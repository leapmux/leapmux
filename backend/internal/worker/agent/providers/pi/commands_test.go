package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPiCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, piProvider{})
}

func TestPiCommandsCatalogRetainsSkillsPromptsExtensionsAndFiltersBridge(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{
		sink:        agent.NewProviderServices(sink),
		steerBridge: &piSteerBridge{Capability: "leapmux-steer-bridge"},
	}

	ok := a.applyPiCommandsPayload(json.RawMessage(`{
		"commands": [
			{"name": "leapmux-steer-bridge", "source": "extension"},
			{"name": "goal", "description": "Manage goal", "source": "extension"},
			{"name": "review", "description": "Review code", "source": "skill", "location": "project", "path": "/repo/.pi/skills/review/SKILL.md"},
			{"name": "summarize", "description": "Summarize diff", "source": "prompt", "location": "user"}
		]
	}`))
	require.True(t, ok)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 3)
	assert.Equal(t, "goal", live[0].Name)
	assert.True(t, (piProvider{}).CanSteerCommand("/goal", live))
	assert.False(t, (piProvider{}).CanSteerCommand("/skill:review", live))
	assert.Equal(t, "/goal ", live[0].LeadingText)
	assert.Equal(t, "review", live[1].Name)
	assert.Equal(t, "/skill:review ", live[1].LeadingText)
	assert.Equal(t, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL, live[1].Kind)
	assert.Equal(t, "summarize", live[2].Name)
	assert.Equal(t, "/summarize ", live[2].LeadingText)
	assert.Equal(t, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT, live[2].Kind)
	assert.True(t, a.isPiExtensionCommand("/goal status"))
	assert.False(t, a.isPiExtensionCommand("/leapmux-steer-bridge"))
	assert.Len(t, sink.CommandUpdates(), 1)

	piDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(piDir, "skills", "deploy"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(piDir, "skills", "deploy", "SKILL.md"), []byte("---\nname: deploy\ndescription: Deploy\n---\n"), 0o644))
	cfg := (piProvider{}).CommandDiscoveryConfig(context.Background(), agent.CommandDiscoveryQuery{
		HomeDir: t.TempDir(),
		Env:     map[string]string{"PI_CODING_AGENT_DIR": piDir},
	})
	discovered, err := skills.DiscoverEntries(context.Background(), skills.ScanConfig{Roots: cfg.Roots})
	require.NoError(t, err)
	require.Len(t, discovered, 1)
	assert.Equal(t, "/skill:deploy ", cfg.LeadingFormat(discovered[0]))
}

func TestPiSendInputLeadingCommandWithMemory(t *testing.T) {
	t.Parallel()

	memory := "<leapmux-memory>fact</leapmux-memory>"

	t.Run("compact matches before JoinMemory", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		defer rig.cleanup()
		rig.responder = func(req piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"summary":"compacted"}`), true, ""
		}

		_, err := rig.agent.SendInput(agent.Input{Text: "/compact keep tests", Memory: memory})
		require.NoError(t, err)

		reqs := rig.requests()
		require.Len(t, reqs, 1)
		assert.Equal(t, CommandCompact, reqs[0].Type)
		assert.Equal(t, "keep tests", reqs[0].Payload["customInstructions"])
	})

	t.Run("extension command matches before JoinMemory and appends memory after command", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		defer rig.cleanup()
		require.True(t, rig.agent.applyPiCommandsPayload(json.RawMessage(`{
			"commands": [{"name": "goal", "description": "Manage goal", "source": "extension"}]
		}`)))
		rig.responder = func(req piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"disposition":"handled"}`), true, ""
		}

		_, err := rig.agent.SendInput(agent.Input{Text: "/goal status", Memory: memory})
		require.NoError(t, err)

		reqs := rig.requests()
		require.Len(t, reqs, 1)
		assert.Equal(t, CommandPrompt, reqs[0].Type)
		msg, _ := reqs[0].Payload["message"].(string)
		assert.True(t, strings.HasPrefix(msg, "/goal status"), "extension command must remain leading, got %q", msg)
		assert.Contains(t, msg, memory, "input.Memory must not be dropped")
		assert.Greater(t, strings.Index(msg, memory), strings.Index(msg, "/goal status"))
	})

	t.Run("non-local skill command appends memory after command without dropping it", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		defer rig.cleanup()
		rig.responder = func(req piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"disposition":"started"}`), true, ""
		}

		_, err := rig.agent.SendInput(agent.Input{Text: "/skill:review src/", Memory: memory})
		require.NoError(t, err)

		require.Eventually(t, func() bool { return len(rig.requests()) == 1 }, time.Second, time.Millisecond)
		reqs := rig.requests()
		require.Len(t, reqs, 1)
		assert.Equal(t, CommandPrompt, reqs[0].Type)
		msg, _ := reqs[0].Payload["message"].(string)
		assert.True(t, strings.HasPrefix(msg, "/skill:review src/"), "skill command must remain leading, got %q", msg)
		assert.Contains(t, msg, memory, "input.Memory must not be dropped")
		assert.Greater(t, strings.Index(msg, memory), strings.Index(msg, "/skill:review src/"))
	})

	t.Run("plain prompt prepends memory normally", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		defer rig.cleanup()
		rig.responder = func(req piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"disposition":"started"}`), true, ""
		}

		_, err := rig.agent.SendInput(agent.Input{Text: "hello world", Memory: memory})
		require.NoError(t, err)

		require.Eventually(t, func() bool { return len(rig.requests()) == 1 }, time.Second, time.Millisecond)
		reqs := rig.requests()
		require.Len(t, reqs, 1)
		msg, _ := reqs[0].Payload["message"].(string)
		assert.True(t, strings.HasPrefix(msg, memory), "plain prompt should prepend memory, got %q", msg)
		assert.Contains(t, msg, "hello world")
	})
}
