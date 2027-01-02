package daemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"amux/internal/access"
	"amux/internal/amuxcfg"
	"amux/internal/core"
	"amux/internal/store"
)

// outBuf bounds the client's outbound queue. Actions and pane input/responses
// are small; this is deep enough that it only ever fills if the socket itself is
// wedged (which the daemon's non-blocking serve loop is designed to prevent).
const outBuf = 1024

const (
	// clientFrameLimit is larger than the daemon's maximum coalesced pane batch
	// after JSON/base64 expansion, while still making every client-side frame
	// allocation finite. A peer that crosses it has desynchronized the stream;
	// Next closes the connection instead of attempting to resume mid-frame.
	clientFrameLimit = 8 << 20
	clientWriteLimit = 5 * time.Second
)

var ErrClientFrameTooLarge = errors.New("daemon client frame exceeds limit")

type clientWrite struct {
	data []byte
	ctx  context.Context
	done chan error
}

// Client is a connection to the daemon. It decodes the inbound frame stream
// (snapshots and action results) one message at a time via Next, and sends
// actions via Send. Send never touches the socket directly: it hands the encoded
// frame to a dedicated writer goroutine over a buffered channel, so a stalled
// socket write can't block the caller (the Bubble Tea Update goroutine, or the
// vterm response-drain goroutine that forwards the emulator's query replies).
type Client struct {
	conn net.Conn
	r    *bufio.Reader
	read sync.Mutex

	out  chan clientWrite
	done chan struct{}
	// writerDone lets Close provide a complete transport-lifetime barrier. The
	// write loop never calls Close, so waiting here cannot self-join.
	writerDone chan struct{}
	once       sync.Once
	// identityOK records that this connection's daemon negotiated the
	// creation identity protocol (NegotiateCreationIdentity). It is per
	// connection: a reconnect negotiates again.
	identityOK atomic.Bool
}

// Dial connects to the daemon socket (single attempt).
func Dial() (*Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second+authDeadline)
	defer cancel()
	return DialContext(ctx)
}

// DialContext connects and authenticates to the daemon while respecting ctx.
// It is used by compatibility relays whose upstream authorization lease must
// not leave a blocked dial alive after the downstream client is revoked.
func DialContext(ctx context.Context) (*Client, error) {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", core.SocketPath())
	if err != nil {
		return nil, err
	}
	credential, err := access.LoadCredential(access.DefaultCredentialDir(access.SubjectHost, access.LocalHostSubject))
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("load daemon host credential: %w", err)
	}
	return authenticateClientContext(ctx, conn, credential)
}

func authenticateClient(conn net.Conn, credential access.Credential) (*Client, error) {
	return authenticateClientContext(context.Background(), conn, credential)
}

func authenticateClientContext(ctx context.Context, conn net.Conn, credential access.Credential) (*Client, error) {
	if ctx == nil {
		_ = conn.Close()
		return nil, context.Canceled
	}
	stopCancellation := watchAuthCancellation(ctx, conn)
	defer stopCancellation()
	_ = conn.SetDeadline(time.Now().Add(authDeadline))
	tlsConfig, err := access.ClientTLSConfig(credential)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("load daemon TLS pin: %w", err)
	}
	secure := tls.Client(conn, tlsConfig)
	if err := secure.HandshakeContext(ctx); err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("verify daemon TLS identity: %w", err)
	}
	defer secure.SetDeadline(time.Time{})
	reader := bufio.NewReader(secure)
	line, err := readBoundedLine(reader, access.MaxBodyBytes)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("read daemon challenge: %w", err)
	}
	var challenge access.SocketChallenge
	if err := json.Unmarshal(line, &challenge); err != nil {
		conn.Close()
		return nil, fmt.Errorf("invalid daemon challenge: %w", err)
	}
	proof, err := access.SignProof(credential, challenge, rand.Reader)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("verify daemon identity: %w", err)
	}
	if err := json.NewEncoder(secure).Encode(proof); err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	line, err = readBoundedLine(reader, access.MaxBodyBytes)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("read daemon authentication: %w", err)
	}
	var welcome access.SocketWelcome
	if err := json.Unmarshal(line, &welcome); err != nil || welcome.Type != access.FrameWelcome || !welcome.OK {
		conn.Close()
		return nil, fmt.Errorf("daemon authentication failed")
	}
	// Define successful authentication as completion before cancellation wins.
	// If cancellation already began, wait for its close callback and fail rather
	// than returning a client whose authenticated transport is being retired.
	if !stopCancellation() {
		return nil, ctx.Err()
	}
	return newClientReader(secure, reader), nil
}

