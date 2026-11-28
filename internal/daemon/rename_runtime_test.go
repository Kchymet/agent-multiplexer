package daemon

import (
	"net"
	"os"
	"strings"
	"testing"

	"amux/internal/core"
)

func TestFreshGwynRuntimeDaemonListener(t *testing.T) {
	// Only socket endpoints are relative: Darwin limits their total path length.
	root, err := os.MkdirTemp(".", ".runtime-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("XDG_RUNTIME_DIR", root)
	t.Setenv("GWYN_SOCK", "")
	sock := core.SocketPath()
	listener, cleanup, err := listenOwnedUnix(sock, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	defer cleanup()
	connection, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
}
