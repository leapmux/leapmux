package opencode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	askMode   = contracts.OpenCodeNativePermissionModeAskBeforeChanges
	rulesMode = contracts.OpenCodeNativePermissionModeRules
	autoMode  = contracts.OpenCodeNativePermissionModeAutoApprove
)

func rule(action, resource, effect string) openCodePermissionRule {
	return openCodePermissionRule{Action: action, Resource: resource, Effect: effect}
}

// The rules that GET /api/agent of OpenCode 2.6.4 reports at the start of each
// agent, and the rules that it adds for its own agents.
var (
	openCodeBaseRules = []openCodePermissionRule{
		rule("*", "*", "allow"), rule("read", "*.env", "ask"), rule("read", "*.env.*", "ask"), rule("read", "*.env.example", "allow"),
	}
	openCodeBuildRules = append(slices.Clone(openCodeBaseRules), rule("question", "*", "allow"))
	openCodePlanRules  = append(slices.Clone(openCodeBuildRules), rule("edit", "*", "deny"), rule("edit", "/home/me/.opencode/plan/*", "allow"))
	// The browser rules come after the rules of the person.
	openCodeBrowserRules = []openCodePermissionRule{rule("browser", "*", "deny"), rule("skill", "browser", "deny")}
	openCodeExploreRules = append(slices.Clone(openCodeBaseRules),
		rule("*", "*", "deny"), rule("shell", "*", "allow"), rule("grep", "*", "allow"), rule("glob", "*", "allow"),
		rule("webfetch", "*", "allow"), rule("websearch", "*", "allow"), rule("read", "*", "allow"), rule("read", "*.env", "ask"),
		rule("subagent", "*", "deny"), rule("external_directory", "*", "allow"))
)

// evaluateRules decides a request as OpenCode does: the last matching rule wins,
// a blanket allow does not cover artifact_publish, and no match asks (matchLast
// and evaluate in packages/core/src/permission/policy.ts of OpenCode 2.6.4).
func evaluateRules(rules []openCodePermissionRule, action, resource string) string {
	for _, candidate := range slices.Backward(rules) {
		if candidate.Effect == "allow" && candidate.Action != action && action == "artifact_publish" {
			continue
		}
		if openCodeActionMatches(candidate.Action, action) && openCodeActionMatches(candidate.Resource, resource) {
			return candidate.Effect
		}
	}
	return "ask"
}

func TestStartRefusesAnUnknownPermissionsValue(t *testing.T) {
	t.Parallel()
	_, err := Start(t.Context(), agent.Options{AgentID: "opencode-invalid", Options: map[string]string{contracts.OpenCodeNativeOptionPermissions: "yes"}}, agent.NewProviderServices(&agenttest.Sink{}))
	require.ErrorContains(t, err, `no permissions value "yes"`)
}

func TestRegistrationServesOnePermissionsOption(t *testing.T) {
	t.Parallel()
	groups := Registration().OptionGroups
	group := optionids.GroupByID(groups, contracts.OpenCodeNativeOptionPermissions)
	require.Same(t, permissionsGroup, group)
	assert.Equal(t, rulesMode, group.GetDefaultValue())
	assert.True(t, group.GetMutable())
	var ids []string
	for _, option := range group.GetOptions() {
		ids = append(ids, option.GetId())
	}
	assert.Equal(t, []string{askMode, rulesMode, autoMode}, ids)
	assert.Contains(t, group.GetOptions()[1].GetDescription(), "without asking", "the default states that OpenCode does not ask by itself")
	assert.Len(t, groups, 2, "one option decides when OpenCode asks, beside the primary agent")
	assert.NotNil(t, optionids.GroupByID(groups, agent.OptionIDPrimaryAgent))
}

func TestPermissionModeFromOptions(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{"": rulesMode, askMode: askMode, rulesMode: rulesMode, autoMode: autoMode} {
		mode, err := permissionModeFromOptions(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: value})
		require.NoError(t, err)
		assert.Equal(t, want, mode)
	}
	_, err := permissionModeFromOptions(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: "Ask"})
	require.Error(t, err)
}

