package launchenv

import (
	"slices"
	"testing"
)

func TestGwynAliasesCannotBypassCapabilities(t *testing.T) {
	ambient := []string{"GWYN_SESSION_ID=foreign", "AMUX_SESSION_ID=old", "GWYN_MUX_TOKEN=secret", "GWYN_JAIL=off", "GWYN_SESSION_ACCESS=/host"}
	for _, key := range []string{"GWYN_MUX_TOKEN", "GWYN_JAIL", "GWYN_RPC_DIR", "GWYN_TLS_KEY"} {
		if _, err := Build(nil, []string{key + "=forbidden"}, ModelCapability{}); err == nil {
			t.Fatalf("accepted %s", key)
		}
	}
	got, err := Build(ambient, []string{"AMUX_SESSION_ID=child"}, ModelCapability{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Contains(got, "AMUX_SESSION_ID=child") || !slices.Contains(got, "GWYN_SESSION_ID=child") {
		t.Fatal(got)
	}
	got, err = Build(ambient, []string{"GWYN_SESSION_ID="}, ModelCapability{})
	if err != nil || len(got) != 2 || !slices.Contains(got, "AMUX_SESSION_ID=") || !slices.Contains(got, "GWYN_SESSION_ID=") {
		t.Fatalf("%v %v", got, err)
	}
}
