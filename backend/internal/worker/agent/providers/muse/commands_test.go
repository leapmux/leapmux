package muse

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMuseCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, museProvider{})
}

func TestMuseSkillPartsAndDisappearedSkillRule(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}

	entries := parseMuseSkillList(json.RawMessage(`{
		"skills": [
			{"name": "review", "description": "Review PR", "path": "/repo/.muse/skills/review/SKILL.md", "scope": "project", "enabled": true},
			{"name": "off", "description": "Disabled", "enabled": false}
		]
	}`))
	require.Len(t, entries, 1)
	a.replaceLiveSkills(entries)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 1)
	assert.Len(t, sink.CommandUpdates(), 1)

	handled, parts, err := a.tryBuildSkillInputParts(agent.Input{Text: "/review pr-42", Memory: "<leapmux-memory>fact</leapmux-memory>"}, false)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, parts, 2)
	assert.Equal(t, "skill", parts[0].Type)
	assert.Equal(t, "review", parts[0].Name)
	assert.Equal(t, "/repo/.muse/skills/review/SKILL.md", parts[0].Path)
	assert.Equal(t, "text", parts[1].Type)
	require.NotNil(t, parts[1].Text)
	assert.Contains(t, *parts[1].Text, "pr-42")
	assert.Contains(t, *parts[1].Text, "leapmux-memory")

	// Rejects attachments with skill part cleanly.
	handled, _, err = a.tryBuildSkillInputParts(agent.Input{
		Text:        "/review",
		Attachments: []*leapmuxv1.Attachment{{Filename: "a.txt", MimeType: "text/plain", Data: []byte("hi")}},
	}, false)
	assert.True(t, handled)
	require.Error(t, err)

	// Disappeared skill fails cleanly under Option A.
	a.replaceLiveSkills(nil)
	handled, _, err = a.tryBuildSkillInputParts(agent.Input{Text: "/review pr-42"}, false)
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer available")
}

