package agenttest

import (
	"sync/atomic"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// NoticeOrderSink records how many notices the transcript held when a provider last cleared its turn. TurnLifecycle holds
// no notices, so it cannot show that the error of a refused prompt came before the clear.
type NoticeOrderSink struct {
	agent.ProviderServices
	transcript *ControlSink
	atClear    atomic.Int64
}

// NewNoticeOrderSink wraps services, which must write to transcript.
func NewNoticeOrderSink(services agent.ProviderServices, transcript *ControlSink) *NoticeOrderSink {
	return &NoticeOrderSink{ProviderServices: services, transcript: transcript}
}

func (s *NoticeOrderSink) SetTurnState(state agent.TurnState, seq uint64) {
	if !state.Active {
		s.atClear.Store(int64(len(s.transcript.Notifications())))
	}
	s.ProviderServices.SetTurnState(state, seq)
}

// NoticesAtClear returns the number of the notices at the last clear. It is zero also without a clear.
func (s *NoticeOrderSink) NoticesAtClear() int { return int(s.atClear.Load()) }
