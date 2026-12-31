package opencode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OpenCode decides each tool call with an ordered list of permission rules. The
// last rule that matches the action and the resource wins, and a call that no
// rule matches asks. The list of a call is the list of its agent, followed by
// the list of its session (`configured` in packages/core/src/permission.ts of
// OpenCode 2.6.4). The list of an agent starts with a rule that allows every
// action. The rules of the global configuration, of the project, and of the
// agent follow it.
//
// So a session rule replaces the decision of the person's configuration, a deny
// included. The rules that LeapMux adds to a session must therefore state every
// decision again that they must not change (askBeforeChangesRules).

// permissionsGroup is the one option that decides when OpenCode asks.
//
//   - Ask Before Changes adds session rules that ask (askBeforeChangesRules).
//   - OpenCode Rules adds no rule, so the configuration of the person decides.
//   - Auto-approve adds no rule either. LeapMux answers each request once, so
//     the choice leaves no saved approval behind (openCodeControls).
//
// OpenCode Rules is the default. It is what a person who wrote rules expects, and
// it keeps the behavior of the `opencode` command.
var permissionsGroup = agent.SelectGroup(contracts.OpenCodeNativeOptionPermissions, "Permissions", agent.OptionOrderPermissionMode, contracts.OpenCodeNativePermissionModeRules, []agent.OptionDef{
	{Id: contracts.OpenCodeNativePermissionModeAskBeforeChanges, Name: "Ask Before Changes", Description: "Ask before a file change, a command, or an MCP tool call. Your OpenCode rules and saved approvals still apply, except a rule that allows every file change or every command."},
	{Id: contracts.OpenCodeNativePermissionModeRules, Name: "OpenCode Rules", Description: "The permission rules of your OpenCode configuration decide. Without rules of your own, OpenCode changes files and runs commands without asking.", Default: true},
	{Id: contracts.OpenCodeNativePermissionModeAutoApprove, Name: "Auto-approve", Description: "Approve the requests of your OpenCode rules for you. Your deny rules still apply, and so does a policy that requires a person."},
})

// permissionModeFromOptions reads the value of the permissions option. An absent
// value is the default.
func permissionModeFromOptions(options optionmap.Map) (string, error) {
	mode := options.Get(contracts.OpenCodeNativeOptionPermissions)
	if mode == "" {
		return permissionsGroup.GetDefaultValue(), nil
	}
	if !slices.ContainsFunc(permissionsGroup.GetOptions(), func(option *leapmuxv1.AvailableOption) bool { return option.GetId() == mode }) {
		return "", fmt.Errorf("OpenCode has no permissions value %q", mode)
	}
	return mode, nil
}

type openCodePermissionRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

const (
	openCodeEffectAllow = "allow"
	openCodeEffectDeny  = "deny"
	openCodeEffectAsk   = "ask"

	openCodeActionRead              = "read"
	openCodeActionEdit              = "edit"
	openCodeActionShell             = "shell"
	openCodeActionExternalDirectory = "external_directory"
)

// openCodeActionsWithoutChanges lists the actions of OpenCode 2.6.4 that change
// nothing before another action or a person decides. Ask Before Changes asks for
// each action that is missing here, so a tool that LeapMux does not know asks: a
// tool of an MCP server, or a tool of a later OpenCode.
var openCodeActionsWithoutChanges = []string{
	openCodeActionRead, "glob", "grep", "webfetch", "websearch", "skill", "todowrite",
	"opencode_list_mcp_resources", "opencode_read_mcp_resource", "opencode_list_mcp_events",
	// The tool shows its own form, so a permission request would ask twice.
	"question",
	// Each call of the script, each call of the subagent, and each read, edit, and
	// command in the directory has its own permission check.
	"execute", "subagent", openCodeActionExternalDirectory,
}

