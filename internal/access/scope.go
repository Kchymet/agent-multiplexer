package access

import (
	"strings"

	"amux/internal/core"
)

// Scope is the authorization scope a restricted session principal needs for one
// daemon control-API operation. The host principal is never restricted.
type Scope string

const (
	// ScopeHost operations are reserved for the authenticated host. The console
	// may hold one as an explicit delegated operator grant (Rule.Console).
	ScopeHost Scope = "host"
	// ScopeSession operations name no session resource and return no per-session
	// data beyond what any active session may see (diagnostics, discovery).
	ScopeSession Scope = "session"
	// ScopeFiltered list operations are allowed for every active session; the
	// daemon projects their result down to the caller's InWorkgroupScope set
	// instead of refusing.
	ScopeFiltered Scope = "filtered"
	// ScopeWorkgroup operations must target a session InWorkgroupScope: the
	// caller itself (self scope, for ordinary agents and repo homes), or for a
	// coordinator also a current direct member of its workgroup.
	ScopeWorkgroup Scope = "workgroup"
)

// Rule classifies one route/verb pair.
type Rule struct {
	Scope Scope
	// Console marks an operation the operator console holds as a delegated grant
	// on any target. Every other restricted role is still held to Scope.
	Console bool
	// Overseer marks an operation the overseer may use, narrowed per verb by
	// allowOverseer / allowOverseerHost (overseer.go). Every unmarked rule is
	// denied to the overseer whatever its scope.
	Overseer bool
	// Allow further narrows a workgroup rule once the target is known to be
	// in scope. self reports whether the target is the caller.
	Allow func(req Request, self bool, target Resource) bool
}

// rules is the complete restricted control-API vocabulary. Every core Action*
// and Query* constant must appear here (TestEveryCoreOperationIsClassified);
// anything absent is denied to every restricted principal.
var rules = map[Route]map[string]Rule{
	RouteAction: {
		core.ActionStart:       {Scope: ScopeWorkgroup, Overseer: true},
		core.ActionSteer:       {Scope: ScopeWorkgroup, Overseer: true, Allow: allowSteer},
		core.ActionHandoff:     {Scope: ScopeWorkgroup, Allow: allowSelfItem},
		core.ActionRename:      {Scope: ScopeWorkgroup},
		core.ActionSetArchived: {Scope: ScopeWorkgroup, Console: true, Overseer: true, Allow: allowArchive},
		core.ActionAddAgent:    {Scope: ScopeWorkgroup, Console: true, Allow: allowAddAgent},
		// Items are acted on as the caller itself (ID = caller); which item it
		// may move is decided per item (items.go). No Console flag: the console
		// too acts only as itself, where it sees every item.
		core.ActionRaiseItem:    {Scope: ScopeWorkgroup, Overseer: true, Allow: allowSelfItem},
		core.ActionItemState:    {Scope: ScopeWorkgroup, Overseer: true, Allow: allowSelfItem},
		core.ActionEscalateItem: {Scope: ScopeWorkgroup, Allow: allowEscalateItem},

		core.ActionRefresh:         {Scope: ScopeHost, Console: true, Overseer: true},
		core.ActionMove:            {Scope: ScopeHost, Console: true},
		core.ActionDelete:          {Scope: ScopeHost, Console: true},
		core.ActionKill:            {Scope: ScopeHost, Console: true},
		core.ActionAddRepo:         {Scope: ScopeHost, Console: true},
		core.ActionRmRepo:          {Scope: ScopeHost, Console: true},
		core.ActionAgentSetRepos:   {Scope: ScopeHost, Console: true},
		core.ActionNewWorkgroup:    {Scope: ScopeHost, Console: true, Overseer: true}, // repo homes: own repo only; overseer: from a user-acknowledged item
		core.ActionCreateWorkspace: {Scope: ScopeHost, Console: true},

		core.ActionArchive:             {Scope: ScopeHost}, // toggle can restore
		core.ActionRestart:             {Scope: ScopeHost},
		core.ActionAuthReload:          {Scope: ScopeHost},
		core.ActionAccountManage:       {Scope: ScopeHost},
		core.ActionCodexLogin:          {Scope: ScopeHost},
		core.ActionCoordinatorSetRepos: {Scope: ScopeHost},
		core.ActionSubscribe:           {Scope: ScopeHost},
		core.ActionQuery:               {Scope: ScopeHost}, // restricted reads use RouteQuery
		// The user answers and dismisses queue entries; no session ever does.
		core.ActionQueueAnswer:  {Scope: ScopeHost},
		core.ActionQueueDismiss: {Scope: ScopeHost},
		core.ActionQueueRelease: {Scope: ScopeHost},
	},
	RoutePane: {
		// Restricted principals use one-shot mailbox RPC only.
		core.ActionPaneOpen:   {Scope: ScopeHost},
		core.ActionPaneInput:  {Scope: ScopeHost},
		core.ActionPaneResize: {Scope: ScopeHost},
		core.ActionPaneClose:  {Scope: ScopeHost},
	},
	RouteQuery: {
		core.QueryVersion:       {Scope: ScopeSession, Overseer: true},
		core.QueryCodexControl:  {Scope: ScopeSession, Overseer: true},
		core.QueryAgentSessions: {Scope: ScopeSession, Overseer: true},

		core.QuerySessions: {Scope: ScopeFiltered, Overseer: true},
		core.QuerySnapshot: {Scope: ScopeFiltered, Overseer: true},
		core.QueryRepos:    {Scope: ScopeFiltered, Overseer: true},

		core.QueryRuntimeEvents: {Scope: ScopeWorkgroup, Overseer: true},
		// A long-poll on one session's rail view: the same state and PRs the
		// caller's scoped status already shows it, for what it may read.
		core.QueryWait: {Scope: ScopeWorkgroup, Overseer: true},
		// The caller's own item inbox and outbox (ID = caller), projected per
		// item by ItemVisible.
		core.QueryItems: {Scope: ScopeWorkgroup, Overseer: true, Allow: allowSelfItem},
		// The question hold: a session waits on its own held AskUserQuestion
		// call (ID = caller) for the user's answer.
		core.QueryQuestionHold: {Scope: ScopeWorkgroup, Allow: allowSelfItem},

		// Raw runtime paths/records and untracked-conversation fallback are never
		// exposed to restricted principals.
		core.QueryRuntimePath:     {Scope: ScopeHost},
		core.QueryRuntimeRecord:   {Scope: ScopeHost},
		core.QueryAccounts:        {Scope: ScopeHost},
		core.QueryAccountManage:   {Scope: ScopeHost},
		core.QueryAccountCeremony: {Scope: ScopeHost},
		core.QueryCodexAuth:       {Scope: ScopeHost},
		// Host-wide process data (other sessions' commands and usage).
		core.QueryResources: {Scope: ScopeHost},
		// Host-wide RPC budget usage, naming other sessions.
		core.QueryRPCBudget: {Scope: ScopeHost},
		// The user question queue, read-only: the admin console and the overseer.
		core.QueryQueue: {Scope: ScopeHost, Console: true, Overseer: true},
	},
}

