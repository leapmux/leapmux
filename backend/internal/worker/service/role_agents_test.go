package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestPickRoleAgent(t *testing.T) {
	t.Parallel()
	const (
		unspecified = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
		claude      = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		codex       = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		grok        = leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	)
	here := roleWorker{name: "mac-mini", system: "macos", installed: []leapmuxv1.AgentProvider{claude, codex}, complete: true}

	t.Run("empty list and agent without a program fit each program", func(t *testing.T) {
		t.Parallel()
		picked, err := pickRoleAgent(&leapmuxv1.MemoryRole{Name: "Empty"}, codex, here)
		require.NoError(t, err)
		assert.Nil(t, picked)

		anyAgent := &leapmuxv1.RoleAgent{Effort: "high"}
		role := &leapmuxv1.MemoryRole{Name: "Any", Agents: []*leapmuxv1.RoleAgent{anyAgent}}
		for _, p := range []leapmuxv1.AgentProvider{unspecified, claude, codex, grok} {
			got, err := pickRoleAgent(role, p, here)
			require.NoError(t, err)
			assert.Same(t, anyAgent, got)
		}
	})

	t.Run("two agents with one program take the first one", func(t *testing.T) {
		t.Parallel()
		first := &leapmuxv1.RoleAgent{Provider: codex, Model: "gpt-first"}
		second := &leapmuxv1.RoleAgent{Provider: codex, Model: "gpt-second"}
		role := &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: []*leapmuxv1.RoleAgent{first, second}}
		got, err := pickRoleAgent(role, codex, here)
		require.NoError(t, err)
		assert.Same(t, first, got)
	})

	t.Run("missing program or other machine falls through to second, and refuses when alone", func(t *testing.T) {
		t.Parallel()
		missing := &leapmuxv1.RoleAgent{Provider: grok}
		otherMachine := &leapmuxv1.RoleAgent{Provider: codex, Workers: []string{"gpu-*"}}
		fallback := &leapmuxv1.RoleAgent{Provider: claude, Model: "opus"}

		got, err := pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{missing, fallback}}, unspecified, here)
		require.NoError(t, err)
		assert.Same(t, fallback, got)

		got, err = pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{otherMachine, fallback}}, unspecified, here)
		require.NoError(t, err)
		assert.Same(t, fallback, got)

		_, err = pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{missing}}, unspecified, here)
		var refusal *memory.Refusal
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, codes.NotFound, refusal.Code)
		assert.Contains(t, refusal.Text, "Grok Build")

		_, err = pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{otherMachine}}, unspecified, here)
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, codes.FailedPrecondition, refusal.Code)
		assert.Contains(t, refusal.Text, "Codex")
		assert.Contains(t, refusal.Text, "mac-mini")

		_, err = pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{missing, otherMachine}}, unspecified, here)
		require.ErrorAs(t, err, &refusal)
		assert.Contains(t, refusal.Text, "Grok Build")
		assert.Contains(t, refusal.Text, "Codex")
		assert.Contains(t, refusal.Text, "mac-mini")
	})

	t.Run("incomplete provider list counts every program as present", func(t *testing.T) {
		t.Parallel()
		incomplete := roleWorker{name: "mac-mini", system: "macos", installed: nil, complete: false}
		grokAgent := &leapmuxv1.RoleAgent{Provider: grok}
		got, err := pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{grokAgent}}, unspecified, incomplete)
		require.NoError(t, err)
		assert.Same(t, grokAgent, got)
	})

	t.Run("stated program absent from role gives no agent and no refusal", func(t *testing.T) {
		t.Parallel()
		role := &leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{{Provider: codex}}}
		got, err := pickRoleAgent(role, claude, here)
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("stated program whose only agent is missing or disallowed is refused", func(t *testing.T) {
		t.Parallel()
		_, err := pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{{Provider: grok}, {Provider: claude}}}, grok, here)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Grok Build")

		_, err = pickRoleAgent(&leapmuxv1.MemoryRole{Name: "R", Agents: []*leapmuxv1.RoleAgent{{Provider: codex, Systems: []string{"linux"}}, {Provider: claude}}}, codex, here)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Codex")
	})
}

