package copilot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopilotCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, copilotProvider{})
}

func TestCopilotCommandsParsingAndDisappearedCommandRule(t *testing.T) {
	t.Parallel()

	entries := parseCopilotCommandsList(json.RawMessage(`{
		"commands": [
			{"name": "status", "description": "Show status", "allowDuringAgentExecution": true},
			{"name": "review", "description": "Review code", "allowDuringAgentExecution": false}
		]
	}`))
	require.Len(t, entries, 2)
	assert.True(t, entries[0].Steerable)
	assert.False(t, entries[1].Steerable)

	sink := &agenttest.Sink{}
	a := &Agent{
		sink: agent.NewProviderServices(sink),
	}
	invocable := map[string]agent.CommandEntry{
		"status": entries[0],
		"review": entries[1],
	}
	a.replaceLiveCommands(entries, invocable)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 2)
	assert.Len(t, sink.CommandUpdates(), 1)

	// Non-steerable live command refuses steering.
	handled, _, err := a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/review src"}, true, 0)
	assert.True(t, handled)
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)

	// Disappeared command fails cleanly under Option A instead of falling through as plain text.
	a.replaceLiveCommands([]agent.CommandEntry{entries[0]}, map[string]agent.CommandEntry{"status": entries[0]})
	handled, _, err = a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/review src"}, false, 1)
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer available")

	// Unrecognized prose/path passes through as plain text.
	handled, _, err = a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/etc/hosts"}, false, 1)
	assert.False(t, handled)
	assert.NoError(t, err)
}

func TestCopilotCommandInvokeDeliveryUncertainKeepsTurnActive(t *testing.T) {
	t.Parallel()

	h := newCopilotRuntimeHarness(t, map[string]string{
		"session.commands.list":   `{"commands":[{"name":"status","description":"Show status","allowDuringAgentExecution":true}]}`,
		"session.skills.list":     `{"skills":[]}`,
		"skills.discover":         `{"skills":[]}`,
		"session.commands.invoke": copilotRuntimeResponseLost,
	}, nil)

	_, err := h.agent.SendInput(agent.Input{Text: "/status"})
	require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.True(t, h.agent.nativeTurnActive(), "uncertain delivery must keep active turn state until reconciled")
	require.NotEmpty(t, h.sink.TurnActiveCalls)
	assert.True(t, h.sink.TurnActiveCalls[len(h.sink.TurnActiveCalls)-1], "uncertain delivery must not publish idle")
}

func TestCopilotSendAndSteerCommandWireRouting(t *testing.T) {
	t.Parallel()

	t.Run("lazy loads catalog, invokes synchronously on SendInput, clears active, and routes SteerInput preserving turn", func(t *testing.T) {
		t.Parallel()
		answers := map[string]string{
			"session.commands.list": `{"commands":[
				{"name":"status","description":"Show status","allowDuringAgentExecution":true},
				{"name":"deploy","description":"Deploy app","allowDuringAgentExecution":false}
			]}`,
			"session.skills.list":     `{"skills":[]}`,
			"skills.discover":         `{"skills":[]}`,
			"session.commands.invoke": `{"startsTurn":false}`,
			"session.send":            `{"messageId":"msg-plain"}`,
		}
		h := newCopilotRuntimeHarness(t, answers, nil)

		// Initially unready: SendInput awaits one-time catalog load before routing.
		_, readyBefore, _ := h.agent.LiveCommands(context.Background())
		assert.False(t, readyBefore)

		delivery, err := h.agent.SendInput(agent.Input{Text: "/status verbose"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputCompleted, delivery.Disposition)
		assert.False(t, h.agent.nativeTurnActive(), "synchronous idle-to-active command must clear active state")
		assert.Equal(t, []string{
			"session.commands.list",
			"session.skills.list",
			"skills.discover",
			"session.commands.invoke",
		}, h.methods())
		params := h.lastParams(t)
		assert.Equal(t, "status", params["command"])
		assert.Equal(t, "verbose", params["arguments"])
		require.Len(t, h.sink.CommandUpdates(), 1)

		// Unrecognized path passes through to session.send as plain text.
		plainDelivery, err := h.agent.SendInput(agent.Input{Text: "/etc/hosts"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputStartedTurn, plainDelivery.Disposition)
		assert.Equal(t, "msg-plain", plainDelivery.Receipt.InputID)
		assert.True(t, h.agent.nativeTurnActive(), "plain send starts an active turn")

		// During the active turn, allowDuringAgentExecution command routes via session.commands.invoke,
		// preserves active turn state, and returns InputCompleted.
		turnCallsBefore := len(h.sink.TurnActiveCalls)
		steerDelivery, err := h.agent.SteerInput(agent.SteerRequest{Content: "/status now", InputID: "in-1", AttemptID: "att-1"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputCompleted, steerDelivery.Disposition)
		assert.True(t, h.agent.nativeTurnActive(), "steered command must leave active turn untouched")
		assert.Len(t, h.sink.TurnActiveCalls, turnCallsBefore, "steered command must not publish idle")
		assert.Equal(t, "session.commands.invoke", h.methods()[len(h.methods())-1])

		// Non-steerable command during active turn is rejected while keeping turn active.
		_, err = h.agent.SteerInput(agent.SteerRequest{Content: "/deploy prod", InputID: "in-2", AttemptID: "att-2"})
		assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)
		assert.True(t, h.agent.nativeTurnActive())
	})

	t.Run("RPC error on session.commands.invoke fails SendInput and clears active state", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.commands.list":   `{"commands":[{"name":"status","description":"Show status","allowDuringAgentExecution":true}]}`,
			"session.skills.list":     `{"skills":[]}`,
			"skills.discover":         `{"skills":[]}`,
			"session.commands.invoke": `{"error":{"code":-32602,"message":"command failed"}}`,
		}, nil)

		_, err := h.agent.SendInput(agent.Input{Text: "/status"})
		require.Error(t, err)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.ErrorContains(t, err, "command failed")
		assert.False(t, h.agent.nativeTurnActive(), "JSON-RPC error must clear optimistic active state")
	})

	t.Run("a command that starts a turn keeps the turn active", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.commands.list":   `{"commands":[{"name":"deploy","description":"Deploy","allowDuringAgentExecution":false}]}`,
			"session.skills.list":     `{"skills":[]}`,
			"skills.discover":         `{"skills":[]}`,
			"session.commands.invoke": `{"startsTurn":true,"messageId":"msg-deploy"}`,
		}, nil)

		delivery, err := h.agent.SendInput(agent.Input{Text: "/deploy prod"})
		require.NoError(t, err)
		assert.Equal(t, agent.InputStartedTurn, delivery.Disposition)
		assert.Equal(t, "msg-deploy", delivery.Receipt.InputID)
		assert.True(t, h.agent.nativeTurnActive())
	})
}