func TestMuseSendInputSkillWireRoutingLazyLoadErrorAndPassThrough(t *testing.T) {
	t.Parallel()

	t.Run("awaits one-time skill/list load, routes matched skill, and passes /etc/hosts through as plain text", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)

		var (
			mu          sync.Mutex
			methods     []string
			turnInputs  [][]inputPart
			turnCounter int
		)
		a.SetStdinForTest(&museTestPeer{
			agent: a,
			reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
				mu.Lock()
				methods = append(methods, method)
				mu.Unlock()
				switch method {
				case museMethodSkillList:
					return agenttest.RPCReply{Result: json.RawMessage(`{
						"skills": [
							{"name": "review", "description": "Review PR", "path": "/repo/.muse/skills/review/SKILL.md", "scope": "project", "enabled": true}
						]
					}`)}
				case methodTurnStart:
					var params struct {
						CommandID string      `json:"commandId"`
						Input     []inputPart `json:"input"`
					}
					require.NoError(t, json.Unmarshal(raw, &params))
					mu.Lock()
					turnCounter++
					turnID := "turn-1"
					if turnCounter > 1 {
						turnID = "turn-2"
					}
					turnInputs = append(turnInputs, params.Input)
					mu.Unlock()
					return agenttest.RPCReply{Result: museJSON(t, map[string]any{
						"commandId":   params.CommandID,
						"status":      "accepted",
						"turnId":      turnID,
						"disposition": museDispositionStarted,
					})}
				default:
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
				}
			},
		})

		_, readyBefore, _ := a.LiveCommands(context.Background())
		assert.False(t, readyBefore)

		// First SendInput with /review triggers ensureSkillsLoaded() and routes as native skill item.
		delivery, err := a.SendInput(agent.Input{Text: "/review pr-42", Memory: "<leapmux-memory>fact</leapmux-memory>"})
		require.NoError(t, err)
		assert.Equal(t, "turn-1", delivery.Receipt.TurnID)
		assert.Equal(t, []string{museMethodSkillList, methodTurnStart}, methods)
		require.Len(t, turnInputs, 1)
		require.Len(t, turnInputs[0], 2)
		assert.Equal(t, "skill", turnInputs[0][0].Type)
		assert.Equal(t, "review", turnInputs[0][0].Name)
		assert.Equal(t, "/repo/.muse/skills/review/SKILL.md", turnInputs[0][0].Path)
		assert.Equal(t, "text", turnInputs[0][1].Type)
		require.NotNil(t, turnInputs[0][1].Text)
		assert.Contains(t, *turnInputs[0][1].Text, "pr-42")
		assert.Contains(t, *turnInputs[0][1].Text, "leapmux-memory")
		require.Len(t, sink.CommandUpdates(), 1)

		// Finish turn-1 so we can send a plain-text path.
		a.stateMu.Lock()
		a.sessions["session"].turnID = ""
		a.stateMu.Unlock()

		// Unrecognized /etc/hosts passes through as plain text without re-calling skill/list.
		delivery, err = a.SendInput(agent.Input{Text: "/etc/hosts"})
		require.NoError(t, err)
		assert.Equal(t, "turn-2", delivery.Receipt.TurnID)
		assert.Equal(t, []string{museMethodSkillList, methodTurnStart, methodTurnStart}, methods)
		require.Len(t, turnInputs, 2)
		require.Len(t, turnInputs[1], 1)
		assert.Equal(t, "text", turnInputs[1][0].Type)
		require.NotNil(t, turnInputs[1][0].Text)
		assert.Equal(t, "/etc/hosts", *turnInputs[1][0].Text)
	})

	t.Run("RPC error on turn/start fails SendInput cleanly", func(t *testing.T) {
		t.Parallel()
		a, _ := testAgent(t)
		a.SetStdinForTest(&museTestPeer{
			agent: a,
			reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
				switch method {
				case museMethodSkillList:
					return agenttest.RPCReply{Result: json.RawMessage(`{"skills":[{"name":"review","path":"/repo/SKILL.md","enabled":true}]}`)}
				case methodTurnStart:
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"skill execution failed"}`)}
				default:
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
				}
			},
		})

		_, err := a.SendInput(agent.Input{Text: "/review pr-42"})
		require.Error(t, err)
		assert.ErrorContains(t, err, "skill execution failed")
	})

	t.Run("MethodNotFound on skill/list leaves catalog unready and prevents re-probing", func(t *testing.T) {
		t.Parallel()
		a, sink := testAgent(t)
		var (
			mu             sync.Mutex
			skillListCalls int
		)
		a.SetStdinForTest(&museTestPeer{
			agent: a,
			reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
				if method == museMethodSkillList {
					mu.Lock()
					skillListCalls++
					mu.Unlock()
				}
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
			},
		})

		a.refreshSkillsCatalog()
		live, ready, _ := a.LiveCommands(context.Background())
		assert.False(t, ready)
		assert.Empty(t, live)
		assert.Empty(t, sink.CommandUpdates())

		// ensureSkillsLoaded must not re-issue skill/list after the failed attempt.
		a.ensureSkillsLoaded()
		mu.Lock()
		calls := skillListCalls
		mu.Unlock()
		assert.Equal(t, 1, calls)
	})
}

func TestMuseCatalogRecoversAndRejectsSkillSteer(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	replies := []agenttest.RPCReply{
		{Error: json.RawMessage(`{"code":-32000,"message":"busy"}`)},
		{Result: json.RawMessage(`{"skills":[{"name":"team/review"}]}`)},
		{Result: json.RawMessage(`{"skills":{}}`)},
	}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
		if method != museMethodSkillList {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"unexpected steer"}`)}
		}
		next := replies[0]
		replies = replies[1:]
		return next
	}})
	a.refreshSkillsCatalog()
	a.startTurn("session", "active")
	_, err := a.SteerInput(agent.SteerRequest{Content: "/team/review"})
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	a.ensureSkillsLoaded()
	entries, ready, _ := a.LiveCommands(t.Context())
	assert.True(t, ready)
	assert.Len(t, entries, 1)
	a.refreshSkillsCatalog()
	entries, _, _ = a.LiveCommands(t.Context())
	assert.Len(t, entries, 1)
}
