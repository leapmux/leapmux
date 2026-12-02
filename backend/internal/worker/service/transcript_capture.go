package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// nativeSessionLifetime uses a non-zero field so each allocation has a distinct
// address instead of aliasing Go's runtime.zerobase.
type nativeSessionLifetime struct{ marker byte }

// nativeSessionFact is the sink's sole native-session identity.
// A changed session receives a new fact and lifetime. A same-session handle
// update preserves lifetime and records prior handles.
type nativeSessionFact struct {
	id           string
	lifetime     *nativeSessionLifetime
	priorHandles []string
}

func newNativeSessionFact(id string) *nativeSessionFact {
	return &nativeSessionFact{id: id, lifetime: &nativeSessionLifetime{marker: 1}}
}

func (f *nativeSessionFact) sameLifetime(other *nativeSessionFact) bool {
	return f != nil && other != nil && f.lifetime != nil && f.lifetime == other.lifetime
}

func (f *nativeSessionFact) withHandle(handle string) *nativeSessionFact {
	prior := slices.Clone(f.priorHandles)
	if f.id != "" && !slices.Contains(prior, f.id) {
		prior = append(prior, f.id)
	}
	return &nativeSessionFact{id: handle, lifetime: f.lifetime, priorHandles: prior}
}

func (f *nativeSessionFact) hasHandle(id string) bool {
	return f != nil && (f.id == id || slices.Contains(f.priorHandles, id))
}

type transcriptOwnerKey struct {
	sink      *agentOutputSink
	session   *nativeSessionFact
	sessionID string
}

// transcriptOwner retains the existing activity authority and its native session.
// The notification mutex protects its committed thread reference.
type transcriptOwner struct {
	sink     *agentOutputSink
	activity *agentActivity
	scope    *activityScope
	session  *nativeSessionFact
	// Each child capture retains the exact lease that owned its output.
	childLease       *childSinkLifetime
	activationLease  *childSinkLifetime
	frameAuthority   bool
	historical       bool
	precomputedSpans bool
	frozen           bool
	// publisherSession protects state admission without changing transcript activity.
	publisherSession *nativeSessionFact
	sessionID        string
	thread           *transcriptThread
	depth            int32
	spanLines        string
	spanColor        int32
	passthroughLines string
	span             agent.SpanInfo
	tracker          *SpanTracker
	// beforeSessionInfoAdmission controls the cache/admission lock boundary in tests.
	beforeSessionInfoAdmission func()
}

// transcriptThread shares only its committed notification reference.
// The per-agent notification mutex protects the reference.
type transcriptThread struct{ reference *notifThreadRef }

// transcriptPublication reports progress through its exact immutable record owner.
type transcriptPublication struct {
	owner *transcriptOwner
}

func (publication *transcriptPublication) Owner() agent.TranscriptOwner { return publication.owner }

// sameLiveAuthority compares immutable facts without reading current state or taking a lock.
func (owner *transcriptOwner) sameLiveAuthority(other *transcriptOwner) bool {
	if owner == nil || other == nil {
		return owner == other
	}
	return owner.sink == other.sink && owner.activity == other.activity && owner.scope == other.scope &&
		owner.session == other.session && owner.sessionID == other.sessionID &&
		owner.publisherSession == other.publisherSession && owner.childLease == other.childLease && owner.activationLease == other.activationLease &&
		owner.historical == other.historical
}

func isOutputProgress(op agent.ProgressOperation) bool {
	return agent.IsOutputProgress(op)
}

func (owner *transcriptOwner) outputProgressCurrentLocked() bool {
	return !owner.historical && owner.sessionCurrentLocked() &&
		owner.sink.childLifetime == owner.childLease &&
		(owner.activationLease == nil || owner.sink.childLifetime == owner.activationLease) &&
		(!owner.frameAuthority || owner.frameSessionCurrentLocked())
}

func (owner *transcriptOwner) currentLocked() bool {
	return owner.sessionCurrentLocked() && owner.activity.scope == owner.scope &&
		(owner.activationLease == nil || owner.sink.childLifetime == owner.activationLease) &&
		(!owner.frameAuthority || owner.frameSessionCurrentLocked())
}

func (owner *transcriptOwner) frameSessionCurrentLocked() bool {
	publisher := owner.sink.turnPublisherSink()
	return !publisher.processOutputRetired.Load() && owner.sink.childLifetime == owner.childLease &&
		publisher.currentMessageSessionFact().sameLifetime(owner.publisherSession) &&
		owner.sink.currentSpanTracker() == owner.tracker
}

func (owner *transcriptOwner) IsTranscriptFrameCurrent() bool {
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	return owner.sessionCurrentLocked() && owner.frameSessionCurrentLocked()
}