func TestAskBeforeChangesRulesKeepTheDecisionsOfTheAgent(t *testing.T) {
	t.Parallel()
	type request struct{ action, resource, want string }
	for _, tc := range []struct {
		name     string
		rules    []openCodePermissionRule
		requests []request
	}{
		{
			name:  "the defaults ask for changes only",
			rules: openCodeBuildRules,
			requests: []request{
				{"edit", "main.go", "ask"},
				{"shell", "ls", "ask"},
				{"github_create_issue", "*", "ask"},
				{"a_tool_of_a_later_version", "x", "ask"},
				{"generate_image", "openai/image", "ask"},
				{"machine_forward", "a:1 b:2", "ask"},
				{"artifact_publish", "site:public", "ask"},
				{"read", "main.go", "allow"},
				{"read", ".env", "ask"},
				{"read", ".env.example", "allow"},
				{"glob", "**", "allow"},
				{"grep", "x", "allow"},
				{"webfetch", "https://example.com", "allow"},
				{"websearch", "x", "allow"},
				{"skill", "review", "allow"},
				{"todowrite", "*", "allow"},
				{"question", "*", "allow"},
				{"request_secret", "KEY", "allow"},
				{"execute", "*", "allow"},
				{"subagent", "general", "allow"},
				{"external_directory", "/other/*", "allow"},
				{"opencode_read_mcp_resource", "docs:x", "allow"},
			},
		},
		{
			name: "the exceptions of the person stay",
			rules: slices.Concat(openCodeBuildRules, []openCodePermissionRule{
				rule("shell", "git status*", "allow"), rule("shell", "rm *", "deny"),
				rule("edit", "docs/*", "allow"), rule("edit", "secret/*", "deny"),
				rule("webfetch", "*", "ask"), rule("external_directory", "*", "deny"),
				rule("github_*", "*", "allow"), rule("github_delete_repo", "*", "deny"),
			}, openCodeBrowserRules),
			requests: []request{
				{"shell", "git status --short", "allow"},
				{"shell", "git push", "ask"},
				{"shell", "rm -r x", "deny"},
				{"edit", "docs/a.md", "allow"},
				{"edit", "secret/a", "deny"},
				{"edit", "main.go", "ask"},
				{"webfetch", "https://example.com", "ask"},
				{"external_directory", "/other/*", "deny"},
				{"github_create_issue", "*", "allow"},
				{"github_delete_repo", "*", "deny"},
				{"gitlab_create_issue", "*", "ask"},
				{"browser", "x", "deny"},
				{"skill", "browser", "deny"},
				{"skill", "review", "allow"},
			},
		},
		{
			name: "a rule that allows every change yields",
			rules: append(slices.Clone(openCodeBuildRules),
				rule("shell", "*", "allow"), rule("edit", "**", "allow"), rule("shell", "sudo *", "deny")),
			requests: []request{
				{"shell", "ls", "ask"},
				{"edit", "main.go", "ask"},
				{"shell", "sudo ls", "deny"},
				{"read", "main.go", "allow"},
			},
		},
		{
			name:  "an action pattern that covers a change and another action",
			rules: append(slices.Clone(openCodeBuildRules), rule("websearch", "*", "deny"), rule("*e*", "*", "allow")),
			requests: []request{
				{"edit", "main.go", "ask"},
				{"shell", "ls", "ask"},
				{"websearch", "x", "allow"},
				{"server_tool", "*", "allow"},
			},
		},
		{
			name:  "the order of the person decides",
			rules: append(slices.Clone(openCodeBuildRules), rule("shell", "git *", "deny"), rule("shell", "git status", "allow"), rule("edit", "a.txt", "allow"), rule("edit", "*", "deny")),
			requests: []request{
				{"shell", "git status", "allow"},
				{"shell", "git push", "deny"},
				{"edit", "a.txt", "deny"},
			},
		},
		{
			name:  "Plan still refuses a change",
			rules: openCodePlanRules,
			requests: []request{
				{"edit", "main.go", "deny"},
				{"edit", "/home/me/.opencode/plan/x.md", "allow"},
				{"shell", "ls", "ask"},
			},
		},
		{
			name:  "Explore still refuses what it does not list",
			rules: openCodeExploreRules,
			requests: []request{
				{"edit", "main.go", "deny"},
				{"github_create_issue", "*", "deny"},
				{"question", "*", "deny"},
				{"subagent", "general", "deny"},
				{"shell", "ls", "ask"},
				{"read", "main.go", "allow"},
				{"read", ".env", "ask"},
			},
		},
		{
			name:     "a blanket ask of the person",
			rules:    append(slices.Clone(openCodeBuildRules), rule("*", "*", "ask")),
			requests: []request{{"read", "main.go", "ask"}, {"edit", "main.go", "ask"}},
		},
		{
			name:     "a blanket deny",
			rules:    []openCodePermissionRule{rule("*", "*", "deny")},
			requests: []request{{"read", "main.go", "deny"}, {"edit", "main.go", "deny"}, {"new_tool", "x", "deny"}},
		},
		{name: "no rules", requests: []request{{"edit", "main.go", "ask"}, {"read", "main.go", "ask"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := slices.Clone(tc.rules)
			session := slices.Concat(tc.rules, replaceOwnRules(nil, askBeforeChangesRules(tc.rules)))
			for _, request := range tc.requests {
				assert.Equal(t, request.want, evaluateRules(session, request.action, request.resource), "%s %s", request.action, request.resource)
			}
			assert.Equal(t, before, tc.rules, "the rules of the catalog stay unchanged")
		})
	}
}

// The new rules can only turn an allow into an ask. A deny or an ask of the
// agent never becomes weaker, whatever rules the person writes.
func TestAskBeforeChangesRulesNeverWeakenADecision(t *testing.T) {
	t.Parallel()
	patterns := []openCodePermissionRule{}
	for _, action := range []string{"*", "edit", "shell", "read", "s*", "srv_*"} {
		for _, resource := range []string{"*", "a*"} {
			for _, effect := range []string{"allow", "ask", "deny"} {
				patterns = append(patterns, rule(action, resource, effect))
			}
		}
	}
	check := func(rules []openCodePermissionRule) {
		session := slices.Concat(rules, askBeforeChangesRules(rules))
		for _, action := range []string{"edit", "shell", "read", "srv_tool", "new"} {
			for _, resource := range []string{"a1", "b1"} {
				before, after := evaluateRules(rules, action, resource), evaluateRules(session, action, resource)
				if before != "allow" {
					require.Equal(t, before, after, "%v: %s %s", rules, action, resource)
					continue
				}
				require.Contains(t, []string{"allow", "ask"}, after, "%v: %s %s", rules, action, resource)
			}
		}
	}
	for _, first := range patterns {
		for _, second := range patterns {
			check([]openCodePermissionRule{first, second})
			// The list of an agent starts with the blanket allow of OpenCode.
			check([]openCodePermissionRule{rule("*", "*", "allow"), first, second})
		}
	}
}

func TestOpenCodeActionMatches(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pattern, action string
		want            bool
	}{
		{"edit", "edit", true},
		{"edit", "edits", false},
		{"ed?t", "edit", true},
		{"ed?t", "edt", false},
		{"e*", "edit", true},
		{"*", "", true},
		{"srv.tool", "srv_tool", false},
		{"srv[tool", "srv[tool", true},
		{"git status *", "git status", true},
		{"git status *", "git status --short", true},
		{"git status *", "git statusx", false},
		{"Edit", "edit", runtime.GOOS == "windows"},
		{"", "edit", false},
	} {
		assert.Equal(t, tc.want, openCodeActionMatches(tc.pattern, tc.action), "%q %q", tc.pattern, tc.action)
	}
	for pattern, want := range map[string]bool{"*": true, "**": true, "* *": true, "": false, "a*": false, "**/*": false, "?": false} {
		assert.Equal(t, want, openCodeMatchesEverything(pattern), pattern)
	}
}

