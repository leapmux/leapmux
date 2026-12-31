package muse

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

type refusingMuseSink struct {
	agent.ProviderServices
}

func (refusingMuseSink) PublishControlRequest(agent.ControlRequest) error {
	return agent.ErrCatalogProbeControlRefused
}

func TestMuseSideQuestionIsolationControlAndStreaming(t *testing.T) {
	t.Parallel()

	for _, bad := range []agent.Options{
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: "sess-1"}},
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitFork, SessionID: "sess-1"}},
		{SideQuestion: true, AdditionalDirs: []string{"/extra"}},
		{SideQuestion: true, LoginShell: true},
	} {
		_, err := Start(t.Context(), bad, agent.NewProbeProviderServices())
		require.Error(t, err)
	}

	var streamed []string
	sink := refusingMuseSink{ProviderServices: agent.NewProbeProviderServices()}
	rootState := &sessionState{
		sink: sink,
		items: map[string]*itemState{
			"item-1": {params: itemParams{Item: nativeItem{Kind: contracts.MuseItemKindAgentMessage, Status: contracts.MuseItemStatusInProgress}}, deltas: map[string]string{}, cursors: map[string]bool{}},
			"item-2": {params: itemParams{Item: nativeItem{Kind: contracts.MuseItemKindReasoning, Status: contracts.MuseItemStatusInProgress}}, deltas: map[string]string{}, cursors: map[string]bool{}},
		},
	}
	childState := &sessionState{
		sink: sink,
		items: map[string]*itemState{
			"item-3": {params: itemParams{Item: nativeItem{Kind: contracts.MuseItemKindAgentMessage, Status: contracts.MuseItemStatusInProgress}}, deltas: map[string]string{}, cursors: map[string]bool{}},
		},
	}
	a := &Agent{
		sink:      sink,
		sessionID: "root-sess",
		opts: agent.Options{
			SideQuestion:     true,
			SideQuestionText: func(delta string) { streamed = append(streamed, delta) },
		},
		sessions: map[string]*sessionState{
			"root-sess":  rootState,
			"child-sess": childState,
		},
	}

	a.handleDelta([]byte(`{"sessionId":"root-sess","itemId":"item-1","field":"text","delta":"root answer","viewCursor":"c1"}`), rootState)
	a.handleDelta([]byte(`{"sessionId":"root-sess","itemId":"item-2","field":"summary.0","delta":"thought","viewCursor":"c2"}`), rootState)
	a.handleDelta([]byte(`{"sessionId":"child-sess","itemId":"item-3","field":"text","delta":"child answer","viewCursor":"c3"}`), childState)
	assert.Equal(t, []string{"root answer"}, streamed)

	record := &controlRecord{
		kind:      controlPublish,
		sessionID: "root-sess",
		nativeID:  "appr-1",
		key:       "appr-1",
		state:     rootState,
		raw:       []byte(`{"method":"approval/requested","params":{}}`),
	}
	assert.True(t, a.applyControlRecord(record), "ErrCatalogProbeControlRefused must not stall the control queue")
}
