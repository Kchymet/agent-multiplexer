package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"amux/internal/agent"
	"amux/internal/core"
	"amux/internal/envcompat"
	"amux/internal/gh"
	"amux/internal/git"
	"amux/internal/harnessbin"
	"amux/internal/panespec"
	"amux/internal/provider"
	"amux/internal/providercfg"
)

// cmdDoctor prints a health summary: required/optional CLI dependencies and the
// amux runtime (daemon, database). Exits non-zero if a required dependency is
// missing, a known component contract is incompatible, or an unexpected daemon
// probe/query error leaves runtime state unknown.
func cmdDoctor() error {
	if runtime.GOOS == "darwin" && sessionContextRestricted() {
		return paneHealth()
	}
	ctx := context.Background()
	fmt.Print("amux doctor\n\n")

	versions := collectVersionReport()
	versionOutput, incompatible := versionLines(versions, true)
	fmt.Println("Versions")
	for _, line := range versionOutput {
		fmt.Println(line)
	}
	if line, pending := updateStatusLine(versions); line != "" {
		mark := "·"
		if pending {
			mark = "⚠"
		}
		fmt.Printf("  %s %-9s %s\n", mark, "update", line)
	}
	for _, line := range harnessRestartLines(versions) {
		fmt.Printf("  · %-9s %s\n", "harness", line)
	}

	type dep struct {
		bin, verArg, note string
		required          bool
	}
	deps := []dep{
		{"git", "--version", "bare clones & worktrees", true},
		{"fzf", "--version", "interactive pickers (new workgroup/agent)", false},
		{"gh", "--version", "browse & clone GitHub repos", false},
	}
	// Agent binaries come from the registry, so adding a harness adds its check
	// here automatically. The default (first-registered) harness is required; the
	// rest are optional alternates.
	for i, kind := range agent.Kinds() {
		if i == 0 {
			deps = append(deps, dep{kind, "--version", "default agent", true})
		} else {
			deps = append(deps, dep{kind, "--version", "alternate agent", false})
		}
	}

	missingRequired := false
	fmt.Println("Isolation")
	if err := panespec.IsolationSupport(); err != nil {
		missingRequired = true
		fmt.Printf("  ✗ %v\n", err)
	} else if runtime.GOOS == "darwin" {
		fmt.Println("  ✓ macOS Seatbelt (sandbox-exec; LaunchServices and host application launching denied)")
	} else {
		fmt.Println("  ✓ Linux bubblewrap >= 0.12.0 (user/PID namespaces required)")
	}
	fmt.Println("Dependencies")
	for _, d := range deps {
		if agent.Known(d.bin) {
			r := agent.Probe(ctx, d.bin)
			if r.Err != nil && !d.required && errors.Is(r.Err, agent.ErrNotInstalled) {
				fmt.Printf("  · %-8s %-26s %s\n", d.bin, "not installed (optional)", d.note)
			} else if r.Err != nil {
				if d.required {
					missingRequired = true
				}
				fmt.Printf("  ✗ %-8s %v\n", d.bin, r.Err)
			} else {
				fmt.Printf("  ✓ %-8s %-26s %s\n      %s  (%s)\n", d.bin, r.Version, d.note, r.Path, r.Binary.Label())
			}
			if harnessbin.Supported(d.bin) {
				m := harnessManager()
				st := m.LoadState(d.bin)
				settings, _ := harnessbin.LoadSettings()
				if label := cachedChannel(settings, d.bin, st); label != "" {
					fmt.Printf("      managed channel: %s\n", label)
				}
				if st.Available != "" && st.CheckedChannel == settings.Channel(d.bin) {
					fmt.Printf("      update %s available — amux harness update %s\n", st.Available, d.bin)
				}
				if m.Current(d.bin) == "" {
					fmt.Printf("      managed install: %s\n", adoptionStatus(st))
				}
			}
			continue
		}
		path, via := resolveCmd(ctx, d.bin)
		switch {
		case path == "" && d.required:
			missingRequired = true
			fmt.Printf("  ✗ %-8s %-26s %s\n", d.bin, "MISSING (required)", d.note)
		case path == "":
			fmt.Printf("  · %-8s %-26s %s\n", d.bin, "not installed (optional)", d.note)
		default:
			fmt.Printf("  ✓ %-8s %-26s %s\n", d.bin, firstLine(binVersion(d.bin, d.verArg)), d.note)
			detail := path
			if via != "" {
				detail += "  (" + via + ")"
			}
			fmt.Printf("      %s\n", detail)
			if d.bin == "gh" {
				if runtime.GOOS == "darwin" {
					status, ok := githubHealth(ctx, path)
					if !ok {
						fmt.Printf("      ⚠ %s. After fixing host authentication, rerun amux agent health in the pane. %s\n", status, paneRemedy)
					} else {
						fmt.Println("     ", status)
					}
				} else if gh.Authed(ctx) {
					fmt.Printf("      authenticated\n")
				} else {
					fmt.Printf("      not authenticated — run: gh auth login\n")
				}
			}
		}
	}

	fmt.Println("\nRuntime")
	daemonStateErr := versionStateError(versions)
	daemonUp := versions.Connected && daemonStateErr == nil
	daemonDenied := daemonAccessDenied(daemonStateErr)
	daemonUnknown := daemonStateErr != nil
	if daemonUp {
		fmt.Printf("  ✓ daemon    running (socket %s)\n", core.SocketPath())
	} else if daemonDenied {
		fmt.Printf("  ✗ daemon    state unknown; access denied at %s: %v\n", core.SocketPath(), daemonStateErr)
		fmt.Println("              unable to determine daemon liveness; doctor never attempts startup")
	} else if daemonUnknown {
		fmt.Printf("  ✗ daemon    state unknown at %s: %v\n", core.SocketPath(), daemonStateErr)
		fmt.Println("              refusing to infer offline from an unexpected daemon error")
	} else {
		fmt.Printf("  · daemon    offline (%v) — starts on `amux` outside an agent session\n", versions.ConnectErr)
	}
	// The daemon is the sole owner of the store, so ask it for the counts over
	// the socket rather than opening the database here. With the daemon offline
	// there's nothing to read — just show where the database lives.
	var repos []core.RepoRow
	var roots []core.WorkgroupRow
	statsOK := false
	var statsErr error
	if daemonUnknown {
		fmt.Printf("  ✗ database  unavailable because daemon state is unknown\n")
	} else if !daemonUp {
		fmt.Printf("  · database  %s (start the daemon to read stats)\n", core.DBPath())
	} else if r, rt, err := doctorStats(); err != nil {
		fmt.Printf("  ✗ database  %v\n", err)
		statsErr = err
	} else {
		repos, roots, statsOK = r, rt, true
		agents := 0
		for _, wg := range roots {
			agents += len(wg.Agents)
			if runtime.GOOS == "darwin" {
				checkPublishedTools(wg.ID)
				for _, a := range wg.Agents {
					if !a.Archived {
						checkPublishedTools(a.ID)
					}
				}
			}
		}
		fmt.Printf("  ✓ database  %s\n", core.DBPath())
		fmt.Printf("              %d repos · %d workgroups · %d agents\n", len(repos), len(roots), agents)
	}

	reportStacks(ctx, repos, statsOK)

	// Session RPC: the response budget every agent's hooks, credential reads
	// and actions draw on. Refusals mean agents were (or are) being stalled.
	if daemonUp {
		if budget, ok := queryRPCBudget(); ok {
			mark := "✓"
			if budget.Rejected > 0 || budget.Files*4 >= budget.MaxFiles*3 {
				mark = "⚠"
			}
			for i, line := range rpcBudgetLines(budget, time.Now()) {
				if i == 0 {
					fmt.Printf("  %s %s\n", mark, line)
				} else {
					fmt.Printf("    %s\n", line)
				}
			}
		}
	}
	for _, line := range daemonLogLines(core.LogPath()) {
		fmt.Println(line)
	}

	// Reconcile the store against on-disk worktree dirs and branches: surface
	// leftovers (a crash or a bug that removed a store row but not its dir/branch)
	// and the reverse (a store row whose dir vanished). Reads only through the
	// daemon's session model, never the store.
	reportCodexControl()
	if daemonUp {
		reportCodexAgentHomes()
		if !sessionContextRestricted() {
			if o, err := readQueue(false); err != nil {
				fmt.Printf("  ⚠ inbox     unavailable (%v)\n", err)
			} else if o.Inbox.ArchivedOrigin > 0 {
				fmt.Printf("  ⚠ inbox     %d orphaned item(s) · amux inbox orphans\n", o.Inbox.ArchivedOrigin)
			} else if o.ItemsTruncated || len(o.Errors) > 0 {
				fmt.Println("  ⚠ inbox     partial read, orphan count unknown")
			} else {
				fmt.Println("  ✓ inbox     no orphaned items")
			}
		}
	}

	fmt.Println("\nReconciliation")
	reconciliationFailed := false
	if daemonUnknown {
		fmt.Printf("  ✗ agents    unavailable because daemon state is unknown\n")
	} else if !statsOK {
		fmt.Printf("  · agents    (start the daemon to reconcile store vs disk)\n")
	} else if err := reconcileSessions(ctx, repos, roots); err != nil {
		reconciliationFailed = true
	}

	// Harness surface drift: each harness self-checks its load-bearing integration
	// with an unversioned upstream CLI (Claude's project-dir path munge) and reports
	// mismatches loudly, instead of resume/status/capture degrading in silence.
	fmt.Println("\nAgent transcripts")
	anyDrift := false
	for _, h := range agent.Harnesses() {
		findings := h.Doctor()
		if len(findings) == 0 {
			continue
		}
		anyDrift = true
		for _, f := range findings {
			fmt.Printf("  ⚠ %-8s %s\n", h.Kind(), f)
		}
	}
	if !anyDrift {
		fmt.Printf("  ✓ claude    transcript folders match their working directories\n")
	} else {
		fmt.Println("  Resume or transcript capture may be affected. Check whether the working directory moved;")
		fmt.Println("  otherwise report these paths as an amux compatibility issue. Keep the transcripts.")
	}

	// Sandbox config: each agent runs against a private copy of the user's harness
	// config; edits an agent made to its copy await the user's decision to
	// propagate or discard. Counted through the daemon (it resolves the agents).
	fmt.Println("\nSandbox config")
	if daemonUnknown {
		fmt.Printf("  ✗ agents    unavailable because daemon state is unknown\n")
	} else if !daemonUp {
		fmt.Printf("  · agents    (start the daemon to compare config copies with your templates)\n")
	} else if agents, edits, err := sandboxDriftSummary(scanProgress(os.Stdout, isTerminal(os.Stdout), "comparing agent config copies")); err != nil {
		fmt.Printf("  ⚠ agents    could not compare config copies: %v\n", err)
	} else if edits == 0 {
		fmt.Printf("  ✓ agents    no agent-side config differences awaiting review\n")
	} else {
		fmt.Printf("  ⚠ agents    %d config file difference%s across %d agent%s — review: amux harness sandbox drift\n",
			edits, plural(edits), agents, plural(agents))
		fmt.Println("              Counts files per agent, not editing actions; harnesses can update their own config.")
		fmt.Println("              Nothing is promoted automatically. Use `amux harness sandbox promote/reset <id> <path>` after review.")
	}

	// Browser: agents open links (gh --web, Claude's login) through $BROWSER, and
	// a value that this shell resolves can still be unreachable from a pane — the
	// sandbox hides $HOME, and a WSL $BROWSER under /mnt/c is a per-machine path.
	fmt.Println("\nBrowser")
	for _, l := range checkBrowser(probeBrowser(ctx, daemonUp)) {
		fmt.Println(l)
	}

	// Provider mode: opt-in, so a machine that never registered says so quietly
	// rather than failing the check. What it reports is the whole chain — config,
	// credential, service, and whether the loop actually reached an orchestrator —
	// because a provider that is installed but silently rejected looks, from the
	// outside, exactly like one that works. The providerId it prints is the
	// physical node's diagnostic id; whether that registration is also a personal
	// compute pool is the orchestrator's decision (docs/remote-provider.md,
	// "Compute pools and machines"), so doctor does not claim it.
	fmt.Println("\nProvider")
	reportProvider()

	// Direct listener: off unless `amux device enable` saved it on, in which
	// case the daemon supervises it. Quiet and never fatal when off.
	fmt.Println("\nDirect")
	reportDirect()

	// Terminal hotkeys: the native TUI's Alt/Option bindings only work when the
	// terminal encodes Option as ESC-prefixed Meta. Best-effort and never fatal;
	// silent when there's nothing to say (non-macOS or an unrecognized terminal).
	if lines := checkHotkeys(envcompat.Getenv, iterm2OptionKeySends); len(lines) != 0 {
		fmt.Println("\nTerminal")
		for _, l := range lines {
			fmt.Println(l)
		}
	}

	// Hyperlinks: a tmux around the TUI strips agents' OSC 8 links unless its
	// terminal-features enable them (doctor_hyperlinks.go). Silent outside tmux.
	if lines := checkHyperlinks(envcompat.Getenv, tmuxClientFeatures); len(lines) != 0 {
		fmt.Println("\nLinks")
		for _, l := range lines {
			fmt.Println(l)
		}
	}

	fmt.Println("\nPaths")
	fmt.Printf("  data     %s\n", core.DataDir())
	fmt.Printf("  state    %s\n", core.StateDir())

	if missingRequired || incompatible || daemonUnknown || statsErr != nil || reconciliationFailed {
		if missingRequired {
			fmt.Println("\n✗ missing a required dependency (see above)")
		}
		if incompatible {
			fmt.Println("\n✗ incompatible amux components (see Versions above)")
		}
		if reconciliationFailed {
			fmt.Println("\n✗ reconciliation incomplete (see Reconciliation above)")
		}
		if daemonUnknown {
			fmt.Println("\n✗ daemon state unknown (see Runtime above)")
			return fmt.Errorf("health check failed: daemon connection: %w", daemonStateErr)
		}
		if statsErr != nil {
			fmt.Println("\n✗ daemon query failed (see Runtime above)")
			return fmt.Errorf("health check failed: daemon query: %w", statsErr)
		}
		if reconciliationFailed {
			fmt.Println("\n✗ reconciliation incomplete (see Reconciliation above)")
		}
		return fmt.Errorf("health check failed")
	}
	fmt.Println("\n✓ all required dependencies present")
	return nil
}

