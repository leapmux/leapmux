package acp

import (
	"bytes"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACPActivePromptPreparationReleasesSessionLock(t *testing.T) {
	t.Parallel()
	a, _ := newTestAgentForRPC(t)
	a.SetPromptActiveForTest(true)

	var sent []string
	err := a.WithActivePromptSession(func() error {
		require.True(t, a.sessionMu.TryLock(), "a context clear must be able to acquire the session lock during preparation")
		a.sessionMu.Unlock()
		return nil
	}, func(sessionID string) error {
		sent = append(sent, sessionID)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"session-1"}, sent)
}

func TestACPActivePromptPreparationRefusesAChangedTarget(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"new session", "new prompt", "new request", "output drained"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			a, _ := newTestAgentForRPC(t)
			a.SetPromptActiveForTest(true)
			a.promptTarget = &acpTranscriptTarget{}
			err := a.WithActivePromptSession(func() error {
				a.turnMu.Lock()
				defer a.turnMu.Unlock()
				a.Mu.Lock()
				defer a.Mu.Unlock()
				switch change {
				case "new session":
					a.sessionID = "session-2"
				case "new prompt":
					a.promptTarget = &acpTranscriptTarget{}
				case "new request":
					a.rootPromptRequest = &acpRootPromptRequest{}
				case "output drained":
					a.promptOutputDrained = true
				}
				return nil
			}, func(string) error {
				t.Error("the old steer reached the sender")
				return nil
			})
			require.ErrorIs(t, err, agent.ErrNoActiveTurn)
		})
	}
}

// The base refuses a send while a prompt runs, for each ACP provider: the send
// reaches no RPC, and the base republishes the turn on demand.
func TestACPSendInputDuringActiveTurnReportsAgentBusy(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a, requests := newTestAgentForRPC(t)
	a.sink = agent.NewProviderServices(sink)
	a.wireTurnActive()
	a.promptActive = true
	_, err := a.SendInput(agent.Input{Text: "later turn"})
	assert.Empty(t, requests(), "a refused send must reach no RPC")
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, sink, a, err)
}

func TestPrepareSteerStoresTheBufferedTextFirst(t *testing.T) {
	b, sink := newACPTurnBase(t, agenttest.NopStdin(&bytes.Buffer{}))
	b.handleACPUpdate(specChunkUpdate(t, "agent_message_chunk", "A1 ", "message"))
	b.handleACPUpdate(specChunkUpdate(t, "agent_message_chunk", "A2", "message"))
	// The manager calls this optional interface before the input queue reserves the steer row.
	if preparer, ok := any(b).(agent.SteerPreparer); ok {
		preparer.PrepareSteer()
	}
	require.NoError(t, b.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{Original: []byte(`{"content":"steer"}`)}, agent.SpanInfo{}))
	b.handleACPUpdate(specChunkUpdate(t, "agent_message_chunk", "A3", "message"))
	b.main().flushAssistantBuffer()
	assert.Equal(t, []string{"text:A1 A2", "text:A3"}, assembledTexts(t, sink.Messages()))
	require.Len(t, sink.Messages(), 3)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, sink.Messages()[1].Source)
}

func TestPrepareSteerWaitsForTheDispatch(t *testing.T) {
	assertACPFlushWaitsForDispatch(t, func(b *Base) { b.PrepareSteer() })
}
