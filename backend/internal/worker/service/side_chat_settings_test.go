package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	claudeProvider = v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	codexProvider  = v1.AgentProvider_AGENT_PROVIDER_CODEX
	hermesProvider = v1.AgentProvider_AGENT_PROVIDER_HERMES
)

// sideChatCatalog lists two models. Only "big" has effort levels.
func sideChatCatalog() []*v1.AvailableOptionGroup {
	option := func(id string, groups ...*v1.AvailableOptionGroup) *v1.AvailableOption {
		return &v1.AvailableOption{Id: id, Name: id, SubGroups: groups}
	}
	efforts := &v1.AvailableOptionGroup{Id: agent.OptionIDEffort, Mutable: true, Options: []*v1.AvailableOption{option("low"), option("high")}}
	return []*v1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Mutable: true, DefaultValue: "big",
		Options: []*v1.AvailableOption{option("big", efforts), option("small", &v1.AvailableOptionGroup{Id: agent.OptionIDEffort, Mutable: true})},
	}}
}

func newSideChatSettingsFixture(t *testing.T) *sideChatFixture {
	t.Helper()
	f := newSideChatFixtureOf(t, []v1.AgentProvider{claudeProvider, codexProvider, hermesProvider})
	_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE agents SET options = '{"model":"big","effort":"high","permissionMode":"bypassPermissions"}' WHERE id = 'source'`)
	require.NoError(t, err)
	f.svc.persistProbedCatalog(codexProvider, sideChatCatalog(), v1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, false)
	return f
}

func TestSideChatSettings(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent    string
		provider v1.AgentProvider
		options  map[string]string
		want     v1.AgentProvider
		model    string
		effort   string
	}{
		"no choice":              {agent: "source", want: claudeProvider, model: "big", effort: "high"},
		"another model":          {agent: "source", options: map[string]string{"model": "sonnet"}, want: claudeProvider, model: "sonnet", effort: "high"},
		"another effort":         {agent: "source", options: map[string]string{"effort": "low"}, want: claudeProvider, model: "big", effort: "low"},
		"another provider":       {agent: "source", provider: codexProvider, options: map[string]string{"model": "big", "effort": "low"}, want: codexProvider, model: "big", effort: "low"},
		"a model without effort": {agent: "source", provider: codexProvider, options: map[string]string{"model": "small"}, want: codexProvider, model: "small"},
		// The model of the agent has effort levels, and the chosen one has none.
		"no effort of the earlier model": {agent: "codex", options: map[string]string{"model": "small"}, want: codexProvider, model: "small"},
		"an agent of Hermes":             {agent: "hermes", provider: codexProvider, options: map[string]string{"model": "big"}, want: codexProvider, model: "big"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSideChatSettingsFixture(t)
			f.seedAgentOf("hermes", hermesProvider)
			f.seedAgentOf("codex", codexProvider)
			_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE agents SET options = '{"model":"big","effort":"high"}' WHERE id = 'codex'`)
			require.NoError(t, err)
			req := firstQuestion("chat", "turn", "question")
			req.AgentId, req.Provider, req.Options = tc.agent, tc.provider, tc.options
			f.mustAsk(req)
			helper, _ := f.nextHelper()
			assert.Equal(t, tc.want, helper.opts.AgentProvider)
			assert.Equal(t, tc.model, helper.opts.Options[agent.OptionIDModel])
			assert.Equal(t, tc.effort, helper.opts.Options[agent.OptionIDEffort])
			assert.NotEqual(t, "bypassPermissions", helper.opts.PermissionMode())
			helper.answer(t, "answer")
			turn := f.awaitEnd("turn")
			assert.Equal(t, sideChatAnswered, turn.State)
			assert.Equal(t, tc.want, turn.AgentProvider)
			assert.Equal(t, tc.agent, turn.AgentID)
			assert.Equal(t, tc.model, turn.Model)
			stored := parseOptions(turn.Options)
			assert.Equal(t, tc.effort, stored[agent.OptionIDEffort])
			assert.NotContains(t, stored, agent.OptionIDPermissionMode)
		})
	}
}

func TestSideChatSettingsOfAnotherProviderStartAtItsDefaults(t *testing.T) {
	t.Parallel()
	f := newSideChatSettingsFixture(t)
	req := firstQuestion("chat", "turn", "question")
	req.Provider = codexProvider
	f.mustAsk(req)
	helper, _ := f.nextHelper()
	want := resolveLaunchOptions(f.svc.Agents.Registry(), nil, codexProvider, false).Options
	assert.Equal(t, want[agent.OptionIDModel], helper.opts.Options[agent.OptionIDModel])
	assert.Equal(t, want[agent.OptionIDEffort], helper.opts.Options[agent.OptionIDEffort], "the effort of the agent must not reach another provider")
	helper.answer(t, "answer")
	f.awaitEnd("turn")
}