// branchRef is one amux/* branch found in a repo's bare clone.
type branchRef struct{ Repo, Branch string }

// reconcileSessions compares the sessions the daemon reports with what's on
// disk — each session's stored directory, the session dirs under SessionsDir
// and the amux/* branches in each repo — and prints drift in both directions.
// Reads only through the daemon's session model, never the store.
func reconcileSessions(ctx context.Context, repos []core.RepoRow, roots []core.WorkgroupRow) error {
	var disk []branchRef
	var inventoryErrs []error
	for _, repo := range repos {
		gitDir := filepath.Join(core.ReposDir(), repo.Name+".git")
		// A prefix, not the glob "amux/*": a glob stops at "/" and would miss
		// amux/<broker>/… branches.
		branches, err := git.ListBranchesE(ctx, gitDir, core.BranchPrefix)
		if err != nil {
			fmt.Printf("  ✗ agents    could not inspect branch inventory for %s: %v\n", repo.Name, err)
			inventoryErrs = append(inventoryErrs, fmt.Errorf("inspect %s branch inventory: %w", repo.Name, err))
			continue
		}
		for _, b := range branches {
			disk = append(disk, branchRef{Repo: repo.Name, Branch: b})
		}
	}
	res := reconcile(core.SessionsDir(), roots, disk)
	if res.Restricted {
		fmt.Printf("  · agents    this view omits session directories; run amux doctor on the host to reconcile\n")
		return errors.Join(inventoryErrs...)
	}

	if res.empty() && len(inventoryErrs) == 0 {
		fmt.Printf("  ✓ agents    store and disk agree\n")
		return nil
	}
	printCapped("agent directory not tracked by amux", res.OrphanDirs, func(d string) string {
		return filepath.Join(core.SessionsDir(), d)
	})
	printCapped("tracked session missing its directory", res.MissingDirs, func(s string) string { return s })
	printCapped("branch not linked to a tracked agent", res.OrphanBranches, func(s string) string { return s })
	if len(res.MissingDirs) > 0 {
		fmt.Println("  Missing directories can prevent agents from resuming. Check moved/deleted paths with: amux ls")
	}
	if len(res.OrphanDirs)+len(res.OrphanBranches) > 0 {
		fmt.Println("  Untracked items may contain work you want to keep. Inspect files and unmerged commits before removing them.")
	}
	if len(inventoryErrs) > 0 {
		fmt.Println("  Branch inventory is incomplete; store/disk agreement cannot be determined.")
	}
	return errors.Join(inventoryErrs...)
}