// RuleFor returns the classification of one route/verb pair; ok is false for an
// unclassified operation, which Authorize denies.
func RuleFor(route Route, verb string) (Rule, bool) {
	rule, ok := rules[route][verb]
	return rule, ok
}

// Classified lists every classified verb per route, for tests and docs.
func Classified() map[Route]map[string]Scope {
	out := make(map[Route]map[string]Scope, len(rules))
	for route, verbs := range rules {
		out[route] = make(map[string]Scope, len(verbs))
		for verb, rule := range verbs {
			out[route][verb] = rule.Scope
		}
	}
	return out
}

// allowSteer permits prompt, interject, and stop in scope. A permission answer
// must name its request and runtime generation, and is never accepted for the
// caller's own prompt: a session approving itself would bypass the approval.
func allowSteer(req Request, self bool, _ Resource) bool {
	switch req.Fields[core.SteerVerb] {
	case core.SteerPrompt, core.SteerInterject, core.SteerStop:
		return true
	case core.SteerPermission:
		return !self && strings.TrimSpace(req.Fields[core.SteerRequestID]) != "" &&
			strings.TrimSpace(req.Fields[RuntimeGenerationField]) != ""
	}
	return false
}

// allowArchive permits explicit archival: an ordinary agent completing itself,
// a coordinator archiving a direct member, or a coordinator archiving its own
// workgroup (which cascades to its members; guides require explicit user
// confirmation first). Repo homes and other roots never archive themselves,
// and every restore is host-only.
//
// Forcing past the open pull-request guard (force=true) is narrower: only a
// coordinator archiving a direct member may. An agent can never force its own
// completion, nor a coordinator its whole workgroup — that takes the host.
func allowArchive(req Request, self bool, target Resource) bool {
	if req.Fields["archived"] != "true" {
		return false
	}
	if req.Fields["force"] == "true" && self {
		return false
	}
	return target.RootID != "" || (self && target.Role == "coordinator")
}

// allowAddAgent permits a coordinator to add to its own workgroup only; its
// field and repo-grant checks run in Policy.authorizeAddAgent.
func allowAddAgent(_ Request, self bool, target Resource) bool {
	return self && target.Role == "coordinator"
}
