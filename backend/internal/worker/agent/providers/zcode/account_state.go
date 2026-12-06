package zcode

import (
	"slices"
	"strconv"
	"sync"
	"time"
)

// zcodeAccountState keeps the latest account inputs and the generation that the
// app-server accepted. One refresh goroutine changes inputs and sends snapshots.
// Runtime credential requests read this state and request an early refresh.
// zcodeBuiltinRelease groups the fields derived from one zcode-builtin.json
// release so they are always updated and read together.
type zcodeBuiltinRelease struct {
	basedOn   string
	rules     []zcodeBuiltinProviderRule
	canonical map[string]string
}

type zcodeAccountState struct {
	mu                sync.Mutex
	release           zcodeBuiltinRelease
	bindings          []zcodeAccountBinding
	plans             map[string]*zcodeStartPlanState
	generation        int
	pushedGeneration  int
	catalogGeneration int
	// acceptedBindings holds the bindings carried by the last app-server-
	// acknowledged payload. Runtime reads these, not the newer pending ones.
	acceptedBindings []zcodeAccountBinding
	// acceptedGeneration is the generation of the last accepted payload.
	acceptedGeneration int
	changed            chan struct{}
	refresh            chan struct{}
}

type zcodeStartPlanState struct {
	credentialFingerprint string
	// requiredGeneration first carries the current credential and entitlement.
	requiredGeneration int
	entitlement        zcodeAccountEntitlement
	retryIndex         int
	nextCheck          *time.Time
}

func newZCodeAccountState(inputs zcodeAccountSnapshotInputs, results map[string]zcodeAccountEntitlement, now time.Time) *zcodeAccountState {
	s := &zcodeAccountState{
		release:          inputs.release,
		bindings:         append([]zcodeAccountBinding(nil), inputs.bindings...),
		acceptedBindings: append([]zcodeAccountBinding(nil), inputs.bindings...),
		plans:            map[string]*zcodeStartPlanState{},
		changed:          make(chan struct{}), refresh: make(chan struct{}, 1),
	}
	for _, binding := range s.bindings {
		if !binding.rule.isStartPlan() {
			continue
		}
		entitlement, ok := results[binding.legacyID]
		if !ok {
			entitlement = zcodeUnknownEntitlement
		}
		plan := &zcodeStartPlanState{
			credentialFingerprint: zcodeSHA256Hex(binding.startPlanCredential()),
			entitlement:           entitlement,
		}
		plan.scheduleNext(now)
		s.plans[binding.legacyID] = plan
	}
	return s
}

// binding returns the accepted binding for accountID. It reads only the last
// app-server-accepted generation, not a newer pending one.
func (s *zcodeAccountState) binding(accountID string) (zcodeAccountBinding, bool) {
	if s == nil {
		return zcodeAccountBinding{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, binding := range s.acceptedBindings {
		if binding.accountID == accountID {
			return binding, true
		}
	}
	return zcodeAccountBinding{}, false
}

func (s *zcodeAccountState) bindingsSnapshot() []zcodeAccountBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]zcodeAccountBinding(nil), s.bindings...)
}

func (s *zcodeAccountState) broadcastLocked() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

func (s *zcodeAccountState) changedLocked() {
	s.generation++
	s.broadcastLocked()
}

func (s *zcodeAccountState) currentRelease() zcodeBuiltinRelease {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.release
}

func (s *zcodeAccountState) replaceRelease(release zcodeBuiltinRelease, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if release.basedOn == s.release.basedOn {
		return false
	}
	s.release = release
	s.changedLocked()
	for _, plan := range s.plans {
		deadline := now
		plan.retryIndex = 0
		plan.nextCheck = &deadline
	}
	return true
}