// printCapped prints up to reconcileCap findings of one kind, then a "+N more"
// summary — accumulated leftovers can run to dozens, and a doctor report should
// flag the drift without burying the rest of the health summary.
func printCapped(label string, items []string, render func(string) string) {
	const reconcileCap = 10
	for i, it := range items {
		if i == reconcileCap {
			fmt.Printf("  ⚠ … and %d more (%d total): %s\n", len(items)-reconcileCap, len(items), label)
			break
		}
		fmt.Printf("  ⚠ %s: %s\n", label, render(it))
	}
}

// reconcileResult is the drift found in each direction, each list sorted.
type reconcileResult struct {
	// Restricted reports that the rows came from a scoped (non-host) view that
	// omits stored directories, so store/disk agreement cannot be determined.
	// When set, the drift lists are empty.
	Restricted bool
	// OrphanDirs are session-shaped directories (a child of a top-level dir
	// under the sessions dir) that no tracked session owns, relative to it.
	OrphanDirs []string
	// MissingDirs describe tracked sessions — members and root sessions such
	// as coordinators and repo homes, archived or not — whose stored directory
	// is not a directory on disk.
	MissingDirs []string
	// OrphanBranches are amux/* branches ("repo · branch") linked to no
	// tracked member.
	OrphanBranches []string
}

