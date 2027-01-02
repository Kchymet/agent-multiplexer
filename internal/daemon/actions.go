package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"amux/internal/access"
	"amux/internal/agent"
	"amux/internal/codexapp"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/launchenv"
	"amux/internal/panespec"
	"amux/internal/store"
	"amux/internal/wsops"
)

// actionDaemonShutdown is intentionally absent from core.ControlActions. It is
// a protected operator operation accepted only on the TLS-authenticated host
// stream; restricted session RPC has a closed vocabulary that excludes it.
const actionDaemonShutdown = "daemon.shutdown"
const actionSessionRecreate = "session.recreate"

const shutdownResponseGrace = 250 * time.Millisecond

// handle executes a control action and returns a Result. State-changing actions
// share wsops.Apply with the multiplexer server and CLI; refresh just re-polls;
// start and steer are engine-only (no store change) and served here.
func (d *Daemon) handle(ctx context.Context, a core.Action) core.Result {
	// A steering verb may hand back a wait (a cold-start prompt's delivery,
	// steer_verify.go) that must run only after handleAction has released the
	// admission it took. A caller already holding admission cannot wait for
	// work that needs that admission, so it gets no slot.
	if a.Action != core.ActionSteer || effectAdmissionHeld(ctx) || postActionFrom(ctx) != nil {
		return d.handleAction(ctx, a)
	}
	ctx, slot := withPostActionSlot(ctx)
	res := d.handleAction(ctx, a)
	if !res.OK || slot.wait == nil {
		return res
	}
	if err := slot.wait(ctx); err != nil {
		return fail("%v", err)
	}
	return res
}