// watchAuthCancellation closes the raw connection on cancellation across the
// complete challenge/proof/welcome exchange, not only TLS HandshakeContext.
// Its returned function is idempotent and waits for any winning close callback,
// making the authentication lifetime a real join barrier.
func watchAuthCancellation(ctx context.Context, conn net.Conn) func() bool {
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		close(closed)
	})
	var once sync.Once
	completed := false
	return func() bool {
		once.Do(func() {
			completed = stop()
			if !completed {
				<-closed
			}
		})
		return completed
	}
}

// newClient wraps a connection and starts its writer goroutine. Used by Dial and
// by tests that dial over an in-memory pipe.
func newClient(conn net.Conn) *Client {
	return newClientReader(conn, bufio.NewReader(conn))
}

func newClientReader(conn net.Conn, reader *bufio.Reader) *Client {
	c := &Client{
		conn:       conn,
		r:          reader,
		out:        make(chan clientWrite, outBuf),
		done:       make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	go c.writeLoop()
	return c
}

// writeLoop is the single writer for the connection: it drains the outbound
// queue to the socket in FIFO order, so byte ordering of input (and query
// replies) is preserved. A write error stops the loop; the reader side surfaces
// the broken connection as an error from Next, which the UI turns into a
// reconnect.
func (c *Client) writeLoop() {
	defer close(c.writerDone)
	for {
		select {
		case <-c.done:
			return
		case request := <-c.out:
			err := c.write(request)
			if request.done != nil {
				request.done <- err
			}
			if err != nil {
				c.stop()
				_ = c.conn.Close()
				return
			}
		}
	}
}

func (c *Client) write(request clientWrite) error {
	if err := request.ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(clientWriteLimit)
	contextBound := false
	if contextDeadline, ok := request.ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
		contextBound = true
	}
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	watchDone := make(chan struct{})
	watchStopped := make(chan struct{})
	go func() {
		defer close(watchStopped)
		select {
		case <-request.ctx.Done():
			_ = c.conn.SetWriteDeadline(time.Now())
		case <-watchDone:
		}
	}()
	_, err := writeAll(c.conn, request.data)
	close(watchDone)
	<-watchStopped
	_ = c.conn.SetWriteDeadline(time.Time{})
	if request.ctx.Err() != nil {
		return request.ctx.Err()
	}
	if err != nil && contextBound && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func writeAll(w io.Writer, data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		n, err := w.Write(data)
		written += n
		data = data[n:]
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrUnexpectedEOF
		}
	}
	return written, nil
}

func (c *Client) stop() { c.once.Do(func() { close(c.done) }) }

// Close stops the writer and closes the connection.
func (c *Client) Close() error {
	c.stop()
	err := c.conn.Close()
	<-c.writerDone
	return err
}

// Send enqueues an action for the writer goroutine without blocking the caller.
// It returns an error only if the action can't be marshalled or the connection
// is already gone; if the outbound queue is full (a wedged socket) the frame is
// dropped rather than stalling the UI, and the ensuing read error triggers a
// reconnect. Ordering is preserved because every frame goes through the same
// FIFO channel and single writer.
func (c *Client) Send(a core.Action) error {
	b, err := marshalClientAction(a)
	if err != nil {
		return err
	}
	return c.enqueue(b)
}

// sendRaw sends one already-encoded JSON frame (without its newline) under
// the same bound and writer as Send.
func (c *Client) sendRaw(frame []byte) error {
	b := append(append([]byte(nil), frame...), '\n')
	if len(b) > clientFrameLimit {
		return ErrClientFrameTooLarge
	}
	return c.enqueue(b)
}