func TestRoleAgent_AllowedHere(t *testing.T) {
	t.Parallel()
	here := func(name, system string) roleWorker { return roleWorker{name: name, system: system} }

	for name, tc := range map[string]struct {
		agent *leapmuxv1.RoleAgent
		here  roleWorker
		want  bool
	}{
		"exact machine":           {&leapmuxv1.RoleAgent{Workers: []string{"gpu-1"}}, here("gpu-1", "linux"), true},
		"wildcard star":           {&leapmuxv1.RoleAgent{Workers: []string{"gpu-*"}}, here("gpu-1", "linux"), true},
		"wildcard question":       {&leapmuxv1.RoleAgent{Workers: []string{"gpu-?"}}, here("gpu-1", "linux"), true},
		"prefix without star":     {&leapmuxv1.RoleAgent{Workers: []string{"gpu"}}, here("gpu-1", "linux"), false},
		"case sensitive":          {&leapmuxv1.RoleAgent{Workers: []string{"GPU-1"}}, here("gpu-1", "linux"), false},
		"brackets literal":        {&leapmuxv1.RoleAgent{Workers: []string{"mac [work]"}}, here("mac [work]", "macos"), true},
		"brackets do not match c": {&leapmuxv1.RoleAgent{Workers: []string{"mac [work]"}}, here("mac w", "macos"), false},
		"slash literal":           {&leapmuxv1.RoleAgent{Workers: []string{"a/b"}}, here("a/b", "linux"), true},
		"backslash literal":       {&leapmuxv1.RoleAgent{Workers: []string{`a\b`}}, here(`a\b`, "windows"), true},
		"star matches anything":   {&leapmuxv1.RoleAgent{Workers: []string{"*"}}, here("anything", "macos"), true},
		"macos allowed":           {&leapmuxv1.RoleAgent{Systems: []string{"macos"}}, here("m", "macos"), true},
		"macos rejected on linux": {&leapmuxv1.RoleAgent{Systems: []string{"macos"}}, here("m", "linux"), false},
		"linux allowed":           {&leapmuxv1.RoleAgent{Systems: []string{"linux"}}, here("m", "linux"), true},
		"windows allowed":         {&leapmuxv1.RoleAgent{Systems: []string{"windows"}}, here("m", "windows"), true},
		"both limits match":       {&leapmuxv1.RoleAgent{Workers: []string{"gpu-*"}, Systems: []string{"linux"}}, here("gpu-2", "linux"), true},
		"worker ok system fails":  {&leapmuxv1.RoleAgent{Workers: []string{"gpu-*"}, Systems: []string{"linux"}}, here("gpu-2", "macos"), false},
		"system ok worker fails":  {&leapmuxv1.RoleAgent{Workers: []string{"gpu-*"}, Systems: []string{"linux"}}, here("mac-1", "linux"), false},
		"no limits allows any":    {&leapmuxv1.RoleAgent{}, here("mac-1", "macos"), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, allowedHere(tc.agent, tc.here))
		})
	}
}

func TestRole_OnlyWorker(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agents []*leapmuxv1.RoleAgent
		want   string
	}{
		"one agent with one name":          {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-1"}}}, "gpu-1"},
		"two agents with the same name":    {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-1"}}, {Workers: []string{"gpu-1"}}}, "gpu-1"},
		"two different names":              {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-1"}}, {Workers: []string{"gpu-2"}}}, ""},
		"agent without limit beside limit": {[]*leapmuxv1.RoleAgent{{}, {Workers: []string{"gpu-1"}}}, ""},
		"two names in one agent":           {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-1", "gpu-2"}}}, ""},
		"name with star":                   {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-*"}}}, ""},
		"name with question mark":          {[]*leapmuxv1.RoleAgent{{Workers: []string{"gpu-?"}}}, ""},
		"empty list":                       {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, onlyWorker(&leapmuxv1.MemoryRole{Agents: tc.agents}))
		})
	}
}

// The lookup of the installed programs starts a shell, which takes seconds on a slow computer. So a role asks for it only
// when one of its agents names a program.
func TestChoicesOfRole_LooksForProgramsOnlyWhenTheRoleNamesOne(t *testing.T) {
	t.Parallel()
	const claude = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	svc, _, _ := setupTestService(t)
	for name, tc := range map[string]struct {
		agents   []*leapmuxv1.RoleAgent
		selected *leapmuxv1.RoleAgent
		looks    int
		model    string
	}{
		"no agent":                           {},
		"an agent without a program":         {agents: []*leapmuxv1.RoleAgent{{Model: "opus"}}, model: "opus"},
		"an agent with a program":            {agents: []*leapmuxv1.RoleAgent{{Provider: claude, Model: "opus"}}, looks: 1, model: "opus"},
		"the second agent has a program":     {agents: []*leapmuxv1.RoleAgent{{Model: "opus"}, {Provider: claude, Model: "sonnet"}}, looks: 1, model: "opus"},
		"a selected agent without a program": {selected: &leapmuxv1.RoleAgent{Model: "opus"}, model: "opus"},
		"a selected agent with a program":    {selected: &leapmuxv1.RoleAgent{Provider: claude, Model: "opus"}, looks: 1, model: "opus"},
	} {
		t.Run(name, func(t *testing.T) {
			looks := 0
			here := func() roleWorker {
				looks++
				return roleWorker{installed: []leapmuxv1.AgentProvider{claude}, complete: true}
			}
			choices, err := svc.choicesOfRole(t.Context(), &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: tc.agents},
				&leapmuxv1.AgentLaunch{AgentProvider: claude}, tc.selected, false, claude, here)
			require.NoError(t, err)
			assert.Equal(t, tc.looks, looks)
			assert.Equal(t, tc.model, choices.options[agent.OptionIDModel])
		})
	}
}