func (r reconcileResult) empty() bool {
	return len(r.OrphanDirs)+len(r.MissingDirs)+len(r.OrphanBranches) == 0
}

// trackedDir is a session that owns a directory, for missing-dir reports.
type trackedDir struct{ id, label, dir string }

// reconcile is the pure core of the session reconciliation: given the sessions
// dir, the daemon's QuerySessions rows, and the amux/* branches found on disk,
// it returns the drift in each direction.
//
// Directories are matched by the exact Dir each session stores, as the daemon
// reports it — never re-derived from ids. The layout has changed over time: a
// member keeps its directory under its original workgroup after a move, a
// coordinator lives in a "coordinator" child of its workgroup container, and a
// legacy root (or repo home) owns the container itself, holding its own
// worktrees beside any member dirs. The stored Dir is what stays authoritative
// across all of them.
//
// Archived sessions are tracked like live ones: archiving keeps the row and the
// directory (it is reversible), so archived members and an archived workgroup's
// children still own their dirs, and a vanished dir still blocks a restore.
func reconcile(sessionsDir string, roots []core.WorkgroupRow, disk []branchRef) reconcileResult {
	byDir := map[string]trackedDir{} // cleaned stored Dir -> owner
	ownsContainer := map[string]bool{}
	legacy := map[string]trackedDir{} // members with no stored Dir, by id
	knownAgent := map[string]bool{}
	knownBranch := map[string]bool{}
	for _, wg := range roots {
		if wg.Role != "" {
			// A root with a role has a session of its own, and the host read
			// model always reports where it lives. A blank Dir means a scoped
			// view that hides physical paths: nothing here can be trusted.
			if wg.Dir == "" {
				return reconcileResult{Restricted: true}
			}
			dir := filepath.Clean(wg.Dir)
			byDir[dir] = trackedDir{id: wg.ID, label: wg.Role, dir: dir}
			// A legacy root (or repo home) is its container: whatever else sits
			// there is that session's own content, not a member.
			ownsContainer[dir] = true
		}
		for _, a := range wg.Agents {
			knownAgent[a.ID] = true
			if a.Branch != "" {
				knownBranch[a.Branch] = true
			}
			label := ""
			if a.Archived {
				label = "archived"
			}
			if a.Dir == "" {
				legacy[a.ID] = trackedDir{id: a.ID, label: label}
				continue
			}
			dir := filepath.Clean(a.Dir)
			byDir[dir] = trackedDir{id: a.ID, label: label, dir: dir}
		}
	}

	var res reconcileResult
	legacySeen := map[string]bool{}
	tops, _ := os.ReadDir(sessionsDir)
	for _, top := range tops {
		if !top.IsDir() || strings.HasPrefix(top.Name(), ".") {
			continue
		}
		container := filepath.Join(sessionsDir, top.Name())
		kids, _ := os.ReadDir(container)
		for _, kid := range kids {
			// Hidden entries are a root session's private config homes.
			if !kid.IsDir() || strings.HasPrefix(kid.Name(), ".") {
				continue
			}
			p := filepath.Join(container, kid.Name())
			if _, ok := byDir[p]; ok {
				continue
			}
			// A member recorded before sessions stored their directory is
			// recognized by its id wherever it lives (it may have moved).
			if _, ok := legacy[kid.Name()]; ok {
				legacySeen[kid.Name()] = true
				continue
			}
			if ownsContainer[container] {
				continue
			}
			res.OrphanDirs = append(res.OrphanDirs, filepath.Join(top.Name(), kid.Name()))
		}
	}

	for _, t := range byDir {
		if reason := notDirReason(t.dir); reason != "" {
			res.MissingDirs = append(res.MissingDirs, t.describe()+": "+t.dir+" ("+reason+")")
		}
	}
	for id, t := range legacy {
		if !legacySeen[id] {
			res.MissingDirs = append(res.MissingDirs, t.describe()+": no directory named "+id+" under "+sessionsDir)
		}
	}

	for _, ref := range disk {
		// A branch is accounted for if it's some agent's stored branch, or — even
		// when that field is blank (older sessions) — if the agent id encoded in the
		// branch is a tracked agent. Only a branch that maps to no session is a leftover.
		if knownBranch[ref.Branch] {
			continue
		}
		if id := agentIDFromBranch(ref.Branch); id != "" && knownAgent[id] {
			continue
		}
		res.OrphanBranches = append(res.OrphanBranches, ref.Repo+" · "+ref.Branch)
	}

	sort.Strings(res.OrphanDirs)
	sort.Strings(res.MissingDirs)
	sort.Strings(res.OrphanBranches)
	return res
}