func (owner *transcriptOwner) sessionCurrentLocked() bool {
	if !owner.sink.registeredCurrent() {
		return false
	}
	current, exists := owner.sink.h.activity.Load(owner.sink.agentID)
	if !exists || current != owner.activity {
		return false
	}
	if !owner.sink.ownsControlPublisher() || owner.session == nil || !owner.sink.currentMessageSessionFact().sameLifetime(owner.session) || owner.session.id != owner.sessionID {
		return false
	}
	rootProgress := owner.sink.turnPublisherSink().progress
	if rootProgress == nil {
		return false
	}
	rootProgress.mu.Lock()
	closed := rootProgress.closed
	rootProgress.mu.Unlock()
	return !closed
}

func (owner *transcriptOwner) IsCurrent() bool {
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	return owner.currentLocked()
}

func (owner *transcriptOwner) IsSessionCurrent() bool {
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	return owner.sessionCurrentLocked()
}

func (publication *transcriptPublication) ReportProgress(update agent.ProgressUpdate) {
	owner := publication.owner
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	admitted := owner.currentLocked()
	if isOutputProgress(update.Operation) {
		admitted = owner.outputProgressCurrentLocked()
	}
	if admitted {
		owner.sink.progress.reportOwned(update, owner)
	}
}

func (owner *transcriptOwner) PublishSessionInfo(info map[string]interface{}) bool {
	return owner.publishSessionInfo(info, false)
}

func (owner *transcriptOwner) publishSessionInfo(info map[string]interface{}, sessionScoped bool) bool {
	encoded := make(map[string][]byte, len(info))
	for key, value := range info {
		data, err := json.Marshal(value)
		if err != nil {
			return false
		}
		encoded[key] = data
	}
	sink := owner.sink
	if owner.beforeSessionInfoAdmission != nil {
		owner.beforeSessionInfoAdmission()
	}
	// Turn completion and goal publication take activity admission before the session-info cache.
	// Use the same order so a pending progress update cannot block their completion.
	owner.activity.mu.Lock()
	admitted := owner.currentLocked()
	if sessionScoped {
		admitted = owner.outputProgressCurrentLocked()
	}
	if !admitted {
		owner.activity.mu.Unlock()
		return false
	}
	sink.sessionInfoMu.Lock()
	changed := make(map[string]interface{}, len(info))
	for key, data := range encoded {
		_, exempt := dedupExemptSessionInfoKeys[key]
		progress := key == contracts.SessionInfoKeyGenerationProgressRevision || key == contracts.SessionInfoKeyThinkingTokens || key == contracts.SessionInfoKeyOutputBytes || key == contracts.SessionInfoKeyOutputBytesMinimum
		if exempt || progress || !bytes.Equal(sink.lastSessionInfo[key], data) {
			changed[key] = json.RawMessage(data)
		}
	}
	event := sessionInfoEvent(sink.agentID, changed)
	if len(changed) == 0 || event == nil {
		sink.sessionInfoMu.Unlock()
		owner.activity.mu.Unlock()
		return false
	}
	if sink.lastSessionInfo == nil {
		sink.lastSessionInfo = make(map[string][]byte)
	}
	for key := range changed {
		_, exempt := dedupExemptSessionInfoKeys[key]
		progress := key == contracts.SessionInfoKeyGenerationProgressRevision || key == contracts.SessionInfoKeyThinkingTokens || key == contracts.SessionInfoKeyOutputBytes || key == contracts.SessionInfoKeyOutputBytesMinimum
		if !exempt && !progress {
			sink.lastSessionInfo[key] = encoded[key]
		}
	}
	sink.h.watcher.EnqueueAgentEvent(sink.agentID, event)
	sink.sessionInfoMu.Unlock()
	owner.activity.mu.Unlock()
	sink.h.watcher.DrainAgentEvents(sink.agentID)
	return true
}

// transcriptMutationLock keeps the original mutex as the only admission authority.
// writerAdmissions observes current and waiting writers for deterministic lifecycle tests.
type transcriptMutationLock struct {
	sync.RWMutex
	writerAdmissions atomic.Int64
}

func (lock *transcriptMutationLock) Lock() {
	lock.writerAdmissions.Add(1)
	lock.RWMutex.Lock()
}

func (lock *transcriptMutationLock) Unlock() {
	lock.RWMutex.Unlock()
	lock.writerAdmissions.Add(-1)
}

func (lock *transcriptMutationLock) TryLock() bool {
	lock.writerAdmissions.Add(1)
	if lock.RWMutex.TryLock() {
		return true
	}
	lock.writerAdmissions.Add(-1)
	return false
}

func (h *OutputHandler) transcriptMutationMutex(rootAgentID string) *transcriptMutationLock {
	value, _ := h.transcriptMu.LoadOrStore(rootAgentID, &transcriptMutationLock{})
	return value.(*transcriptMutationLock)
}

