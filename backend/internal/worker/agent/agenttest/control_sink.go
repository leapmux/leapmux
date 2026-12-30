package agenttest

import (
	"maps"
	"slices"
	"sync"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// ControlRequestRecord captures one provider request for publication.
type ControlRequestRecord struct {
	// AgentSessionID is the provider session that the sink stores with the
	// request: the one that the request states, else the session that the sink
	// holds when it stores the request (see ControlSink.PublishControlRequest).
	AgentSessionID string
	NativeTurnID   string
	RequestID      string
	InstanceID     string
	Payload        []byte
	SourceSeq      int64
	SpanID         string
	// NonBlocking mirrors agent.ControlRequest.NonBlocking: true for a request
	// the agent does not wait for.
	NonBlocking bool
	// AutomaticAnswerFailed mirrors agent.ControlRequest.AutomaticAnswerFailed.
	AutomaticAnswerFailed bool
	Plan                  string
}

// ControlSink adds control-request and plan records to Sink.
// It keeps its own worker-notification collection also.
type ControlSink struct {
	Sink

	crMu              sync.Mutex
	publishedControls []ControlRequestRecord
	canceledControls  []string
	PublicationError  error
	notifications     []map[string]any
}

var _ agent.ServiceFacets = (*ControlSink)(nil)

// PublishControlRequest records the request. A request that states no session
// takes the session that the sink holds now, as the worker's own sink stores it
// (agentOutputSink.PublishControlRequest). Before the first UpdateSessionID
// that session is empty, which is the state that a request of a handshake
// meets.
func (s *ControlSink) PublishControlRequest(request agent.ControlRequest) error {
	sessionID := request.AgentSessionID
	if sessionID == "" {
		sessionID = s.LastSessionID()
	}
	s.crMu.Lock()
	defer s.crMu.Unlock()
	if s.PublicationError != nil {
		return s.PublicationError
	}
	s.publishedControls = append(s.publishedControls, ControlRequestRecord{
		AgentSessionID: sessionID,
		NativeTurnID:   request.NativeTurnID,
		RequestID:      request.RequestID,
		InstanceID:     request.InstanceID,
		Payload:        append([]byte(nil), request.Payload...),
		SourceSeq:      request.SourceSeq,
		SpanID:         request.SpanID,
		NonBlocking:    request.NonBlocking,
		Plan:           request.Plan,

		AutomaticAnswerFailed: request.AutomaticAnswerFailed,
	})
	return nil
}

// CancelControlRequest records the retirement. Sink's own implementation is a
// no-op, so without this a superseded card would look retired either way.
func (s *ControlSink) CancelControlRequest(requestID string) {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	s.canceledControls = append(s.canceledControls, requestID)
}

func (s *ControlSink) CancelControlRequestInstance(requestID, instanceID string) {
	s.CancelControlRequest(requestID)
}

func (s *ControlSink) CanceledControls() []string {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	return append([]string(nil), s.canceledControls...)
}

// ResetCanceledControls forgets every retirement recorded so far, so a test can
// count only the ones that follow.
func (s *ControlSink) ResetCanceledControls() {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	s.canceledControls = nil
}

func (s *ControlSink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	return s.persistWorkerNotification(content, s.PersistLeapMuxNotification)
}

func (s *ControlSink) PersistLeapMuxNotification(info map[string]any) {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	cp := make(map[string]any, len(info))
	maps.Copy(cp, info)
	s.notifications = append(s.notifications, cp)
}

// PublishedControls returns the requests in publication order.
func (s *ControlSink) PublishedControls() []ControlRequestRecord {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	return append([]ControlRequestRecord(nil), s.publishedControls...)
}

func (s *ControlSink) PublishedControlCount() int {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	return len(s.publishedControls)
}

// Answer is data as the Worker delivers an answer to the request requestID:
// with the instance of the request's latest publication
// (agent.RawInput.ControlInstanceID). It states no instance for a request that
// the sink never published.
func (s *ControlSink) Answer(requestID string, data []byte) agent.RawInput {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	for _, v := range slices.Backward(s.publishedControls) {
		if v.RequestID == requestID {
			return agent.RawInput{Data: data, ControlInstanceID: v.InstanceID}
		}
	}
	return agent.RawInput{Data: data}
}

func (s *ControlSink) LastPublishedControl() ControlRequestRecord {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	return s.publishedControls[len(s.publishedControls)-1]
}

// Notifications returns a snapshot of every PersistLeapMuxNotification
// call in order.
func (s *ControlSink) Notifications() []map[string]any {
	s.crMu.Lock()
	defer s.crMu.Unlock()
	return append([]map[string]any(nil), s.notifications...)
}