func TestSideChatRefusesSettings(t *testing.T) {
	t.Parallel()
	f := newSideChatSettingsFixture(t)
	f.seedAgentOf("hermes", hermesProvider)
	for name, tc := range map[string]struct {
		agent    string
		provider v1.AgentProvider
		options  map[string]string
		code     codes.Code
	}{
		"a provider without side chats": {"source", hermesProvider, nil, codes.FailedPrecondition},
		"Hermes without another choice": {"hermes", 0, nil, codes.FailedPrecondition},
		"an unregistered provider":      {"source", v1.AgentProvider_AGENT_PROVIDER_PI, nil, codes.FailedPrecondition},
		"an unknown model":              {"source", codexProvider, map[string]string{"model": "absent"}, codes.InvalidArgument},
		"an effort of another model":    {"source", codexProvider, map[string]string{"model": "small", "effort": "low"}, codes.InvalidArgument},
		"a permission mode":             {"source", 0, map[string]string{"permissionMode": "bypassPermissions"}, codes.InvalidArgument},
		// The value is the one that the helper gets anyway, but a permission is never a choice.
		"the fixed permission profile": {"source", codexProvider, map[string]string{contracts.CodexOptionPermissionProfile: "read-only"}, codes.InvalidArgument},
		"an unknown option":            {"source", 0, map[string]string{"unknown": "x"}, codes.InvalidArgument},
		"an empty model":               {"source", 0, map[string]string{"model": ""}, codes.InvalidArgument},
		"a NUL":                        {"source", 0, map[string]string{"model": "a\x00"}, codes.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			req := firstQuestion("chat", "turn", "question")
			req.AgentId, req.Provider, req.Options = tc.agent, tc.provider, tc.options
			f.refused(req, tc.code, "")
		})
	}
	assert.Zero(t, f.starts.Load())
	assert.Zero(t, f.count("side_chats"))
}

func TestSideChatRepeatsOnlyTheSameSettings(t *testing.T) {
	t.Parallel()
	f := newSideChatSettingsFixture(t)
	ask := func(provider v1.AgentProvider, model string) *v1.AskSideChatRequest {
		req := firstQuestion("chat", "turn", "question")
		req.Provider, req.Options = provider, map[string]string{"model": model}
		return req
	}
	f.mustAsk(ask(codexProvider, "big"))
	helper, _ := f.nextHelper()
	helper.answer(t, "answer")
	f.awaitEnd("turn")
	f.mustAsk(ask(codexProvider, "big"))
	f.refused(ask(codexProvider, "small"), codes.InvalidArgument, "another question")
	f.refused(ask(claudeProvider, "big"), codes.InvalidArgument, "another question")
	assert.EqualValues(t, 1, f.starts.Load())
}

// The card shows what the helper runs with, and a repeated request still compares with what the user asked for.
func TestSideChatStoresTheReportedSettings(t *testing.T) {
	t.Parallel()
	registry := testRegistry
	planned := sideChatSettings{provider: codexProvider, options: OptionMap{"model": "asked", "effort": "low", "permissionMode": "never"}}
	assert.Equal(t, OptionMap{"model": "asked", "effort": "low"}, startedSideChatSettings(registry, planned, nil).options)
	groups := []*v1.AvailableOptionGroup{{Id: "model", CurrentValue: "reported"}, {Id: "permissionMode", CurrentValue: "never"}}
	started := startedSideChatSettings(registry, planned, groups)
	assert.Equal(t, "reported", started.model)
	assert.Equal(t, OptionMap{"model": "reported", "effort": "low"}, started.options)
}

func TestSideChatFollowUpRepeatsSettingsThatNoCatalogLists(t *testing.T) {
	t.Parallel()
	f := newSideChatSettingsFixture(t)
	req := firstQuestion("chat", "turn-1", "question")
	req.Provider, req.Options = codexProvider, map[string]string{"model": "big"}
	f.mustAsk(req)
	helper, _ := f.nextHelper()
	helper.answer(t, "answer")
	f.awaitEnd("turn-1")
	_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE side_chat_turns SET options = '{"model":"big-20270101"}'`)
	require.NoError(t, err)

	next := followUp("chat", "turn-2", "and then?")
	next.Provider, next.Options = codexProvider, map[string]string{"model": "big-20260101"}
	f.refused(next, codes.InvalidArgument, "does not offer the model")
	next.Options = map[string]string{"model": "big-20270101"}
	f.mustAsk(next)
	second, _ := f.nextHelper()
	assert.Equal(t, "big-20270101", second.opts.Options[agent.OptionIDModel])
	second.answer(t, "answer")
	f.awaitEnd("turn-2")
}
