package main

import "testing"

func TestRetirementArgs(t *testing.T) {
	for _, bad := range [][]string{{"a", "--withdraw", "--handoff", "b"}, {"--handoff", "a"}, {"a", "--handoff", "--withdraw"}, {"a", "--handoff="}, {"a", "--handoff", "b", "--handoff", "c"}} {
		if _, _, err := retirementArgs(bad, true); err == nil {
			t.Fatal(bad)
		}
	}
	id, f, err := retirementArgs([]string{"-f", "a", "--handoff", "b"}, true)
	if err != nil || id != "a" || f["handoff"] != "b" || f["force"] != "true" {
		t.Fatal(id, f, err)
	}
	if _, _, err := retirementArgs([]string{"a", "--force"}, false); err == nil {
		t.Fatal("force on recreate")
	}
}
