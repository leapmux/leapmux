package service

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// activityScope owns one turn between changed turn publications or process changes.
// agentActivity.mu guards every field. Repeated turn publications keep the scope.
type activityScope struct {
	publisher         any
	turnSequence      uint64
	attempts          map[*stopAttempt]struct{}
	controlsStopped   bool
	transcriptThreads map[transcriptOwnerKey]*transcriptThread
}

type stopDisposition uint8

const (
	stopPending stopDisposition = iota
	stopDelivered
	stopIgnored
	stopFailed
)

// stopAttempt retains its exact disposition after the scope removes its active mark.
// agentActivity.mu guards the disposition and preserveOpenSpans. The allocation
// supplies its unique identity.
type stopAttempt struct {
	disposition       stopDisposition
	preserveOpenSpans bool
}

type ownedControlRequest struct {
	claimToken string
	scope      *activityScope
}

type agentStopRequest struct {
	h           *OutputHandler
	activity    *agentActivity
	agentID     string
	rootAgentID string
	scope       *activityScope
	attempt     *stopAttempt
	controls    []controlRequestInstance
	// beforeIdleReset pauses SettleIdleStop under st.mu before clearing spans in tests.
	beforeIdleReset func()
}

func (s *agentOutputSink) ownsControlPublisher() bool {
	if s.retired.Load() {
		return false
	}
	publisher, adopted := s.h.turnPublisher.Load(s.rootAgentID)
	return !adopted || publisher == s.turnPublisher()
}

// lockControlMutation retains one activity entry before it waits for the mutation mutex.
// Entry deletion and admission check the same activity mutex and map identity.
func (h *OutputHandler) lockControlMutation(agentID, rootAgentID string) (*agentActivity, *activityScope, func()) {
	return h.lockControlMutationLease(agentID, rootAgentID, true)
}

// lockControlMutationRetainingEntry is lockControlMutation for a mutation that
// leaves its agent running, such as a session-change retirement. Its release
// never retires the activity entry. A session change can leave a published,
// retirable entry behind: retiring it here mints a replacement at the next
// read, and that replacement's first publish retires again. A concurrent
// transcript write reads that churn as a vanished owner (see
// transcriptOwner.currentLocked) and drops the event it was about to publish.
func (h *OutputHandler) lockControlMutationRetainingEntry(agentID, rootAgentID string) (*agentActivity, *activityScope, func()) {
	return h.lockControlMutationLease(agentID, rootAgentID, false)
}

func (h *OutputHandler) lockControlMutationLease(agentID, rootAgentID string, retireEntryOnRelease bool) (*agentActivity, *activityScope, func()) {
	for {
		st := h.activityFor(agentID, rootAgentID)
		st.mu.Lock()
		current, exists := h.activity.Load(agentID)
		if !exists || current != st {
			st.mu.Unlock()
			continue
		}
		rootAgentID = st.rootAgentID
		scope := h.scopeLocked(st, rootAgentID)
		st.controlMutations++
		st.mu.Unlock()
		st.controlMu.Lock()
		return st, scope, func() {
			st.mu.Lock()
			st.controlMutations--
			retire := retireEntryOnRelease && rootAgentID != agentID && st.hasPublished && st.published != leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING && st.retirableLocked()
			st.mu.Unlock()
			st.controlMu.Unlock()
			if retire {
				h.retireActivity(agentID, st)
			}
		}
	}
}

func (h *OutputHandler) scopeLocked(st *agentActivity, rootAgentID string) *activityScope {
	publisher, _ := h.turnPublisher.Load(rootAgentID)
	if st.scope == nil || st.scope.publisher != publisher {
		st.scope = &activityScope{publisher: publisher}
	}
	return st.scope
}

func (st *agentActivity) stopRequestedLocked() bool {
	return st.scope != nil && len(st.scope.attempts) > 0
}

