package main

import "testing"

func TestMetricsRestricted(t *testing.T) {
	old := sessionContextRestricted
	sessionContextRestricted = func() bool { return true }
	defer func() { sessionContextRestricted = old }()
	if err := cmdMetrics(nil); err == nil || err.Error() != "metrics requires the local host CLI" {
		t.Fatal(err)
	}
}
