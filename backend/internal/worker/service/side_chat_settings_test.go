package service

import (
	"fmt"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	claudeProvider = v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	codexProvider  = v1.AgentProvider_AGENT_PROVIDER_CODEX
	hermesProvider = v1.AgentProvider_AGENT_PROVIDER_HERMES
	qoderProvider  = v1.AgentProvider_AGENT_PROVIDER_QODER
	grokProvider   = v1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	devinProvider  = v1.AgentProvider_AGENT_PROVIDER_DEVIN
)

// sideChatCatalog lists two models. Only "big" has effort levels.
func sideChatCatalog() []*v1.AvailableOptionGroup {
	option := func(id string, groups ...*v1.AvailableOptionGroup) *v1.AvailableOption {
		return &v1.AvailableOption{Id: id, Name: id, SubGroups: groups}
	}
	efforts := &v1.AvailableOptionGroup{Id: agent.OptionIDEffort, Mutable: true, Options: []*v1.AvailableOption{option("low"), option("high")}}
	return []*v1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Mutable: true, DefaultValue: "big",
		Options: []*v1.AvailableOption{option("big", efforts), option("small")},
	}}
}

// flatSideChatCatalog lists the same models, and one list of effort levels for both, as Qoder does.
func flatSideChatCatalog() []*v1.AvailableOptionGroup {
	return []*v1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Mutable: true, DefaultValue: "big", Options: []*v1.AvailableOption{{Id: "big"}, {Id: "small"}}},
		{Id: agent.OptionIDEffort, Mutable: true, Options: []*v1.AvailableOption{{Id: "low"}, {Id: "high"}}},
	}
}