func (t trackedDir) describe() string {
	if t.label == "" {
		return t.id
	}
	return t.id + " (" + t.label + ")"
}

// notDirReason returns "" when dir is a directory, else why it is not.
func notDirReason(dir string) string {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "does not exist"
	case err != nil:
		return err.Error()
	case !info.IsDir():
		return "not a directory"
	}
	return ""
}

// agentIDFromBranch extracts the agent id from an amux branch of any scheme
// (amux/<broker>/<root>-<agent>[-<description>] or the pre-broker
// amux/<root>-<agent>[-<description>] → <agent>), or "" for a legacy amux/<root>
// branch that names no agent. This lets reconciliation match a branch to a live
// agent by id even when the session's stored branch is blank.
func agentIDFromBranch(branch string) string {
	p, _ := core.ParseBranch(branch)
	return p.Agent
}

// iTerm2's per-profile "Option Key Sends" setting: 0 Normal (Option types
// composed characters like ¬ and the TUI's Alt hotkeys never fire), 1 Meta,
// 2 Esc+.
const optionKeyNormal = 0

// checkHotkeys reports whether the outer terminal likely delivers the native
// TUI's Alt/Option hotkeys (Alt+h/l/a/q, Alt+1..3), which require Option to be
// encoded as ESC-prefixed Meta. The outer terminal is detected via LC_TERMINAL
// and TERM_PROGRAM — both survive into tmux sessions, so this sees through a
// tmux layer. For iTerm2 the verdict is made definitive by reading the active
// profile's (ITERM_PROFILE) "Option Key Sends" value via optionKeySends; if
// that read fails the check degrades to an informational hint. Returns the
// lines to print, or nil when there is nothing to say (non-macOS or an
// unrecognized terminal).
func checkHotkeys(getenv func(string) string, optionKeySends func(profile string) (int, error)) []string {
	term := getenv("LC_TERMINAL")
	if term == "" {
		term = getenv("TERM_PROGRAM")
	}
	switch term {
	case "iTerm2", "iTerm.app":
		const fix = `iTerm2 → Settings → Profiles → Keys → General → set "Left Option (⌥) key" to "Esc+"`
		v, err := optionKeySends(getenv("ITERM_PROFILE"))
		switch {
		case err != nil:
			return []string{
				"  · hotkeys   iTerm2 detected but its profile settings are unreadable",
				"              if Alt/Option hotkeys (Alt+h/l/a/q, Alt+1..3) don't work: " + fix,
			}
		case v == optionKeyNormal:
			return []string{
				`  ⚠ hotkeys   iTerm2 Option key is "Normal" — Alt/Option hotkeys (Alt+h/l/a/q, Alt+1..3) never reach the TUI`,
				"              fix: " + fix,
			}
		default:
			return []string{"  ✓ hotkeys   iTerm2 sends Option as Esc+/Meta — Alt/Option hotkeys work"}
		}
	case "Apple_Terminal":
		return []string{
			"  · hotkeys   Terminal.app swallows Alt/Option hotkeys unless Option acts as Meta",
			`              enable: Terminal → Settings → Profiles → Keyboard → "Use Option as Meta key"`,
		}
	}
	return nil
}