func (c *Client) enqueue(b []byte) error {
	select {
	case c.out <- clientWrite{data: b, ctx: context.Background()}:
		return nil
	case <-c.done:
		return net.ErrClosed
	default:
		return net.ErrClosed
	}
}

// SendContext writes an action through the client's single FIFO writer and
// waits until the complete frame reaches the authenticated daemon connection.
// It is intended for protocol relays that must apply backpressure and cannot
// treat a queued write as delivery. Writes have a five-second ceiling even
// when ctx has no deadline; cancellation interrupts blocked I/O and retires the
// connection because a partially written JSON frame cannot be resumed safely.
func (c *Client) SendContext(ctx context.Context, a core.Action) error {
	if ctx == nil {
		return context.Canceled
	}
	b, err := marshalClientAction(a)
	if err != nil {
		return err
	}
	request := clientWrite{data: b, ctx: ctx, done: make(chan error, 1)}
	select {
	case c.out <- request:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return net.ErrClosed
	}
	select {
	case err := <-request.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select {
		case err := <-request.done:
			return err
		default:
			return net.ErrClosed
		}
	}
}

func marshalClientAction(a core.Action) ([]byte, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if len(b) > clientFrameLimit {
		return nil, ErrClientFrameTooLarge
	}
	return b, nil
}

// Shutdown requests a clean daemon shutdown over the already authenticated
// host stream and waits for the daemon's acknowledgement. It never reads or
// signals a pidfile process.
func (c *Client) Shutdown() error {
	if err := c.Send(core.Action{Action: actionDaemonShutdown}); err != nil {
		return err
	}
	for {
		frame, err := c.Next()
		if err != nil {
			return err
		}
		if frame.Result == nil {
			continue
		}
		if !frame.Result.OK {
			return fmt.Errorf("%s", frame.Result.Error)
		}
		return nil
	}
}

// RecreateSession replaces one runtime through the authenticated host stream.
// It is intentionally not part of restricted session RPC.
func (c *Client) RecreateSession(id string) error {
	return c.RecreateWithItems(id, nil)
}
func (c *Client) RecreateWithItems(id string, fields map[string]string) error {
	if err := c.Send(core.Action{Action: actionSessionRecreate, ID: id, Fields: fields}); err != nil {
		return err
	}
	for {
		frame, err := c.Next()
		if err != nil {
			return err
		}
		if frame.Result == nil {
			continue
		}
		if !frame.Result.OK {
			return fmt.Errorf("%s", frame.Result.Error)
		}
		return nil
	}
}

// Dispatch applies one host lifecycle/control action through the authenticated
// primary daemon and returns the created session id, if any. Snapshot frames
// may precede the result on this subscribed stream and are skipped.
func (c *Client) Dispatch(a core.Action) (string, error) {
	if err := c.Send(a); err != nil {
		return "", err
	}
	for {
		frame, err := c.Next()
		if err != nil {
			return "", err
		}
		if frame.Result == nil {
			continue
		}
		if !frame.Result.OK {
			return "", &RejectedError{Msg: frame.Result.Error, Code: frame.Result.Code}
		}
		return frame.Result.NewID, nil
	}
}

// RejectedError is the daemon's own not-OK answer to an action: the daemon
// received it and replied with a failure. It is not proof that nothing
// happened (a stop can fail after the interrupt was delivered, for instance);
// it only rules out the transport ambiguity of a send or read failure, which
// leaves even whether the daemon saw the action unknown. Its text is the
// daemon's message, unchanged.
type RejectedError struct {
	Msg string
	// Code is the daemon's stable failure class (core.Result.Code), when it
	// set one (e.g. the question queue's "asker_gone" and "answered").
	Code string
}

func (e *RejectedError) Error() string { return e.Msg }

// ResultCode is the daemon's failure class (Code); the provider relays it on
// a session-result without importing this package.
func (e *RejectedError) ResultCode() string { return e.Code }

var _ interface{ ResultCode() string } = (*RejectedError)(nil)