func TestReplaceOwnRulesKeepsTheOtherRulesOfTheSession(t *testing.T) {
	t.Parallel()
	grant, denied := rule("external_directory", "/shared/*", "allow"), rule("external_directory", "/shared/private/*", "deny")
	others := []openCodePermissionRule{grant, denied}

	installed := replaceOwnRules(others, []openCodePermissionRule{rule("edit", "*", "ask"), grant})
	assert.Equal(t, []openCodePermissionRule{rule("edit", "*", "ask"), grant, openCodeOwnRulesEnd, grant, denied}, installed, "the other rules stay last, so they win")
	assert.Equal(t, installed, replaceOwnRules(installed, []openCodePermissionRule{rule("edit", "*", "ask"), grant}))

	replaced := replaceOwnRules(installed, []openCodePermissionRule{rule("shell", "*", "ask")})
	assert.Equal(t, []openCodePermissionRule{rule("shell", "*", "ask"), openCodeOwnRulesEnd, grant, denied}, replaced)
	assert.Equal(t, others, replaceOwnRules(replaced, nil), "an equal rule of another owner stays")

	assert.Equal(t, others, replaceOwnRules(others, nil), "rules without the mark belong to somebody else")
	empty := replaceOwnRules(nil, nil)
	assert.NotNil(t, empty, "a request states an empty list and not null")
	assert.Empty(t, empty)
}

