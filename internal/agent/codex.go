package agent

import (
	"errors"
	"log"
	"os"
	"time"

	"amux/internal/cfghome"
	"amux/internal/codexcfg"
	"amux/internal/continuation"
	"amux/internal/core"
	"amux/internal/engine"
	"amux/internal/hostprep"
	"amux/internal/store"
)

// codexHarness implements Harness for OpenAI's Codex CLI, mapping its on-disk
// rollout convention onto the abstract primitives. Codex has no hook mechanism to
// report turn state, so Activity falls back to rollout-file freshness, and it owns
// its own session-id lifecycle (it mints its own uuid — amux can't pin one).
type codexHarness struct{}

func (codexHarness) Kind() string { return "codex" }

// codexModels is the built-in Codex model catalog of full model IDs, Codex's
// current default (gpt-6-astra) first. It mirrors the picker-visible catalog
// the harness web UI offers (frontend/src/modelCatalog.ts there) and is the
// fallback for a machine whose Codex has never cached the live catalog (never
// run, or too old to fetch one).
var codexModels = []string{
	"gpt-6-astra",
	"gpt-5.6-sol",
	"gpt-5.6-terra",
	"gpt-5.6-luna",
	"gpt-5.5",
	"gpt-5.4-mini",
	"gpt-5.3-codex-spark",
}

// Models is the live catalog Codex cached for the signed-in account
// (codexcfg.Home.CachedModels — the same list its own /model picker offers, in
// the same order), falling back to the built-in catalog when there is none; the
// user's configured model (config.toml) is always offered too, so a model the
// cache hides or predates is still selectable.
func (codexHarness) Models() []string {
	user := codexcfg.UserHome()
	catalog := user.CachedModels()
	if len(catalog) == 0 {
		catalog = codexModels
	}
	return mergeModels(catalog, []string{user.PreferredModel()})
}

// DefaultModel is the first-offered model: Codex's own top pick when the live
// catalog is cached, else the built-in default.
func (h codexHarness) DefaultModel() string { return h.Models()[0] }
func (codexHarness) PreferredModel() string { return codexcfg.PreferredModel() }

// CurrentModel reads Codex's latest turn_context, which records the model chosen
// for every turn and therefore reflects `/model` changes. Unlike Claude, Codex
// exposes no command-hook or status-line callback.
func (h codexHarness) CurrentModel(s store.Session) (string, bool) {
	if report, ok := core.SessionRuntimeModel(s.ID, s.ClaudeID); ok {
		return report.Model, true
	}
	if path, ok := h.RuntimeTranscriptPath(s); ok {
		return latestModelLine(path, codexModelLine)
	}
	// Never infer a model from the private home's newest unpinned rollout. Codex
	// may create auxiliary reviewer threads in the same home; folding one of
	// those observations into Workspace.SetModel would change the main thread's
	// next managed turn. Until the runtime id is pinned, retain the requested
	// store model (or use the exact subject/runtime report above).
	return "", false
}