// PaneOpen asks the daemon to attach this connection to a tab of an agent,
// streaming its output back as pane frames. The caller mints paneID (unique
// within the connection).
func (c *Client) PaneOpen(paneID, agentID string, tab, cols, rows int) error {
	return c.Send(core.Action{Action: core.ActionPaneOpen, PaneID: paneID, ID: agentID, Tab: tab, Cols: cols, Rows: rows})
}

func (c *Client) PaneOpenContext(ctx context.Context, paneID, agentID string, tab, cols, rows int) error {
	return c.SendContext(ctx, core.Action{Action: core.ActionPaneOpen, PaneID: paneID, ID: agentID, Tab: tab, Cols: cols, Rows: rows})
}

// PaneInput forwards input bytes to an attached pane.
func (c *Client) PaneInput(paneID string, data []byte) error {
	return c.Send(core.Action{Action: core.ActionPaneInput, PaneID: paneID, Data: data})
}

func (c *Client) PaneInputContext(ctx context.Context, paneID string, data []byte) error {
	return c.SendContext(ctx, core.Action{Action: core.ActionPaneInput, PaneID: paneID, Data: data})
}

// PaneResize forwards a resize to an attached pane.
func (c *Client) PaneResize(paneID string, cols, rows int) error {
	return c.Send(core.Action{Action: core.ActionPaneResize, PaneID: paneID, Cols: cols, Rows: rows})
}

func (c *Client) PaneResizeContext(ctx context.Context, paneID string, cols, rows int) error {
	return c.SendContext(ctx, core.Action{Action: core.ActionPaneResize, PaneID: paneID, Cols: cols, Rows: rows})
}

// PaneClose detaches a pane (the agent keeps running in the daemon's engine).
func (c *Client) PaneClose(paneID string) error {
	return c.Send(core.Action{Action: core.ActionPaneClose, PaneID: paneID})
}

func (c *Client) PaneCloseContext(ctx context.Context, paneID string) error {
	return c.SendContext(ctx, core.Action{Action: core.ActionPaneClose, PaneID: paneID})
}

// Query asks the daemon for a store-backed read model (QueryRepos, QuerySessions)
// and returns its rows as raw JSON for the caller to unmarshal into the matching
// row type. Snapshot frames that arrive first are skipped; a failed Data frame
// surfaces the daemon's error. This is the read counterpart to Send: it keeps the
// CLI from opening the store itself.
func (c *Client) Query(name string) (json.RawMessage, error) {
	return c.queryAction(core.Action{Action: core.ActionQuery, Query: name})
}

// QueryFields is Query with request fields (e.g. QueryQueue's "all").
func (c *Client) QueryFields(name string, fields map[string]string) (json.RawMessage, error) {
	return c.queryAction(core.Action{Action: core.ActionQuery, Query: name, Fields: fields})
}

// queryAction is the general form of Query: it carries a full ActionQuery (so a
// read model can take an id, e.g. QueryRuntimePath) and returns the raw rows.
func (c *Client) queryAction(a core.Action) (json.RawMessage, error) {
	if err := c.Send(a); err != nil {
		return nil, err
	}
	for {
		f, err := c.Next()
		if err != nil {
			return nil, err
		}
		if f.Data == nil {
			continue
		}
		if !f.Data.OK {
			return nil, fmt.Errorf("%s", f.Data.Error)
		}
		return f.Data.Rows, nil
	}
}

// CodexControl reads the actual daemon startup selection with a bounded wait.
// Older daemons return an unknown-query error rather than a guessed selection.
func (c *Client) CodexControl() (amuxcfg.Control, error) {
	var control amuxcfg.Control
	if err := c.conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return control, err
	}
	defer c.conn.SetDeadline(time.Time{})
	raw, err := c.Query(core.QueryCodexControl)
	if err != nil {
		return control, err
	}
	if err := json.Unmarshal(raw, &control); err != nil {
		return control, err
	}
	if control.Effective != amuxcfg.PTY && control.Effective != amuxcfg.AppServer {
		return control, fmt.Errorf("daemon did not report a Codex control selection")
	}
	return control, nil
}

