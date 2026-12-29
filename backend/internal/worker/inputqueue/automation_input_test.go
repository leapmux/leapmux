package inputqueue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const automationKind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION

// enqueueAutomation queues an input as the engine of the Automations does: without a sender.
func enqueueAutomation(t *testing.T, store *Store, id, text string) {
	t.Helper()
	_, err := store.Enqueue(t.Context(), NewItem{ID: id, AgentID: "agent-1", Kind: automationKind, Text: text})
	require.NoError(t, err)
}

// A command in the instruction of an Automation stays text, and an edit keeps the kind: the chat must
// still say that the Automation sent the input.
func TestStoreKeepsTheKindOfAnAutomationInput(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	enqueueAutomation(t, store, "run", "/compact")
	snapshot, err := store.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, automationKind, snapshot.Items[0].Kind)
	assert.False(t, snapshot.Items[0].ReclassifyOnEdit)
	assert.Empty(t, snapshot.Items[0].EditRefusal, "the user can edit it")

	kind, err := store.KindAfterEdit(t.Context(), "agent-1", "run", "/clear")
	require.NoError(t, err)
	assert.Equal(t, automationKind, kind)
}

// The queue deletes its row when the agent accepts the input, so the transcript carries the mark. A drop
// of the steer reads it there, and in the queue row before.
func TestStoreMarksTheTranscriptOfAnAutomationInput(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	_, _, err := store.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	enqueueAutomation(t, store, "run", "Two events arrived.")
	prepared, _, err := store.PrepareSteer(t.Context(), "agent-1", "run", false)
	require.NoError(t, err)
	require.NotNil(t, prepared, "an input of an Automation can steer a turn")
	want := SteeredInput{Automation: true, Text: "Two events arrived."}
	steered, err := store.SteeredInput(t.Context(), "agent-1", "run")
	require.NoError(t, err)
	assert.Equal(t, want, steered)

	transcript, _, err := store.Accept(t.Context(), *prepared, DispatchResult{Steering: true})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, transcript.LandmarkKind)
	steered, err = store.SteeredInput(t.Context(), "agent-1", "run")
	require.NoError(t, err)
	assert.Equal(t, want, steered)
}

func TestIsAutomationInput(t *testing.T) {
	t.Parallel()
	marked, err := withAutomationInput(nil, automationKind)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"automation_input":true}}`, string(marked))
	is, err := isAutomationInput(marked)
	require.NoError(t, err)
	assert.True(t, is)

	fromAgent, err := withAgentMessageSender(nil, claudeSender())
	require.NoError(t, err)
	for name, supplement := range map[string][]byte{"none": nil, "a sender": fromAgent, "another value": []byte(`{"metadata":{"automation_input":false}}`)} {
		is, err := isAutomationInput(supplement)
		require.NoError(t, err, name)
		assert.False(t, is, name)
	}
	for number, name := range leapmuxv1.AgentInputKind_name {
		supplement, err := withAutomationInput(fromAgent, leapmuxv1.AgentInputKind(number))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentInputKind(number) == automationKind, string(supplement) != string(fromAgent), name)
	}
}

func TestManagerStageInitialMessage_OfAnAutomation(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	tx, err := database.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, manager.StageInitialMessage(t.Context(), tx, "agent-1", "first", automationKind, "Find the cause.", nil, nil))
	require.NoError(t, tx.Commit())
	snapshot, err := manager.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, automationKind, snapshot.Items[0].Kind)
	assert.False(t, snapshot.Items[0].ReclassifyOnEdit)
}