// iterm2OptionKeySends reads the "Option Key Sends" value for the named iTerm2
// profile from ~/Library/Preferences/com.googlecode.iterm2.plist via PlistBuddy.
// Best-effort: any failure (no PlistBuddy, unreadable plist, profile or key not
// found) returns an error and doctor falls back to a hint instead of a warning.
func iterm2OptionKeySends(profile string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	plist := filepath.Join(home, "Library", "Preferences", "com.googlecode.iterm2.plist")
	// Profiles live in the "New Bookmarks" array; find the active one by name.
	// The array only holds user-created profiles, so a capped scan is plenty.
	for i := 0; i < 64; i++ {
		name, err := plistBuddyPrint(plist, fmt.Sprintf(":New Bookmarks:%d:Name", i))
		if err != nil {
			break // ran off the end of the array, or the plist is unreadable
		}
		if name != profile {
			continue
		}
		v, err := plistBuddyPrint(plist, fmt.Sprintf(":New Bookmarks:%d:Option Key Sends", i))
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(v)
	}
	return 0, fmt.Errorf("profile %q not found in %s", profile, plist)
}

func plistBuddyPrint(plist, entry string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// PlistBuddy re-tokenizes the -c string on whitespace, so an entry path with
	// a space ("New Bookmarks") must be quoted inside the command itself.
	out, err := exec.CommandContext(ctx, "/usr/libexec/PlistBuddy", "-c", "Print '"+entry+"'", plist).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// doctorStats reads the repo and workgroup counts from the daemon (the store
// owner) for the health summary. It reuses the same read models the CLI's
// `repo ls` / `session ls` go through, so doctor never opens the store itself.
func doctorStats() ([]core.RepoRow, []core.WorkgroupRow, error) {
	repos, err := queryRepos()
	if err != nil {
		return nil, nil, err
	}
	roots, err := querySessions()
	if err != nil {
		return nil, nil, err
	}
	return repos, roots, nil
}

// resolveCmd locates bin the way amux actually needs it, reporting how it was
// found: this shell's PATH, or the login shell (handles non-lazy nvm/asdf).
func resolveCmd(ctx context.Context, bin string) (path, via string) {
	if p, err := exec.LookPath(bin); err == nil {
		return p, ""
	}
	shell := envcompat.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	if out, err := exec.Command(shell, "-lic", "command -v "+bin).Output(); err == nil {
		if p := strings.TrimSpace(string(out)); strings.ContainsRune(p, '/') {
			return p, "via login shell"
		}
	}
	return "", ""
}

func binVersion(bin, arg string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, arg).Output()
	return string(out)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// reportProvider prints doctor's Provider section: the config `amux cloud
// install` wrote, the token file's mode, the user service, and the provider
// loop's own last registration and heartbeat. Never fatal — provider mode is
// opt-in, so "not configured" is a normal, healthy state.
func reportProvider() {
	cfg, err := providercfg.Load()
	if errors.Is(err, os.ErrNotExist) {
		fmt.Printf("  · config    not configured — `amux cloud connect --orchestrator host:port --token-file <path>`\n")
		return
	}
	if err != nil {
		fmt.Printf("  ✗ config    %v\n", err)
		return
	}
	fmt.Printf("  ✓ config    %s\n", providercfg.Path())
	detail := "orchestrator " + cfg.Orchestrator
	if cfg.Name != "" {
		detail += " · name " + cfg.Name
	}
	if cfg.PublishSessions {
		feature := " · sessions"
		if cfg.ReadOnlySessions {
			feature += " (read-only)"
		}
		if cfg.RuntimeEvents {
			feature += " + runtime-events"
		}
		detail += feature
	}
	fmt.Printf("              %s\n", detail)
	reportProviderToken(cfg.TokenFile)
	reportProviderService()
	reportProviderStatus()
}

// reportProviderToken checks the bearer credential is present and not readable
// by anyone else — the service reads it unattended, so nobody is watching for a
// stray 0644.
func reportProviderToken(path string) {
	if path == "" {
		fmt.Printf("  ⚠ token     no token-file in the config; the provider falls back to $AMUX_PROVIDER_TOKEN\n")
		return
	}
	st, err := os.Stat(path)
	switch {
	case err != nil:
		fmt.Printf("  ✗ token     %v\n", err)
	case st.Mode().Perm() != 0o600:
		fmt.Printf("  ⚠ token     %s is mode %04o, want 0600 — run: chmod 600 %s\n", path, st.Mode().Perm(), path)
	default:
		fmt.Printf("  ✓ token     %s (mode 0600)\n", path)
	}
}

// reportProviderService reports the user service and, on Linux, whether linger
// keeps it alive past logout.
func reportProviderService() {
	svc, err := providercfg.Service()
	if err != nil {
		fmt.Printf("  · service   %v — run `amux cloud run <addr>` in the foreground\n", err)
		return
	}
	p := svc.Probe()
	switch {
	case !p.Installed:
		fmt.Printf("  · service   no %s unit installed — run: amux cloud connect\n", svc.Kind())
		return
	case p.Active:
		fmt.Printf("  ✓ service   %s · %s\n", svc.Kind(), p.Detail)
	default:
		fmt.Printf("  ⚠ service   %s · %s (not running)\n", svc.Kind(), p.Detail)
	}
	enabledAtBoot := "enabled at login"
	if !p.Enabled {
		enabledAtBoot = "NOT enabled at login"
	}
	fmt.Printf("              %s · %s\n", svc.Path(), enabledAtBoot)
	if enabled, known := providercfg.Linger(); known && !enabled {
		fmt.Printf("  ⚠ linger    off — the service stops when your last session closes; run: %s\n", providercfg.LingerHint())
	}
}

// reportProviderStatus reads the status file the provider loop writes. It is the
// only way to tell a registered provider from one that is running but has never
// been accepted — the difference the log would show if anyone were reading it.
func reportProviderStatus() {
	st, err := provider.ReadStatus(provider.StatusPath())
	if errors.Is(err, os.ErrNotExist) {
		fmt.Printf("  · status    the provider has not run yet (no %s)\n", provider.StatusPath())
		return
	}
	if err != nil {
		fmt.Printf("  ✗ status    %v\n", err)
		return
	}
	mark := "·"
	switch st.State {
	case provider.StateRegistered:
		mark = "✓"
	case provider.StateRejected:
		mark = "✗"
	case provider.StateDisconnected, provider.StateDialing:
		mark = "⚠"
	}
	// A "registered" record whose process is gone is a lie the file cannot
	// retract on its own (SIGKILL, a reboot); say so instead of repeating it.
	live := processAlive(st.PID)
	if !live && st.State != provider.StateStopped {
		mark = "⚠"
	}
	fmt.Printf("  %s status    %s (%s)\n", mark, st.State, ago(st.UpdatedAt))
	line := fmt.Sprintf("registered %s · heartbeat %s", ago(st.RegisteredAt), ago(st.HeartbeatAt))
	if st.ProviderID != "" {
		line = "providerId " + st.ProviderID + " · " + line
	}
	fmt.Printf("              %s · %d panes\n", line, st.Panes)
	if st.OwnerUserID != "" {
		owner := st.OwnerUserID
		if st.OwnerEmail != "" {
			owner += " (" + st.OwnerEmail + ")"
		}
		fmt.Printf("              owner %s\n", owner)
	}
	if !live && st.State != provider.StateStopped {
		fmt.Printf("              pid %d is gone — the provider died without recording a stop\n", st.PID)
	}
	if st.LastError != "" {
		fmt.Printf("              last error: %s\n", st.LastError)
	}
}

// ago renders a timestamp as a compact age, or "never" for a zero time.
func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String() + " ago"
}