func TestOpenCodeDirectoryGrants(t *testing.T) {
	t.Parallel()
	grants, err := openCodeDirectoryGrants([]string{"/one", "/two/"})
	require.NoError(t, err)
	assert.Equal(t, []openCodePermissionRule{rule("external_directory", "/one/*", "allow"), rule("external_directory", "/two/*", "allow")}, grants)
	for _, path := range []string{"/extra*", "/dir?"} {
		_, _, err := (&Agent{}).openRootSession(t.Context(), agent.Options{AdditionalDirs: []string{path}})
		require.ErrorContains(t, err, "wildcard")
	}
}

// fakeSessions is a stateful fake of the session routes that decide permissions.
// A new child copies the permissions of its parent, as OpenCode does.
type fakeSessions struct {
	mu       sync.Mutex
	sessions map[string]*fakeSession
	agents   map[string][]openCodePermissionRule
	calls    []string
	refuse   func(id string) int
}

type fakeSession struct {
	ID          string                   `json:"id"`
	ParentID    string                   `json:"parentID,omitempty"`
	Agent       string                   `json:"agent"`
	Permissions []openCodePermissionRule `json:"permissions,omitempty"`
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{
		sessions: map[string]*fakeSession{"ses_1": {ID: "ses_1", Agent: "build"}},
		agents: map[string][]openCodePermissionRule{
			"build": openCodeBuildRules, "plan": openCodePlanRules, "general": append(slices.Clone(openCodeBaseRules), rule("question", "*", "deny")), "custom": openCodeExploreRules,
		},
	}
}

func (f *fakeSessions) addChild(id, agentID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[id] = &fakeSession{ID: id, ParentID: "ses_1", Agent: agentID, Permissions: slices.Clone(f.sessions["ses_1"].Permissions)}
}

func (f *fakeSessions) decide(id, action, resource string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	session := f.sessions[id]
	return evaluateRules(slices.Concat(f.agents[session.Agent], session.Permissions), action, resource)
}

func (f *fakeSessions) permissions(id string) []openCodePermissionRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sessions[id].Permissions)
}

func (f *fakeSessions) takeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

