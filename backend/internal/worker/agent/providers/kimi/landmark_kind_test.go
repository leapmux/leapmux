package kimi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestKimiConversationLandmarkKinds(t *testing.T) {
	t.Parallel()

	rig := newKimiConversationRig(t)
	rig.startPublicTurn(t, kimiMainAgentID, "turn-1", 0)
	rig.conversationFrame(t, `{"type":"item.started","turn_id":"turn-1","item":{"type":"system","item_id":"compact-running","kind":"compaction","trigger":"manual","status":"running","created_at":"2026-11-18T00:00:00Z"}}`)
	rig.conversationFrame(t, `{"type":"item.ended","turn_id":"turn-1","item":{"type":"system","item_id":"compact-done","kind":"compaction","trigger":"manual","status":"ended","outcome":"completed","created_at":"2026-11-18T00:00:01Z"}}`)
	awaitKimiTestOutput(t, rig.agent.sink)

	rootRows := rig.sink.Messages()
	require.Len(t, rootRows, 1, "running compaction item records no row; ended compaction item records one")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION, rootRows[0].LandmarkKind)

	adoptNativeKimiChild(t, rig.agent, "agent-0")
	rig.startPublicTurn(t, "agent-0", "child-turn", 0)
	rig.conversationAgentFrame(t, "agent-0", `{"type":"item.ended","turn_id":"child-turn","item":{"type":"user_message","item_id":"child-prompt","status":"ended","outcome":"completed","created_at":"2026-11-18T00:00:02Z","prompt_ids":[],"placement":"opener","origin":{"kind":"system"},"text":"Check the files.","attachments":[],"skills":[]}}`)
	require.NoError(t, agent.FlushPendingOutput(rig.agent.run("agent-0").childLifetime.writer))

	_, child := childOf(t, rig.sink, "session_1/agent-0")
	childRows := child.Messages()
	require.Len(t, childRows, 1)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, childRows[0].LandmarkKind)
}