// reconcileBindings invalidates results when their effective credential changes.
// It also admits newly signed-in plans and removes plans that lost all credentials.
// Selection, team project, and entitlement changes also trigger reconciliation.
func (s *zcodeAccountState) reconcileBindings(bindings []zcodeAccountBinding, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.EqualFunc(s.bindings, bindings, zcodeSameBindingIdentity) {
		s.changedLocked()
	}
	s.bindings = bindings
	active := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		if !binding.rule.isStartPlan() {
			continue
		}
		active[binding.legacyID] = true
		fingerprint := zcodeSHA256Hex(binding.startPlanCredential())
		plan := s.plans[binding.legacyID]
		if plan != nil && plan.credentialFingerprint == fingerprint {
			continue
		}
		s.changedLocked()
		deadline := now
		s.plans[binding.legacyID] = &zcodeStartPlanState{
			credentialFingerprint: fingerprint, requiredGeneration: s.generation,
			entitlement: zcodeUnknownEntitlement, nextCheck: &deadline,
		}
	}
	for id := range s.plans {
		if !active[id] {
			delete(s.plans, id)
			s.changedLocked()
		}
	}
}

func zcodeSameEntitlement(a, b zcodeAccountEntitlement) bool {
	if a.Availability != b.Availability || a.UnavailableReason != b.UnavailableReason ||
		(a.Models == nil) != (b.Models == nil) || !slices.Equal(a.Models, b.Models) ||
		(a.EffectiveAt == nil) != (b.EffectiveAt == nil) {
		return false
	}
	return a.EffectiveAt == nil || *a.EffectiveAt == *b.EffectiveAt
}

// zcodeSameBindingIdentity compares the fields whose change requires a new
// account snapshot: identity, selection, inline credential, team project, and entitlement.
func zcodeSameBindingIdentity(a, b zcodeAccountBinding) bool {
	if a.accountID != b.accountID || a.legacyID != b.legacyID || a.current != b.current || a.configKey() != b.configKey() {
		return false
	}
	if (a.team == nil) != (b.team == nil) {
		return false
	}
	if a.team != nil && *a.team != *b.team {
		return false
	}
	return zcodeSameEntitlement(a.entitlement, b.entitlement)
}

// isSettled reports whether an entitlement is current at now and needs no
// retry: available, unavailable, or pending with a future effective time.
func (e zcodeAccountEntitlement) isSettled(now time.Time) bool {
	switch e.Availability {
	case zcodeAvailabilityAvailable, zcodeAvailabilityUnavailable:
		return true
	case zcodeAvailabilityPending:
		return e.EffectiveAt != nil && *e.EffectiveAt > zcodeTimeSeconds(now)
	default:
		return false
	}
}

func (s *zcodeAccountState) learnLocked(id string, entitlement zcodeAccountEntitlement, now time.Time) {
	plan := s.plans[id]
	if plan == nil {
		return
	}
	if entitlement.Availability == zcodeAvailabilityUnknown && plan.entitlement.isSettled(now) {
		return
	}
	if !zcodeSameEntitlement(plan.entitlement, entitlement) {
		plan.entitlement = entitlement
		s.changedLocked()
		plan.requiredGeneration = s.generation
	}
}

// completeChecks accepts only results for the credential that remains current.
func (s *zcodeAccountState) completeChecks(bindings []zcodeAccountBinding, results map[string]zcodeAccountEntitlement, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, binding := range bindings {
		plan := s.plans[binding.legacyID]
		if plan == nil || plan.credentialFingerprint != zcodeSHA256Hex(binding.startPlanCredential()) {
			continue
		}
		entitlement, ok := results[binding.legacyID]
		if !ok {
			entitlement = zcodeUnknownEntitlement
		}
		s.learnLocked(binding.legacyID, entitlement, now)
		plan.scheduleNext(now)
		// Scheduling can end an immediate check without changing its unknown
		// result. Wake requests waiting for that check as well as snapshot changes.
		s.broadcastLocked()
	}
}