func TestCopilotRefreshNativeCommandsMethodNotFoundTolerance(t *testing.T) {
	t.Parallel()

	t.Run("all opportunistic probes returning MethodNotFound leaves catalog unready and prevents re-probing", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.commands.list": `{"error":{"code":-32601,"message":"Method not found"}}`,
			"session.skills.list":   `{"error":{"code":-32601,"message":"Method not found"}}`,
			"skills.discover":       `{"error":{"code":-32601,"message":"Method not found"}}`,
		}, nil)

		h.agent.refreshNativeCommands()
		live, ready, _ := h.agent.LiveCommands(context.Background())
		assert.False(t, ready)
		assert.Empty(t, live)
		assert.Empty(t, h.sink.CommandUpdates())
		assert.Equal(t, []string{
			"session.commands.list",
			"session.skills.list",
			"skills.discover",
		}, h.methods())

		// ensureCommandsLoaded must not re-probe after the failed attempt.
		h.agent.ensureCommandsLoaded()
		assert.Len(t, h.methods(), 3)
	})

	t.Run("partial probe support still captures skills and fires NotifyCommandsChanged", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, map[string]string{
			"session.commands.list": `{"error":{"code":-32601,"message":"Method not found"}}`,
			"session.skills.list":   `{"skills":[{"name":"lint","description":"Lint code","path":"/repo/.github/skills/lint/SKILL.md","source":"project"}]}`,
			"skills.discover":       `{"error":{"code":-32601,"message":"Method not found"}}`,
		}, nil)

		h.agent.refreshNativeCommands()
		live, ready, rev := h.agent.LiveCommands(context.Background())
		require.True(t, ready)
		assert.Equal(t, uint64(1), rev)
		require.Len(t, live, 1)
		assert.Equal(t, "lint", live[0].Name)
		require.Len(t, h.sink.CommandUpdates(), 1)
	})
}

func TestCopilotCommandAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{`{}`, `{"startsTurn":"true"}`, `{"startsTurn":true}`, `{"startsTurn":true,"messageId":"msg"}`} {
		t.Run(reply, func(t *testing.T) {
			t.Parallel()
			h := newCopilotRuntimeHarness(t, map[string]string{
				"session.commands.list":   `{"commands":[{"name":"deploy"}]}`,
				"session.skills.list":     `{"skills":[]}`,
				"skills.discover":         `{"skills":[]}`,
				"session.commands.invoke": reply,
			}, nil)
			delivery, err := h.agent.SendInput(agent.Input{Text: "/deploy"})
			if reply == `{"startsTurn":true,"messageId":"msg"}` {
				require.NoError(t, err)
				assert.Equal(t, "msg", delivery.Receipt.TurnID)
				assert.Len(t, h.agent.replyCaptures, 1)
			} else {
				assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
				assert.Empty(t, h.agent.replyCaptures)
			}
			assert.True(t, h.agent.nativeTurnActive())
		})
	}
}

func TestCopilotCommandOwners(t *testing.T) {
	t.Parallel()
	h := newCopilotRuntimeHarness(t, map[string]string{
		"session.commands.list": `{"commands":[{"name":"one","aliases":["/two","shared"],"allowDuringAgentExecution":true},{"name":"two","aliases":["shared"]}]}`,
		"session.skills.list":   `{"skills":[{"name":"one"}]}`,
		"skills.discover":       `{"skills":[]}`,
	}, nil)
	h.agent.refreshNativeCommands()
	entries, _, _ := h.agent.LiveCommands(t.Context())
	assert.Len(t, entries, 2)
	assert.Equal(t, []string{"shared"}, entries[0].Aliases)
	assert.Equal(t, "one", h.agent.invokeCommands["shared"].Name)
	assert.Equal(t, "two", h.agent.invokeCommands["two"].Name)
}