func newSideChatSettingsFixture(t *testing.T) *sideChatFixture {
	t.Helper()
	f := newSideChatFixtureOf(t, []v1.AgentProvider{claudeProvider, codexProvider, hermesProvider, qoderProvider, grokProvider, devinProvider})
	_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE agents SET options = '{"model":"big","effort":"high","permissionMode":"bypassPermissions"}' WHERE id = 'source'`)
	require.NoError(t, err)
	f.svc.persistProbedCatalog(codexProvider, sideChatCatalog(), v1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, false)
	f.svc.persistProbedCatalog(qoderProvider, flatSideChatCatalog(), v1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, false)
	return f
}

// seedAgentWith stores another agent with the options that it runs with.
func (f *sideChatFixture) seedAgentWith(id string, provider v1.AgentProvider, options string) {
	f.t.Helper()
	f.seedAgentOf(id, provider)
	_, err := f.svc.DB.ExecContext(f.t.Context(), "UPDATE agents SET options = ? WHERE id = ?", options, id)
	require.NoError(f.t, err)
}

// answeredWith asks, answers, and returns the options of the helper and the ones that the turn stores.
func (f *sideChatFixture) answeredWith(req *v1.AskSideChatRequest) (started, stored OptionMap) {
	f.t.Helper()
	f.mustAsk(req)
	helper, _ := f.nextHelper()
	helper.answer(f.t, "answer")
	return helper.opts.Options, parseOptions(f.awaitEnd(req.GetTurnId()).Options)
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
			f.seedAgentWith("codex", codexProvider, `{"model":"big","effort":"high"}`)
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
			stored := parseOptions(turn.Options)
			assert.Equal(t, tc.model, stored[agent.OptionIDModel])
			assert.Equal(t, tc.effort, stored[agent.OptionIDEffort])
			assert.NotContains(t, stored, agent.OptionIDPermissionMode)
		})
	}
}

// The levels of an effort come from a list for each model, from one list for all models, or only from the session.
func TestSideChatKeepsOnlyAnEffortThatTheModelCanHave(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		provider  v1.AgentProvider
		agent     string
		options   map[string]string
		effortID  string
		want      string
		wantModel string
	}{
		"one list, no choice":           {qoderProvider, `{"model":"big","effort":"high"}`, nil, "effort", "high", "big"},
		"one list, another effort":      {qoderProvider, `{"model":"big","effort":"high"}`, map[string]string{"model": "big", "effort": "low"}, "effort", "low", "big"},
		"one list, another model":       {qoderProvider, `{"model":"big","effort":"high"}`, map[string]string{"model": "small"}, "effort", "high", "small"},
		"a model that no catalog lists": {claudeProvider, `{"model":"big","effort":"xhigh"}`, map[string]string{"model": "future"}, "effort", "", "future"},
		"Grok, another model":           {grokProvider, `{"model":"big","reasoning_effort":"high"}`, map[string]string{"model": "small"}, "reasoning_effort", "", "small"},
		"Grok, no choice":               {grokProvider, `{"model":"big","reasoning_effort":"high"}`, nil, "reasoning_effort", "high", "big"},
		"Grok, another effort":          {grokProvider, `{"model":"big","reasoning_effort":"high"}`, map[string]string{"effort": "low"}, "reasoning_effort", "low", "big"},
		// The launch of an agent stores the well-known ID until the session reports its own.
		"Grok, the effort of a new agent": {grokProvider, `{"model":"big","effort":"high"}`, nil, "reasoning_effort", "high", "big"},
		"Devin, another effort":           {devinProvider, `{"model":"big"}`, map[string]string{"effort": "low"}, "thought_level", "low", "big"},
		"Devin, its own option":           {devinProvider, `{"model":"big"}`, map[string]string{"thought_level": "low"}, "thought_level", "low", "big"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSideChatSettingsFixture(t)
			f.seedAgentWith("asked", tc.provider, tc.agent)
			req := firstQuestion("chat", "turn", "question")
			req.AgentId, req.Options = "asked", tc.options
			started, stored := f.answeredWith(req)
			for what, options := range map[string]OptionMap{"the helper": started, "the turn": stored} {
				assert.Equal(t, tc.wantModel, options[agent.OptionIDModel], what)
				assert.Equal(t, tc.want, options[tc.effortID], what)
				if tc.effortID != agent.OptionIDEffort {
					assert.NotContains(t, options, agent.OptionIDEffort, what)
				}
			}
			// A repeated request compares with what the user asked for, and not with the option of the provider.
			f.mustAsk(req)
			assert.EqualValues(t, 1, f.starts.Load())
		})
	}
}

// The account of the user can give a new agent its model and its effort.
func TestSideChatSettingsUseTheLaunchDefaultsOfTheAccount(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	_, refusal := f.setLaunchDefaults(t, direct(), &v1.SetLaunchDefaultsRequest{
		ChangeId: "defaults",
		Defaults: &v1.LaunchDefaults{NewTabs: &v1.LaunchDefault{Provider: codexProvider, Model: "gpt-5.5", Effort: "high"}},
	})
	require.Zero(t, refusal)
	source := db.Agent{ID: "source", AgentProvider: claudeProvider, Options: `{"model":"opus","effort":"low"}`}
	for name, tc := range map[string]struct {
		provider      v1.AgentProvider
		options       map[string]string
		model, effort string
	}{
		"the provider of the defaults": {codexProvider, nil, "gpt-5.5", "high"},
		"another effort":               {codexProvider, map[string]string{"effort": "low"}, "gpt-5.5", "low"},
		"the provider of the agent":    {claudeProvider, nil, "opus", "low"},
	} {
		settings, err := f.svc.resolveSideChatSettings(t.Context(), direct(), source, &v1.AskSideChatRequest{Provider: tc.provider, Options: tc.options})
		require.NoError(t, err, name)
		assert.Equal(t, tc.model, settings.options[agent.OptionIDModel], name)
		assert.Equal(t, tc.effort, settings.options[agent.OptionIDEffort], name)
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
		"an effort of no model":         {"source", qoderProvider, map[string]string{"model": "big", "effort": "absent"}, codes.InvalidArgument},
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
	assert.Equal(t, OptionMap{"model": "asked", "effort": "low"}, startedSideChatOptions(registry, planned, nil))
	groups := func(values ...string) (out []*v1.AvailableOptionGroup) {
		for i := 0; i < len(values); i += 2 {
			out = append(out, &v1.AvailableOptionGroup{Id: values[i], CurrentValue: values[i+1]})
		}
		return out
	}
	assert.Equal(t, OptionMap{"model": "reported", "effort": "high"}, startedSideChatOptions(registry, planned, groups("model", "reported", "permissionMode", "never", "effort", "high")))
	// The helper runs without the effort that it does not report, so the card must not show it.
	assert.Equal(t, OptionMap{"model": "reported"}, startedSideChatOptions(registry, planned, groups("model", "reported", "permissionMode", "never")))
}

// The card shows the reported options while the helper still answers.
func TestSideChatShowsTheReportedSettingsOfARunningTurn(t *testing.T) {
	t.Parallel()
	f := newSideChatSettingsFixture(t)
	report := make(chan struct{})
	f.prepare = func(h *sideChatTestHelper) error {
		<-report
		h.groups = []*v1.AvailableOptionGroup{{Id: agent.OptionIDModel, CurrentValue: "big-20270101"}}
		return nil
	}
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	watch := f.watch("chat")
	watch.await(t, "the planned options", func(c *v1.SideChat) bool {
		return maps.Equal(lastTurn(c).GetOptions(), map[string]string{"model": "big", "effort": "high"})
	})
	close(report)
	shown := watch.await(t, "the reported options", func(c *v1.SideChat) bool {
		return maps.Equal(lastTurn(c).GetOptions(), map[string]string{"model": "big-20270101"})
	})
	assert.Equal(t, sideChatRunning, lastTurn(shown).GetState())
	helper, _ := f.nextHelper()
	helper.answer(t, "answer")
	assert.Equal(t, OptionMap{"model": "big-20270101"}, parseOptions(f.awaitEnd("turn").Options))
}

// A follow-up changes the settings that the last turn ran with, and not those of the agent.
func TestSideChatFollowUpChangesTheLastTurn(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) *sideChatFixture {
		t.Helper()
		f := newSideChatSettingsFixture(t)
		f.seedAgentWith("codex", codexProvider, `{"model":"big","effort":"high"}`)
		f.seedAgentWith("codex-2", codexProvider, `{"model":"big","effort":"high"}`)
		return f
	}
	// asked answers the first question with the model "small", which has no effort.
	asked := func(f *sideChatFixture) OptionMap {
		f.t.Helper()
		first := firstQuestion("chat", "turn-1", "question")
		first.AgentId, first.Options = "codex", map[string]string{"model": "small"}
		started, stored := f.answeredWith(first)
		require.NotContains(f.t, started, agent.OptionIDEffort)
		require.NotContains(f.t, stored, agent.OptionIDEffort)
		return stored
	}
	next := func(agentID string, options map[string]string) *v1.AskSideChatRequest {
		req := followUp("chat", "turn-2", "and then?")
		req.AgentId, req.Options = agentID, options
		return req
	}

	t.Run("the same settings", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		started, stored := f.answeredWith(next("codex", asked(f)))
		for _, options := range []OptionMap{started, stored} {
			assert.Equal(t, "small", options[agent.OptionIDModel])
			assert.NotContains(t, options, agent.OptionIDEffort, "the effort of the agent belongs to another model")
		}
	})
	t.Run("another model", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		asked(f)
		started, _ := f.answeredWith(next("codex", map[string]string{"model": "big"}))
		assert.Equal(t, "big", started[agent.OptionIDModel])
		assert.NotContains(t, started, agent.OptionIDEffort)
	})
	t.Run("no settings", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		asked(f)
		started, _ := f.answeredWith(next("codex", nil))
		assert.Equal(t, "big", started[agent.OptionIDModel], "an empty request uses the settings of the agent")
		assert.Equal(t, "high", started[agent.OptionIDEffort])
	})
	t.Run("another agent", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		asked(f)
		started, _ := f.answeredWith(next("codex-2", map[string]string{"effort": "low"}))
		assert.Equal(t, "big", started[agent.OptionIDModel])
		assert.Equal(t, "low", started[agent.OptionIDEffort])
	})
	t.Run("another provider", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		asked(f)
		req := next("codex", map[string]string{"effort": "low"})
		req.Provider = claudeProvider
		started, _ := f.answeredWith(req)
		assert.NotEqual(t, "small", started[agent.OptionIDModel])
		assert.Equal(t, "low", started[agent.OptionIDEffort])
	})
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
	// The agent that the question is about is the one of the last turn, and its own provider does not answer.
	_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE side_chat_turns SET options = '{"model":"big-20270101","effort":"high"}'`)
	require.NoError(t, err)

	next := followUp("chat", "turn-2", "and then?")
	next.Provider, next.Options = codexProvider, map[string]string{"model": "big-20260101"}
	f.refused(next, codes.InvalidArgument, "does not offer the model")
	for i, effort := range []string{"high", "low"} {
		next = followUp("chat", fmt.Sprintf("turn-%d", i+2), "and then?")
		next.Provider, next.Options = codexProvider, map[string]string{"model": "big-20270101", "effort": effort}
		started, stored := f.answeredWith(next)
		for _, options := range []OptionMap{started, stored} {
			assert.Equal(t, "big-20270101", options[agent.OptionIDModel])
			assert.Equal(t, effort, options[agent.OptionIDEffort])
		}
	}
}
