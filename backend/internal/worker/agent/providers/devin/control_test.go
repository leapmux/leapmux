package devin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestDevinControlRequestsKeepNumericAndStringIdentitiesSeparate(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	// The shared frames state a session of their own. An agent that has no session yet reads every session as its own.
	p.agent.SetSessionIDForTest("")
	agenttest.AssertControlIdentitiesStaySeparate(t, p.sink, p.agent.HandleOutput, contracts.MCPElicitationMethodACP)
	agenttest.AssertPublishedControlKeys(t, devinProvider{}, p.sink)
}

func TestDevinPublishesEachPromptWithTheSpanOfItsCall(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		payload []byte
		span    string
	}{
		"permission": {permissionRequest(t, "p", "call_1", nil, "allow_once", "reject_once"), "call_1"},
		"question":   {questionRequest(t, true), "call_1"},
		"MCP form":   {[]byte(mcpForm), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			prompt := p.prompt("hello")
			p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
			p.agent.HandleOutput(tc.payload)
			require.Equal(t, 1, p.sink.PublishedControlCount())
			assert.JSONEq(t, string(tc.payload), string(p.sink.LastPublishedControl().Payload))
			assert.Equal(t, tc.span, p.sink.LastPublishedControl().SpanID)
			p.finish(prompt, "end_turn")
		})
	}
}

// A cancel ends each open request itself. An answer ahead of the cancel would let the model start one more call.
func TestDevinInterruptCancelsBeforeItWithdrawsAPermission(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
	p.agent.HandleOutput(permissionRequest(t, "p", "call_1", nil, "allow_once", "reject_once"))
	require.Equal(t, 1, p.sink.PublishedControlCount())

	require.NoError(t, p.agent.Interrupt(agent.StopContext{}))

	assert.Equal(t, devinTestSession, p.await(acp.MethodSessionCancel).Params["sessionId"])
	p.finish(prompt, "cancelled")
	assert.NotEmpty(t, p.sink.CanceledControls())
}

func TestDevinControlRequestSpanID(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "call_1", devinControlRequestSpanID(providerkit.ParseLine(questionRequest(t, true))))
	assert.Empty(t, devinControlRequestSpanID(providerkit.ParseLine([]byte(mcpForm))))
	assert.Empty(t, devinControlRequestSpanID(providerkit.ParseLine(permissionRequest(t, 1, "call_1", nil, "allow_once"))), "the base reads a permission")
}

// The Bypass preset answers the permission of a call. A plan is a decision of the user in every mode.
func TestDevinBypassPresetNeverApprovesAPlan(t *testing.T) {
	t.Parallel()
	assert.True(t, devinPermissionAllowsBypass(providerkit.ParseLine(permissionRequest(t, 1, "call_1", nil, "allow_once", "reject_once"))))
	assert.False(t, devinPermissionAllowsBypass(providerkit.ParseLine(planRequest(t))))
}