// Version reports the daemon build and the database schema it owns. The
// deadline keeps diagnostics bounded when a stale process accepts a connection
// but does not answer. A daemon predating this query returns an unknown-query
// error, which callers render as an unknown version rather than guessing.
func (c *Client) Version() (core.VersionInfo, error) {
	var info core.VersionInfo
	if err := c.conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return info, err
	}
	defer c.conn.SetDeadline(time.Time{})
	raw, err := c.Query(core.QueryVersion)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, err
	}
	if info.DaemonVersion == "" || info.DaemonProtocol == 0 {
		return info, fmt.Errorf("daemon returned incomplete version information")
	}
	return info, nil
}

// Snapshot returns the daemon's current session rail — the same inventory it
// broadcasts to subscribers — so a peer (the provider) publishes it without
// opening the store itself.
func (c *Client) Snapshot() ([]core.Session, error) {
	raw, err := c.queryAction(core.Action{Action: core.ActionQuery, Query: core.QuerySnapshot})
	if err != nil {
		return nil, err
	}
	var sessions []core.Session
	if len(raw) == 0 {
		return nil, nil
	}
	return sessions, json.Unmarshal(raw, &sessions)
}

// RuntimePath resolves a session id to the on-disk transcript path a runtime-event
// stream tails, via the daemon (empty when the session has no supported record).
func (c *Client) RuntimePath(id string) (string, error) {
	raw, err := c.queryAction(core.Action{Action: core.ActionQuery, Query: core.QueryRuntimePath, ID: id})
	if err != nil {
		return "", err
	}
	var path string
	if len(raw) == 0 {
		return "", nil
	}
	return path, json.Unmarshal(raw, &path)
}

// RuntimeRecord resolves a session id to its on-disk transcript and the runtime
// that wrote it, via the daemon. A zero record (empty Path) means the session has
// no record a runtime-event reader supports.
func (c *Client) RuntimeRecord(id string) (core.RuntimeRecord, error) {
	raw, err := c.queryAction(core.Action{Action: core.ActionQuery, Query: core.QueryRuntimeRecord, ID: id})
	if err != nil {
		return core.RuntimeRecord{}, err
	}
	var rec core.RuntimeRecord
	if len(raw) == 0 {
		return rec, nil
	}
	return rec, json.Unmarshal(raw, &rec)
}

// Frame is a decoded inbound message: exactly one of Snapshot/Result/Pane/Data
// is set.
type Frame struct {
	Snapshot *core.Snapshot
	Result   *core.Result
	// Identity accompanies Result on an identity creation's answer
	// (DispatchIdentity); nil otherwise.
	Identity *store.Identity
	Pane     *core.PaneFrame
	Data     *core.Data
}

// Next blocks until the next frame arrives (or the connection errors).
func (c *Client) Next() (Frame, error) {
	return c.NextContext(context.Background())
}