// NoteAgentStopRequested publishes a stop before queue bookkeeping or native delivery.
// The returned request owns only its turn scope and its exact control instances.
func (h *OutputHandler) NoteAgentStopRequested(agentID, rootAgentID string) *agentStopRequest {
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	request := h.captureStopLocked(st, agentID, rootAgentID)
	if request.scope.attempts == nil {
		request.scope.attempts = make(map[*stopAttempt]struct{})
	}
	request.scope.attempts[request.attempt] = struct{}{}
	st.mu.Unlock()
	h.publishStopMark(agentID, rootAgentID)
	return request
}

// NoteAgentPreempted captures the running turn of a root agent for a
// preemption. Like a stop, a delivered interrupt withdraws the prompts of the
// turn. Unlike a stop, it publishes no stop mark: the agent goes on with the
// next input at once, so it never reads as idle.
func (h *OutputHandler) NoteAgentPreempted(agentID string) *agentStopRequest {
	st := h.activityFor(agentID, agentID)
	st.mu.Lock()
	defer st.mu.Unlock()
	return h.captureStopLocked(st, agentID, agentID)
}

// captureStopLocked captures the turn scope and the prompts that a stop or a
// preemption ends. The caller holds st.mu.
func (h *OutputHandler) captureStopLocked(st *agentActivity, agentID, rootAgentID string) *agentStopRequest {
	request := &agentStopRequest{
		h: h, activity: st, agentID: agentID, rootAgentID: rootAgentID,
		scope: h.scopeLocked(st, rootAgentID), attempt: &stopAttempt{},
	}
	request.controls = st.controlsOfScopeLocked(request.scope)
	return request
}

// controlsOfScopeLocked returns each request of a turn that waits for an answer, also one that
// LeapMux answers in place of the user. The caller holds st.mu.
func (st *agentActivity) controlsOfScopeLocked(scope *activityScope) []controlRequestInstance {
	var instances []controlRequestInstance
	for _, controls := range []map[string]ownedControlRequest{st.pendingControl, st.hiddenControl} {
		for requestID, control := range controls {
			if control.scope == scope {
				instances = append(instances, controlRequestInstance{RequestID: requestID, ClaimToken: control.claimToken})
			}
		}
	}
	return instances
}

func (r *agentStopRequest) Context() agent.StopContext {
	// Capture the attempt identity without retaining the control snapshot.
	h, st, scope, attempt := r.h, r.activity, r.scope, r.attempt
	agentID, rootAgentID := r.agentID, r.rootAgentID
	return agent.NewStopContext(func() {
		h.withdrawStopAttempt(st, scope, attempt, stopIgnored, agentID, rootAgentID)
	}).WithPreserveOpenSpans(func() {
		st.mu.Lock()
		attempt.preserveOpenSpans = true
		st.mu.Unlock()
	})
}

func (r *agentStopRequest) Failed() {
	r.h.withdrawStopAttempt(r.activity, r.scope, r.attempt, stopFailed, r.agentID, r.rootAgentID)
}

func (h *OutputHandler) withdrawStopAttempt(st *agentActivity, scope *activityScope, attempt *stopAttempt, disposition stopDisposition, agentID, rootAgentID string) {
	st.mu.Lock()
	_, exists := scope.attempts[attempt]
	attempt.disposition = disposition
	delete(scope.attempts, attempt)
	accepted := false
	for other := range scope.attempts {
		accepted = accepted || other.disposition == stopDelivered
	}
	scope.controlsStopped = accepted
	current := st.scope == scope
	st.mu.Unlock()
	if exists && current {
		h.publishStopMark(agentID, rootAgentID)
	}
}

func (r *agentStopRequest) IsCurrent() bool {
	r.activity.mu.Lock()
	defer r.activity.mu.Unlock()
	return r.activity.scope == r.scope
}

