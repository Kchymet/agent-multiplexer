package wsops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"amux/internal/skills"
	"amux/internal/store"
)

// Pin the operational contract across all four rendered surfaces without
// freezing unrelated guide text or prompt wrapping.
func TestNativeStackGolden(t *testing.T) {
	dest := t.TempDir()
	if err := skills.Install(dest); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	golden := strings.Split(strings.TrimSpace(read("testdata/native-stack.golden")), "\n")
	root := store.Session{ID: "wg", Name: "payments", Agent: "codex", Dir: "/sandbox/wg"}
	coordinator := coordinatorGuide(root)
	if !strings.Contains(coordinator, "Stack # / order | Operator | Base / parent PR | Head / published SHA") {
		t.Error("missing stack ledger")
	}
	for name, body := range map[string]string{
		"member":      memberGuide(store.Session{ID: "member", RootID: root.ID, Agent: "codex"}),
		"coordinator": coordinator,
		"create-pr":   read(filepath.Join(dest, "create-pr", "SKILL.md")),
		"babysit-pr":  read(filepath.Join(dest, "babysit-pr", "SKILL.md")),
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Join(strings.Fields(body), " ")
			for _, line := range golden {
				if !strings.Contains(text, line) {
					t.Errorf("missing %q", line)
				}
			}
			for _, old := range []string{
				"no stacking tools", "Stacked on #", "Followed by #",
				"gh pr edit <n> --base", "--base <predecessor-branch>",
				`gh pr create --draft --head "$HEAD" --base "$BASE"`,
				"gh stack submit --open", "native-stack-guide", "%!",
			} {
				if strings.Contains(text, old) {
					t.Errorf("unexpected %q", old)
				}
			}
		})
	}
}