func (f *fakeSessions) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	reply := func(value any) { assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"data": value})) }
	switch r.URL.Path {
	case "/api/model/default":
		_, _ = w.Write([]byte(`{"data":{"id":"model","providerID":"provider"}}`))
		return
	case "/api/model":
		_, _ = w.Write([]byte(`{"data":` + openCodeCatalogModelsFixture + `}`))
		return
	case "/api/agent":
		var agents []map[string]any
		assert.NoError(t, json.Unmarshal([]byte(openCodeCatalogAgentsFixture), &agents))
		for _, entry := range agents {
			entry["permissions"] = f.agents[entry["id"].(string)]
		}
		reply(agents)
		return
	case "/api/session/active":
		_, _ = w.Write([]byte(`{"data":{}}`))
		return
	}
	id, route, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	session := f.sessions[id]
	if session == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch {
	case route == "" && r.Method == http.MethodGet:
		reply(session)
	case route == "" && r.Method == http.MethodPatch:
		if f.refuse != nil {
			if status := f.refuse(id); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		var body map[string]json.RawMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Len(t, body, 1, "a change of the permissions touches no other field")
		session.Permissions = nil
		assert.NoError(t, json.Unmarshal(body["permissions"], &session.Permissions))
		assert.NotNil(t, session.Permissions, "the request states a list")
		w.WriteHeader(http.StatusNoContent)
	case route == "agent":
		var body struct {
			Agent string `json:"agent"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		session.Agent = body.Agent
		w.WriteHeader(http.StatusNoContent)
	case route == "message":
		_, _ = w.Write([]byte(`{"data":[],"cursor":{}}`))
	case route == "permission" || route == "form":
		_, _ = w.Write([]byte(`{"data":[]}`))
	default:
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

// permissionAgent is a running agent over a fake whose catalog holds the rules of
// OpenCode's own agents.
func permissionAgent(t *testing.T, fake *fakeSessions) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) { fake.serve(t, w, r) })
	a, sink := assemblyAgent(t, rpc)
	a.dispatch.Lock()
	defer a.dispatch.Unlock()
	require.NoError(t, a.refreshNativeCatalogLocked(t.Context()))
	fake.takeCalls()
	return a, sink
}

func selectPermissions(t *testing.T, a *Agent, mode string) {
	t.Helper()
	result := a.UpdateSettings(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: mode})
	require.True(t, result.AppliedLive)
	assert.Equal(t, mode, result.SurfacedOptions[contracts.OpenCodeNativeOptionPermissions])
}

func TestPermissionsOptionChangesTheNextActionOfARunningAgent(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, sink := permissionAgent(t, fake)
	assert.Equal(t, rulesMode, a.SettingsSnapshot().SurfacedOptions[contracts.OpenCodeNativeOptionPermissions])
	assert.Equal(t, "allow", fake.decide("ses_1", "edit", "main.go"))

	selectPermissions(t, a, askMode)
	assert.Equal(t, "ask", fake.decide("ses_1", "edit", "main.go"))
	assert.Equal(t, "ask", fake.decide("ses_1", "shell", "ls"))
	assert.Equal(t, "allow", fake.decide("ses_1", "read", "main.go"))
	assert.False(t, a.controls.autoApproveEnabled())
	assert.Equal(t, []string{"PATCH /api/session/ses_1"}, fake.takeCalls())
	assert.Equal(t, 2, sink.SettingsRefreshCount(), "the catalog refresh and the change persist the settings")

	selectPermissions(t, a, askMode)
	assert.Empty(t, fake.takeCalls(), "an unchanged option sends no request")

	selectPermissions(t, a, autoMode)
	assert.Empty(t, fake.permissions("ses_1"), "Auto-approve answers the rules of the person and adds none")
	assert.True(t, a.controls.autoApproveEnabled())

	selectPermissions(t, a, askMode)
	assert.Equal(t, "ask", fake.decide("ses_1", "edit", "main.go"))
	assert.False(t, a.controls.autoApproveEnabled())

	selectPermissions(t, a, rulesMode)
	assert.Empty(t, fake.permissions("ses_1"))
	assert.False(t, a.controls.autoApproveEnabled())
}

func TestPermissionsOptionIgnoresAnUnknownValue(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, askMode)
	fake.takeCalls()
	result := a.UpdateSettings(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: "everything"})
	assert.Equal(t, askMode, result.SurfacedOptions[contracts.OpenCodeNativeOptionPermissions])
	assert.Empty(t, fake.takeCalls())
}

func TestARefusedPermissionChangeKeepsThePreviousMode(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, autoMode)
	fake.refuse = func(string) int { return http.StatusInternalServerError }

	result := a.UpdateSettings(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: askMode})

	assert.False(t, result.AppliedLive, "the Worker restarts the agent with the requested option")
	assert.Equal(t, autoMode, a.currentPermissionMode())
	assert.True(t, a.controls.autoApproveEnabled())
}

func TestAnAgentSwitchCarriesTheRulesOfTheNewAgent(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, askMode)
	fake.takeCalls()

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, askMode, result.SurfacedOptions[contracts.OpenCodeNativeOptionPermissions])
	assert.Equal(t, []string{"POST /api/session/ses_1/agent", "PATCH /api/session/ses_1"}, fake.takeCalls())
	assert.Equal(t, "deny", fake.decide("ses_1", "edit", "main.go"), "Plan refuses a change also while the option asks")
	assert.Equal(t, "ask", fake.decide("ses_1", "shell", "ls"))

	// Another client switches back.
	fake.mu.Lock()
	fake.sessions["ses_1"].Agent = "build"
	fake.mu.Unlock()
	require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.agent.selected", map[string]any{"sessionID": "ses_1", "agent": "build"})))
	assert.Equal(t, "ask", fake.decide("ses_1", "edit", "main.go"))
}

// OpenCode copies the session rules of the parent into a new subagent. They
// repeat the decisions of the parent's agent, so they would let a subagent ask
// for what its own agent refuses.
func TestASubagentGetsTheRulesOfItsOwnAgent(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, askMode)
	fake.addChild("ses_child", "custom")
	require.Equal(t, "ask", fake.decide("ses_child", "edit", "main.go"), "the copy alone weakens the deny of the subagent")
	fake.takeCalls()

	require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.created", map[string]any{"sessionID": "ses_child"})))

	calls := fake.takeCalls()
	assert.Equal(t, []string{"GET /api/session/ses_child", "PATCH /api/session/ses_child"}, calls[:2], "the rules come before the search for the spawning call")
	assert.Equal(t, "deny", fake.decide("ses_child", "edit", "main.go"))
	assert.Equal(t, "ask", fake.decide("ses_child", "shell", "ls"))
	assert.Equal(t, "allow", fake.decide("ses_child", "read", "main.go"))

	selectPermissions(t, a, rulesMode)
	assert.Empty(t, fake.permissions("ses_child"), "a change reaches a subagent that already runs")
	assert.Equal(t, "allow", fake.decide("ses_child", "shell", "ls"))
	selectPermissions(t, a, askMode)
	assert.Equal(t, "ask", fake.decide("ses_child", "shell", "ls"))
	assert.Equal(t, "deny", fake.decide("ses_child", "edit", "main.go"))
}

func TestASubagentFromTheToolMetadataGetsTheRulesOfItsOwnAgent(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, askMode)
	fake.addChild("ses_child", "custom")
	a.dispatch.Lock()
	err := a.observeNativeChildMetadataLocked(a.root, &openCodeToolState{name: "subagent", spanID: "span"}, json.RawMessage(`{"sessionID":"ses_child"}`))
	a.dispatch.Unlock()
	require.NoError(t, err)
	assert.Equal(t, "deny", fake.decide("ses_child", "edit", "main.go"))

	// A later call of the tool can continue the child with another agent.
	fake.mu.Lock()
	fake.sessions["ses_child"].Agent = "general"
	fake.mu.Unlock()
	a.dispatch.Lock()
	err = a.observeNativeChildMetadataLocked(a.root, &openCodeToolState{name: "subagent", spanID: "span"}, json.RawMessage(`{"sessionID":"ses_child"}`))
	a.dispatch.Unlock()
	require.NoError(t, err)
	assert.Equal(t, "ask", fake.decide("ses_child", "edit", "main.go"))
	assert.Equal(t, "deny", fake.decide("ses_child", "question", "*"))
}

// A 404 of the event stream ends it for good, so a subagent that disappears must
// not report one.
func TestADeletedSubagentDoesNotEndTheEventStream(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	fake.addChild("ses_child", "general")
	require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.created", map[string]any{"sessionID": "ses_child"})))
	fake.refuse = func(id string) int {
		if id == "ses_child" {
			return http.StatusNotFound
		}
		return 0
	}
	selectPermissions(t, a, askMode)
	assert.Equal(t, "ask", fake.decide("ses_1", "edit", "main.go"))
}

func TestAConfigurationChangeReachesTheSessionRules(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"agent.updated", "config.updated"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			fake := newFakeSessions()
			a, _ := permissionAgent(t, fake)
			selectPermissions(t, a, askMode)
			fake.mu.Lock()
			fake.agents["build"] = append(slices.Clone(openCodeBuildRules), rule("edit", "secret/*", "deny"))
			fake.mu.Unlock()
			require.Equal(t, "ask", fake.decide("ses_1", "edit", "secret/a"), "the older session rules hide the new deny")

			require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, event, map[string]any{})))

			assert.Equal(t, "deny", fake.decide("ses_1", "edit", "secret/a"))
			assert.Equal(t, "ask", fake.decide("ses_1", "edit", "main.go"))
		})
	}
}

func TestSessionRulesOfAnotherClientStay(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	selectPermissions(t, a, askMode)
	own := fake.permissions("ses_1")
	replace := func(eventID string, rules []openCodePermissionRule) {
		fake.mu.Lock()
		fake.sessions["ses_1"].Permissions = rules
		fake.mu.Unlock()
		raw, err := json.Marshal(map[string]any{"id": eventID, "created": 0, "type": "session.permissions", "data": map[string]any{"sessionID": "ses_1", "permissions": rules}})
		require.NoError(t, err)
		require.NoError(t, a.acceptNativeEvent(t.Context(), raw))
	}
	fake.takeCalls()
	replace("evt_echo", own)
	assert.Empty(t, fake.takeCalls(), "the echo of a change needs no request")

	foreign := rule("shell", "make *", "allow")
	replace("evt_foreign", []openCodePermissionRule{foreign})
	assert.Equal(t, append(slices.Clone(own), foreign), fake.permissions("ses_1"), "a list without the rules of LeapMux gets them again")
	assert.Equal(t, "allow", fake.decide("ses_1", "shell", "make test"))

	selectPermissions(t, a, rulesMode)
	assert.Equal(t, []openCodePermissionRule{foreign}, fake.permissions("ses_1"))
}

// The create request states the rules, so the first action already follows them.
func TestOpenRootSessionStatesThePermissionRulesOfANewSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, mode, primary string
		dirs                []string
		want                map[string]string
	}{
		{name: "rules", mode: rulesMode, want: map[string]string{"edit": "allow", "external_directory": "ask"}},
		{name: "auto-approve", mode: autoMode, want: map[string]string{"edit": "allow", "external_directory": "ask"}},
		{name: "ask", mode: askMode, want: map[string]string{"edit": "ask", "external_directory": "ask"}},
		{name: "ask in Plan", mode: askMode, primary: "plan", want: map[string]string{"edit": "deny", "external_directory": "allow"}},
		// A rule of the person that asks for each outside directory must not take the grant back.
		{name: "ask with an additional directory", mode: askMode, dirs: []string{"/more"}, want: map[string]string{"edit": "ask", "external_directory": "allow"}},
		{name: "rules with an additional directory", mode: rulesMode, dirs: []string{"/more"}, want: map[string]string{"edit": "allow", "external_directory": "allow"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var created openCodeSessionCreate
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "POST /api/session", r.Method+" "+r.URL.Path, "the create request needs no second request")
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&created))
				_, _ = w.Write([]byte(`{"data":{"id":"ses_new","agent":"build"}}`))
			})
			a := &Agent{rpc: rpc, catalog: openCodeCatalogFixture(t), permissionMode: tc.mode}
			a.catalog.agents[0].Permissions = append(slices.Clone(openCodeBuildRules), rule("external_directory", "*", "ask"))
			a.catalog.agents[1].Permissions = openCodePlanRules
			_, _, err := a.openRootSession(t.Context(), agent.Options{WorkingDir: "/work", AdditionalDirs: tc.dirs, Options: optionmap.Map{agent.OptionIDPrimaryAgent: tc.primary}})
			require.NoError(t, err)
			decisions := slices.Concat(a.catalog.agentPermissions(tc.primary), created.Permissions)
			for action, want := range tc.want {
				assert.Equal(t, want, evaluateRules(decisions, action, "/more/file"), action)
			}
			if tc.mode != askMode && len(tc.dirs) == 0 {
				assert.Nil(t, created.Permissions, "a session without rules of LeapMux states none")
			}
		})
	}
}

// A resumed or forked session keeps the rules of its last run. The restore puts
// the rules of this run in their place.
func TestARestoredSessionGetsTheRulesOfThisRun(t *testing.T) {
	t.Parallel()
	private := rule("external_directory", "/old/private/*", "deny")
	stored := append(replaceOwnRules(nil, append(askBeforeChangesRules(openCodeBuildRules), rule("external_directory", "/old/*", "allow"))), private)
	for _, tc := range []struct {
		mode string
		dirs []string
		want []openCodePermissionRule
	}{
		{mode: rulesMode, want: []openCodePermissionRule{private}},
		{mode: autoMode, want: []openCodePermissionRule{private}},
		{mode: rulesMode, dirs: []string{"/new"}, want: []openCodePermissionRule{rule("external_directory", "/new/*", "allow"), openCodeOwnRulesEnd, private}},
		{mode: askMode, want: append(replaceOwnRules(nil, askBeforeChangesRules(openCodeBuildRules)), private)},
		{mode: askMode, dirs: []string{"/old"}, want: stored},
	} {
		t.Run(fmt.Sprint(tc.mode, tc.dirs), func(t *testing.T) {
			t.Parallel()
			fake := newFakeSessions()
			a, _ := permissionAgent(t, fake)
			fake.sessions["ses_1"].Permissions = slices.Clone(stored)
			a.setPermissionMode(tc.mode)
			grants, err := openCodeDirectoryGrants(tc.dirs)
			require.NoError(t, err)
			a.directoryGrants = grants

			require.NoError(t, a.restoreRun(t.Context(), a.root))

			assert.Equal(t, tc.want, fake.permissions("ses_1"))
			patches := slices.DeleteFunc(fake.takeCalls(), func(call string) bool { return !strings.HasPrefix(call, http.MethodPatch) })
			if slices.Equal(tc.want, stored) {
				assert.Empty(t, patches, "equal rules need no request")
			} else {
				assert.Len(t, patches, 1)
			}
			fake.addChild("ses_child", "general")
			_, err = a.ensureOwnedRun(t.Context(), "ses_child")
			require.NoError(t, err)
			assert.Equal(t, map[string]string{askMode: "ask", rulesMode: "allow", autoMode: "allow"}[tc.mode], fake.decide("ses_child", "edit", "main.go"))
		})
	}
}

func TestARefusedRuleChangeStopsTheRestore(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	a.setPermissionMode(askMode)
	fake.refuse = func(string) int { return http.StatusForbidden }
	require.ErrorContains(t, a.restoreRun(t.Context(), a.root), "set the permission rules")
}

// A subagent that appears while the option changes must not keep the rules of
// the previous value.
func TestAPermissionChangeAndANewSubagentAgree(t *testing.T) {
	t.Parallel()
	fake := newFakeSessions()
	a, _ := permissionAgent(t, fake)
	var workers sync.WaitGroup
	for i := range 8 {
		id := fmt.Sprintf("ses_child%d", i)
		fake.addChild(id, "general")
		workers.Go(func() {
			_, err := a.ensureOwnedRun(t.Context(), id)
			assert.NoError(t, err)
		})
	}
	workers.Go(func() {
		assert.True(t, a.UpdateSettings(optionmap.Map{contracts.OpenCodeNativeOptionPermissions: askMode}).AppliedLive)
	})
	workers.Wait()
	for i := range 8 {
		assert.Equal(t, "ask", fake.decide(fmt.Sprintf("ses_child%d", i), "edit", "main.go"))
	}
}

func TestAgentPermissionsOfTheCatalog(t *testing.T) {
	t.Parallel()
	catalog := openCodeCatalogFixture(t)
	catalog.agents[0].Permissions = openCodeBuildRules
	assert.Equal(t, openCodeBuildRules, catalog.agentPermissions("build"))
	assert.Equal(t, openCodeBuildRules, catalog.agentPermissions(""), "a session without an agent runs the default agent")
	assert.Equal(t, []openCodePermissionRule{rule("*", "*", "deny")}, catalog.agentPermissions("missing"), "OpenCode denies every action of an unknown agent")
}