// Argv builds Codex's launch argv. It defaults to "Approve for me": on-request
// approvals routed to Codex's automatic reviewer, mirroring Claude's auto mode.
// It uses a sandbox unless the user opts out with
// AMUX_CODEX_SANDBOX=none. Override the level with AMUX_CODEX_SANDBOX=
// read-only|workspace-write|danger-full-access.
func (codexHarness) Argv(model string, extra ...string) ([]string, error) {
	var args []string
	if sb := envOr("AMUX_CODEX_SANDBOX", "workspace-write"); sb != "none" {
		args = append(args, "--sandbox", sb)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return codexcfg.NoSelfUpdate(codexcfg.FullscreenTUI(codexcfg.AutomaticApprovals(finishArgv("codex", args, extra)))), nil
}

// NewSessionID returns "" — Codex mints its own uuid on its first run and can't be
// told one up front; amux adopts the real id afterward (see PlanLaunch).
func (codexHarness) NewSessionID() string { return "" }

// Config templates the user's Codex home into the agent's sandbox: the copy
// lives at <agent dir>/.amux/codex and CODEX_HOME points Codex at it (see
// codexcfg.Template).
func (codexHarness) Config(s store.Session) (cfghome.Spec, bool) {
	if s.Dir == "" {
		return cfghome.Spec{}, false
	}
	return codexcfg.Template(s.ID, s.Dir), true
}

// home is the agent's private Codex home (its rollouts, config, trust), or the
// user's when the session has no dir.
func (h codexHarness) home(s store.Session) codexcfg.Home {
	if sp, ok := h.Config(s); ok {
		return codexcfg.At(sp.Dir)
	}
	return codexcfg.UserHome()
}

// PlanLaunch decides how to start a Codex agent — resume an existing rollout or
// start fresh — and keeps the pinned rollout uuid in step with what's on disk. A
// pinned id resumes iff its rollout file still exists (`codex resume <id>` locates
// a session by uuid regardless of cwd, so existence is the exact question). With
// no usable pin it adopts the newest rollout recorded under the launch dir,
// persisting it so later launches resume it.
//
// Rollouts live in the agent's private home; one recorded in the user's home
// before homes were private is carried over on first sight.
func (h codexHarness) PlanLaunch(req LaunchRequest) (LaunchDecision, error) {
	s := req.Session
	home := h.home(s)
	if s.ClaudeID != "" {
		if err := carryOverRollout(req.Root, home, s.ClaudeID); err != nil {
			return LaunchDecision{}, err
		}
		if _, ok, err := home.RolloutPathRooted(req.Root, s.ClaudeID); err != nil {
			return LaunchDecision{}, err
		} else if ok {
			core.ClearNotice(s.ClaudeID)
			return LaunchDecision{Dir: req.Dir, Extra: resumedExtra(req, "resume", s.ClaudeID)}, nil
		}
		if continuation.IsPrompt(req.ResumePrompt) {
			return LaunchDecision{}, errors.New("cannot recover a missing pinned conversation")
		}
		warnResumeFailed(req)
	}
	// No usable pin. Adopt the newest rollout under this dir if there is one. When
	// this replaces a lost pin, key the rail notice under the adopted id: the rail
	// reads notices by the pinned id, so one left under the lost id would never render.
	// A rollout the user's home recorded for this dir before homes were private is
	// carried over first, so the adoption sees it.
	if id, ok := codexcfg.UserHome().LatestSession(req.Dir); ok {
		if err := carryOverRollout(req.Root, home, id); err != nil {
			return LaunchDecision{}, err
		}
	}
	if id, ok, err := home.LatestSessionRooted(req.Root, req.Dir); err != nil {
		return LaunchDecision{}, err
	} else if ok {
		if s.ClaudeID != "" && id != s.ClaudeID {
			_ = core.WriteNotice(id, "couldn't resume pinned conversation — resumed the newest one instead")
			req.ResumeWork = false // prior running intent belongs to the lost conversation
		}
		persistConvID(s.ID, id)
		return LaunchDecision{Dir: req.Dir, Extra: resumedExtra(req, "resume", id)}, nil
	}
	if s.ClaudeID != "" {
		persistConvID(s.ID, "")
	}
	return LaunchDecision{Dir: req.Dir, Extra: freshExtra(req.Prompt)}, nil
}

// carryOverRollout copies uuid's rollout from the user's home into home when
// home lacks it and the user's has it — the one-time migration of a
// conversation recorded before the agent had a private home.
func carryOverRollout(root *hostprep.Root, home codexcfg.Home, uuid string) error {
	user := codexcfg.UserHome()
	if home == user {
		return nil
	}
	if _, ok, err := home.RolloutPathRooted(root, uuid); err != nil || ok {
		return err
	}
	src, ok := user.RolloutPath(uuid)
	if !ok {
		return nil
	}
	f, err := os.Open(src)
	if err != nil {
		return nil
	}
	defer f.Close()
	dst := home.NewRolloutPath(uuid)
	rel, err := root.Rel(dst)
	if err != nil {
		return err
	}
	if err := root.AtomicWriteFrom(rel, f, 0o644); err != nil {
		return err
	}
	log.Printf("amux: carried rollout %s into the agent's private Codex home", uuid)
	return nil
}

// PrepareLaunch trusts the launch dir in the agent's own home so Codex doesn't
// prompt to trust the folder on startup. With codex.generated_config off (the
// default) that is all it does: the legacy behavior. With it on, it
// regenerates the agent's config.toml from an allowlist of the
// user's inference settings and trusts the launch dir in it (codexcfg
// PrepareAgentConfigRooted). A home seeded by an
// older amux (a verbatim copy of the user's config, with its notify hook,
// plugins, MCP servers and trust entries) is therefore repaired on this launch.
// The launch dir's [projects] entry is the one table amux adds: Codex's -c
// overrides split keys on every '.', so a quoted path (agent dirs contain
// ".local" and ".amux") cannot be passed on the command line. Codex has no hook
// mechanism to install.
func (h codexHarness) PrepareLaunch(root *hostprep.Root, s store.Session, dir string) error {
	home := h.home(s)
	if home == codexcfg.UserHome() || !codexcfg.GeneratedConfigEnabled() {
		// No private home: never rewrite the user's. Or codex.generated_config
		// is off (the default): the legacy behavior, trust the launch dir only.
		return home.TrustDirRooted(root, dir)
	}
	user, _ := os.ReadFile(codexcfg.ConfigPath()) // unreadable: generate from nothing
	return home.PrepareAgentConfigRooted(root, user, dir)
}

// Keys are Codex's interactive bindings (see codexKeys).
func (codexHarness) Keys() Keys { return codexKeys() }

// codexBusyWindow is how recently a rollout must have been written for Activity to
// treat the session as mid-turn — a heuristic tuned to err toward "busy" only
// briefly after the last write so a graceful stop waits out an active turn without
// being blocked forever by a stale file.
const codexBusyWindow = 45 * time.Second

// Activity reports Codex's turn state. Codex exposes no hook signal, so this is
// two-tier: first honor an explicit state if something recorded one in the same
// store Claude's hooks use; otherwise fall back to the rollout's mtime (see
// rolloutWrite) — written within codexBusyWindow reads as Busy, an older rollout
// as Safe, and no rollout at all as Unknown (never blocks a shutdown).
func (h codexHarness) Activity(s store.Session) engine.Activity {
	if rec, ok := core.SessionHookState(s.ID, s.ClaudeID); ok {
		switch rec.State {
		case core.StateRunning, core.StateWaiting:
			return engine.ActivityBusy
		case core.StateReady, core.StateIdle:
			return engine.ActivitySafe
		}
	}
	mod, ok := h.rolloutWrite(s)
	if !ok {
		return engine.ActivityUnknown
	}
	if time.Since(mod) < codexBusyWindow {
		return engine.ActivityBusy
	}
	return engine.ActivitySafe
}

// rolloutWrite is when this session's Codex last wrote its rollout — the pinned
// uuid's file when amux has one, else the newest rollout in the agent's own
// private home.
//
// The fallback is what keeps an unpinned session honest. Codex mints its uuid on
// its first run and amux only adopts it at the *next* launch (PlanLaunch), so
// throughout a first run ClaudeID is "" and there is no pinned file to stat. With
// only the pinned lookup that reads as Unknown — which the rail renders as a
// "running" that never clears, however long the agent sits idle at its prompt.
// The agent's private home holds only its own rollouts (including any subagent
// thread, whose writes are equally this session's activity), so its newest write
// is exactly the signal wanted. A dirless session has no private home — only the
// user's shared one, where a stranger's rollout would answer for this session —
// so it stays Unknown rather than guess.
func (h codexHarness) rolloutWrite(s store.Session) (time.Time, bool) {
	home := h.home(s)
	if path, ok := home.RolloutPath(s.ClaudeID); ok {
		fi, err := os.Stat(path)
		if err != nil {
			return time.Time{}, false
		}
		return fi.ModTime(), true
	}
	if _, private := h.Config(s); !private {
		return time.Time{}, false
	}
	return home.LatestRolloutTime()
}

// RailState degrades honestly to running/ready via the coarse Activity signal —
// Codex can't report Claude's fine-grained turn states.
func (h codexHarness) RailState(s store.Session) string {
	return railStateFromActivity(h.Activity(s))
}

// RestoreTranscript gap-fills Codex's rollout for the session from amux's
// captured backup. When a rollout already exists it restores into that path (the
// one `codex resume` reads); when none does, it reconstructs a plausible rollout
// path in the agent's home so a subsequent `codex resume <id>` can still discover
// the gap-filled transcript. cwd is unused — Codex keys rollouts by uuid, not by
// munged cwd.
func (h codexHarness) RestoreTranscript(root *hostprep.Root, s store.Session, cwd string) (bool, error) {
	if s.ClaudeID == "" {
		return false, nil
	}
	home := h.home(s)
	dst, ok, err := home.RolloutPathRooted(root, s.ClaudeID)
	if err != nil {
		return false, err
	}
	if !ok {
		dst = home.NewRolloutPath(s.ClaudeID)
	}
	return restoreCapturedRooted(root, s.ID, s.ClaudeID, dst)
}

// SkillsDir / GuideFile: Codex reads the vendor-neutral Agent Skills layout —
// .agents/skills and AGENTS.md under the launch root.
func (codexHarness) SkillsDir(root string) string { return agentsSkillsDir(root) }
func (codexHarness) GuideFile(root string) string { return agentsGuideFile(root) }

// homes is every Codex home on the machine: the user's own, then each agent's.
func (h codexHarness) homes() []codexcfg.Home {
	out := []codexcfg.Home{codexcfg.UserHome()}
	for _, d := range agentDirs(h.Kind()) {
		out = append(out, codexcfg.At(codexcfg.AgentHome(d)))
	}
	return out
}

// ListSessions merges every Codex home's rollout listing into the kind-neutral
// shape, most recent first.
func (h codexHarness) ListSessions() []SessionInfo {
	var out []SessionInfo
	seen := map[string]bool{}
	for _, home := range h.homes() {
		for _, s := range home.ListSessions() {
			if seen[s.Path] {
				continue
			}
			seen[s.Path] = true
			out = append(out, SessionInfo{
				ID: s.ID, Cwd: s.Cwd, Project: s.Project, Path: s.Path, Size: s.Size, Modified: s.Modified,
			})
		}
	}
	sortSessions(out)
	return out
}

// RuntimeTranscriptPath resolves a Codex session to its rollout jsonl — the
// record internal/runtimeevents tails for structured events. Codex keys rollouts
// by uuid rather than by cwd, so the pinned id is the whole lookup within the
// agent's home; a session whose rollout is not on disk (never launched, or
// pruned) resolves to false and the provider honestly emits nothing for it.
func (h codexHarness) RuntimeTranscriptPath(s store.Session) (string, bool) {
	if s.ClaudeID == "" {
		return "", false
	}
	if p, ok := h.home(s).RolloutPath(s.ClaudeID); ok {
		return p, true
	}
	// Not yet carried into the agent's home (no launch since homes became
	// private): answer the user's copy so a live reader keeps following it.
	if user := codexcfg.UserHome(); user != h.home(s) {
		return user.RolloutPath(s.ClaudeID)
	}
	return "", false
}

// RuntimePermissionPath reports that Codex has no separate permission journal:
// Codex records its approval prompts in the rollout itself, so the transcript
// reader already produces permission_request events for them and a second source
// would only duplicate them.
func (codexHarness) RuntimePermissionPath(store.Session) (string, bool) { return "", false }

// Doctor: Codex has no amux-managed config surface to drift-check.
func (codexHarness) Doctor() []string { return nil }