func readCapturedOwner(content agent.MessageContent) (*transcriptOwner, error) {
	if content.Publication == nil {
		return nil, nil
	}
	owner, valid := content.Publication.Owner().(*transcriptOwner)
	if !valid || owner == nil || owner.sink == nil || owner.activity == nil || owner.scope == nil || owner.session == nil || owner.thread == nil || owner.sessionID != content.AgentSessionID {
		return nil, errors.New("the captured transcript owner does not match its destination")
	}
	return owner, nil
}

func (sink *agentOutputSink) capturedOwner(content agent.MessageContent) (*transcriptOwner, error) {
	owner, err := readCapturedOwner(content)
	if err != nil {
		return nil, err
	}
	if owner != nil && owner.sink != sink {
		return nil, errors.New("the captured transcript owner does not match its destination")
	}
	return owner, nil
}

func (owner *transcriptOwner) enqueueMessage(message *leapmuxv1.AgentChatMessage) {
	owner.activity.mu.Lock()
	message.TranscriptOnly = message.TranscriptOnly || !owner.currentLocked()
	owner.sink.h.enqueueMessage(owner.sink.agentID, message)
	owner.activity.mu.Unlock()
}

func (owner *transcriptOwner) dropOutputTail(spanID string) {
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	if owner.outputProgressCurrentLocked() {
		owner.sink.progress.dropTail(spanID)
	}
}

func (owner *transcriptOwner) dropOutputTailForFrame(spanID string) {
	owner.activity.mu.Lock()
	defer owner.activity.mu.Unlock()
	if owner.sessionCurrentLocked() && owner.frameSessionCurrentLocked() {
		owner.sink.progress.dropTail(spanID)
	}
}

func (sink *agentOutputSink) CaptureMessage(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	if content.Publication != nil {
		return content.Clone()
	}
	mutation := sink.h.transcriptMutationMutex(sink.rootAgentID)
	mutation.RLock()
	defer mutation.RUnlock()
	return sink.captureMessageUnderMutation(content, span)
}

// captureMessageUnderMutation captures while the caller holds the root mutation lock.
func (sink *agentOutputSink) captureMessageUnderMutation(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	content = content.Clone()
	if content.Publication != nil {
		return content
	}
	session := sink.currentMessageSessionFact()
	publisherSession := sink.turnPublisherSink().currentMessageSessionFact()
	if content.AgentSessionID == "" {
		content.AgentSessionID = session.id
	}
	current := sink.registeredCurrent()
	var activity *agentActivity
	if current {
		activity = sink.h.activityFor(sink.agentID, sink.rootAgentID)
	} else {
		sink.childMu.Lock()
		if sink.historicalActivity == nil {
			sink.historicalActivity = &agentActivity{rootAgentID: sink.rootAgentID, scope: &activityScope{publisher: sink.turnPublisher()}}
		}
		activity = sink.historicalActivity
		sink.childMu.Unlock()
	}
	activity.mu.Lock()
	scope := activity.scope
	if current {
		scope = sink.h.scopeLocked(activity, sink.rootAgentID)
	}
	key := transcriptOwnerKey{sink: sink, session: session, sessionID: content.AgentSessionID}
	if scope.transcriptThreads == nil {
		scope.transcriptThreads = make(map[transcriptOwnerKey]*transcriptThread)
	}
	thread := scope.transcriptThreads[key]
	if thread == nil {
		thread = &transcriptThread{}
		scope.transcriptThreads[key] = thread
	}
	activity.mu.Unlock()
	owner := &transcriptOwner{sink: sink, activity: activity, scope: scope, session: session, publisherSession: publisherSession, sessionID: content.AgentSessionID,
		thread: thread, childLease: sink.childLifetime, tracker: sink.currentSpanTracker()}
	content.Publication = &transcriptPublication{owner: owner.withSpanSnapshot(owner.tracker, span)}
	return content
}

// withSpanSnapshot keeps immutable authority and replaces only span geometry.
type spanSnapshotter interface {
	Snapshot(parentSpanID, connectorSpanID string, closing bool) (int32, string, int32)
}

func (owner *transcriptOwner) withSpanSnapshot(tracker spanSnapshotter, span agent.SpanInfo) *transcriptOwner {
	next := *owner
	connector := resolveConnectorSpanID(span.SpanID, span.ConnectorSpanID, span.ParentSpanID, span.Closing)
	next.depth, next.spanLines, next.spanColor = tracker.Snapshot(span.ParentSpanID, connector, span.Closing)
	if span.SpanColor != 0 || span.NoSpan {
		next.spanColor = span.SpanColor
	}
	_, next.passthroughLines, _ = tracker.Snapshot("", "", false)
	next.span = span
	return &next
}
