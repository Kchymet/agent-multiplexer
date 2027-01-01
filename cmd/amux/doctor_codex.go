package main

import (
	"fmt"
	"strings"

	"amux/internal/amuxcfg"
	"amux/internal/codexcfg"
	"amux/internal/core"
	"amux/internal/daemon"
	"amux/internal/hostprep"
)

// reportCodexAgentHomes flags Codex agent homes whose config.toml still carries
// host integrations (notify, computer use, plugins, MCP servers): homes seeded
// by an amux that copied the user's config verbatim, whose agent has not been
// launched since. It always runs, whatever codex.generated_config says: with
// the switch on a launch regenerates the file, so the remedy is a restart; with
// it off (the default) the report says how to enable it.
// Reads go through the pinned session root without following links.
func reportCodexAgentHomes() {
	fmt.Println("\nCodex agent config")
	enabled := codexcfg.GeneratedConfigEnabled()
	remedy := "restart the agent to regenerate it"
	if enabled {
		fmt.Printf("  · %s on: agent config.toml is generated from an allowlist at every launch\n", amuxcfg.CodexGeneratedConfigKey)
	} else {
		fmt.Printf("  · %s off (default): agent config.toml is a verbatim copy of your own\n", amuxcfg.CodexGeneratedConfigKey)
		remedy = "enable `amux config set " + amuxcfg.CodexGeneratedConfigKey + " on`, then restart the agent to regenerate it"
	}
	agents, err := sandboxAgents("")
	if err != nil {
		fmt.Printf("  · not checked: %v\n", firstLine(err.Error()))
		return
	}
	checked, flagged := 0, 0
	for _, sa := range agents {
		for _, spec := range sa.specs {
			if spec.Kind != "codex" {
				continue
			}
			hazards, err := codexHomeHazards(spec.Root, spec.Dir)
			if err != nil {
				continue // no home yet, or an unreadable one: nothing to report
			}
			checked++
			if len(hazards) > 0 {
				flagged++
				fmt.Printf("  ⚠ %s: config.toml has %s — %s\n", sa.s.ID, strings.Join(hazards, ", "), remedy)
			}
		}
	}
	if flagged == 0 {
		fmt.Printf("  ✓ %d Codex agent home(s) carry no notify hook, computer use, plugins or MCP servers\n", checked)
	}
}

func codexHomeHazards(sessionRoot, home string) ([]string, error) {
	r, err := hostprep.OpenSession(sessionRoot)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	rel, err := r.Rel(codexcfg.At(home).ConfigPath())
	if err != nil {
		return nil, err
	}
	b, err := r.ReadFile(rel)
	if err != nil {
		return nil, err
	}
	return codexcfg.AgentConfigHazards(b), nil
}

func controlOverride(c amuxcfg.Control) string {
	if !c.OverrideSet {
		return "unset"
	}
	return fmt.Sprintf("%q", c.Override)
}

func storedControl(value string) string {
	if value == "" {
		return "unset (default pty)"
	}
	return value
}

// reportCodexControl never starts a daemon. Its query works on Linux and macOS;
// an older or unreachable daemon has unknown selection, regardless of this shell.
func reportCodexControl() {
	fmt.Println("\nCodex control")
	current, err := amuxcfg.ResolveCodexControl()
	fmt.Printf("  config file: %s\n", core.ConfigPath())
	if err != nil {
		fmt.Printf("  ✗ saved setting: %v (startup rejected; fix before restarting)\n", err)
	} else {
		fmt.Printf("  saved codex.control: %s\n", storedControl(current.Persisted))
		fmt.Printf("  next start from this shell: %s (source=%s)\n", current.Effective, current.Source)
	}
	fmt.Printf("  shell %s: %s (not daemon state)\n", amuxcfg.ControlEnv, controlOverride(current))
	if current.Warning != "" {
		fmt.Printf("  ⚠ %s\n", current.Warning)
	}
	c, dialErr := daemon.Dial()
	if dialErr != nil {
		fmt.Printf("  running daemon: unknown/unreachable (%v)\n", dialErr)
		return
	}
	defer c.Close()
	running, queryErr := c.CodexControl()
	if queryErr != nil {
		fmt.Printf("  running daemon: selection unknown (diagnostic query unavailable: %v); older daemons require an update and restart to report it\n", queryErr)
		return
	}
	fmt.Printf("  running daemon: %s (source=%s; reported over %s)\n", running.Effective, running.Source, core.SocketPath())
	fmt.Printf("    at startup: config=%s; saved=%s; %s=%s\n", running.ConfigPath, storedControl(running.Persisted), amuxcfg.ControlEnv, controlOverride(running))
	if running.Warning != "" {
		fmt.Printf("  ⚠ daemon: %s\n", running.Warning)
	}
	if err == nil && (current.Persisted != running.Persisted || current.ConfigPath != running.ConfigPath || current.Effective != running.Effective) {
		fmt.Println("  ⚠ startup inputs differ; amux daemon restart is needed to apply changes (stops hosted agents); review the override first")
	}
}
