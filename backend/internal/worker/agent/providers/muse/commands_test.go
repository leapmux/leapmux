package muse

import (
	"context"
	"encoding/json"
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
