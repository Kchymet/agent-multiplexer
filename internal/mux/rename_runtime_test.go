package mux

import (
	"os"
	"testing"

	"amux/internal/core"
)

func TestFreshGwynRuntimeMuxListener(t *testing.T) {
	root, err := os.MkdirTemp(".", ".runtime-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("XDG_RUNTIME_DIR", root)
	t.Setenv("GWYN_MUX_SOCK", "")
	cert, key := genCert(t, t.TempDir())
	t.Setenv("GWYN_TLS_CERT", cert)
	t.Setenv("GWYN_TLS_KEY", key)
	listener, err := Listen("unix:" + core.MuxSocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
}