// handleAction is handle without the post-admission wait.
func (d *Daemon) handleAction(ctx context.Context, a core.Action) core.Result {
	if a.Action == core.ActionHandoff {
		return fail("owner acceptance requires authenticated session RPC")
	}
	if isItemVerb(a.Action) && !effectAdmissionHeld(ctx) {
		// Items touch only the item store, under the acting session's lock.
		return d.handleItemAction(ctx, a)
	}
	// Direct session actions and cloud approvals can arrive independently
	// of the queue endpoint. Bind them to the same exact permission identity.
	if d.answers != nil && a.Action == core.ActionSteer && a.Fields[core.SteerVerb] == core.SteerPermission {
		return d.acceptPermission(ctx, a)
	}
	if a.Action == core.ActionSteer && a.Fields[core.SteerVerb] == core.SteerAnswer && !effectAdmissionHeld(ctx) {
		// A relayed VerbAnswer is a queue answer bound to the steered session
		// (access already confined it to the host: allowSteer admits no
		// restricted principal for it).
		return d.handleQueueAction(ctx, steerAnswerAction(a))
	}
	if isQueueVerb(a.Action) && !effectAdmissionHeld(ctx) {
		// A queue answer re-derives its entry, then runs an existing guarded
		// verb (a steer, an item state change) under that verb's own locks.
		return d.handleQueueAction(ctx, a)
	}
	if (a.Action == "" || a.Action == core.ActionRefresh) && !effectAdmissionHeld(ctx) {
		// A refresh only wakes the poller; it reads and changes nothing.
		if err := revalidateDeferred(ctx); err != nil {
			return fail("authorization changed before execution: %v", err)
		}
		d.triggerPoll()
		return ok()
	}
	// releaseCreation is set while a creation holds creationMu under the shared
	// gate; the new session starts under its own lock after it is released.
	var releaseCreation func()
	// lockedMembers is the member set a workgroup start resolved and locked; it
	// starts exactly those, never a member a concurrent creation just added.
	var lockedMembers []string
	if id, ok := sessionScopedAction(a); ok && !effectAdmissionHeld(ctx) {
		// The action touches only one session's runtime and credential, so it
		// waits only for that session (and for holders of the unsplit gate).
		// Every policy mutation still takes the gate exclusively, so the guard
		// below cannot be crossed by one.
		waitStart := time.Now()
		release := d.admitSessions(id, guardSubject(ctx), a.Fields["handoff"])
		defer release()
		admitted := time.Now()
		defer func() {
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held session %s %v (waited %v)", a.Action, a.ID, id,
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
	} else if ids, creation, ok := archiveScopedAction(a); ok && !effectAdmissionHeld(ctx) {
		// Archiving, renaming or deleting a session changes only that session
		// (and a root's members), so it locks exactly those, plus the caller's
		// session for its guard. Every other check on them runs under their
		// locks or the exclusive gate. Archive and delete also hold creationMu
		// so no member is added meanwhile; if one was added before it was
		// taken, the locked set is stale and the pass starts again.
		waitStart := time.Now()
		release := sync.OnceFunc(d.admitSessions(append(append([]string{}, ids...), guardSubject(ctx), a.Fields["handoff"])...))
		defer release()
		if creation {
			d.creationMu.Lock()
			if current, found := sessionAndMembers(a.ID); !found || !sameMembers(ids, current) {
				d.creationMu.Unlock()
				release()
				if !found {
					return fail("session %s not found", a.ID)
				}
				return d.handle(ctx, a)
			}
			defer d.creationMu.Unlock()
		}
		admitted := time.Now()
		defer func() {
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held %d sessions %v (waited %v)", a.Action, a.ID, len(ids),
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
	} else if ids, ok := repoScopedAction(a); ok && !effectAdmissionHeld(ctx) {
		// Tracking a repo or re-scoping one agent's repos changes no other
		// session's authorization: removing a repo and changing a coordinator's
		// repo ceiling stay exclusive. The git work serializes with creations
		// and deletions on creationMu.
		waitStart := time.Now()
		release := d.admitSessions(append(ids, guardSubject(ctx))...)
		defer release()
		d.creationMu.Lock()
		defer d.creationMu.Unlock()
		admitted := time.Now()
		defer func() {
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held repo work %v (waited %v)", a.Action, a.ID,
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
	} else if workgroupStart(a) && !effectAdmissionHeld(ctx) {
		// A workgroup start starts every member. It resolves them once, locks
		// exactly those sessions and starts only those: a member a concurrent
		// creation adds afterwards is started by that creation, under its lock.
		waitStart := time.Now()
		release := d.admitShared()
		defer release()
		ids, err := d.agentsUnder(a.ID)
		if err != nil {
			return fail("%v", err)
		}
		if len(ids) == 0 {
			return fail("no agent to start for %q", a.ID)
		}
		unlock := d.sessionLocks.lock(append(ids, guardSubject(ctx))...)
		defer unlock()
		lockedMembers = ids
		admitted := time.Now()
		defer func() {
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held %d sessions %v (waited %v)", a.Action, a.ID, len(ids),
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
	} else if creationAction(a) && !effectAdmissionHeld(ctx) {
		// Creating a session changes no existing session's authorization.
		// Grants and membership moves are exclusive, and archive and delete
		// hold creationMu, so none crosses it. Creations serialize among
		// themselves on creationMu, which also keeps reconcile from opening a
		// half-created session's mailbox. A guarded caller's session is locked
		// so an archive of the caller cannot cross its guard.
		waitStart := time.Now()
		release := sync.OnceFunc(d.admitSessions(guardSubject(ctx)))
		defer release()
		d.creationMu.Lock()
		var once sync.Once
		releaseCreation = func() {
			once.Do(func() {
				d.creationMu.Unlock()
				release()
			})
		}
		defer releaseCreation()
		admitted := time.Now()
		defer func() {
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held creation %v (waited %v)", a.Action, a.ID,
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
	} else if !effectAdmissionHeld(ctx) {
		waitStart := time.Now()
		var admitted time.Time
		defer func() {
			// The gates taken below serialize every session's reports; an action
			// holding them for long is the usual cause of a daemon-wide stall.
			if admitted.IsZero() {
				return
			}
			if held := time.Since(admitted); held >= slowSessionDispatch {
				stallLog.printf("action-held:"+a.Action, "action %s %s held the effect gate %v (waited %v)", a.Action, a.ID,
					held.Round(time.Millisecond), admitted.Sub(waitStart).Round(time.Millisecond))
			}
		}()
		// Use the same lock order as mailbox serving: dispatch ownership, then
		// effect admission. For an explicit restore, drain the old completion
		// owner before taking effectMu; its cleanup may already be waiting there.
		// Holding dispatchMu prevents another old-principal call entering between
		// that drain and the final admission lock.
		if d.sessionRPC != nil {
			d.sessionRPC.dispatchMu.Lock()
			defer d.sessionRPC.dispatchMu.Unlock()
			if restore, _ := hostRestoreRequested(a); restore {
				d.sessionRPC.completions.cancelAndWait(a.ID)
				session, found, err := lookupSession(a.ID)
				if err != nil {
					return fail("restore session: %v", err)
				}
				if found && session.Role() == store.RoleCoordinator {
					// A group restore also regrants eligible members. Drain any
					// member completion owner before taking its cleanup effect lock.
					db, err := store.OpenReadOnly()
					if err != nil {
						return fail("restore members: %v", err)
					}
					children, err := db.Children(a.ID)
					db.Close()
					if err != nil {
						return fail("restore members: %v", err)
					}
					for _, child := range children {
						if !child.Archived {
							d.sessionRPC.completions.cancelAndWait(child.ID)
						}
					}
				}
			}
		}
		d.lockEffectExclusive()
		defer d.effectMu.Unlock()
		admitted = time.Now()
		if d.sessionRPC != nil {
			if restore, _ := hostRestoreRequested(a); restore {
				// A self-completion takes no dispatchMu, so one may have registered
				// since the drain; finish rechecks ownership and skips it.
				d.sessionRPC.completions.cancel(a.ID)
			}
		}
		ctx = withEffectAdmission(ctx)
	}
	if err := revalidateDeferred(ctx); err != nil {
		return fail("authorization changed before execution: %v", err)
	}
	switch a.Action {
	case actionSessionRecreate, core.ActionRestart:
		if a.Action == actionSessionRecreate {
			if err := validateFields(a.Fields, "handoff", "withdraw"); err != nil {
				return fail("session recreation accepts exactly one session id: %v", err)
			}
		}
		if a.ID == "" || a.Kind != "" || a.Cwd != "" || a.Target != "" || a.Query != "" ||
			(a.Action == core.ActionRestart && len(a.Fields) != 0) || a.PaneID != "" || a.Tab != 0 || a.Cols != 0 || a.Rows != 0 || len(a.Data) != 0 {
			return fail("session restart/recreation accepts exactly one session id")
		}
		var db *store.DB
		if a.Action == actionSessionRecreate {
			var err error
			db, err = store.Open()
			if err != nil {
				return failErr(err)
			}
			defer db.Close()
			if err := db.CheckItems(a.ID, false, wsops.Disposition(a.Fields)); err != nil {
				return failErr(err)
			}
		}
		if err := d.replaceSession(ctx, a.ID, a.Action == actionSessionRecreate); err != nil {
			return fail("%v", err)
		}
		if db != nil {
			if err := db.DisposeItems(a.ID, false, wsops.Disposition(a.Fields)); err != nil {
				return fail("runtime recreated but inbox disposition failed: %v", err)
			}
		}
		d.triggerPoll()
		r := ok()
		if a.Action == core.ActionRestart {
			r.RestartedID = a.ID
		}
		return r
	case actionDaemonShutdown:
		if a.ID != "" || a.Kind != "" || a.Cwd != "" || a.Target != "" || a.Query != "" ||
			len(a.Fields) != 0 || a.PaneID != "" || a.Tab != 0 || a.Cols != 0 || a.Rows != 0 || len(a.Data) != 0 {
			return fail("daemon shutdown accepts no arguments")
		}
		// connState writes the successful result asynchronously. Give the
		// authenticated caller a bounded opportunity to observe it before Run
		// tears down the authority and listener.
		// Acceptance is final once this result is returned. The client normally
		// closes immediately after observing it, so its connection context must
		// not cancel the already-authorized shutdown during the response grace.
		if !d.startDeferredWork(func() {
			timer := time.NewTimer(shutdownResponseGrace)
			defer timer.Stop()
			<-timer.C
			d.requestShutdown()
		}) {
			return fail("daemon shutdown is already in progress")
		}
		return ok()
	case "", core.ActionRefresh:
		d.triggerPoll()
		return ok()
	case core.ActionStart:
		start := func() error { return d.startEngineFor(ctx, a.ID) }
		if lockedMembers != nil {
			start = func() error {
				if err := revalidateDeferred(ctx); err != nil {
					return err
				}
				return d.startAgents(ctx, a.ID, lockedMembers)
			}
		}
		if err := start(); err != nil {
			return fail("%v", err)
		}
		d.triggerPoll()
		return ok()
	case core.ActionAccountManage:
		r, err := accountManageFields(a)
		if err != nil {
			return fail("account_request_invalid")
		}
		result := d.accountCall(ctx, r, false)
		if !result.OK {
			return fail("%s", result.Error)
		}
		return ok()
	case core.ActionAuthReload:
		if err := d.queueAuthReload(a); err != nil {
			return fail("%v", err)
		}
		d.triggerPoll()
		return ok()
	case core.ActionCodexLogin:
		if err := d.codexLogin(a); err != nil {
			return fail("%v", err)
		}
		return ok()
	case core.ActionSteer:
		// Engine-only like start: it drives the agent inside a running session and
		// changes no store state, so it never reaches wsops.
		if err := d.steer(ctx, a); err != nil {
			r := fail("%v", err)
			var busy *composerBusyError
			if errors.As(err, &busy) {
				r.Code = codeComposerBusy
			}
			return r
		}
		return ok()
	default:
		// One descriptor-driven path: Dispatch stops the engine (via killEngineFor)
		// for the verbs whose descriptor says so — including set-archived, which the
		// old inline switch missed, so the CLI's archive left the process running
		// while the TUI's stopped it. killEngineFor runs before the store mutation so
		// a root delete still reads its children from the pre-deletion store.
		if err := d.accountCreationReady(ctx, a); err != nil {
			return fail("%v", err)
		}
		var newID string
		var err error
		if restore, restoreErr := hostRestoreRequested(a); restoreErr != nil {
			return fail("%v", restoreErr)
		} else if restore {
			newID, err = d.restoreSessionAccess(ctx, a)
		} else if call := identityCallFrom(ctx); call != nil {
			// Only the host loop sets this (hostIdentityAction), and only for a
			// creation verb: the same dispatch, returning the store identity.
			var ident store.Identity
			ident, err = d.dispatchIdentity(ctx, a, call.req.ExpectRoot, d.killEngineFor)
			if err == nil {
				newID, call.identity, call.set = ident.ID, ident, true
			}
		} else {
			newID, err = d.dispatch(ctx, a, d.killEngineFor)
		}
		if err != nil {
			return failErr(err)
		}
		d.triggerPoll()
		r := ok()
		r.NewID = newID
		if desc := core.DescriptorFor(a.Action); desc.CreatesSession && newID != "" {
			// Start the exact session returned by every creation verb. The native TUI
			// also starts a new session by attaching to it, but remote/headless clients
			// do not necessarily attach after creation. In particular, an add-agent
			// prompt must begin running without waiting for the user to switch to it.
			// For a root, the returned id is the coordinator itself; startAgent avoids
			// startEngineFor's root fan-out to the members.
			start := func() error { return d.startAgent(ctx, newID) }
			if releaseCreation != nil {
				// Start under the new session's admission, taken together with
				// the caller's in one sorted acquisition: adding a key to a
				// held set could deadlock against a workgroup archive.
				releaseCreation()
				start = func() error {
					release := d.admitSessions(newID, guardSubject(ctx))
					defer release()
					return d.startAgent(ctx, newID)
				}
			}
			if err := start(); err != nil {
				kind := "agent"
				if desc.TargetsRoot {
					kind = "workgroup"
				}
				r.OK = false
				r.Error = fmt.Sprintf("%s %s created, but failed to start: %v; open it to retry", kind, newID, err)
			}
			d.triggerPoll()
		}
		return r
	}
}

func hostRestoreRequested(action core.Action) (bool, error) {
	switch action.Action {
	case core.ActionSetArchived:
		return action.Fields["archived"] == "false", nil
	case core.ActionArchive:
		session, found, err := wsops.ResolveSession(action.ID)
		if err != nil {
			return false, err
		}
		if !found {
			return false, fmt.Errorf("session %s not found", action.ID)
		}
		return session.Archived, nil
	default:
		return false, nil
	}
}

// restoreSessionAccess is reached only through the authenticated host stream.
// It drains any completion owner and proves the old runtime quiescent, then
// explicitly regrants exactly the latest revoked credential while archived
// policy remains fail-closed. Only a confirmed successor permits the active
// store transition. Partial publication is observed, never blindly retried;
// archived/current and archived/revoked are both explicit retryable states.
func (d *Daemon) restoreSessionAccess(ctx context.Context, action core.Action) (string, error) {
	session, found, err := wsops.ResolveSession(action.ID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("session %s not found", action.ID)
	}
	if session.Mode == store.ModeConsole || session.Mode == store.ModeOverseer {
		return "", d.restoreConsoleAccess(ctx, session)
	}
	if !session.IsRoot() {
		parent, found, err := lookupSession(session.RootID)
		if err != nil {
			return "", err
		}
		if found && parent.Archived {
			return "", fmt.Errorf("restore workgroup %q before restoring member %q", parent.ID, session.ID)
		}
	}
	expected, regrant, lapsed, err := d.restoreCredentialState(ctx, action.ID)
	if err != nil {
		return "", err
	}
	if !session.Archived && !regrant {
		return wsops.Dispatch(ctx, action, d.killEngineFor)
	}
	if !session.Archived {
		// Repair an active/revoked row left by an older partial restore before
		// attempting a successor publication. The archived policy state is the
		// durable recovery marker; an explicit retry can always resume from it.
		_, archiveErr := wsops.ApplyResult(ctx, core.Action{
			Action: core.ActionSetArchived,
			ID:     action.ID,
			Fields: map[string]string{"archived": "true"},
		})
		current, currentFound, lookupErr := lookupSession(action.ID)
		if lookupErr != nil || !currentFound || !current.Archived {
			return "", errors.Join(archiveErr, lookupErr, fmt.Errorf("restore recovery could not preserve archived state"))
		}
	}
	if session.Role() == store.RoleCoordinator {
		// Keep the root archived until every previously active member has a
		// usable credential. Partial publication remains fenced by the parent
		// and is safe to retry through this explicit host operation.
		db, openErr := store.OpenReadOnly()
		if openErr != nil {
			return "", openErr
		}
		children, readErr := db.Children(session.ID)
		db.Close()
		if readErr != nil {
			return "", readErr
		}
		for _, child := range children {
			if child.Archived {
				continue
			}
			if err := d.restoreDormantAccess(ctx, child, true); err != nil {
				return "", fmt.Errorf("restore workgroup member %s: %w", child.ID, err)
			}
		}
	}
	var newID string
	d.authMu.Lock()
	d.permissions.retireAnd(action.ID, func() {
		if err = d.quiesceSessionRuntimeLocked(action.ID); err != nil {
			return
		}
		var successor access.Principal
		if regrant {
			// Retire a merely lapsed key only now, with archived policy committed
			// and the runtime proven quiescent, so an earlier failure in this
			// flow cannot leave the subject revoked with no successor.
			if lapsed != nil {
				if revokeErr := d.authority.RevokeCurrent(ctx, *lapsed); revokeErr != nil {
					err = fmt.Errorf("retire expired credential before regrant: %w", revokeErr)
					return
				}
			}
			if _, regrantErr := d.authority.Regrant(ctx, access.SubjectSession, action.ID, expected); regrantErr != nil {
				current, currentErr := d.authority.Current(ctx, access.SubjectSession, action.ID)
				if currentErr != nil || current.Generation != expected+1 {
					err = fmt.Errorf("restore credential regrant: %w", regrantErr)
					return
				}
			}
			current, currentErr := d.authority.Current(ctx, access.SubjectSession, action.ID)
			if currentErr != nil || current.Generation != expected+1 {
				err = errors.Join(currentErr, fmt.Errorf("restore successor generation was not published"))
				return
			}
			successor = access.Principal{
				KeyID: current.KeyID, SubjectID: current.SubjectID, Kind: current.Kind, Generation: current.Generation,
			}
		}

		// Only now publish the active store row. Until the successor is confirmed,
		// archived policy denies every operation even though the fresh key may be
		// cryptographically readable from the stable credential directory.
		var applyErr error
		newID, applyErr = wsops.Dispatch(ctx, action, nil)
		if applyErr == nil {
			return
		}
		current, currentFound, lookupErr := lookupSession(action.ID)
		if lookupErr == nil && currentFound && !current.Archived {
			// The store mutation committed but its caller observed an uncertain
			// failure. Do not retry it; the intended state is already durable.
			return
		}
		err = applyErr
		if regrant && successor.KeyID != "" {
			// The store stayed archived, so retire the unused successor when
			// possible. Failure is still fail-closed: archived policy denies this
			// credential, and a later explicit retry can finish the transition.
			if revokeErr := d.authority.RevokeCurrent(ctx, successor); revokeErr != nil && !errors.Is(revokeErr, access.ErrGenerationChanged) {
				err = errors.Join(err, fmt.Errorf("retire unused restore credential: %w", revokeErr))
			}
		}
	})
	d.authMu.Unlock()
	if err != nil {
		return "", err
	}
	return newID, nil
}

// quiesceSessionRuntimeLocked terminates every process that could retain this
// session's stable credential-directory mount. Engine.Kill and Supervisor.Close
// are synchronous: their production implementations return only after the
// launched process has been reaped. We additionally verify the exact captured
// handles are no longer live before a caller may publish a successor key.
// d.authMu and the permission gate are held by the caller.
func (d *Daemon) quiesceSessionRuntimeLocked(subjectID string) error {
	delete(d.authPending, engine.Key{AgentID: subjectID, Tab: panespec.TabAgent})
	var instances []engine.Instance
	if d.engine != nil {
		for tab := 0; tab < 3; tab++ {
			key := engine.Key{AgentID: subjectID, Tab: tab}
			if instance, ok := d.engine.Lookup(key); ok {
				instances = append(instances, instance)
			}
			d.engine.Kill(key)
		}
	}
	var supervisor *codexapp.Supervisor
	if d.codex != nil {
		supervisor, _ = d.codex.Get(subjectID)
	}
	d.closeCodex(subjectID)
	for _, instance := range instances {
		if instance.Alive() {
			return fmt.Errorf("session %s runtime did not terminate", subjectID)
		}
		if current, ok := d.engine.Lookup(instance.Key()); ok && current == instance {
			return fmt.Errorf("session %s runtime remains published", subjectID)
		}
	}
	if supervisor != nil {
		if current, ok := d.codex.Get(subjectID); ok && current == supervisor {
			return fmt.Errorf("session %s App Server did not terminate", subjectID)
		}
	}
	return nil
}

// restoreCredentialState reports, without mutating the authority, whether a
// restore must regrant and which generation it must follow. For a merely
// expired current key it also returns that principal so the caller can retire
// it immediately before regranting, once every other precondition holds.
func (d *Daemon) restoreCredentialState(ctx context.Context, subjectID string) (expected uint64, regrant bool, lapsed *access.Principal, err error) {
	if d.authority == nil {
		return 0, false, nil, fmt.Errorf("credential authority unavailable")
	}
	_, err = d.authority.Current(ctx, access.SubjectSession, subjectID)
	switch {
	case err == nil, errors.Is(err, access.ErrNotProvisioned):
		return 0, false, nil, nil
	case errors.Is(err, access.ErrExpired):
		credential, loadErr := access.LoadCredential(d.authority.CredentialDir(access.SubjectSession, subjectID))
		if loadErr != nil {
			return 0, false, nil, loadErr
		}
		principal := credentialPrincipal(credential)
		return principal.Generation, true, &principal, nil
	case errors.Is(err, access.ErrRevoked):
		revoked, lastErr := d.authority.LastRevoked(ctx, access.SubjectSession, subjectID)
		if lastErr != nil {
			return 0, false, nil, lastErr
		}
		return revoked.Generation, true, nil, nil
	default:
		return 0, false, nil, err
	}
}

// restoreConsoleAccess restores the built-in console, which has no store row
// and is never archived. Its runtime is quiesced and exactly the latest lapsed
// or revoked generation is regranted; nothing in the store changes. The
// reconcile loop reopens the mailbox once a current credential exists.
func (d *Daemon) restoreConsoleAccess(ctx context.Context, session store.Session) error {
	return d.restoreDormantAccess(ctx, session, false)
}

// restoreDormantAccess reuses the host authority path for console recovery and
// members fenced by an archived parent. It never changes a member's own flag.
func (d *Daemon) restoreDormantAccess(ctx context.Context, session store.Session, quiesce bool) error {
	expected, regrant, lapsed, err := d.restoreCredentialState(ctx, session.ID)
	if err != nil || (!regrant && !quiesce) {
		return err
	}
	d.authMu.Lock()
	defer d.authMu.Unlock()
	d.permissions.retireAnd(session.ID, func() {
		if err = d.quiesceSessionRuntimeLocked(session.ID); err != nil {
			return
		}
		if !regrant {
			return
		}
		if lapsed != nil {
			if revokeErr := d.authority.RevokeCurrent(ctx, *lapsed); revokeErr != nil {
				err = fmt.Errorf("retire expired session credential before regrant: %w", revokeErr)
				return
			}
		}
		if _, regrantErr := d.authority.Regrant(ctx, access.SubjectSession, session.ID, expected); regrantErr != nil {
			current, currentErr := d.authority.Current(ctx, access.SubjectSession, session.ID)
			if currentErr != nil || current.Generation != expected+1 {
				err = fmt.Errorf("restore session credential regrant: %w", regrantErr)
			}
		}
	})
	return err
}

// replaceSession preflights a host-authorized replacement before stopping the
// old runtime. A restart replaces the named agent and App Server, preserving
// conversation identity, sibling sessions and terminal/editor processes.
// Compatibility recreation also stops tabs retaining obsolete access mounts.
func (d *Daemon) replaceSession(ctx context.Context, id string, allTabs bool) error {
	_, err := d.replaceSessionWith(ctx, id, replaceOptions{allTabs: allTabs})
	return err
}

// replaceOptions tune replaceSessionWith.
type replaceOptions struct {
	allTabs bool
	// retarget, when set, rewrites the resolved launch argv before the first
	// attempt (a crash fallback relaunches the version a session ran before).
	retarget func(argv []string) ([]string, error)
	// fallback, when set, rewrites a freshly resolved launch argv for a second
	// attempt when launching the replacement fails after the old runtime was
	// stopped, so the session is not left dead (a harness update falls back to
	// the version the session ran before).
	fallback func(argv []string) ([]string, error)
}

// fallbackLaunchError reports that the replacement failed to launch but the
// fallback launch succeeded: the session runs, on the fallback argv.
type fallbackLaunchError struct{ err error }

func (e *fallbackLaunchError) Error() string {
	return fmt.Sprintf("replacement failed to launch (%v); relaunched with the fallback", e.err)
}
func (e *fallbackLaunchError) Unwrap() error { return e.err }

// replaceSessionWith is replaceSession returning the published runtime
// (engine.Instance or *codexapp.Supervisor).
func (d *Daemon) replaceSessionWith(ctx context.Context, id string, opts replaceOptions) (any, error) {
	allTabs := opts.allTabs
	spec, err := d.launchSpec(ctx, id)
	if err != nil {
		return nil, err
	}
	if spec.Session.Archived {
		return nil, fmt.Errorf("session %s is archived; restore it before restarting", id)
	}
	record := d.captureRestart(engine.Key{AgentID: id, Tab: panespec.TabAgent})
	work := d.restartIntent(startIntent{record: &record, resumeGoal: true}, &spec)
	kill := func() {
		if allTabs {
			d.killRuntimeFor(id)
			return
		}
		d.authMu.Lock()
		defer d.authMu.Unlock()
		d.permissions.retireAnd(id, func() {
			key := engine.Key{AgentID: id, Tab: panespec.TabAgent}
			delete(d.authPending, key)
			if d.engine != nil {
				d.engine.Kill(key)
			}
			d.closeCodex(id)
		})
	}
	if d.structuredControl(spec.Session) {
		session := spec.Session
		launch := func(dir string, env, argv []string, endpoint string) (any, error) {
			published, _, err := d.publishPermissionRuntime(id, func() (any, error) {
				return d.codex.Ensure(ctx, id, dir, env, argv, endpoint, session.Model, session.Prompt, session.ClaudeID, codexapp.LaunchOptions{Sandbox: panespec.CodexSandboxForLaunch(), RestartWork: work, Goals: agent.NativeGoals(session), ScheduledRecovery: d.managedRecovery(session)})
			})
			if err != nil {
				return nil, err
			}
			if _, ok := published.(*codexapp.Supervisor); !ok {
				return nil, fmt.Errorf("App Server returned no runtime")
			}
			d.noteHarnessLaunch(id, published, argv)
			return published, nil
		}
		dir, env, argv, endpoint, err := panespec.AppServerCommand(spec)
		if err != nil {
			return nil, err
		}
		if opts.retarget != nil {
			if argv, err = opts.retarget(argv); err != nil {
				return nil, err
			}
		}
		if err := revalidateDeferred(ctx); err != nil {
			return nil, err
		}
		kill()
		published, err := launch(dir, env, argv, endpoint)
		if err == nil || opts.fallback == nil {
			return published, err
		}
		dir, env, argv, endpoint, ferr := panespec.AppServerCommand(spec)
		if ferr == nil {
			argv, ferr = opts.fallback(argv)
		}
		if ferr == nil {
			published, ferr = launch(dir, env, argv, endpoint)
		}
		if ferr != nil {
			return nil, fmt.Errorf("%w (fallback: %v)", err, ferr)
		}
		return published, &fallbackLaunchError{err: err}
	}
	if d.engine == nil {
		return nil, fmt.Errorf("engine unavailable")
	}
	launch := func(dir string, env, argv []string) (any, error) {
		published, _, err := d.publishPermissionRuntime(id, func() (any, error) {
			return d.ensurePane(ctx, engine.Spec{
				Key: engine.Key{AgentID: id, Tab: panespec.TabAgent}, Dir: dir, Env: env,
				ModelAccess: launchenv.ForRuntime(spec.Session.Agent), Argv: argv,
			})
		})
		if err != nil {
			retireUnstarted(id, argv)
			return nil, err
		}
		if _, ok := published.(engine.Instance); !ok {
			return nil, fmt.Errorf("engine returned no runtime")
		}
		return published, nil
	}
	dir, env, argv, err := d.resolve(spec, panespec.TabAgent)
	if err != nil {
		return nil, err
	}
	if opts.retarget != nil {
		retargeted, err := opts.retarget(argv)
		if err != nil {
			retireUnstarted(id, argv)
			return nil, err
		}
		argv = retargeted
	}
	if err := revalidateDeferred(ctx); err != nil {
		retireUnstarted(id, argv)
		return nil, err
	}
	kill()
	published, err := launch(dir, env, argv)
	if err == nil || opts.fallback == nil {
		return published, err
	}
	// Resolve afresh (a resolved argv carries a single-use account launch) and
	// retarget it.
	dir, env, argv, ferr := d.resolve(spec, panespec.TabAgent)
	if ferr == nil {
		var retargeted []string
		if retargeted, ferr = opts.fallback(argv); ferr != nil {
			retireUnstarted(id, argv)
		} else {
			published, ferr = launch(dir, env, retargeted)
		}
	}
	if ferr != nil {
		return nil, fmt.Errorf("%w (fallback: %v)", err, ferr)
	}
	return published, &fallbackLaunchError{err: err}
}

func ok() core.Result { return core.Result{Type: "result", OK: true} }

func fail(format string, args ...any) core.Result {
	return core.Result{Type: "result", OK: false, Error: fmt.Sprintf(format, args...)}
}

// codeOpenPullRequests marks the open-PR guard's refusal (wsops.OpenPRError).
// Its message holds only session ids, branches, PR URLs and remedies, so it is
// the one action failure a restricted caller sees verbatim.
const codeOpenPullRequests = "open_pull_requests"

// failErr is fail("%v", err), tagging a guard refusal with its stable code.
func failErr(err error) core.Result {
	r := fail("%v", err)
	var blocked *store.OpenItemsError
	if errors.As(err, &blocked) {
		r.Code = "open_items"
		r.Error = blocked.Error()
	}
	var open *wsops.OpenPRError
	if errors.As(err, &open) {
		r.Code = codeOpenPullRequests
		r.Error = open.Error()
	}
	return r
}
