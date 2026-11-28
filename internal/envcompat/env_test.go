package envcompat

import (
	"reflect"
	"testing"
)

func TestPrecedence(t *testing.T) {
	for _, tc := range []struct {
		values  map[string]string
		want    string
		present bool
	}{
		{map[string]string{}, "", false},
		{map[string]string{"AMUX_X": "old"}, "old", true},
		{map[string]string{"AMUX_X": "old", "GWYN_X": "new"}, "new", true},
		{map[string]string{"AMUX_X": "old", "GWYN_X": ""}, "", true},
	} {
		lookup := func(k string) (string, bool) { v, ok := tc.values[k]; return v, ok }
		for _, key := range []string{"AMUX_X", "GWYN_X"} {
			got, ok := LookupWith(lookup, key)
			if got != tc.want || ok != tc.present {
				t.Fatalf("%v: %s = %q,%v", tc.values, key, got, ok)
			}
		}
	}
}

func TestChildOverridesConflictingInheritedAliases(t *testing.T) {
	for _, value := range []string{"child", ""} {
		for _, key := range []string{"AMUX_X", "GWYN_X"} {
			got := Merge([]string{"AMUX_X=old", "GWYN_X=parent", "PATH=/bin"}, []string{key + "=" + value})
			want := []string{"AMUX_X=" + value, "GWYN_X=" + value, "PATH=/bin"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v want %v", got, want)
			}
			if got := Remove(got, key); !reflect.DeepEqual(got, []string{"PATH=/bin"}) {
				t.Fatal(got)
			}
		}
	}
	for _, entries := range [][]string{{"GWYN_X=", "AMUX_X=old"}, {"AMUX_X=old", "GWYN_X="}} {
		if got := Merge(entries); !reflect.DeepEqual(got, []string{"AMUX_X=", "GWYN_X="}) {
			t.Fatal(got)
		}
	}
}

func TestUnsetBoth(t *testing.T) {
	t.Setenv("AMUX_X", "old")
	t.Setenv("GWYN_X", "new")
	if err := Unsetenv("AMUX_X"); err != nil {
		t.Fatal(err)
	}
	if _, ok := LookupEnv("GWYN_X"); ok {
		t.Fatal("alias survived removal")
	}
}