// askBeforeChangesRules returns the session rules of Ask Before Changes for an
// agent with agentRules. They state each rule of the agent again, in the same
// order, so each decision of the agent stays, and a deny in particular. One kind
// of rule changes: a rule that allows every file change or every command asks
// instead. This is the rule at the start of each list, or a rule of the person
// such as `"bash": "allow"`, which contradicts the choice. A narrower rule, such
// as `"git status*": "allow"`, is an exception to the choice and stays.
func askBeforeChangesRules(agentRules []openCodePermissionRule) []openCodePermissionRule {
	var rules []openCodePermissionRule
	for _, rule := range agentRules {
		everyAction, everyResource := openCodeMatchesEverything(rule.Action), openCodeMatchesEverything(rule.Resource)
		if everyAction && everyResource {
			// No rule before this one can win again.
			rules = rules[:0]
		}
		if rule.Effect != openCodeEffectAllow || !everyResource {
			rules = append(rules, rule)
			continue
		}
		if everyAction {
			rules = append(rules, openCodePermissionRule{Action: rule.Action, Resource: rule.Resource, Effect: openCodeEffectAsk})
			for _, action := range openCodeActionsWithoutChanges {
				rules = append(rules, openCodePermissionRule{Action: action, Resource: rule.Resource, Effect: openCodeEffectAllow})
			}
			continue
		}
		rules = append(rules, rule)
		for _, action := range []string{openCodeActionEdit, openCodeActionShell} {
			if openCodeActionMatches(rule.Action, action) {
				rules = append(rules, openCodePermissionRule{Action: action, Resource: rule.Resource, Effect: openCodeEffectAsk})
			}
		}
	}
	return rules
}

// openCodeEveryValue matches a pattern that matches every value
// (isUniversalPattern in packages/core/src/permission/policy.ts).
var openCodeEveryValue = regexp.MustCompile(`^\*+(?: \*)?$`)

func openCodeMatchesEverything(pattern string) bool { return openCodeEveryValue.MatchString(pattern) }

// openCodeActionMatches reports whether the action pattern of a rule matches
// action (packages/core/src/util/wildcard.ts): `*` is any text, `?` is one
// character, and a last ` *` is optional. Windows ignores the case.
func openCodeActionMatches(pattern, action string) bool {
	expression := strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(pattern))
	if prefix, found := strings.CutSuffix(expression, " .*"); found {
		expression = prefix + "( .*)?"
	}
	flags := "(?s)"
	if runtime.GOOS == "windows" {
		flags = "(?si)"
	}
	return regexp.MustCompile(flags + "^" + expression + "$").MatchString(action)
}

// openCodeDirectoryGrants returns the rules that allow access to the additional
// directories.
func openCodeDirectoryGrants(dirs []string) ([]openCodePermissionRule, error) {
	rules := make([]openCodePermissionRule, 0, len(dirs))
	for _, dir := range dirs {
		// A literal wildcard would also grant access to sibling directories.
		dir = filepath.ToSlash(dir)
		if strings.ContainsAny(dir, "*?") {
			return nil, errors.New("OpenCode cannot grant an additional directory containing a wildcard")
		}
		rules = append(rules, openCodePermissionRule{Action: openCodeActionExternalDirectory, Resource: strings.TrimSuffix(dir, "/") + "/*", Effect: openCodeEffectAllow})
	}
	return rules, nil
}

// openCodeOwnRulesEnd ends the rules that LeapMux owns in the list of a session.
// They come first in the list. No tool has this action, so the rule decides
// nothing. The list itself keeps the mark, because a metadata entry would need a
// second request, and a subagent can write its metadata at the same time.
var openCodeOwnRulesEnd = openCodePermissionRule{Action: "leapmux.session-rules-end", Resource: "*", Effect: openCodeEffectAsk}

// replaceOwnRules returns the list of a session with own in place of the rules
// that LeapMux put there before. Every other rule of the session stays behind
// them, so it still wins.
func replaceOwnRules(session, own []openCodePermissionRule) []openCodePermissionRule {
	others := session[slices.Index(session, openCodeOwnRulesEnd)+1:]
	if len(own) == 0 {
		return append([]openCodePermissionRule{}, others...)
	}
	return slices.Concat(own, []openCodePermissionRule{openCodeOwnRulesEnd}, others)
}

// sideQuestionPermissionRules denies every tool except read-only workspace inspection.
func sideQuestionPermissionRules() []openCodePermissionRule {
	return []openCodePermissionRule{
		{Action: "*", Resource: "*", Effect: openCodeEffectDeny},
		{Action: openCodeActionRead, Resource: "*", Effect: openCodeEffectAllow},
		{Action: "glob", Resource: "*", Effect: openCodeEffectAllow},
		{Action: "grep", Resource: "*", Effect: openCodeEffectAllow},
	}
}