// Delivered withdraws the captured turn's controls after successful native delivery.
// Exact claim tokens protect replacement controls that reuse the same request ID.
func (r *agentStopRequest) Delivered(target agent.StopTarget) {
	if !target.IsCurrent() {
		r.Failed()
		return
	}
	st, _, release := r.h.lockControlMutation(r.agentID, r.rootAgentID)
	publication := controlPublication{}
	defer func() { r.h.finishControlPublication(st, r.agentID, r.rootAgentID, publication, release) }()
	r.activity.mu.Lock()
	if r.attempt.disposition == stopIgnored || r.attempt.disposition == stopFailed {
		r.activity.mu.Unlock()
		return
	}
	r.attempt.disposition = stopDelivered
	r.scope.controlsStopped = true
	r.activity.mu.Unlock()
	controls := append([]controlRequestInstance(nil), r.controls...)
	st.mu.Lock()
	controls = append(controls, st.controlsOfScopeLocked(r.scope)...)
	st.mu.Unlock()
	seen := make(map[controlRequestInstance]struct{}, len(controls))
	for _, control := range controls {
		if _, repeated := seen[control]; repeated {
			continue
		}
		seen[control] = struct{}{}
		request, ok := r.h.controls.deleteBlocking(r.agentID, control.RequestID, control.ClaimToken)
		if !ok {
			continue
		}
		publication.enqueueCancellation(r.h, r.agentID, request.RequestID, request.ClaimToken)
	}
}

// SettleIdleRootStop finalizes a delivered root interrupt when no turn is
// active.
func (r *agentStopRequest) SettleIdleRootStop() {
	if r == nil || r.agentID != r.rootAgentID {
		return
	}
	r.SettleIdleStop()
}

// SettleIdleStop finalizes a delivered root or multi-turn child interrupt when
// no turn is active. It resets any remaining open spans, permission checks, and
// progress unless the provider explicitly requested PreserveOpenSpans, then
// rotates st.scope so subsequent prompts and spans are not suppressed by the
// old stop scope. Registry-only children (turnSeq == 0) never report turn
// state, so idle settlement leaves them untouched.
func (r *agentStopRequest) SettleIdleStop() {
	if r == nil {
		return
	}
	isChild := r.agentID != r.rootAgentID
	mutation := r.h.transcriptMutationMutex(r.rootAgentID)
	mutation.Lock()
	st := r.activity
	st.mu.Lock()
	if r.attempt.disposition != stopDelivered || st.turnActive || st.scope != r.scope || (isChild && st.turnSeq == 0) {
		st.mu.Unlock()
		mutation.Unlock()
		return
	}
	preserve := r.attempt.preserveOpenSpans
	var hasRootSpans bool
	if !isChild {
		hasRootSpans = r.h.hasOpenRootSpans(r.rootAgentID)
	}
	var resetSink *agentOutputSink
	if !preserve {
		var value any
		var ok bool
		if isChild {
			value, ok = r.h.sinksByAgent.Load(r.agentID)
		} else {
			value, ok = r.h.rootSinks.Load(r.rootAgentID)
		}
		if ok {
			candidate := value.(*agentOutputSink)
			if r.scope.publisher == nil || candidate.turnPublisher() == r.scope.publisher {
				resetSink = candidate
				resetSink.clearPermissionChecks()
				if r.beforeIdleReset != nil {
					r.beforeIdleReset()
				}
				if hasRootSpans || (isChild && resetSink.currentSpanTracker().HasActiveSpans()) {
					resetSink.currentSpanTracker().Reset()
				}
			}
		} else if !isChild && hasRootSpans && r.h.trackers != nil {
			if r.beforeIdleReset != nil {
				r.beforeIdleReset()
			}
			r.h.trackers.reset(r.rootAgentID)
		} else if isChild && r.h.trackers != nil {
			if tracker, _, found := r.h.trackers.get(r.agentID); found && tracker.HasActiveSpans() {
				if r.beforeIdleReset != nil {
					r.beforeIdleReset()
				}
				r.h.trackers.reset(r.agentID)
			}
		}
	}
	st.scope = &activityScope{publisher: r.scope.publisher}
	st.mu.Unlock()
	if resetSink != nil && resetSink.progress != nil {
		resetSink.progress.report(agent.ResetProgress())
	}
	mutation.Unlock()
	if hasRootSpans {
		r.h.publishSpanActivity(r.rootAgentID, settleImmediate)
	}
}
