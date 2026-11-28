package codexapp

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestFreshGwynRuntimeCodexSocketPreparedBeforeExec(t *testing.T) {
	root, err := os.MkdirTemp(".", ".runtime-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("XDG_RUNTIME_DIR", root)
	s := New(Config{Endpoint: EndpointFor("fresh"), Bin: filepath.Join(t.TempDir(), "missing")})
	if err := s.Start(context.Background(), nil); err == nil {
		t.Fatal("missing binary unexpectedly started")
	}
	// Start must prepare the directory before the child tries to bind, even
	// when spawning the child fails. Exercise a real bind at that exact path.
	listener, err := net.Listen("unix", SocketPathFor("fresh"))
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
}
