package rolefile

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

func TestRoles_ReadWriteReadRoundTrip(t *testing.T) {
	t.Parallel()
	const input = `roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
      Cite file and line numbers.
    agents:
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart
        options:
          service_tier: fast
          thinking: on
        workers:
          - "gpu-*"
        systems:
          - linux
      - provider: claude
        model: opus
        effort: high
        permission_mode: plan
  - name: Notes
    instructions: Summarize the diff.
`
	got, err := ReadRoles([]byte(input))
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "Reviewer", got[0].GetName())
	assert.Equal(t, "A second opinion on a plan or a large diff.", got[0].GetWhenToUse())
	assert.Equal(t, "Report only defects that you can prove in the code.\nCite file and line numbers.", got[0].GetInstructions())
	require.Len(t, got[0].GetAgents(), 2)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, got[0].GetAgents()[0].GetProvider())
	assert.Equal(t, "gpt-6.2", got[0].GetAgents()[0].GetModel())
	assert.Equal(t, "xhigh", got[0].GetAgents()[0].GetEffort())
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, got[0].GetAgents()[0].GetPermissionPreset())
	assert.Equal(t, "on", got[0].GetAgents()[0].GetOptions()["thinking"], "unquoted on stays the text 'on'")
	assert.Equal(t, "fast", got[0].GetAgents()[0].GetOptions()["service_tier"])
	assert.Equal(t, []string{"gpu-*"}, got[0].GetAgents()[0].GetWorkers())
	assert.Equal(t, []string{"linux"}, got[0].GetAgents()[0].GetSystems())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, got[0].GetAgents()[1].GetProvider())
	assert.Equal(t, "plan", got[0].GetAgents()[1].GetPermissionMode())
	assert.Equal(t, "Notes", got[1].GetName())
	assert.Equal(t, "Summarize the diff.", got[1].GetInstructions())
	assert.Empty(t, got[1].GetAgents())
}

func TestAgents_ReadWriteReadRoundTrip(t *testing.T) {
	t.Parallel()
	agents := []*leapmuxv1.RoleAgent{
		{
			Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Model:       "gpt-6.2",
			Effort:      "xhigh",
			Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART},
			Options:     map[string]string{"service_tier": "fast"},
			Workers:     []string{"gpu-*"},
			Systems:     []string{"linux"},
		},
		{
			Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Model:       "opus",
			Effort:      "high",
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "plan"},
		},
	}

	written, err := WriteAgents(agents)
	require.NoError(t, err)
	got, err := ReadAgents(written)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for i := range agents {
		assert.True(t, proto.Equal(agents[i], got[i]), "agent[%d]:\nwant: %v\ngot:  %v", i, agents[i], got[i])
	}

	emptyYAML, err := WriteAgents(nil)
	require.NoError(t, err)
	assert.Equal(t, "[]\n", string(emptyYAML))
	emptyGot, err := ReadAgents(emptyYAML)
	require.NoError(t, err)
	assert.Empty(t, emptyGot)
}

func TestReadRoles_EmptyAndMissingRoles(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", " \n", "# comment only\n"} {
		_, err := ReadRoles([]byte(raw))
		assert.ErrorIs(t, err, yamlfile.ErrEmpty, "%q", raw)
	}
	_, err := ReadRoles([]byte("{}\n"))
	fault, ok := errors.AsType[*yamlfile.Error](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, 1, fault.Line)
	assert.Contains(t, fault.Error(), `"roles"`)

	roles, err := ReadRoles([]byte("roles: []\n"))
	require.NoError(t, err)
	assert.Empty(t, roles)
}