// scheduleNext retains the finite retry budget for transient failures. A future
// effective time is a separate trigger and starts a new budget when it arrives.
func (p *zcodeStartPlanState) scheduleNext(now time.Time) {
	p.nextCheck = nil
	if p.entitlement.isSettled(now) {
		if p.entitlement.Availability == zcodeAvailabilityPending {
			p.retryIndex = 0
		}
		return
	}
	if p.retryIndex < len(zcodeStartPlanRecheckDelays) {
		deadline := now.Add(zcodeStartPlanRecheckDelays[p.retryIndex])
		p.retryIndex++
		p.nextCheck = &deadline
	}
}

func zcodeTimeSeconds(now time.Time) float64 { return float64(now.UnixMilli()) / 1000 }

func (p *zcodeStartPlanState) due(now time.Time) bool {
	if p.nextCheck != nil {
		return !now.Before(*p.nextCheck)
	}
	return p.entitlement.Availability == zcodeAvailabilityPending && p.retryIndex == 0 &&
		p.entitlement.EffectiveAt != nil && *p.entitlement.EffectiveAt <= zcodeTimeSeconds(now)
}

func (s *zcodeAccountState) dueStartPlans(now time.Time) []zcodeAccountBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []zcodeAccountBinding
	for _, binding := range s.bindings {
		if plan := s.plans[binding.legacyID]; plan != nil && plan.due(now) {
			due = append(due, binding)
		}
	}
	return due
}

func (s *zcodeAccountState) nextDelay(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	delay := zcodeAccountPollInterval
	for _, plan := range s.plans {
		if plan.due(now) {
			return 0
		}
		if plan.nextCheck != nil {
			delay = min(delay, max(0, plan.nextCheck.Sub(now)))
		}
		if plan.entitlement.Availability == zcodeAvailabilityPending && plan.entitlement.EffectiveAt != nil {
			seconds := *plan.entitlement.EffectiveAt - zcodeTimeSeconds(now)
			// Compare before converting, so a remote far-future time cannot overflow.
			if seconds > 0 && seconds < delay.Seconds() {
				delay = time.Duration(seconds * float64(time.Second))
			}
		}
	}
	return delay
}

func (s *zcodeAccountState) credentialAccepted(id, credential string, usage bool) (bool, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plan := s.plans[id]
	if plan == nil {
		return false, nil
	}
	if plan.credentialFingerprint != zcodeSHA256Hex(credential) || s.pushedGeneration < plan.requiredGeneration {
		return false, s.changed
	}
	if usage || (plan.entitlement.Availability == zcodeAvailabilityAvailable && (plan.entitlement.Models == nil || len(plan.entitlement.Models) > 0)) {
		return true, s.changed
	}
	if plan.entitlement.Availability == zcodeAvailabilityUnknown && plan.retryIndex == 0 && plan.nextCheck != nil {
		return false, s.changed
	}
	return false, nil
}

func (s *zcodeAccountState) requestRefresh() {
	select {
	case s.refresh <- struct{}{}:
	default:
	}
}

func (s *zcodeAccountState) unpushed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation != s.pushedGeneration
}

// payload identifies every changed generation independently of acknowledgement
// success. Retrying the same generation is idempotent.
func (s *zcodeAccountState) payload(baseRevision string) (zcodeAccountProviderPayload, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	revision := baseRevision
	if s.generation > 0 {
		revision += "#" + strconv.Itoa(s.generation)
	}
	entitlements := make(map[string]zcodeAccountEntitlement, len(s.plans))
	for id, plan := range s.plans {
		entitlements[id] = plan.entitlement
	}
	return newZCodeAccountProviderPayload(s.bindings, s.release.basedOn, revision, entitlements), s.generation
}

// accepted publishes the bindings carried by an acknowledged payload. The
// accepted generation advances atomically with the bindings it carries. A
// regression to an older generation never replaces newer accepted bindings.
func (s *zcodeAccountState) accepted(generation int, bindings []zcodeAccountBinding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushedGeneration = max(s.pushedGeneration, generation)
	if generation >= s.acceptedGeneration {
		s.acceptedGeneration = generation
		s.acceptedBindings = append([]zcodeAccountBinding(nil), bindings...)
	}
	s.broadcastLocked()
}