// ownPermissionRules returns the rules that LeapMux keeps in a session that runs
// agentID. The directory grants come last, because they are a choice for this
// session, and a rule of the agent must not take them back.
func (a *Agent) ownPermissionRules(agentID string) []openCodePermissionRule {
	if a.sideQuestion {
		return sideQuestionPermissionRules()
	}
	a.Mu.Lock()
	mode, catalog, grants := a.permissionMode, a.catalog, a.directoryGrants
	a.Mu.Unlock()
	if mode != contracts.OpenCodeNativePermissionModeAskBeforeChanges {
		return grants
	}
	return slices.Concat(askBeforeChangesRules(catalog.agentPermissions(agentID)), grants)
}

// reconcilePermissions gives the session of info the rules that LeapMux keeps in
// it, and returns the resulting list. It sends a request only for a difference.
//
// A subagent needs its own call. OpenCode copies the list of the parent into a
// new child session, and a later change of the parent does not reach the child.
// The copy states the decisions of the parent's agent, which can be weaker than
// the rules of the child's agent. OpenCode builds the first model request of the
// child within a few milliseconds, before this change can arrive. That request
// can therefore offer a tool that the child's agent denies. OpenCode checks the
// permission again when the tool runs, and then it denies the call.
func (a *Agent) reconcilePermissions(ctx context.Context, info openCodeSessionInfo) ([]openCodePermissionRule, error) {
	rules := replaceOwnRules(info.Permissions, a.ownPermissionRules(info.Agent))
	if slices.Equal(rules, info.Permissions) {
		return rules, nil
	}
	err := a.rpc.setPermissions(ctx, info.ID, rules)
	if providerkit.IsHTTPStatus(err, http.StatusNotFound) {
		// A deleted session needs no rules. The error would end the event stream,
		// which reads a 404 as a server without the route.
		return info.Permissions, nil
	}
	if err != nil {
		return nil, fmt.Errorf("set the permission rules of OpenCode session %q: %w", info.ID, err)
	}
	return rules, nil
}

// reconcileRunPermissionsLocked requires a.dispatch, which orders a change of the
// permissions option against the adoption of a new subagent.
func (a *Agent) reconcileRunPermissionsLocked(ctx context.Context, run *openCodeRun) error {
	run.mu.Lock()
	info := openCodeSessionInfo{ID: run.id, Agent: run.selectedAgentID, Permissions: run.permissions}
	run.mu.Unlock()
	rules, err := a.reconcilePermissions(ctx, info)
	if err != nil {
		return err
	}
	run.observePermissions(rules)
	return nil
}

// reconcileAllPermissionsLocked requires a.dispatch.
func (a *Agent) reconcileAllPermissionsLocked(ctx context.Context) error {
	a.Mu.Lock()
	runs := make([]*openCodeRun, 0, len(a.runs))
	for _, run := range a.runs {
		runs = append(runs, run)
	}
	a.Mu.Unlock()
	var failures error
	for _, run := range runs {
		failures = errors.Join(failures, a.reconcileRunPermissionsLocked(ctx, run))
	}
	return failures
}

func (a *Agent) currentPermissionMode() string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.permissionMode == "" {
		return permissionsGroup.GetDefaultValue()
	}
	return a.permissionMode
}

func (a *Agent) setPermissionMode(mode string) {
	a.Mu.Lock()
	a.permissionMode = mode
	a.Mu.Unlock()
}

// applyPermissionMode selects mode for the root session and its subagents. The
// next tool call of each session follows it, also in a turn that runs. It changes
// the rules first: a refused change leaves the previous mode, and a mode that asks
// never runs without its rules.
func (a *Agent) applyPermissionMode(ctx context.Context, mode string) error {
	a.dispatch.Lock()
	defer a.dispatch.Unlock()
	previous := a.currentPermissionMode()
	a.setPermissionMode(mode)
	if err := a.reconcileAllPermissionsLocked(ctx); err != nil {
		a.setPermissionMode(previous)
		return err
	}
	a.controls.setAutoApprove(mode == contracts.OpenCodeNativePermissionModeAutoApprove)
	return nil
}