func TestReadRoles_FaultsReportLine(t *testing.T) {
	t.Parallel()

	tooManyAgents := "roles:\n  - name: Big\n    agents:\n"
	for range contracts.MemoryLimitsRoleAgentsMax + 1 {
		tooManyAgents += "      - provider: codex\n"
	}
	tooManyWorkers := "roles:\n  - name: Wide\n    agents:\n      - provider: codex\n        workers:\n"
	for i := range contracts.MemoryLimitsRoleLimitsMax + 1 {
		tooManyWorkers += fmt.Sprintf("          - box-%d\n", i)
	}

	for name, tc := range map[string]struct {
		file string
		line int
		want string
	}{
		"unknown key": {
			"roles:\n  - name: Reviewer\n    modle: gpt-6\n",
			3, `has no key "modle"`,
		},
		"duplicate role name": {
			"roles:\n  - name: Reviewer\n  - name: reviewer\n",
			3, `already has the name "reviewer"`,
		},
		"unknown program": {
			"roles:\n  - name: Reviewer\n    agents:\n      - provider: clippy\n",
			4, `unknown provider "clippy"`,
		},
		"systems as scalar instead of list": {
			"roles:\n  - name: Reviewer\n    agents:\n      - provider: codex\n        systems: linux\n",
			5, "systems must be a list",
		},
		"unknown system": {
			"roles:\n  - name: Reviewer\n    agents:\n      - provider: codex\n        systems: [solaris]\n",
			5, `unknown system "solaris"`,
		},
		"name over limit": {
			"roles:\n  - name: " + strings.Repeat("a", contracts.MemoryLimitsRoleNameMaxBytes+1) + "\n",
			2, fmt.Sprintf("at most %d bytes", contracts.MemoryLimitsRoleNameMaxBytes),
		},
		"when over limit": {
			"roles:\n  - name: R\n    when: " + strings.Repeat("w", contracts.MemoryLimitsRoleWhenToUseMaxBytes+1) + "\n",
			3, fmt.Sprintf("at most %d bytes", contracts.MemoryLimitsRoleWhenToUseMaxBytes),
		},
		"instructions over limit": {
			"roles:\n  - name: R\n    instructions: " + strings.Repeat("x", contracts.MemoryLimitsInstructionsMaxBytes+1) + "\n",
			3, fmt.Sprintf("at most %d bytes", contracts.MemoryLimitsInstructionsMaxBytes),
		},
		"too many agents": {
			tooManyAgents,
			4 + contracts.MemoryLimitsRoleAgentsMax, fmt.Sprintf("at most %d agents", contracts.MemoryLimitsRoleAgentsMax),
		},
		"too many workers": {
			tooManyWorkers,
			6 + contracts.MemoryLimitsRoleLimitsMax, fmt.Sprintf("at most %d machines", contracts.MemoryLimitsRoleLimitsMax),
		},
		"two agents with one missing provider": {
			"roles:\n  - name: R\n    agents:\n      - provider: codex\n      - model: opus\n",
			5, "choose a provider",
		},
		"permission mode without provider": {
			"roles:\n  - name: R\n    agents:\n      - permission_mode: plan\n",
			4, "permission_mode belongs to a provider",
		},
		"options without provider": {
			"roles:\n  - name: R\n    agents:\n      - options:\n          tier: fast\n",
			5, "options belong to a provider",
		},
		"model inside options": {
			"roles:\n  - name: R\n    agents:\n      - provider: codex\n        options:\n          model: gpt-6\n",
			6, "set model in its own field",
		},
		"both permissions and permission_mode": {
			"roles:\n  - name: R\n    agents:\n      - provider: codex\n        permissions: smart\n        permission_mode: plan\n",
			6, "not both",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ReadRoles([]byte(tc.file))
			fault, ok := errors.AsType[*yamlfile.Error](err)
			require.True(t, ok, "expected *yamlfile.Error, got %T: %v", err, err)
			assert.Equal(t, tc.line, fault.Line, fault.Error())
			assert.Contains(t, fault.Error(), tc.want)
		})
	}
}

func TestReadAgents_Faults(t *testing.T) {
	t.Parallel()
	_, err := ReadAgents([]byte(""))
	assert.ErrorIs(t, err, yamlfile.ErrEmpty)

	for name, tc := range map[string]struct {
		file string
		line int
		want string
	}{
		"not a list":         {"provider: codex\n", 1, "must be a list"},
		"unknown key":        {"- provider: codex\n  modle: gpt-6\n", 2, `has no key "modle"`},
		"missing provider":   {"- provider: codex\n- model: opus\n", 2, "choose a provider"},
		"systems not a list": {"- provider: codex\n  systems: linux\n", 2, "systems must be a list"},
		"secret in model":    {"- provider: codex\n  model: ghp_123456789012345678901234567890123456\n", 2, "github token"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ReadAgents([]byte(tc.file))
			fault, ok := errors.AsType[*yamlfile.Error](err)
			require.True(t, ok, "expected *yamlfile.Error, got %T: %v", err, err)
			assert.Equal(t, tc.line, fault.Line, fault.Error())
			assert.Contains(t, strings.ToLower(fault.Error()), strings.ToLower(tc.want))
		})
	}
}
