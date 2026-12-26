package acp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestBypassCannotApproveARequestFromARetiredSession(t *testing.T) {
	a, sink, requests := newRetiringTestAgent(t)
	_, err := a.ClearContext("")
	require.NoError(t, err)
	checks := 0
	a.hooks.WithBypassPermission = func(claim func()) { checks++; claim() }
	a.hooks.PermissionAllowsBypass = func(*providerkit.ParsedLine) bool { return true }
	frame := []byte(`{"jsonrpc":"2.0","id":73,"method":"session/request_permission","params":{"sessionId":"session-1","options":[{"optionId":"allow","kind":"allow_once"}]}}`)
	a.PublishSessionControlRequest(providerkit.ParseLine(frame), acpPermissionCancelAnswer())
	syncTestPeer(t, a)
	assert.Zero(t, checks, "session ownership precedes every standing-policy check")
	assert.Empty(t, sink.PublishedControls())
	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, agenttest.JSONRPCResultsByID(t, rawLinesOf(requests()))["73"])
}

func TestPermissionApprovalAnswerRequiresOneUnambiguousOfferedOption(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`not JSON`, `null`, `{}`, `{"options":null}`, `{"options":"allow"}`,
		`{"options":[{"optionId":"yes","kind":"allow_always"}]}`,
		`{"options":[{"optionId":"","kind":"allow_once"}]}`,
		`{"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"yes","kind":"reject_once"}]}`,
		`{"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"other","kind":"allow_once"}]}`,
	} {
		assert.Nil(t, permissionApprovalAnswer(json.RawMessage(raw)), raw)
	}
	answer := permissionApprovalAnswer(json.RawMessage(`{"options":[{"optionId":"no","kind":"reject_once"},{"optionId":"native:once","kind":"allow_once"}]}`))
	encoded, err := json.Marshal(answer)
	require.NoError(t, err)
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"native:once"}}`, string(encoded))
}

func TestWithOptionValueClaimsUnderTheSettingsLock(t *testing.T) {
	t.Parallel()
	b, _ := newACPTurnBase(t, &agenttest.Stdin{})
	b.permissionMode = "test-bypass"
	b.options.values = map[string]string{"approval": "test-bypass"}
	count := 0
	claim := func() {
		count++
		unlocked := b.Mu.TryLock()
		if unlocked {
			b.Mu.Unlock()
		}
		assert.False(t, unlocked, "a settings change cannot pass the authorization check before the claim")
	}
	b.WithOptionValue(agent.OptionIDPermissionMode, "test-bypass", claim)
	b.WithOptionValue("approval", "test-bypass", claim)
	b.WithOptionValue("approval", "", claim)
	b.WithOptionValue("missing", "test-bypass", claim)
	b.WithOptionValue(agent.OptionIDPermissionMode, "ask", claim)
	assert.Equal(t, 2, count)
}

func TestWithPresetOptionsClaimsOnlyWhileEveryOptionHolds(t *testing.T) {
	t.Parallel()
	b, _ := newACPTurnBase(t, &agenttest.Stdin{})
	b.permissionMode = "yolo"
	b.options.values = map[string]string{"approval": "always", "sandbox": "on"}
	// A deferred write is the value that takes effect, so it wins over the reported one.
	b.options.deferredWrites = map[string]string{"sandbox": "off"}
	count := 0
	claim := func() {
		count++
		unlocked := b.Mu.TryLock()
		if unlocked {
			b.Mu.Unlock()
		}
		assert.False(t, unlocked, "a settings change cannot pass the authorization check before the claim")
	}

	b.WithPresetOptions(map[string]string{agent.OptionIDPermissionMode: "yolo", "approval": "always", "sandbox": "off"}, claim)
	assert.Equal(t, 1, count, "every option holds its preset value")

	for name, preset := range map[string]map[string]string{
		"one option differs":        {agent.OptionIDPermissionMode: "yolo", "approval": "ask"},
		"the reported value lost":   {"sandbox": "on"},
		"an option that is absent":  {"missing": "yes"},
		"an empty preset value":     {"approval": ""},
		"an empty preset":           {},
		"no preset":                 nil,
		"the permission mode moved": {agent.OptionIDPermissionMode: "ask"},
	} {
		b.WithPresetOptions(preset, claim)
		assert.Equalf(t, 1, count, "%s claims nothing", name)
	}
}

func TestBypassPresetHookReadsTheBypassPreset(t *testing.T) {
	t.Parallel()
	b, _ := newACPTurnBase(t, &agenttest.Stdin{})
	b.permissionMode = "yolo"
	presets := agent.PermissionPresets{
		agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: "auto"},
		agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: "yolo"},
	}
	count := 0
	b.BypassPresetHook(presets)(func() { count++ })
	assert.Equal(t, 1, count, "the Bypass preset holds")

	b.permissionMode = "auto"
	b.BypassPresetHook(presets)(func() { count++ })
	assert.Equal(t, 1, count, "the Smart preset is not Bypass")

	b.BypassPresetHook(agent.PermissionPresets{agent.PermissionPresetSmart: {agent.OptionIDPermissionMode: "auto"}})(func() { count++ })
	assert.Equal(t, 1, count, "a provider without a Bypass preset grants no standing approval")
}

func newACPControlTestBase(t *testing.T) (*Base, *agenttest.ControlSink) {
	t.Helper()
	b, _ := newACPTurnBase(t, &agenttest.Stdin{})
	sink := &agenttest.ControlSink{}
	b.sink = agent.NewProviderServices(sink)
	return b, sink
}

func TestPublishSessionControlRequestPropagatesSpanID(t *testing.T) {
	t.Parallel()

	t.Run("non-bypassed permission uses toolCallId", func(t *testing.T) {
		t.Parallel()
		b, sink := newACPControlTestBase(t)
		frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"session-1","toolCall":{"toolCallId":"acp-call-1"},"options":[{"optionId":"allow","kind":"allow_once"}]}}`)
		b.PublishSessionControlRequest(providerkit.ParseLine(frame), acpPermissionCancelAnswer())
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Equal(t, "acp-call-1", sink.LastPublishedControl().SpanID)
	})

	t.Run("bypass-eligible permission falling back to manual keeps toolCallId", func(t *testing.T) {
		t.Parallel()
		b, sink := newACPControlTestBase(t)
		// WithBypassPermission never invokes claim, so ApproveUnpublishedControlRequest does not queue
		// and PublishSessionControlRequest falls through to PublishControlRequest on the answer != nil branch.
		b.hooks.WithBypassPermission = func(func()) {}
		b.hooks.PermissionAllowsBypass = func(*providerkit.ParsedLine) bool { return true }
		frame := []byte(`{"jsonrpc":"2.0","id":2,"method":"session/request_permission","params":{"sessionId":"session-1","toolCall":{"toolCallId":"acp-call-2"},"options":[{"optionId":"allow","kind":"allow_once"}]}}`)
		b.PublishSessionControlRequest(providerkit.ParseLine(frame), acpPermissionCancelAnswer())
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Equal(t, "acp-call-2", sink.LastPublishedControl().SpanID)
	})

	t.Run("elicitation without hook carries empty SpanID", func(t *testing.T) {
		t.Parallel()
		b, sink := newACPControlTestBase(t)
		frame := []byte(`{"jsonrpc":"2.0","id":3,"method":"elicitation/create","params":{"sessionId":"session-1","message":"Provide token"}}`)
		b.PublishSessionControlRequest(providerkit.ParseLine(frame), providerkit.MCPElicitationCancelAnswer())
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Empty(t, sink.LastPublishedControl().SpanID)
	})

	t.Run("custom method uses Hooks.ControlRequestSpanID", func(t *testing.T) {
		t.Parallel()
		b, sink := newACPControlTestBase(t)
		b.hooks.ControlRequestSpanID = func(line *providerkit.ParsedLine) string {
			if line.Method == "custom/ask" {
				return providerkit.StringField(line.Params, "toolCallId")
			}
			return ""
		}
		frame := []byte(`{"jsonrpc":"2.0","id":4,"method":"custom/ask","params":{"sessionId":"session-1","toolCallId":"custom-span-4"}}`)
		b.PublishSessionControlRequest(providerkit.ParseLine(frame), nil)
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Equal(t, "custom-span-4", sink.LastPublishedControl().SpanID)
	})
}
