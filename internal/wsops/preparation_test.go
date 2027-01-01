package wsops

import (
	"errors"
	"fmt"
	"testing"

	"amux/internal/hostprep"
)

// AgentCommand refuses a launch when a preparation step reports
// hostprep.ErrUnsafe (for example a Codex agent config.toml that could be
// neither regenerated nor removed); other preparation failures are logged.
func TestOptionalPreparationRefusesOnlyUnsafe(t *testing.T) {
	unsafe := fmt.Errorf("%w: agent config.toml could not be regenerated or removed", hostprep.ErrUnsafe)
	if err := optionalPreparation("prepare codex launch", unsafe); !hostprep.IsUnsafe(err) {
		t.Fatalf("unsafe preparation error not returned: %v", err)
	}
	if err := optionalPreparation("prepare codex launch", errors.New("disk full")); err != nil {
		t.Fatalf("ordinary preparation error refused the launch: %v", err)
	}
}
