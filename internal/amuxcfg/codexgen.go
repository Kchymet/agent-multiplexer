package amuxcfg

import (
	"encoding/json"
	"fmt"

	"amux/internal/core"
)

// CodexGeneratedConfigKey is the config path of the generated agent config
// switch (`codex.generated_config`): whether a Codex agent's config.toml is
// generated from an allowlist of the user's inference settings (and
// regenerated at every launch) instead of copied verbatim. Off by default: off
// or unset keeps the legacy verbatim copy. It is re-read at every seed, reset,
// launch and promote, so it applies to each agent's next launch; a running
// Codex keeps the config it loaded at startup.
const CodexGeneratedConfigKey = "codex.generated_config"

// CodexGeneratedConfig returns the saved switch, or set=false when unconfigured.
func CodexGeneratedConfig() (value, set bool, err error) {
	top, err := Read()
	if err != nil {
		return false, false, err
	}
	codex, err := codexSection(top)
	if err != nil {
		return false, false, err
	}
	b, ok := codex["generated_config"]
	if !ok {
		return false, false, nil
	}
	if err := json.Unmarshal(b, &value); err != nil {
		return false, false, fmt.Errorf("%s: %s must be true or false", core.ConfigPath(), CodexGeneratedConfigKey)
	}
	return value, true, nil
}

// ResolveCodexGeneratedConfig is the effective switch: on only when saved on.
// A missing or malformed setting keeps the legacy behavior (off).
func ResolveCodexGeneratedConfig() bool {
	value, set, err := CodexGeneratedConfig()
	return err == nil && set && value
}

// SetCodexGeneratedConfig saves the switch; nil unsets it (back to off).
// Sibling codex keys (codex.control) are preserved.
func SetCodexGeneratedConfig(value *bool) error {
	top, err := Read()
	if err != nil {
		return err
	}
	codex, err := codexSection(top)
	if err != nil {
		return err
	}
	if value == nil {
		delete(codex, "generated_config")
	} else {
		codex["generated_config"], _ = json.Marshal(*value)
	}
	if len(codex) == 0 {
		delete(top, "codex")
	} else {
		top["codex"], _ = json.Marshal(codex)
	}
	return Write(top)
}