// NextContext reads one complete daemon frame with a hard byte cap. Only one
// read may be active per Client. Cancellation interrupts the underlying read;
// Close likewise interrupts it by closing the connection.
func (c *Client) NextContext(ctx context.Context) (Frame, error) {
	if ctx == nil {
		return Frame{}, context.Canceled
	}
	c.read.Lock()
	defer c.read.Unlock()
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	contextDeadline, hasContextDeadline := ctx.Deadline()
	if hasContextDeadline {
		if err := c.conn.SetReadDeadline(contextDeadline); err != nil {
			return Frame{}, err
		}
	}
	watchDone := make(chan struct{})
	watchStopped := make(chan struct{})
	go func() {
		defer close(watchStopped)
		select {
		case <-ctx.Done():
			_ = c.conn.SetReadDeadline(time.Now())
		case <-watchDone:
		}
	}()
	line, err := readBoundedLine(c.r, clientFrameLimit)
	close(watchDone)
	<-watchStopped
	_ = c.conn.SetReadDeadline(time.Time{})
	if err != nil {
		// Any failed read may have consumed a partial JSON line. Retire the
		// connection rather than interpreting its suffix as another frame.
		c.stop()
		_ = c.conn.Close()
		if ctx.Err() != nil {
			return Frame{}, ctx.Err()
		}
		if hasContextDeadline && !time.Now().Before(contextDeadline) {
			return Frame{}, context.DeadlineExceeded
		}
		return Frame{}, err
	}
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return Frame{}, err
	}
	switch env.Type {
	case "snapshot":
		var s core.Snapshot
		if err := json.Unmarshal(line, &s); err != nil {
			return Frame{}, err
		}
		return Frame{Snapshot: &s}, nil
	case "result":
		var r identityResult
		if err := json.Unmarshal(line, &r); err != nil {
			return Frame{}, err
		}
		return Frame{Result: &r.Result, Identity: r.Identity}, nil
	case core.FramePaneReset, core.FramePaneOutput, core.FramePaneExit:
		var p core.PaneFrame
		if err := json.Unmarshal(line, &p); err != nil {
			return Frame{}, err
		}
		return Frame{Pane: &p}, nil
	case core.FrameData:
		var dm core.Data
		if err := json.Unmarshal(line, &dm); err != nil {
			return Frame{}, err
		}
		return Frame{Data: &dm}, nil
	default:
		// Unknown frame: return an empty frame so the caller can keep reading.
		return Frame{}, nil
	}
}

func readBoundedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		// ReadSlice waits for its whole internal buffer when no delimiter is
		// present. Once less than that buffer remains, consume individual bytes
		// so the first byte over the limit is rejected immediately instead of
		// waiting for an attacker to supply a full additional buffer.
		if limit-len(line) <= reader.Size() {
			b, err := reader.ReadByte()
			if err != nil {
				return nil, err
			}
			if len(line) == limit {
				return nil, ErrClientFrameTooLarge
			}
			line = append(line, b)
			if b == '\n' {
				return line, nil
			}
			continue
		}
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > limit {
			return nil, ErrClientFrameTooLarge
		}
		line = append(line, fragment...)
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// RelayHostProof checks that another local process holds the current host
// credential, using the daemon's own challenge/proof unchanged: it opens the
// host socket (pinned by this process's host credential), hands the daemon's
// issuer-signed challenge to prove, forwards the returned proof, and requires
// the daemon's welcome. The host listener admits only SubjectHost keys, so a
// session or provider credential fails here. The authenticated connection is
// closed without sending any request. `amux device` uses it to gate its local
// administration channel.
func RelayHostProof(ctx context.Context, prove func(access.SocketChallenge) (access.SocketProof, error)) error {
	pin, err := access.LoadCredential(access.DefaultCredentialDir(access.SubjectHost, access.LocalHostSubject))
	if err != nil {
		return fmt.Errorf("load daemon host credential: %w", err)
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", core.SocketPath())
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := watchAuthCancellation(ctx, conn)
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(authDeadline))
	tlsConfig, err := access.ClientTLSConfig(pin)
	if err != nil {
		return fmt.Errorf("load daemon TLS pin: %w", err)
	}
	secure := tls.Client(conn, tlsConfig)
	if err := secure.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("verify daemon TLS identity: %w", err)
	}
	reader := bufio.NewReader(secure)
	line, err := readBoundedLine(reader, access.MaxBodyBytes)
	if err != nil {
		return fmt.Errorf("read daemon challenge: %w", err)
	}
	var challenge access.SocketChallenge
	if err := json.Unmarshal(line, &challenge); err != nil {
		return fmt.Errorf("invalid daemon challenge: %w", err)
	}
	if err := access.VerifyChallenge(pin, challenge); err != nil {
		return fmt.Errorf("verify daemon identity: %w", err)
	}
	proof, err := prove(challenge)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(secure).Encode(proof); err != nil {
		return err
	}
	line, err = readBoundedLine(reader, access.MaxBodyBytes)
	if err != nil {
		return fmt.Errorf("read daemon authentication: %w", err)
	}
	var welcome access.SocketWelcome
	if err := json.Unmarshal(line, &welcome); err != nil || welcome.Type != access.FrameWelcome || !welcome.OK {
		return access.ErrInvalidCredential
	}
	return nil
}
