package agenttest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/leapmux/leapmux/util/validate"
)

// SettingsRefresh records the arguments of a PersistSettingsRefresh call.
type SettingsRefresh struct {
	Model          string
	Effort         string
	PermissionMode string
	Options        map[string]string
}

// ModeChange records the args of a NotifyPermissionModeChanged call.
type ModeChange struct {
	Old string
	New string
}

// Sink is a test implementation of ProviderServices that records calls.
type Sink struct {
	todoItems          []todoevents.Item
	planUpdates        []PlanUpdateRecord
	outputQueue        agent.OutputQueue
	childLifetime      *testChildSinkLifetime
	initialUserMessage agent.InitialUserMessage
	// nativeChildKey belongs to this sink's direct parent and uses that parent's childSinkMu.
	nativeChildKey string
	// PersistErr controls storage refusal. A test may change it only while no
	// write runs, because the write path reads it without a separate lock.
	PersistErr error
	// Plugin optionally supplies the provider plugin so PersistNotification can
	// derive native error landmarks via Plugin.Classify, mirroring OutputHandler.
	Plugin             agent.Provider
	mu                 sync.Mutex
	messages           []Message
	notifications      []Message
	refusedTurnEnds    []error
	progress           []agent.ProgressUpdate
	progressCount      agent.ProgressCounter
	sessionIDs         []string
	resumeHandles      []string
	sessionFact        atomic.Pointer[testSessionFact]
	sessionObservation *sinkSessionObservationWriter
	transcriptScope    *testTranscriptScope
	permissionModes    []string
	modeChanges        []ModeChange
	settingsRefreshes  []SettingsRefresh
	sessionInfos       []map[string]interface{}

	nativeReplyTurns        []agent.NativeReplyTurn
	nativeReplyRetirements  map[agent.NativeInputReceipt]leapmuxv1.AgentInputTurnOutcome
	nativeControlInputs     []agent.NativeControlInputs
	nativeInputTurnBindings map[agent.NativeInputReceipt]string
	// leapMuxNotifications holds every PersistLeapMuxNotification payload in
	// arrival order. These are the worker's OWN notification envelopes, which no
	// provider writes, so a test reads the meaning rather than provider bytes.
	leapMuxNotifications []map[string]interface{}
	openSpans            []SpanOpen
	closedSpans          []string
	// TurnActiveCalls records each SetTurnState value in order.
	// A provider must publish its turn-end envelope before it clears the active flag.
	// A missing or early clear can leave the agent busy forever.
	TurnActiveCalls []bool
	// turnKinds records the queue classification that accompanied each turn
	// state.
	turnStates []agent.TurnState
	// requeuedInputs records each RequeueDroppedInput call in order, including repeats.
	// The Worker ignores a repeated drop.
	// The test sink retains repeats so a test can detect the provider defect.
	requeuedInputs   []RequeuedInput
	steerEchoReports []SteerEchoReport
	steerResolutions []agent.SteerResolution
	// RequeueErr makes RequeueDroppedInput return an error instead of recording the call.
	// The provider must report that the queue refused the input.
	// Set this field at construction. Reads require no lock.
	RequeueErr error
	// turnLifecycle interleaves the turn-end envelope with the turn-flag
	// transitions, which the two slices above cannot show apart. See
	// TurnLifecycle.
	turnLifecycle      []string
	reservedColorSpans []SpanOpen
	// tracker is the REAL span engine. Delegating to it is what keeps this
	// double from drifting from the behavior it stands in for.
	tracker        spantrack.SpanTracker
	resetSpanCount int
	turnSeqs       []uint64
	statusActives  []string
	// goals records each UpsertGoal in arrival order. goalClears counts ClearGoal calls.
	// Both fields retain neutral GoalUpdate values.
	// A parser test can check the meaning without reading native protocol bytes.
	goals       []agent.GoalUpdate
	currentGoal *agent.GoalUpdate
	goalClears  int
	// goalClearSnapshots records the snapshot flag of every ClearGoal, in order.
	// The count alone cannot tell a restatement from a real removal, and that is
	// the whole distinction the flag exists to carry.
	goalClearSnapshots         []bool
	goalCapabilityPublishes    int
	inputProcessStatePublishes int
	autoSchedules              []agent.AutoRetrySchedule
	autoCancels                []leapmuxv1.AgentInputKind
	planModeToolUses           sync.Map
	// childSinkMu + children let Sink serve ChildSink as a per-child Sink
	// so provider tests can assert what got routed into a subagent transcript.
	childSinkMu sync.Mutex
	children    map[childSinkIdentity]*Sink
	childIDMu   sync.Mutex
	childIDVal  string
	// spawnSpans records this sink's direct children under childSinkMu.
	// The Worker requires the same direct parent when it reads a child row.
	spawnSpans map[string]string
	// registryRoot links a child sink to the sink whose registry it shares.
	// Production keys every registry row by the ROOT agent (the sink's
	// rootAgentID), so a grandchild's row is physically the root's: a child
	// sink reads and writes the same registry its root does. Nil on the root
	// itself, which is its own registry.
	registryRoot *Sink
	// bgTasks records the latest registry state per row key (owner == this sink).
	bgTasks map[string]bgTaskRow
	// bgTaskStatuses records distinct status values per row key, in order.
	// A fast-exiting shell can Close before a test reads bgTasks, so the
	// trail is the only way to prove Running landed first. Duplicate writes
	// (no-op upsert, absorbed reject) are skipped so length asserts stay
	// meaningful.
	bgTaskStatuses map[string][]bgtask.Status
	// OnUpsertBackgroundTask runs before UpsertBackgroundTask takes the lock.
	// A test can pause a provider's update after child registration.
	// Set this hook before the first upsert.
	OnUpsertBackgroundTask func(task bgtask.Upsert)
	// OnCloseBackgroundTask runs before CloseBackgroundTask takes the lock.
	// A test can observe the process state when a row reaches its final status.
	// Set this hook before the first close.
	OnCloseBackgroundTask func(rowKey string, status bgtask.Status)
	// revivedTasks records every row key ReviveBackgroundTask actually reopened,
	// in order. The effect alone cannot prove the call: a revive leaves the row
	// running, which is also how it looked before it ever finished.
	revivedTasks []string
	// ReviveErr makes ReviveBackgroundTask return an error without reopening the row.
	// A test can reach the failure path where a late message cannot reopen a finished task.
	// Set this field at construction. Reads require no lock.
	ReviveErr error
	// LookupErr, when set, is what LookupBackgroundTask returns instead of an
	// answer -- the "registry unreadable" third case, which a miss cannot stand
	// in for. Read without the lock: set at construction.
	LookupErr error
	// lookups counts the LookupBackgroundTask calls for each row key, so a test
	// can prove that a caller keeps an answer rather than reading it again.
	// Guarded by bgTasksMu.
	lookups map[string]int
	// SpawnSpanErr makes ChildSpawnSpan return an error instead of a span.
	// This differs from a missing child, as LookupErr differs from a missing registry row.
	// A restart test can check the path where the spawn span cannot be read.
	// Set this field at construction. Reads require no lock.
	SpawnSpanErr error
	// GroupLabelErr makes LookupBackgroundTaskGroupLabel return an error, the
	// "registry unreadable" answer, which a miss cannot stand in for.
	// GroupRowKeysErr makes ListBackgroundTaskGroupRowKeys return an error, and
	// GroupRelabelErr makes RelabelBackgroundTaskGroup refuse its write and
	// change no row. A group method of a child sink fails with the knob of the
	// child or of its registry root (groupErr), because both read the root's
	// registry, as a child of the real Worker reads the same table. Set these
	// fields at construction. Reads require no lock.
	GroupLabelErr   error
	GroupRowKeysErr error
	GroupRelabelErr error
	// bgTaskNextOrder is the insertion order of the row that the fake inserted
	// last (bgTaskRow). Guarded by bgTasksMu.
	bgTaskNextOrder uint64
	// groupRelabels records every RelabelBackgroundTaskGroup call, in order.
	// Guarded by bgTasksMu.
	groupRelabels []GroupRelabel
	bgTasksMu     sync.Mutex
	// SuppressNotificationBroadcast makes PersistNotification report false. It
	// simulates the service layer that folds a changing notification into an
	// existing thread tail. The zero value reports a broadcast.
	SuppressNotificationBroadcast bool
	// Native record identities include their original provider session.
	messageKeys map[nativeMessageIdentity]int
	turnEndKeys map[nativeMessageIdentity]struct{}
	// retractedKeys holds the eviction receipts: a retained key never reinserts.
	retractedKeys map[nativeMessageIdentity]struct{}
	retractions   []MessageRetraction
}

type nativeMessageIdentity struct{ sessionID, key string }

// MessageRetraction records one RetractMessagesByIdempotencyKey call and the
// stored rows it removed, in recorded-position sequence order.
type MessageRetraction struct {
	AgentSessionID string
	Keys           []string
	Seqs           []int64
}

// Sink implements the service facets. A test passes it to a provider through
// NewProviderServices, as the production sink does.
var _ agent.ServiceFacets = (*Sink)(nil)

type Message struct {
	// stored distinguishes committed rows from the failed attempts in Messages.
	stored               bool
	Source               leapmuxv1.MessageSource
	AgentSessionID       string
	NativeInputID        string
	NativeTurnID         string
	InputTurnOutcome     leapmuxv1.AgentInputTurnOutcome
	IdempotencyKey       string
	Content              []byte
	SupplementalContent  []byte
	Metadata             []byte
	SupplementalRevision int64
	Completion           agent.MessageCompletion
	TranscriptOnly       bool
	// Retracted marks a committed row that a native eviction later deleted.
	// The fake keeps the attempt visible at its recorded position.
	Retracted       bool
	ParentSpanID    string
	ConnectorSpanID string
	SpanID          string
	SpanType        string
	Opening         bool
	Closing         bool
	ExtraOpens      []agent.SpanOpen
	ExtraCloses     []string
	SpanColor       int32
	LandmarkKind    leapmuxv1.LandmarkKind
	// NoSpan mirrors SpanInfo.NoSpan.
	// The row carries a span ID but owns no span.
	// Its span_color stays zero. Persistence must not copy a color from the connector.
	NoSpan bool
	// TurnEnd is set on entries recorded by PersistTurnEnd so tests can
	// distinguish the turn-end divider from regular AGENT messages
	// without inspecting the inner content.
	TurnEnd bool
	// SpansOpenAtPersist records the open spans when the message reaches persistence.
	// The Worker derives span_lines from the same state.
	// Persist tool_use before its span opens, with empty span_lines.
	// Persist tool_result while its span remains open, with connector_end.
	SpansOpenAtPersist []SpanOpen
}

// Stored distinguishes a committed row from a refused write attempt.
func (message Message) Stored() bool { return message.stored }

type SpanOpen struct {
	SpanID       string
	ParentSpanID string
}

// liveSpansLocked snapshots the spans the REAL tracker holds open, in column
// order. The service layer derives a row's span_lines from exactly that state,
// so this is the observable that pins the ordering rule a provider must follow.
func (s *Sink) liveSpansLocked() []SpanOpen {
	return openSpanSnapshot(&s.tracker)
}

func openSpanSnapshot(tracker *spantrack.SpanTracker) []SpanOpen {
	active := tracker.ActiveSpans()
	if len(active) == 0 {
		return nil
	}
	open := make([]SpanOpen, 0, len(active))
	for _, a := range active {
		open = append(open, SpanOpen{SpanID: a.SpanID, ParentSpanID: tracker.ParentOf(a.SpanID)})
	}
	return open
}

// PersistMessage records each write attempt. Set PersistErr to exercise the provider's failure path.
// Failed attempts remain observable but claim no native message key.
func (s *Sink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistMessageLocked(source, content, span, false)
}

// persistMessageLocked records failed attempts but claims only successful native keys. The caller holds mu.
func (s *Sink) persistMessageLocked(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo, turnEnd bool) error {
	if err := agent.ValidateMessageCompletion(content); err != nil {
		return err
	}
	if !agent.StorableLandmarkKind(content.LandmarkKind) {
		return fmt.Errorf("message cannot store landmark kind %d", content.LandmarkKind)
	}
	owner, err := s.capturedOwnerLocked(content)
	if err != nil {
		return err
	}
	if err := agent.ValidateIncomingMessageMetadata(content.Metadata); err != nil {
		return err
	}
	identity := s.messageIdentityLocked(content)
	if identity.key != "" {
		if _, retracted := s.retractedKeys[identity]; retracted {
			// A retained key never reinserts, exactly as CreateMessage skips it.
			return nil
		}
		if s.PersistErr == nil {
			if _, exists := s.messageKeys[identity]; exists {
				return nil
			}
			if s.messageKeys == nil {
				s.messageKeys = make(map[nativeMessageIdentity]int)
			}
			s.messageKeys[identity] = len(s.messages)
		}
	}
	currentSessionID := s.currentSessionIDLocked()
	liveCurrent := owner == nil && (currentSessionID == "" || content.AgentSessionID == "" || content.AgentSessionID == currentSessionID) ||
		owner != nil && owner.spanCurrentLocked()
	var spans []SpanOpen
	if liveCurrent && (owner == nil || owner.captureMode.usesLiveSpanSnapshot()) {
		spans = s.liveSpansLocked()
	} else if owner != nil {
		spans = slices.Clone(owner.spans)
	}
	s.messages = append(s.messages, Message{Source: source, AgentSessionID: identity.sessionID, IdempotencyKey: identity.key, Content: append([]byte(nil), content.Original...), SupplementalContent: append([]byte(nil), content.Supplemental...),
		NativeInputID: content.NativeInputID, NativeTurnID: content.NativeTurnID, InputTurnOutcome: content.InputTurnOutcome,
		stored:   s.PersistErr == nil,
		Metadata: append([]byte(nil), content.Metadata...), Completion: content.Completion, ParentSpanID: span.ParentSpanID, ConnectorSpanID: span.ConnectorSpanID, SpanID: span.SpanID, SpanType: span.SpanType, Opening: span.Opening, Closing: span.Closing, ExtraOpens: slices.Clone(span.ExtraOpens), ExtraCloses: slices.Clone(span.ExtraCloses), SpanColor: span.SpanColor, LandmarkKind: content.LandmarkKind, NoSpan: span.NoSpan, TurnEnd: turnEnd, SpansOpenAtPersist: spans,
		TranscriptOnly: owner != nil && !owner.currentLocked()})
	if s.PersistErr == nil {
		if liveCurrent {
			transition := span.Transition()
			if !transition.IsZero() {
				_, _ = s.tracker.Commit(transition, func() error { return nil })
				for _, open := range transition.Open {
					s.openSpans = append(s.openSpans, SpanOpen{SpanID: open.SpanID, ParentSpanID: open.ParentSpanID})
				}
				s.closedSpans = append(s.closedSpans, transition.Close...)
			}
		}
		content.WriteReceipt.RecordStoredMessage(int64(len(s.messages)))
		content.WriteReceipt.RecordStoredWrite(true)
	}
	return s.PersistErr
}

func (s *Sink) capturedOwnerLocked(content agent.MessageContent) (*testTranscriptOwner, error) {
	if content.Publication == nil {
		return nil, nil
	}
	owner, valid := content.Publication.Owner().(*testTranscriptOwner)
	if !valid || owner == nil || owner.sink != s || owner.key.sessionID != content.AgentSessionID {
		return nil, errors.New("the captured transcript owner does not match its destination")
	}
	return owner, nil
}

// messageIdentityLocked uses the message's native session or the sink's current session. The caller holds mu.
func (s *Sink) messageIdentityLocked(content agent.MessageContent) nativeMessageIdentity {
	identity := nativeMessageIdentity{sessionID: content.AgentSessionID, key: content.IdempotencyKey}
	if identity.sessionID == "" && content.Publication == nil {
		identity.sessionID = s.currentSessionIDLocked()
	}
	return identity
}

// currentSessionIDLocked returns the current native session. The caller holds mu.
func (s *Sink) currentSessionIDLocked() string {
	session := s.sessionFact.Load()
	if session == nil {
		return ""
	}
	return session.id
}

func (s *Sink) EnrichMessage(change agent.MessageEnrichment) (bool, error) {
	if err := agent.ValidateMessageCompletion(agent.MessageContent{Completion: change.Completion}); err != nil {
		return false, err
	}
	if change.SpanID == "" && change.Seq == 0 || change.Seq < 0 || change.PreviousRevision < 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sessionID := change.AgentSessionID
	if sessionID == "" && change.Publication == nil {
		sessionID = s.currentSessionIDLocked()
	}
	if change.Publication != nil {
		if _, err := s.capturedOwnerLocked(agent.MessageContent{Publication: change.Publication, AgentSessionID: change.AgentSessionID}); err != nil {
			return false, err
		}
		sessionID = change.AgentSessionID
	}
	if s.PersistErr != nil {
		return false, s.PersistErr
	}
	for index := len(s.messages) - 1; index >= 0; index-- {
		if change.Seq > 0 && change.Seq != int64(index+1) {
			continue
		}
		message := &s.messages[index]
		if !message.stored || message.Retracted {
			continue
		}
		if message.AgentSessionID != sessionID {
			continue
		}
		if message.SpanID == change.SpanID && message.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
			// The real sink asks whether the supplement SAYS anything new, not
			// whether its bytes differ. See JSONCanonicalEqual.
			if agent.JSONCanonicalEqual(message.SupplementalContent, change.SupplementalContent) && (change.Completion == "" || change.Completion == message.Completion) {
				return false, nil
			}
			if bytes.Equal(message.Content, change.OriginalContent) && message.SupplementalRevision == change.PreviousRevision {
				message.SupplementalContent = append([]byte(nil), change.SupplementalContent...)
				if change.Completion != "" {
					message.Completion = change.Completion
				}
				message.SupplementalRevision++
				change.WriteReceipt.RecordStoredEnrichment(change.PreviousRevision, message.SupplementalRevision, change.SupplementalContent)
				return true, nil
			}
			break
		}
	}
	return false, nil
}

func (s *Sink) ReadMessageByIdempotencyKey(sessionID, idempotencyKey string) (*agent.StoredMessage, error) {
	if idempotencyKey == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, found := s.messageKeys[nativeMessageIdentity{sessionID: sessionID, key: idempotencyKey}]
	if !found {
		return nil, nil
	}
	if index < 0 || index >= len(s.messages) || !s.messages[index].stored || s.messages[index].AgentSessionID != sessionID || s.messages[index].IdempotencyKey != idempotencyKey {
		return nil, errors.New("the recorded native message index is invalid")
	}
	return s.storedSpanRow(index), nil
}

// RetractMessagesByIdempotencyKey records eviction receipts and marks the
// matching stored rows retracted. A duplicate key claims nothing new. A
// captured content whose owner no longer matches this sink refuses the claim.
func (s *Sink) RetractMessagesByIdempotencyKey(captured agent.MessageContent, keys []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.capturedOwnerLocked(captured); err != nil {
		return err
	}
	base := s.messageIdentityLocked(captured)
	record := MessageRetraction{AgentSessionID: base.sessionID, Keys: append([]string(nil), keys...)}
	for _, key := range keys {
		if key == "" {
			continue
		}
		identity := nativeMessageIdentity{sessionID: base.sessionID, key: key}
		if _, exists := s.retractedKeys[identity]; exists {
			continue
		}
		if s.retractedKeys == nil {
			s.retractedKeys = make(map[nativeMessageIdentity]struct{})
		}
		s.retractedKeys[identity] = struct{}{}
		if index, stored := s.messageKeys[identity]; stored {
			s.messages[index].Retracted = true
			delete(s.messageKeys, identity)
			record.Seqs = append(record.Seqs, int64(index+1))
		}
	}
	s.retractions = append(s.retractions, record)
	return nil
}

// IsMessageRetracted reports a retained eviction receipt for one key in the
// captured scope. An empty key is never retracted.
func (s *Sink) IsMessageRetracted(captured agent.MessageContent, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.capturedOwnerLocked(captured); err != nil {
		return false, err
	}
	identity := s.messageIdentityLocked(captured)
	identity.key = key
	_, retracted := s.retractedKeys[identity]
	return retracted, nil
}

// Retractions returns a snapshot of every RetractMessagesByIdempotencyKey
// call in order, with the stored-row sequences each call removed.
func (s *Sink) Retractions() []MessageRetraction {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]MessageRetraction(nil), s.retractions...)
}

func (s *Sink) ReadToolRequest(spanID string) (*agent.StoredMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index, message := range s.messages {
		if s.spanRowMatches(message, spanID) {
			return s.storedSpanRow(index), nil
		}
	}
	return nil, nil
}

func (s *Sink) ReadToolResult(spanID string) (*agent.StoredMessage, error) {
	s.mu.Lock()
	sessionID := s.currentSessionIDLocked()
	s.mu.Unlock()
	return s.ReadToolResultForSession(spanID, sessionID)
}

func (s *Sink) ReadToolResultForSession(spanID, sessionID string) (*agent.StoredMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := len(s.messages) - 1; index >= 0; index-- {
		message := s.messages[index]
		if message.stored && !message.Retracted && spanID != "" && message.SpanID == spanID && message.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT && message.AgentSessionID == sessionID {
			return s.storedSpanRow(index), nil
		}
	}
	return nil, nil
}

func (s *Sink) ReadToolResultBySeq(seq int64) (*agent.StoredMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= 0 || seq > int64(len(s.messages)) {
		return nil, nil
	}
	message := s.messages[seq-1]
	if !message.stored || message.Retracted || message.Source != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT || message.SpanID == "" {
		return nil, nil
	}
	return s.storedSpanRow(int(seq - 1)), nil
}

func (s *Sink) spanRowMatches(message Message, spanID string) bool {
	return message.stored && !message.Retracted && spanID != "" && message.SpanID == spanID && message.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT && message.AgentSessionID == s.currentSessionIDLocked()
}

// storedSpanRow copies a committed row. The fake uses recorded positions as
// sequence IDs, including gaps from failed attempts. The caller holds mu.
func (s *Sink) storedSpanRow(index int) *agent.StoredMessage {
	message := s.messages[index]
	return &agent.StoredMessage{Seq: int64(index + 1), Revision: message.SupplementalRevision, Content: agent.MessageContent{
		AgentSessionID: message.AgentSessionID, IdempotencyKey: message.IdempotencyKey, Completion: message.Completion, Original: append([]byte(nil), message.Content...), Supplemental: append([]byte(nil), message.SupplementalContent...), Metadata: append([]byte(nil), message.Metadata...),
	}}
}

func (s *Sink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	return s.persistTurnEnd(content, span, true)
}

func (s *Sink) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	return s.persistTurnEnd(content, span, false)
}

func (s *Sink) persistTurnEnd(content agent.MessageContent, span agent.SpanInfo, publish bool) error {
	content.LandmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.capturedOwnerLocked(content); err != nil {
		return err
	}
	if content.Completion == "" {
		method := "PersistTurnEnd"
		if !publish {
			method = "PersistTurnEndUnpublished"
		}
		err := fmt.Errorf("agenttest.Sink.%s: turn-end message has empty completion", method)
		s.refusedTurnEnds = append(s.refusedTurnEnds, err)
		return err
	}
	if !publish {
		return s.persistMessageLocked(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span, false)
	}
	identity := s.messageIdentityLocked(content)
	if identity.key != "" && s.PersistErr == nil {
		if _, exists := s.turnEndKeys[identity]; exists {
			return nil
		}
	}
	err := s.persistMessageLocked(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span, true)
	if err != nil {
		return err
	}
	if identity.key != "" {
		if s.turnEndKeys == nil {
			s.turnEndKeys = make(map[nativeMessageIdentity]struct{})
		}
		s.turnEndKeys[identity] = struct{}{}
	}
	content.WriteReceipt.RecordStoredWrite(true)
	s.turnLifecycle = append(s.turnLifecycle, "turn_end")
	return nil
}

// RefusedTurnEnds returns every turn end that this sink or any of its child
// sinks refused for an empty completion.
func (s *Sink) RefusedTurnEnds() []error {
	s.mu.Lock()
	out := slices.Clone(s.refusedTurnEnds)
	s.mu.Unlock()

	s.childSinkMu.Lock()
	children := make([]*Sink, 0, len(s.children))
	for _, c := range s.children {
		children = append(children, c)
	}
	s.childSinkMu.Unlock()

	for _, c := range children {
		out = append(out, c.RefusedTurnEnds()...)
	}
	return out
}

func (s *Sink) SetNativeControlInputs(binding agent.NativeControlInputs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding.InputIDs = slices.Clone(binding.InputIDs)
	s.nativeControlInputs = append(s.nativeControlInputs, binding)
	return nil
}

func (s *Sink) NativeControlInputBindings() []agent.NativeControlInputs {
	s.mu.Lock()
	defer s.mu.Unlock()
	bindings := slices.Clone(s.nativeControlInputs)
	for i := range bindings {
		bindings[i].InputIDs = slices.Clone(bindings[i].InputIDs)
	}
	return bindings
}

func (s *Sink) PublishNativeReplyTurn(turn agent.NativeReplyTurn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn.Items = slices.Clone(turn.Items)
	turn.Inputs = slices.Clone(turn.Inputs)
	s.nativeReplyTurns = append(s.nativeReplyTurns, turn)
	return nil
}

func (s *Sink) NativeReplyTurns() []agent.NativeReplyTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	turns := slices.Clone(s.nativeReplyTurns)
	for i := range turns {
		turns[i].Items = slices.Clone(turns[i].Items)
		turns[i].Inputs = slices.Clone(turns[i].Inputs)
	}
	return turns
}

func (s *Sink) BindNativeInputTurn(receipt agent.NativeInputReceipt, turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeInputTurnBindings == nil {
		s.nativeInputTurnBindings = make(map[agent.NativeInputReceipt]string)
	}
	s.nativeInputTurnBindings[receipt] = turnID
	return nil
}

func (s *Sink) NativeInputTurnBindings() map[agent.NativeInputReceipt]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.nativeInputTurnBindings)
}
func (s *Sink) RetireNativeInputTurn(receipt agent.NativeInputReceipt, outcome leapmuxv1.AgentInputTurnOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeReplyRetirements == nil {
		s.nativeReplyRetirements = make(map[agent.NativeInputReceipt]leapmuxv1.AgentInputTurnOutcome)
	}
	s.nativeReplyRetirements[receipt] = outcome
	return nil
}

func (s *Sink) NativeReplyRetirements() map[agent.NativeInputReceipt]leapmuxv1.AgentInputTurnOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.nativeReplyRetirements)
}

// SetTurnState records the provider's turn flag transitions in order, so a
// provider test can assert the exact sequence it published.
func (s *Sink) SetTurnState(state agent.TurnState, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previousActive := len(s.TurnActiveCalls) > 0 && s.TurnActiveCalls[len(s.TurnActiveCalls)-1]
	if s.transcriptScope == nil || previousActive != state.Active {
		s.transcriptScope = &testTranscriptScope{active: state.Active}
	}
	s.TurnActiveCalls = append(s.TurnActiveCalls, state.Active)
	s.turnStates = append(s.turnStates, state)
	s.turnSeqs = append(s.turnSeqs, seq)
	s.turnLifecycle = append(s.turnLifecycle, fmt.Sprintf("turn_active:%t", state.Active))
}

// RequeuedInput is one steer that a provider handed back through
// RequeueDroppedInput.
type RequeuedInput struct {
	// Request is the steer request that the provider handed back.
	Request agent.SteerRequest
	// TurnActive is the last turn state that the provider published before the
	// call, and false when it published none.
	TurnActive bool
}

// RequeueDroppedInput records the steer that the provider handed back. It also
// records the call in TurnLifecycle as `requeue:<input id>`, so a test can
// assert that the input reached the queue before the turn ended.
func (s *Sink) RequeueDroppedInput(dropped agent.SteerRequest) error {
	if s.RequeueErr != nil {
		return s.RequeueErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := len(s.TurnActiveCalls) > 0 && s.TurnActiveCalls[len(s.TurnActiveCalls)-1]
	s.requeuedInputs = append(s.requeuedInputs, RequeuedInput{Request: dropped, TurnActive: active})
	s.turnLifecycle = append(s.turnLifecycle, "requeue:"+dropped.InputID)
	return nil
}

// SteerEchoReport records one delivery outcome from the provider.
type SteerEchoReport struct {
	Outcome agent.SteerOutcome
	Count   int
}

func (s *Sink) OutputQueue() *agent.OutputQueue { return &s.outputQueue }

// A standalone provider test sink has no Worker process registry generation.
func (*Sink) CaptureBackgroundTaskExit(bool) func() error     { return nil }
func (*Sink) CaptureBackgroundTaskStartFailure() func() error { return nil }

func (s *Sink) CaptureSteerReport(count int, outcome agent.SteerOutcome) func() error {
	return func() error {
		s.mu.Lock()
		err := s.PersistErr
		s.mu.Unlock()
		if err != nil {
			return err
		}
		switch outcome {
		case agent.SteerOutcomeEchoed:
			s.ReportSteersEchoed(count)
		case agent.SteerOutcomeDropped:
			s.ReportSteersDropped(count)
		case agent.SteerOutcomeUncertain:
			s.ReportSteersUncertain(count)
		default:
			return fmt.Errorf("invalid steer outcome: %d", outcome)
		}
		return nil
	}
}

func (s *Sink) CaptureSteerResolution(resolution agent.SteerResolution) func() error {
	return func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.PersistErr != nil {
			return s.PersistErr
		}
		s.steerResolutions = append(s.steerResolutions, resolution)
		return nil
	}
}

func (s *Sink) SteerResolutions() []agent.SteerResolution {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.steerResolutions)
}

func (s *Sink) ReportSteersEchoed(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steerEchoReports = append(s.steerEchoReports, SteerEchoReport{Outcome: agent.SteerOutcomeEchoed, Count: count})
	s.turnLifecycle = append(s.turnLifecycle, fmt.Sprintf("steer-echoed:%d", count))
}

func (s *Sink) ReportSteersDropped(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steerEchoReports = append(s.steerEchoReports, SteerEchoReport{Outcome: agent.SteerOutcomeDropped, Count: count})
	s.turnLifecycle = append(s.turnLifecycle, fmt.Sprintf("steer-dropped:%d", count))
}

func (s *Sink) ReportSteersUncertain(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steerEchoReports = append(s.steerEchoReports, SteerEchoReport{Outcome: agent.SteerOutcomeUncertain, Count: count})
	s.turnLifecycle = append(s.turnLifecycle, fmt.Sprintf("steer-uncertain:%d", count))
}

// SteerEchoReports returns a copy of the reports in call order.
func (s *Sink) SteerEchoReports() []SteerEchoReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.steerEchoReports)
}

// RequeuedInputs returns every RequeueDroppedInput call that the sink took, in
// order.
func (s *Sink) RequeuedInputs() []RequeuedInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]RequeuedInput(nil), s.requeuedInputs...)
}

// TurnKinds returns the queue classification of each publish, in arrival
// order. A provider that can classify its turn must not lose that fact before
// the queue computes CanSteer.
func (s *Sink) TurnKinds() []leapmuxv1.AgentInputKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	kinds := make([]leapmuxv1.AgentInputKind, len(s.turnStates))
	for i, state := range s.turnStates {
		if state.Steerable {
			kinds[i] = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
		}
	}
	return kinds
}

// TurnSeqs returns each published ordering token in arrival order.
// The provider must compute the token and active flag in one critical section.
// Otherwise, concurrent publishers can leave the Worker with an active flag for a finished turn.
func (s *Sink) TurnSeqs() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.turnSeqs...)
}

// TurnLifecycle returns turn-end envelopes, flag changes, and returned input in their combined arrival order.
//
// Every provider must preserve this order.
// PersistTurnEnd supplies the finished turn's tool count to the Worker activity latch.
// The following clear completes the turn with that count.
// An early clear loses the count and causes a completion sound for a turn that used no tool.
// Separate slices cannot show the relative order.
func (s *Sink) TurnLifecycle() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.turnLifecycle...)
}

// TurnActives returns the published turn states in order.
func (s *Sink) TurnActives() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.TurnActiveCalls...)
}

// TurnStates returns the published turn states in order, with their Steerable
// flags.
func (s *Sink) TurnStates() []agent.TurnState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.turnStates)
}

// LatestTurnState returns the state with the highest publication sequence.
// Publishers can arrive out of order. The first state at a sequence wins.
func (s *Sink) LatestTurnState() (agent.TurnState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.turnSeqs) == 0 {
		return agent.TurnState{}, false
	}
	latest := 0
	for i, sequence := range s.turnSeqs {
		if sequence > s.turnSeqs[latest] {
			latest = i
		}
	}
	return s.turnStates[latest], true
}

// LastTurnActive returns the last published turn state and whether any state exists.
// A missing publish differs from an incorrect value.
// A provider that never publishes a clear leaves the previous active flag in place.
func (s *Sink) LastTurnActive() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.TurnActiveCalls) == 0 {
		return false, false
	}
	return s.TurnActiveCalls[len(s.TurnActiveCalls)-1], true
}

func (s *Sink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, err := s.capturedOwnerLocked(content)
	if err != nil {
		return false, err
	}
	if err := agent.ValidateMessageCompletion(content); err != nil {
		return false, err
	}
	if err := agent.ValidateNotificationLandmarkKind(content.LandmarkKind); err != nil {
		return false, err
	}
	var payload map[string]interface{}
	_ = json.Unmarshal(content.Original, &payload)
	report := payload[contracts.NotificationFieldType] == contracts.NotificationTypeSubagentReport
	landmark := leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
	if payload[contracts.NotificationFieldType] == contracts.NotificationTypeAgentError ||
		(s.Plugin != nil && s.Plugin.Classify(content.Original).AgentError()) {
		landmark = leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR
	} else if report {
		landmark = leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT
	}
	identity := s.messageIdentityLocked(content)
	if identity.key != "" {
		for _, message := range s.notifications {
			if message.AgentSessionID != identity.sessionID {
				continue
			}
			stored, err := testNotificationSupplement(message)
			if err != nil {
				return false, err
			}
			entries, err := agent.DecodeNotificationJournal(stored)
			if err != nil {
				return false, err
			}
			for _, entry := range entries {
				if entry.IdempotencyKey != identity.key {
					continue
				}
				expected, err := agent.NewNotificationEntry(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, source, content)
				if err != nil {
					return false, err
				}
				if message.Source != source || !report && entry.Fingerprint != expected.Fingerprint {
					return false, fmt.Errorf("notification identity conflict for key %q", identity.key)
				}
				return false, nil
			}
		}
	}
	entry, err := agent.NewNotificationEntry(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, source, content)
	if err != nil {
		return false, err
	}
	stored, err := agent.AppendNotificationJournal(nil, content, entry)
	if err != nil {
		return false, err
	}
	decoded, err := agent.DecodeMessageSupplement(content.Original, stored)
	if err != nil {
		return false, err
	}
	s.notifications = append(s.notifications, Message{stored: true, Source: source, AgentSessionID: identity.sessionID,
		Content: slices.Clone(content.Original), SupplementalContent: decoded.Supplemental, Metadata: decoded.Metadata, Completion: content.Completion,
		LandmarkKind: landmark, TranscriptOnly: owner != nil && !owner.currentLocked()})
	if report {
		s.leapMuxNotifications = append(s.leapMuxNotifications, payload)
	}
	content.WriteReceipt.RecordStoredWrite(!s.SuppressNotificationBroadcast)
	return !s.SuppressNotificationBroadcast, nil
}

// testNotificationSupplement rebuilds the stored envelope from one recorded notification.
func testNotificationSupplement(message Message) ([]byte, error) {
	fields := map[string]json.RawMessage{"metadata": message.Metadata}
	if len(message.SupplementalContent) > 0 {
		fields["provider"] = message.SupplementalContent
	}
	return json.Marshal(fields)
}

// The span methods call the real SpanTracker.
// The previous local active set and type map drifted twice from the tracker.
// They retained a closed span's type after the tracker removed it.
// They drifted again after the tracker began to retain it.
// Separate recording slices let tests check each call.
func (s *Sink) OpenSpan(spanID string, parentSpanID string) {
	s.mu.Lock()
	s.openSpans = append(s.openSpans, SpanOpen{SpanID: spanID, ParentSpanID: parentSpanID})
	s.mu.Unlock()
	s.tracker.OpenSpan(spanID, parentSpanID)
}

func (s *Sink) CloseSpan(spanID string) {
	s.mu.Lock()
	s.closedSpans = append(s.closedSpans, spanID)
	s.mu.Unlock()
	s.tracker.CloseSpan(spanID)
}

// ResetSpans records its position in the turn lifecycle.
// The provider must reset the finished turn's spans before it clears the active flag.
// That clear releases the Worker input queue.
// Otherwise, a passthrough column can draw the finished turn's span beside the next message.
func (s *Sink) ResetSpans() {
	s.mu.Lock()
	s.resetSpanCount++
	s.turnLifecycle = append(s.turnLifecycle, "reset_spans")
	s.mu.Unlock()
	s.tracker.Reset()
}

func (s *Sink) SetSpanType(spanID, spanType string) {
	s.tracker.SetSpanType(spanID, spanType)
}

func (s *Sink) GetSpanType(spanID string) string {
	return s.tracker.GetSpanType(spanID)
}

// ReserveSpanColor records the requested span and its parent.
// A span that never opens must never reserve a color.
// The tracker retains one pending reservation, which prevents the next span from using that color.
// The parent determines the column.
// A child transcript reserves its color under the spawn span.
func (s *Sink) ReserveSpanColor(spanID, parentSpanID string) int32 {
	s.mu.Lock()
	s.reservedColorSpans = append(s.reservedColorSpans, SpanOpen{SpanID: spanID, ParentSpanID: parentSpanID})
	s.mu.Unlock()
	// The real tracker retains this reservation in its pending slot.
	// A span that reserves a color without opening prevents the next span from using that color.
	return s.tracker.ReserveSpanColor(spanID, parentSpanID)
}

// ReservedColorSpans returns a copy of the span IDs that reserved a color.
func (s *Sink) ReservedColorSpans() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.reservedColorSpans))
	for _, r := range s.reservedColorSpans {
		ids = append(ids, r.SpanID)
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// ReservedColors returns each reservation with the parent span it was made
// under.
func (s *Sink) ReservedColors() []SpanOpen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SpanOpen(nil), s.reservedColorSpans...)
}

func (s *Sink) ReportProgress(update agent.ProgressUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress = append(s.progress, update)
	snapshot, changed := s.progressCount.Apply(update)
	if changed {
		s.sessionInfos = append(s.sessionInfos, map[string]interface{}{
			contracts.SessionInfoKeyThinkingTokens:     snapshot.ThinkingTokens,
			contracts.SessionInfoKeyOutputBytes:        snapshot.OutputBytes,
			contracts.SessionInfoKeyOutputBytesMinimum: snapshot.OutputBytesMinimum,
		})
	}
}

func (s *Sink) ProgressUpdates() []agent.ProgressUpdate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]agent.ProgressUpdate(nil), s.progress...)
}

func (s *Sink) PublishControlRequest(agent.ControlRequest) error { return nil }
func (s *Sink) CancelControlRequest(string)                      {}
func (s *Sink) CancelControlRequestInstance(string, string)      {}
func (s *Sink) UpdateSessionID(sessionID string) {
	s.updateSessionID(sessionID, false)
}

func (s *Sink) UpdateSessionHandle(handle string) {
	if handle == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumeHandles = append(s.resumeHandles, handle)
}

func (s *Sink) BindChildSessionID(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID == "" {
		return agent.ErrChildIdentityRefused
	}
	if session := s.sessionFact.Load(); session != nil && session.id != "" {
		if session.id != sessionID {
			return agent.ErrChildIdentityRefused
		}
		return nil
	}
	s.sessionIDs = append(s.sessionIDs, sessionID)
	s.sessionFact.Store(newTestSessionFact(sessionID))
	return nil
}

func (s *Sink) AdoptNativeSession(sessionID string) {
	s.updateSessionID(sessionID, true)
}

func (s *Sink) updateSessionID(sessionID string, newLifetime bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionIDs = append(s.sessionIDs, sessionID)
	session := s.sessionFact.Load()
	if newLifetime || session == nil || session.id != sessionID {
		s.sessionFact.Store(newTestSessionFact(sessionID))
	}
	if newLifetime || (session != nil && session.id != "" && session.id != sessionID) {
		s.tracker.Reset()
	}
}
func (s *Sink) UpdatePermissionMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permissionModes = append(s.permissionModes, mode)
}
func (s *Sink) NotifyPermissionModeChanged(oldMode, newMode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modeChanges = append(s.modeChanges, ModeChange{Old: oldMode, New: newMode})
}
func (s *Sink) PersistSettingsRefresh(refresh optionmap.Map) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.persistSettingsRefreshLocked(refresh)
}

func (s *Sink) persistSettingsRefreshLocked(refresh optionmap.Map) {
	// Split the unified refresh map back into the named fields the assertions read:
	// the three well-known axes plus every other key as an "extra". An axis the
	// provider omitted reads back as "" (absent), matching the old "" sentinel.
	options := make(map[string]string)
	for k, v := range refresh {
		switch k {
		case agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode:
		default:
			options[k] = v
		}
	}
	s.settingsRefreshes = append(s.settingsRefreshes, SettingsRefresh{
		Model:          refresh[agent.OptionIDModel],
		Effort:         refresh[agent.OptionIDEffort],
		PermissionMode: refresh[agent.OptionIDPermissionMode],
		Options:        options,
	})
}
func (s *Sink) BroadcastStatusActive(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusActives = append(s.statusActives, sessionID)
}
func (s *Sink) BroadcastSessionInfo(info map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Copy the map to avoid aliasing.
	cp := make(map[string]interface{}, len(info))
	for k, v := range info {
		cp[k] = v
	}
	s.sessionInfos = append(s.sessionInfos, cp)
}

// PersistWorkerNotification records a captured worker envelope after its write succeeds.
func (s *Sink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	return s.persistWorkerNotification(content, s.PersistLeapMuxNotification)
}

func (s *Sink) persistWorkerNotification(content agent.MessageContent, record func(map[string]interface{})) (bool, error) {
	s.mu.Lock()
	_, err := s.capturedOwnerLocked(content)
	if err == nil {
		err = s.PersistErr
	}
	s.mu.Unlock()
	if err != nil {
		return false, err
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(content.Original, &payload); err != nil {
		return false, err
	}
	record(payload)
	content.WriteReceipt.RecordStoredWrite(true)
	return true, nil
}

// PersistLeapMuxNotification copies the worker notification because a caller can reuse its map.
func (s *Sink) PersistLeapMuxNotification(info map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make(map[string]interface{}, len(info))
	for k, v := range info {
		cp[k] = v
	}
	s.leapMuxNotifications = append(s.leapMuxNotifications, cp)
}

func (s *Sink) PersistSubagentReport(write agent.SubagentReportWrite) (bool, error) {
	if write.RowKey != "" {
		r := s.registry()
		r.bgTasksMu.Lock()
		item, ok := r.bgTaskLocked(bgtask.NormalizeRowKey(write.RowKey))
		r.bgTasksMu.Unlock()
		if ok {
			write.ReportID = agent.ScopeSubagentReportID(write.ReportID, item.ReviveCount)
		}
		write.RowKey = ""
	}
	captured, present, err := agent.CaptureSubagentReport(s, write)
	if err != nil || !present {
		return false, err
	}
	return captured.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX)
}
func (s *Sink) PersistChildSubagentReport(write agent.ChildSubagentReportWrite) (bool, error) {
	// The COMPLETE native key, never a trimmed one: trimming maps two provider
	// identities onto one string, and the report then lands on a different
	// child than the one the provider named.
	if write.RowKey == "" {
		return false, fmt.Errorf("child subagent report has no row key")
	}
	childID, _, found, err := s.LookupBackgroundTask(write.RowKey)
	if err != nil {
		return false, err
	}
	if !found || childID == "" {
		return false, fmt.Errorf("subagent report child for row %q is unavailable", write.RowKey)
	}
	r := s.registry()
	r.bgTasksMu.Lock()
	item, _ := r.bgTaskLocked(bgtask.NormalizeRowKey(write.RowKey))
	r.bgTasksMu.Unlock()
	reportWrite := write.Write
	reportWrite.ReportID = agent.ScopeSubagentReportID(reportWrite.ReportID, item.ReviveCount)
	reportWrite.RowKey = ""
	return s.ChildSink(childID).PersistSubagentReport(reportWrite)
}
func (s *Sink) StorePlanModeToolUse(toolUseID, targetMode string) {
	s.planModeToolUses.Store(toolUseID, targetMode)
}

func (s *Sink) LoadAndDeletePlanModeToolUse(toolUseID string) (string, bool) {
	v, ok := s.planModeToolUses.LoadAndDelete(toolUseID)
	if !ok {
		return "", false
	}
	return v.(string), true
}

// ownsGoal matches the Worker: only a root sink can write a goal.
// A child sink refuses the write and records nothing.
// An accepting test sink would hide a provider that replaces the session objective with a child objective.
// Only the service test would detect that defect.
// A child Sink retains its child ID.
func (s *Sink) ownsGoal() bool { return s.childAgentID() == "" }

// UpsertGoal and ClearGoal record what a provider reported, so a parser test
// asserts against the neutral GoalUpdate rather than the provider's wire bytes.
func (s *Sink) UpsertGoal(update agent.GoalUpdate) {
	if !s.ownsGoal() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upsertGoalLocked(update)
}

func (s *Sink) upsertGoalLocked(update agent.GoalUpdate) {
	s.goals = append(s.goals, update)
	s.currentGoal = &update
}

func (s *Sink) UpdateGoalStatus(expected, status agent.GoalStatus) {
	if !s.ownsGoal() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.currentGoal == nil || s.currentGoal.Status != expected {
		return
	}
	update := *s.currentGoal
	update.Status = status
	update.StatusDetail = ""
	s.currentGoal = &update
	s.goals = append(s.goals, update)
}

func (s *Sink) ClearGoal(snapshot bool) {
	if !s.ownsGoal() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearGoalLocked(snapshot)
}

func (s *Sink) clearGoalLocked(snapshot bool) {
	s.currentGoal = nil
	s.goalClears++
	s.goalClearSnapshots = append(s.goalClearSnapshots, snapshot)
}

// PublishGoalCapabilities records each call.
// The Manager calls it once per start.
// A provider test must check that publication follows registration.
func (s *Sink) PublishGoalCapabilities() {
	if !s.ownsGoal() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.goalCapabilityPublishes++
}

// GoalClearSnapshots returns the snapshot flag of every ClearGoal, in order.
func (s *Sink) GoalClearSnapshots() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.goalClearSnapshots...)
}

// GoalCapabilityPublishes counts the PublishGoalCapabilities calls.
func (s *Sink) GoalCapabilityPublishes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.goalCapabilityPublishes
}

// PublishInputProcessState records a process-readiness publication.
func (s *Sink) PublishInputProcessState() {
	s.mu.Lock()
	s.inputProcessStatePublishes++
	s.mu.Unlock()
}

// InputProcessStatePublishes counts process-readiness publications.
func (s *Sink) InputProcessStatePublishes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inputProcessStatePublishes
}

// Goals returns the goal reports in arrival order.
func (s *Sink) Goals() []agent.GoalUpdate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]agent.GoalUpdate(nil), s.goals...)
}

// LastGoal returns the most recent goal report, or false when none arrived.
func (s *Sink) LastGoal() (agent.GoalUpdate, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.goals) == 0 {
		return agent.GoalUpdate{}, false
	}
	return s.goals[len(s.goals)-1], true
}

// GoalClears counts the ClearGoal calls.
func (s *Sink) GoalClears() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.goalClears
}

// CaptureAutoRetry freezes the fake's publication owner like the worker sink.
func (s *Sink) CaptureAutoRetry() agent.AutoRetryWriter {
	content := s.CaptureMessage(agent.MessageContent{}, agent.SpanInfo{})
	return &capturedAutoRetryWriter{owner: content.Publication.Owner().(*testTranscriptOwner)}
}

type capturedAutoRetryWriter struct{ owner *testTranscriptOwner }

func (writer *capturedAutoRetryWriter) schedule(kind leapmuxv1.AgentInputKind, resetAt time.Time, payload []byte) {
	sink := writer.owner.sink
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if writer.owner.currentLocked() {
		sink.autoSchedules = append(sink.autoSchedules, agent.AutoRetrySchedule{
			Kind: kind, ResetAt: resetAt, SourcePayload: slices.Clone(payload),
		})
	}
}

func (writer *capturedAutoRetryWriter) cancel(kind leapmuxv1.AgentInputKind) {
	sink := writer.owner.sink
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if writer.owner.currentLocked() {
		sink.autoCancels = append(sink.autoCancels, kind)
	}
}

func (writer *capturedAutoRetryWriter) ScheduleUsageLimitRetry(resetAt time.Time, payload []byte) {
	writer.schedule(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, resetAt, payload)
}

func (writer *capturedAutoRetryWriter) ScheduleServerErrorRetry(payload []byte) {
	writer.schedule(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, time.Time{}, payload)
}

func (writer *capturedAutoRetryWriter) CancelUsageLimitRetry() {
	writer.cancel(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT)
}

func (writer *capturedAutoRetryWriter) CancelServerErrorRetry() {
	writer.cancel(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR)
}

// The four retry methods record the request that the production sink sends,
// so a provider test asserts the kind, the instant, and the payload.
func (s *Sink) ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte) {
	s.recordAutoSchedule(agent.AutoRetrySchedule{
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, ResetAt: resetAt, SourcePayload: sourcePayload,
	})
}
func (s *Sink) ScheduleServerErrorRetry(sourcePayload []byte) {
	s.recordAutoSchedule(agent.AutoRetrySchedule{
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR, SourcePayload: sourcePayload,
	})
}
func (s *Sink) CancelUsageLimitRetry() {
	s.recordAutoCancel(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT)
}
func (s *Sink) CancelServerErrorRetry() {
	s.recordAutoCancel(leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR)
}
func (s *Sink) recordAutoSchedule(schedule agent.AutoRetrySchedule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autoSchedules = append(s.autoSchedules, schedule)
}
func (s *Sink) recordAutoCancel(kind leapmuxv1.AgentInputKind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autoCancels = append(s.autoCancels, kind)
}

// --- Subagent transcripts and the background-task registry (test recording) ---

type childSinkIdentity struct{ spanID, providerKey, lateChildID string }

// EnsureChildAgent resolves a child by its spawn span or native key without a database.
// Replaying the same identity returns the same child ID.
func (s *Sink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	if !spec.RegistryRole.IsCanonicalChildActivity() {
		return "", fmt.Errorf("child creation requires a canonical activity role")
	}
	if spec.SpawnSpanID == "" && spec.ProviderChildKey == "" {
		return "", errors.New("a child requires a native key or a spawn span")
	}
	rowKey := ""
	if spec.ProviderChildKey != "" {
		rowKey = bgtask.NormalizeRowKey(spec.ProviderChildKey)
	}
	s.childSinkMu.Lock()
	defer s.childSinkMu.Unlock()
	if s.children == nil {
		s.children = make(map[childSinkIdentity]*Sink)
	}
	var child *Sink
	registry := s.registry()
	if rowKey != "" {
		registry.bgTasksMu.Lock()
		childID := registry.bgTasks[rowKey].item.ChildAgentID
		registry.bgTasksMu.Unlock()
		for _, candidate := range s.children {
			if childID != "" && candidate.childAgentID() == childID {
				child = candidate
				break
			}
		}
	}
	identity := childSinkIdentity{providerKey: spec.ProviderChildKey}
	if spec.ProviderChildKey == "" {
		identity = childSinkIdentity{spanID: spec.SpawnSpanID}
	}
	if child == nil {
		child = s.children[identity]
	}
	if child == nil && spec.SpawnSpanID != "" {
		for _, candidate := range s.children {
			if s.spawnSpans[candidate.childAgentID()] != spec.SpawnSpanID {
				continue
			}
			if spec.ProviderChildKey != "" && candidate.nativeChildKey != "" {
				continue
			}
			if spec.ProviderChildKey != "" && spec.AgentSessionID != "" && candidate.LastSessionID() != "" && candidate.LastSessionID() != spec.AgentSessionID {
				continue
			}
			if child != nil && child.childAgentID() != candidate.childAgentID() {
				return "", fmt.Errorf("the spawn origin identifies several native children: %w", agent.ErrChildIdentityRefused)
			}
			child = candidate
		}
	}
	if child != nil && child.nativeChildKey != "" && spec.ProviderChildKey != "" && child.nativeChildKey != spec.ProviderChildKey {
		return "", fmt.Errorf("the child spawn span belongs to another native child: %w", agent.ErrChildIdentityRefused)
	}
	if child != nil && spec.AgentSessionID != "" && child.LastSessionID() != spec.AgentSessionID {
		return "", fmt.Errorf("the child belongs to another native session: %w", agent.ErrChildIdentityRefused)
	}
	cid := "child-of-" + spec.SpawnSpanID
	if spec.SpawnSpanID == "" {
		cid = "child-key-" + rowKey
	}
	if child != nil {
		cid = child.childAgentID()
	} else if s.childAgentID() != "" {
		// Parent-local span IDs can repeat below different children of one registry.
		cid = "nested-child-" + id.Generate()
	}
	if child == nil {
		for _, existing := range s.children {
			if existing.childAgentID() == cid {
				cid = "child-" + id.Generate()
				break
			}
		}
	}
	if rowKey != "" {
		registry.bgTasksMu.Lock()
		defer registry.bgTasksMu.Unlock()
		if err := registry.validateCanonicalRegistryRowLocked(bgtask.Item{Role: spec.RegistryRole, RowKey: rowKey, ChildAgentID: cid}); err != nil {
			return "", err
		}
	}
	if child == nil {
		child = &Sink{nativeChildKey: spec.ProviderChildKey, registryRoot: s.registry()}
		if spec.AgentSessionID != "" {
			child.UpdateSessionID(spec.AgentSessionID)
		}
		child.setChildAgentID(cid)
		if len(spec.Options) > 0 {
			child.PersistSettingsRefresh(spec.Options)
		}
		child.SpawnSpanErr = s.SpawnSpanErr
		s.children[identity] = child
	} else if child.nativeChildKey == "" && spec.ProviderChildKey != "" {
		child.nativeChildKey = spec.ProviderChildKey
	}
	if spec.ProviderChildKey != "" {
		for provisional, existing := range s.children {
			if provisional.spanID != "" && existing == child {
				delete(s.children, provisional)
			}
		}
		s.children[identity] = child
	}
	if spec.SpawnSpanID != "" {
		if s.spawnSpans == nil {
			s.spawnSpans = make(map[string]string)
		}
		if s.spawnSpans[cid] == "" {
			s.spawnSpans[cid] = spec.SpawnSpanID
		}
	}
	if rowKey != "" {
		item, _ := registry.bgTaskLocked(rowKey)
		item.RowKey, item.ChildAgentID, item.Kind = rowKey, cid, bgtask.KindSubagent
		item.Role = spec.RegistryRole
		if item.Status == bgtask.StatusUnspecified {
			item.Status = bgtask.StatusRunning
		}
		if item.ParentAgentID == "" {
			item.ParentAgentID = s.childAgentID()
		}
		if spec.Title != "" {
			item.Title = spec.Title
		}
		registry.putBgTaskLocked(rowKey, item)
		registry.recordBgTaskStatusLocked(rowKey, item.Status)
	}
	return cid, nil
}

// registry returns the sink that physically owns the background-task registry:
// the root of this sink's descendant tree. Every registry mutation and lookup
// routes through it, so a row a grandchild opens is the row its root closes.
func (s *Sink) registry() *Sink {
	if s.registryRoot != nil {
		return s.registryRoot
	}
	return s
}

// childAgentID returns the synthetic ID that EnsureChildAgent assigns to this child sink.
// The parent reads it while it holds childSinkMu.
// The child uses its own lock for this field, which prevents a parent-to-child lock ordering hazard.
func (s *Sink) childAgentID() string {
	s.childIDMu.Lock()
	defer s.childIDMu.Unlock()
	return s.childIDVal
}

func (s *Sink) setChildAgentID(id string) {
	s.childIDMu.Lock()
	defer s.childIDMu.Unlock()
	s.childIDVal = id
}

// ChildSpawnSpan reads a span only for this sink's direct child, as the Worker does.
// An empty ID requires no read and returns no error.
func (s *Sink) ChildSpawnSpan(childAgentID string) (string, error) {
	if childAgentID == "" {
		return "", nil
	}
	if s.SpawnSpanErr != nil {
		return "", s.SpawnSpanErr
	}
	s.childSinkMu.Lock()
	defer s.childSinkMu.Unlock()
	return s.spawnSpans[childAgentID], nil
}

// ChildSink returns the services of Child(childAgentID), so messages routed into
// a subagent transcript are recorded on a distinct sink a test can assert against.
func (s *Sink) ChildSink(childAgentID string) agent.ProviderServices {
	child := s.Child(childAgentID)
	return agent.NewOrderedProviderServices(child.OutputQueue(), agent.NewProviderServices(child))
}

// Child returns the per-child Sink created by EnsureChildAgent, or a fresh
// empty one for a child id that EnsureChildAgent never created.
func (s *Sink) Child(childAgentID string) *Sink {
	s.childSinkMu.Lock()
	defer s.childSinkMu.Unlock()
	for _, c := range s.children {
		if c.childAgentID() == childAgentID {
			return c
		}
	}
	// A child id that was not EnsureChildAgent'd (e.g. an explicit PersistChild*):
	// create a fresh recording sink so the call still records.
	c := &Sink{registryRoot: s.registry()}
	c.setChildAgentID(childAgentID)
	if s.children == nil {
		s.children = make(map[childSinkIdentity]*Sink)
	}
	s.children[childSinkIdentity{lateChildID: childAgentID}] = c
	return c
}

func (s *Sink) PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span agent.SpanInfo) error {
	return s.ChildSink(childAgentID).PersistMessage(source, agent.MessageContent{Original: content}, span)
}

func (s *Sink) PersistChildTurnEnd(childAgentID string, content agent.MessageContent, span agent.SpanInfo) error {
	return s.ChildSink(childAgentID).PersistTurnEnd(content, span)
}

// PersistChildPrompt writes a USER message with {"content": prompt} into an empty child transcript.
// It ignores a blank prompt.
// Tests read the child's Messages snapshot.
func (s *Sink) PersistChildPrompt(childAgentID, prompt string) error {
	if childAgentID == "" || strings.TrimSpace(prompt) == "" {
		return nil
	}
	cs := s.Child(childAgentID)
	content, err := json.Marshal(map[string]string{"content": prompt})
	if err != nil {
		return err
	}
	writer := agent.NewOrderedProviderServices(cs.OutputQueue(), agent.NewProviderServices(cs))
	return cs.initialUserMessage.Persist(writer, agent.MessageContent{
		Original:     content,
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
	}, func() (bool, error) {
		return !cs.hasStoredTranscript(), nil
	})
}

func (s *Sink) hasStoredTranscript() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, message := range s.messages {
		if message.stored {
			return true
		}
	}
	return len(s.notifications) > 0 || len(s.leapMuxNotifications) > 0
}

// PersistChildUserMessage appends to an existing child transcript, as the Worker does.
// It ignores a blank message or an empty child ID.
func (s *Sink) PersistChildUserMessage(childAgentID, text string) error {
	if childAgentID == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	content, err := json.Marshal(map[string]string{"content": text})
	if err != nil {
		return err
	}
	return s.ChildSink(childAgentID).PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{
		Original:     content,
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE,
	}, agent.SpanInfo{})
}

// testFakeEndedAt supplies a fixed instant for each active-to-final transition.
// The test sink models whether ended_at exists, rather than its exact time.
// A non-final status check proved nothing when the test sink never set this field.
//
// The test sink does not model updated_at, although every production update sets it.
// LookupBackgroundTask returns a status and child ID rather than an Item.
// No provider decision can read updated_at through that method.
// A fixed instant cannot prove that a later write advances updated_at.
// The real clock would make the test sink nondeterministic.
// Test that timestamp in the service package with the real registry.
var testFakeEndedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (s *Sink) UpsertBackgroundTask(task bgtask.Upsert) error {
	if s.OnUpsertBackgroundTask != nil {
		s.OnUpsertBackgroundTask(task)
	}
	// An upsert with no key has no identity to open a row under: the registry
	// refuses it, as production does, rather than deriving a key for bytes no
	// provider sent. A caller with no linkage skips the call entirely.
	if task.RowKey == "" {
		return fmt.Errorf("background task upsert has no row key")
	}
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	// The Worker uses task.Clean().ToItem().PreservingBlanksFrom(existing).
	// Keep the same chain here.
	// Clean supplies the stored title. ToItem includes each new Upsert field.
	// PreservingBlanksFrom keeps each existing descriptive field when the update supplies a blank value.
	// Claude task_notification can supply only status and description.
	// The previous test sink cleared Title for that update, although production retained it.
	//
	// Normalize the row key before this chain, as agentOutputSink.applyAndBroadcast does.
	// An unusable native key gets a derived key rather than losing the row.
	// A test sink that retains the raw key would accept a row key that production never stores.
	task.RowKey = bgtask.NormalizeRowKey(task.RowKey)
	existing, _ := r.bgTaskLocked(task.RowKey)
	item := task.Clean().ToItem().PreservingBlanksFrom(existing)
	// Default ParentAgentID AFTER PreservingBlanksFrom so a root-sink update
	// without ParentAgentID keeps a grandchild's stored parent.
	if item.ParentAgentID == "" {
		item.ParentAgentID = s.childAgentID()
	}
	if err := item.ValidateRole(); err != nil {
		return err
	}
	if err := r.validateCanonicalRegistryRowLocked(item); err != nil {
		return err
	}
	// A final status is absorbing, as in the registry: a replayed non-final
	// upsert must not resurrect a row that already ended. Without this the fake
	// was MORE permissive than production, so a test pinning the guard failed
	// against code that has it.
	if existing.Status.IsFinished() && !item.Status.IsFinished() {
		item.Status = existing.Status
		item.EndedAt = existing.EndedAt
	}
	if !existing.Status.IsFinished() && item.Status.IsFinished() && item.EndedAt.IsZero() {
		item.EndedAt = testFakeEndedAt
	}
	r.putBgTaskLocked(task.RowKey, item)
	r.recordBgTaskStatusLocked(task.RowKey, item.Status)
	return nil
}

// bgTaskRow is one registry row of the fake, with its insertion order. The
// registry gives a new row the next seq, and a group read orders its rows by
// it. The fake models no display cap, so it never re-admits an evicted row, and
// a row keeps its first order for good, where the registry gives a re-admitted
// row a new seq. The order is part of the row, so a delete or a rename moves
// or drops both together.
type bgTaskRow struct {
	item  bgtask.Item
	order uint64
}

// bgTaskLocked returns the item of the row rowKey. The caller holds bgTasksMu.
func (s *Sink) bgTaskLocked(rowKey string) (bgtask.Item, bool) {
	row, ok := s.bgTasks[rowKey]
	return row.item, ok
}

// putBgTaskLocked stores item as the row rowKey. A new row takes the next
// insertion order, and a row that exists keeps its own. The caller holds
// bgTasksMu.
func (s *Sink) putBgTaskLocked(rowKey string, item bgtask.Item) {
	if s.bgTasks == nil {
		s.bgTasks = make(map[string]bgTaskRow)
	}
	row, exists := s.bgTasks[rowKey]
	if !exists {
		s.bgTaskNextOrder++
		row.order = s.bgTaskNextOrder
	}
	row.item = item
	s.bgTasks[rowKey] = row
}

// GroupRelabel is one RelabelBackgroundTaskGroup call, as the caller made it.
type GroupRelabel struct {
	GroupKey string
	Label    string
}

// groupErr returns the error that a group method of s fails with: knob of s
// itself, or else the same knob of the registry root.
func (s *Sink) groupErr(knob func(*Sink) error) error {
	if err := knob(s); err != nil {
		return err
	}
	return knob(s.registry())
}

// groupRowKeysLocked returns the keys of the group's rows, oldest first, as
// the registry orders rows by seq. The caller holds bgTasksMu of the registry
// root.
func (s *Sink) groupRowKeysLocked(groupKey string) []string {
	var keys []string
	for key, row := range s.bgTasks {
		if row.item.GroupKey == groupKey {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(left, right string) int {
		return cmp.Or(cmp.Compare(s.bgTasks[left].order, s.bgTasks[right].order), cmp.Compare(left, right))
	})
	return keys
}

// LookupBackgroundTaskGroupLabel returns the label of the newest row of the
// group that states a label, as the registry orders rows by seq.
func (s *Sink) LookupBackgroundTaskGroupLabel(groupKey string) (string, bool, error) {
	if err := s.groupErr(func(s *Sink) error { return s.GroupLabelErr }); err != nil {
		return "", false, err
	}
	if groupKey == "" {
		return "", false, nil
	}
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	keys := r.groupRowKeysLocked(groupKey)
	for _, key := range slices.Backward(keys) {
		if label := r.bgTasks[key].item.GroupLabel; label != "" {
			return label, true, nil
		}
	}
	return "", false, nil
}

// ListBackgroundTaskGroupRowKeys returns the keys of the group's rows, oldest
// first.
func (s *Sink) ListBackgroundTaskGroupRowKeys(groupKey string) ([]string, error) {
	if err := s.groupErr(func(s *Sink) error { return s.GroupRowKeysErr }); err != nil {
		return nil, err
	}
	if groupKey == "" {
		return nil, nil
	}
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return r.groupRowKeysLocked(groupKey), nil
}

// RelabelBackgroundTaskGroup sets the cleaned label on every row of the
// group, and keeps every other field. It records each call, also a refused
// one.
func (s *Sink) RelabelBackgroundTaskGroup(groupKey, label string) error {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	r.groupRelabels = append(r.groupRelabels, GroupRelabel{GroupKey: groupKey, Label: label})
	if err := s.groupErr(func(s *Sink) error { return s.GroupRelabelErr }); err != nil {
		return err
	}
	label = validate.CleanNameTo(label, bgtask.LabelByteLimit)
	if groupKey == "" || label == "" {
		return nil
	}
	for key, row := range r.bgTasks {
		if row.item.GroupKey == groupKey {
			row.item.GroupLabel = label
			r.bgTasks[key] = row
		}
	}
	return nil
}

// GroupRelabels returns every RelabelBackgroundTaskGroup call, in order.
func (s *Sink) GroupRelabels() []GroupRelabel {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return append([]GroupRelabel(nil), r.groupRelabels...)
}

// validateCanonicalRegistryRowLocked matches the worker's partial unique index.
// The registry lock covers this check and the write that follows it.
func (s *Sink) validateCanonicalRegistryRowLocked(item bgtask.Item) error {
	if !item.Role.IsCanonicalChildActivity() {
		return nil
	}
	for key, row := range s.bgTasks {
		if existing := row.item; key != item.RowKey && existing.ChildAgentID == item.ChildAgentID && existing.Role.IsCanonicalChildActivity() {
			return fmt.Errorf("the child already has a canonical activity row")
		}
	}
	return nil
}

func (s *Sink) recordBgTaskStatusLocked(rowKey string, status bgtask.Status) {
	if s.bgTaskStatuses == nil {
		s.bgTaskStatuses = make(map[string][]bgtask.Status)
	}
	log := s.bgTaskStatuses[rowKey]
	if len(log) > 0 && log[len(log)-1] == status {
		return
	}
	s.bgTaskStatuses[rowKey] = append(log, status)
}

func (s *Sink) UpdateBackgroundTaskStatus(rowKey string, status bgtask.Status, activeForm string) error {
	rowKey = bgtask.NormalizeRowKey(rowKey)
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	if item, ok := r.bgTaskLocked(rowKey); ok {
		// Monotonic and absorbing, as in the registry: a late or replayed
		// non-final update must not resurrect a finished row.
		if item.Status.IsFinished() && !status.IsFinished() {
			return nil
		}
		if !item.Status.IsFinished() && status.IsFinished() {
			item.EndedAt = testFakeEndedAt
		}
		item.Status = status
		item.ActiveForm = activeForm
		r.putBgTaskLocked(rowKey, item)
		r.recordBgTaskStatusLocked(rowKey, status)
	}
	return nil
}

func (s *Sink) CloseBackgroundTask(rowKey string, status bgtask.Status) error {
	if err := bgtask.ValidateFinishedStatus(status); err != nil {
		return err
	}
	if s.OnCloseBackgroundTask != nil {
		s.OnCloseBackgroundTask(rowKey, status)
	}
	rowKey = bgtask.NormalizeRowKey(rowKey)
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	if item, ok := r.bgTaskLocked(rowKey); ok {
		// First close wins, as in the registry: a re-close cannot relabel a row
		// that already ended.
		if item.Status.IsFinished() {
			return nil
		}
		item.Status = status
		item.EndedAt = testFakeEndedAt
		r.putBgTaskLocked(rowKey, item)
		r.recordBgTaskStatusLocked(rowKey, status)
	}
	return nil
}

func (s *Sink) LookupBackgroundTask(rowKey string) (string, bgtask.Status, bool, error) {
	var noStatus bgtask.Status
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	if r.lookups == nil {
		r.lookups = make(map[string]int)
	}
	r.lookups[rowKey]++
	if s.LookupErr != nil {
		return "", noStatus, false, s.LookupErr
	}
	if rowKey == "" {
		return "", noStatus, false, nil
	}
	rowKey = bgtask.NormalizeRowKey(rowKey)
	item, ok := r.bgTaskLocked(rowKey)
	if !ok {
		return "", noStatus, false, nil
	}
	return item.ChildAgentID, item.Status, true, nil
}

// LookupChildIdentity resolves a stored registry key to its durable child by
// its exact spelling, mirroring the service: the registry row states the child
// agent id, and the child sink retains the provider's own native key bytes.
func (s *Sink) LookupChildIdentity(identity bgtask.RowIdentity) (agent.ChildIdentity, bool, error) {
	r := s.registry()
	r.bgTasksMu.Lock()
	item, found := r.bgTaskLocked(identity.String())
	r.bgTasksMu.Unlock()
	if !found || item.ChildAgentID == "" {
		return agent.ChildIdentity{}, false, nil
	}
	native := ""
	s.childSinkMu.Lock()
	for _, child := range s.children {
		if child.childAgentID() == item.ChildAgentID {
			native = child.nativeChildKey
			break
		}
	}
	s.childSinkMu.Unlock()
	return agent.ChildIdentity{AgentID: item.ChildAgentID, ProviderChildKey: native}, true, nil
}

// LookupBackgroundTaskCalls returns how many times LookupBackgroundTask read
// rowKey.
func (s *Sink) LookupBackgroundTaskCalls(rowKey string) int {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return r.lookups[rowKey]
}

// ReviveBackgroundTask mirrors the registry's revive: a finished row returns to
// running with its ended_at cleared, and an absent or already-active row is a
// no-op. The row keys it actually revived are recorded so a test can assert the
// call happened rather than only its effect.
func (s *Sink) ReviveBackgroundTask(rowKey string) error {
	if s.ReviveErr != nil {
		return s.ReviveErr
	}
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	normalized := bgtask.NormalizeRowKey(rowKey)
	item, ok := r.bgTaskLocked(normalized)
	if !ok || !item.Status.IsFinished() {
		return nil
	}
	item.Status = bgtask.StatusRunning
	item.ReviveCount++
	// ReviveAgentBackgroundTask clears both ActiveForm and Description.
	// These fields describe the finished run's activity and output file.
	// The test sink must clear both fields also.
	// Otherwise, a test could incorrectly accept an output path that survives a restart.
	item.ActiveForm = ""
	item.Description = ""
	item.EndedAt = time.Time{}
	r.putBgTaskLocked(normalized, item)
	r.recordBgTaskStatusLocked(normalized, item.Status)
	r.revivedTasks = append(r.revivedTasks, normalized)
	return nil
}

// UnlinkBackgroundTask models a provisional task whose child link was not retained.
// A combined row keeps its task outcome. An activity-only row has no valid unlinked
// representation, so a refused linkage leaves that row absent. Display eviction
// cannot create this state because linked rows remain in storage.
func (s *Sink) UnlinkBackgroundTask(rowKey string) {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	item, ok := r.bgTaskLocked(rowKey)
	if !ok {
		return
	}
	if item.Role == bgtask.RoleChildActivity {
		delete(r.bgTasks, rowKey)
		return
	}
	item.ChildAgentID = ""
	item.Role = bgtask.RoleTaskOutcome
	r.putBgTaskLocked(rowKey, item)
}

// ChildAgentIDs lists each child transcript that this sink supplies.
// A test can detect a second transcript after resolution.
// Return child IDs rather than the spawn spans that identify the map entries.
// Returning the keys made existing NotContains checks pass without testing the expected behavior.
func (s *Sink) ChildAgentIDs() []string {
	s.childSinkMu.Lock()
	defer s.childSinkMu.Unlock()
	ids := make([]string, 0, len(s.children))
	for _, c := range s.children {
		ids = append(ids, c.childAgentID())
	}
	return ids
}

// RevivedTasks returns the row keys ReviveBackgroundTask actually reopened.
func (s *Sink) RevivedTasks() []string {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return append([]string(nil), r.revivedTasks...)
}

func (s *Sink) RenameBackgroundTask(oldKey, newKey string) error {
	// The empty-key no-op FIRST, as production does: NormalizeRowKey("") derives a
	// digest, so normalizing first would rename onto a key no registry stores.
	if oldKey == "" || newKey == "" {
		return nil
	}
	// BOTH keys, as production does: normalizing one and not the other is how a
	// rename stops finding its own row.
	oldKey, newKey = bgtask.NormalizeRowKey(oldKey), bgtask.NormalizeRowKey(newKey)
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	item, ok := r.bgTaskLocked(oldKey)
	if !ok || oldKey == newKey {
		return nil
	}
	// An occupied alias retains the destination lifecycle. A combined child-task
	// source transfers canonical responsibility; independent activity cannot merge
	// into a task outcome. The same neutral resolver supplies the production rule.
	if target, occupied := r.bgTaskLocked(newKey); occupied {
		resolved, err := item.ResolveAlias(target)
		if err != nil {
			return err
		}
		outcomeAlias := item.Role == bgtask.RoleTaskOutcome && target.Role == bgtask.RoleTaskOutcome
		if outcomeAlias || item.ChildAgentID == "" || item.ChildAgentID == resolved.ChildAgentID {
			delete(r.bgTasks, oldKey)
		}
		r.putBgTaskLocked(newKey, resolved)
		return nil
	}
	// The row moves with its order: a rename keeps the row's place, as the
	// registry keeps its seq.
	row := r.bgTasks[oldKey]
	delete(r.bgTasks, oldKey)
	row.item.RowKey = newKey
	r.bgTasks[newKey] = row
	return nil
}

// RowKeys lists the registry row keys this sink holds, sorted. The KEYS
// and not the count: a duplicate row is only recognizable by the key it took.
func RowKeys(sink *Sink) []string {
	rows := sink.BackgroundTasks()
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, row.RowKey)
	}
	return keys
}

// CleanupChildAgent is a no-op on the test fake: tests that exercise the
// per-child cleanup use the real OutputHandler via svc.Output.NewRootSink.
func (s *Sink) CleanupChildAgent(childAgentID string) {}

// BackgroundTasks returns the shared registry as a snapshot sorted by row key,
// exactly what the Worker broadcasts for the root: every descendant's row is
// physically the root registry's, and each row's ParentAgentID states the
// parent that owns it. A test that wants one owner's rows filters on that
// linkage.
// The map does not supply a stable order.
// Sorting lets a test check the complete list without searching for each row.
func (s *Sink) BackgroundTasks() []bgtask.Item {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	out := make([]bgtask.Item, 0, len(r.bgTasks))
	for _, row := range r.bgTasks {
		out = append(out, row.item)
	}
	slices.SortFunc(out, func(a, b bgtask.Item) int { return cmp.Compare(a.RowKey, b.RowKey) })
	return out
}

// MessageCount returns the number of recorded message attempts.
func (s *Sink) MessageCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *Sink) NotificationCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.notifications)
}

func (s *Sink) LastNotification() Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifications[len(s.notifications)-1]
}

// PersistedNotifications returns a snapshot of every PersistNotification
// call in order. Distinct from ControlSink.Notifications, which
// captures PersistLeapMuxNotification map payloads.
func (s *Sink) PersistedNotifications() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.notifications...)
}

// LeapMuxNotifications returns a snapshot of every PersistLeapMuxNotification
// call in order.
func (s *Sink) LeapMuxNotifications() []map[string]interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]interface{}(nil), s.leapMuxNotifications...)
}

// AgentErrorTexts returns the text of each agent error notification in
// notifications, in order. Pass the result of Sink.LeapMuxNotifications or of
// ControlSink.Notifications. A notification that states no text gives an empty
// string.
func AgentErrorTexts(notifications []map[string]interface{}) []string {
	var texts []string
	for _, notification := range notifications {
		if notification[contracts.NotificationFieldType] == contracts.NotificationTypeAgentError {
			text, _ := notification[contracts.NotificationFieldError].(string)
			texts = append(texts, text)
		}
	}
	return texts
}

// Messages returns recorded message attempts, including failed writes.
func (s *Sink) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return nil
	}
	messages := make([]Message, len(s.messages))
	for index, message := range s.messages {
		message.Content = slices.Clone(message.Content)
		message.SupplementalContent = slices.Clone(message.SupplementalContent)
		message.Metadata = slices.Clone(message.Metadata)
		message.ExtraOpens = slices.Clone(message.ExtraOpens)
		message.ExtraCloses = slices.Clone(message.ExtraCloses)
		message.SpansOpenAtPersist = slices.Clone(message.SpansOpenAtPersist)
		messages[index] = message
	}
	return messages
}

// SessionIDCount returns the number of recorded session ID updates, including
// UpdateSessionID, BindChildSessionID, and AdoptNativeSession calls.
func (s *Sink) SessionIDCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessionIDs)
}

// ResumeHandles returns every handle recorded by UpdateSessionHandle in order.
func (s *Sink) ResumeHandles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.resumeHandles)
}

// LastResumeHandle returns the most recently recorded resume handle, or "".
func (s *Sink) LastResumeHandle() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.resumeHandles) == 0 {
		return ""
	}
	return s.resumeHandles[len(s.resumeHandles)-1]
}

// MessageSessionID is the session this sink stamps on the rows it writes.
func (s *Sink) MessageSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentSessionIDLocked()
}

// LastSessionID returns the most recently recorded session ID.
func (s *Sink) LastSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentSessionIDLocked()
}

func (s *Sink) SettingsRefreshCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.settingsRefreshes)
}

func (s *Sink) StatusActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.statusActives)
}

func (s *Sink) ModeChanges() []ModeChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ModeChange(nil), s.modeChanges...)
}

func (s *Sink) LastSettingsRefresh() SettingsRefresh {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsRefreshes[len(s.settingsRefreshes)-1]
}

func (s *Sink) PermissionMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.permissionModes) == 0 {
		return ""
	}
	return s.permissionModes[len(s.permissionModes)-1]
}

// SessionInfoCount returns the number of BroadcastSessionInfo calls.
func (s *Sink) SessionInfoCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessionInfos)
}

// LastSessionInfo returns the most recently recorded session info.
func (s *Sink) LastSessionInfo() map[string]interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessionInfos) == 0 {
		return nil
	}
	return s.sessionInfos[len(s.sessionInfos)-1]
}

// OpenSpans returns a copy of all opened span IDs.
func (s *Sink) OpenSpans() []SpanOpen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SpanOpen(nil), s.openSpans...)
}

// ClosedSpans returns a copy of all closed span IDs.
func (s *Sink) ClosedSpans() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.closedSpans...)
}

// ClosedSpanCount returns the number of CloseSpan calls.
func (s *Sink) ClosedSpanCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.closedSpans)
}

func (s *Sink) ResetSpanCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resetSpanCount
}

func (s *Sink) AutoScheduleCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.autoSchedules)
}

func (s *Sink) LastAutoSchedule() agent.AutoRetrySchedule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autoSchedules[len(s.autoSchedules)-1]
}

func (s *Sink) AutoCancelCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.autoCancels)
}

func (s *Sink) LastAutoCancel() leapmuxv1.AgentInputKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autoCancels[len(s.autoCancels)-1]
}

// nop is a no-op implementation of ServiceFacets.
type nop struct{}

var _ agent.ServiceFacets = nop{}

// Nop returns provider services that discard all output.
func Nop() agent.ProviderServices { return agent.NewProviderServices(nop{}) }

func (nop) PersistMessage(leapmuxv1.MessageSource, agent.MessageContent, agent.SpanInfo) error {
	return nil
}
func (nop) LookupChildIdentity(bgtask.RowIdentity) (agent.ChildIdentity, bool, error) {
	return agent.ChildIdentity{}, false, nil
}
func (nop) EnrichMessage(agent.MessageEnrichment) (bool, error) { return false, nil }
func (nop) TranscriptScopeFor(agent.CapturedTranscript) (agent.TranscriptScope, error) {
	return nil, errors.New("the transcript sink has no captured authority")
}

func (nop) HistoricalTranscriptScopeFor(agent.CapturedTranscript) (agent.TranscriptScope, error) {
	return nil, errors.New("the no-op sink has no historical transcript authority")
}
func (nop) ReadToolRequest(string) (*agent.StoredMessage, error)                     { return nil, nil }
func (nop) ReadToolResult(string) (*agent.StoredMessage, error)                      { return nil, nil }
func (nop) ReadToolResultBySeq(int64) (*agent.StoredMessage, error)                  { return nil, nil }
func (nop) ReadToolResultForSession(string, string) (*agent.StoredMessage, error)    { return nil, nil }
func (nop) ReadMessageByIdempotencyKey(string, string) (*agent.StoredMessage, error) { return nil, nil }
func (nop) RetractMessagesByIdempotencyKey(agent.MessageContent, []string) error {
	return nil
}
func (nop) IsMessageRetracted(agent.MessageContent, string) (bool, error)        { return false, nil }
func (nop) PersistWorkerNotification(agent.MessageContent) (bool, error)         { return false, nil }
func (nop) PersistTurnEnd(agent.MessageContent, agent.SpanInfo) error            { return nil }
func (nop) PersistTurnEndUnpublished(agent.MessageContent, agent.SpanInfo) error { return nil }
func (nop) SetTurnState(agent.TurnState, uint64)                                 {}
func (nop) SetNativeControlInputs(agent.NativeControlInputs) error               { return nil }
func (nop) PublishNativeReplyTurn(agent.NativeReplyTurn) error                   { return nil }
func (nop) BindNativeInputTurn(agent.NativeInputReceipt, string) error           { return nil }
func (nop) RetireNativeInputTurn(agent.NativeInputReceipt, leapmuxv1.AgentInputTurnOutcome) error {
	return nil
}
func (nop) RequeueDroppedInput(agent.SteerRequest) error    { return nil }
func (nop) CaptureBackgroundTaskExit(bool) func() error     { return nil }
func (nop) CaptureBackgroundTaskStartFailure() func() error { return nil }
func (nop) OutputQueue() *agent.OutputQueue                 { return nil }
func (nop) CaptureSteerReport(int, agent.SteerOutcome) func() error {
	return func() error { return nil }
}
func (nop) CaptureSteerResolution(agent.SteerResolution) func() error {
	return func() error { return nil }
}
func (nop) ReportSteersEchoed(int)    {}
func (nop) ReportSteersUncertain(int) {}
func (nop) ReportSteersDropped(int)   {}
func (nop) PersistNotification(leapmuxv1.MessageSource, agent.MessageContent) (bool, error) {
	return true, nil
}
func (nop) CaptureMessage(content agent.MessageContent, _ agent.SpanInfo) agent.MessageContent {
	return content.Clone()
}
func (nop) OpenSpan(string, string)                           {}
func (nop) CloseSpan(string)                                  {}
func (nop) ResetSpans()                                       {}
func (nop) SetSpanType(string, string)                        {}
func (nop) GetSpanType(string) string                         { return "" }
func (nop) ReserveSpanColor(string, string) int32             { return 0 }
func (nop) ReportProgress(agent.ProgressUpdate)               {}
func (nop) PublishControlRequest(agent.ControlRequest) error  { return nil }
func (nop) CancelControlRequest(string)                       {}
func (nop) CancelControlRequestInstance(string, string)       {}
func (nop) MessageSessionID() string                          { return "" }
func (nop) UpdateSessionID(string)                            {}
func (nop) UpdateSessionHandle(string)                        {}
func (nop) BindChildSessionID(string) error                   { return nil }
func (nop) AdoptNativeSession(string)                         {}
func (nop) UpdatePermissionMode(string)                       {}
func (nop) NotifyPermissionModeChanged(string, string)        {}
func (nop) PersistSettingsRefresh(optionmap.Map)              {}
func (nop) BroadcastStatusActive(string)                      {}
func (nop) BroadcastSessionInfo(map[string]interface{})       {}
func (nop) PublishInputProcessState()                         {}
func (nop) PersistLeapMuxNotification(map[string]interface{}) {}
func (nop) PersistSubagentReport(write agent.SubagentReportWrite) (bool, error) {
	payload, err := write.NotificationPayload()
	return payload != nil, err
}
func (nop) PersistChildSubagentReport(agent.ChildSubagentReportWrite) (bool, error) { return true, nil }
func (nop) StorePlanModeToolUse(string, string)                                     {}
func (nop) LoadAndDeletePlanModeToolUse(string) (string, bool)                      { return "", false }
func (nop) UpdatePlan([]byte, leapmuxv1.ContentCompression, string)                 {}
func (nop) UpsertGoal(agent.GoalUpdate)                                             {}
func (nop) UpdateGoalStatus(agent.GoalStatus, agent.GoalStatus)                     {}
func (nop) ClearGoal(bool)                                                          {}
func (nop) PublishGoalCapabilities()                                                {}
func (nop) GoalWriterFor(agent.CapturedTranscript) (agent.CapturedGoalWriter, error) {
	return nil, errors.New("the nop sink captures no goal authority")
}
func (nop) CaptureAutoRetry() agent.AutoRetryWriter               { return nop{} }
func (nop) ScheduleUsageLimitRetry(time.Time, []byte)             {}
func (nop) ScheduleServerErrorRetry([]byte)                       {}
func (nop) CancelUsageLimitRetry()                                {}
func (nop) CancelServerErrorRetry()                               {}
func (nop) EnsureChildAgent(agent.ChildAgentSpec) (string, error) { return "", nil }
func (nop) ChildSpawnSpan(string) (string, error)                 { return "", nil }
func (nop) ChildSink(string) agent.ProviderServices               { return Nop() }
func (nop) AcquireChildSink(string) agent.ChildSinkLease {
	return agent.ChildSinkLease{Sink: Nop(), CaptureMessage: func(content agent.MessageContent, _ agent.SpanInfo) agent.MessageContent { return content.Clone() }, Cleanup: func() bool { return true }}
}
func (n nop) AcquireChildStateSink(childID string) agent.ChildSinkLease {
	return n.AcquireChildSink(childID)
}

func (nop) PersistChildMessage(string, leapmuxv1.MessageSource, []byte, agent.SpanInfo) error {
	return nil
}
func (nop) PersistChildTurnEnd(string, agent.MessageContent, agent.SpanInfo) error { return nil }
func (nop) PersistChildPrompt(string, string) error                                { return nil }
func (nop) UpsertBackgroundTask(bgtask.Upsert) error                               { return nil }
func (nop) UpdateBackgroundTaskStatus(string, bgtask.Status, string) error {
	return nil
}
func (nop) CloseBackgroundTask(string, bgtask.Status) error { return nil }
func (nop) RenameBackgroundTask(string, string) error       { return nil }
func (nop) LookupBackgroundTask(string) (string, bgtask.Status, bool, error) {
	var noStatus bgtask.Status
	return "", noStatus, false, nil
}
func (nop) ReviveBackgroundTask(string) error { return nil }
func (nop) LookupBackgroundTaskGroupLabel(string) (string, bool, error) {
	return "", false, nil
}
func (nop) RelabelBackgroundTaskGroup(string, string) error         { return nil }
func (nop) ListBackgroundTaskGroupRowKeys(string) ([]string, error) { return nil, nil }
func (nop) PersistChildUserMessage(string, string) error            { return nil }
func (nop) CleanupChildAgent(string)                                {}

// LastSessionInfoValue returns the most recent value recorded for a session-info
// key, and whether any payload carried it.
func (s *Sink) LastSessionInfoValue(key string) (interface{}, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sessionInfos) - 1; i >= 0; i-- {
		if v, ok := s.sessionInfos[i][key]; ok {
			return v, true
		}
	}
	return nil, false
}

// SessionInfoValues returns every value recorded for a session-info key, in
// send order.
func (s *Sink) SessionInfoValues(key string) []interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	var values []interface{}
	for _, info := range s.sessionInfos {
		if value, ok := info[key]; ok {
			values = append(values, value)
		}
	}
	return values
}

// LastThinkingTokens returns the most recently broadcast thinking_tokens value,
// or -1 when none has been broadcast yet. -1 (not 0) is the sentinel so a test
// can tell "never broadcast" apart from a real 0.
func (s *Sink) LastThinkingTokens() int64 {
	if v, ok := s.LastSessionInfoValue(contracts.SessionInfoKeyThinkingTokens); ok {
		return v.(int64)
	}
	return -1
}

// SessionInfos returns every recorded session-info payload, in order.
func (s *Sink) SessionInfos() []map[string]interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sessionInfos)
}

// StatusActives returns every recorded status-active broadcast, in order.
func (s *Sink) StatusActives() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statusActives)
}

// SessionIDs returns every recorded session id, in order.
func (s *Sink) SessionIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sessionIDs)
}

// PermissionModes returns every recorded permission mode, in order.
func (s *Sink) PermissionModes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.permissionModes)
}

// ProgressSnapshot returns the snapshot of every progress update the sink
// counted.
func (s *Sink) ProgressSnapshot() agent.ProgressSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progressCount.Snapshot()
}

// BackgroundTask returns the latest registry state of rowKey, and whether the
// sink holds a row for it.
func (s *Sink) BackgroundTask(rowKey string) (bgtask.Item, bool) {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return r.bgTaskLocked(rowKey)
}

// BackgroundTaskStatuses returns the distinct statuses rowKey took, in order.
func (s *Sink) BackgroundTaskStatuses(rowKey string) []bgtask.Status {
	r := s.registry()
	r.bgTasksMu.Lock()
	defer r.bgTasksMu.Unlock()
	return slices.Clone(r.bgTaskStatuses[rowKey])
}

func (sink *Sink) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	if queue == nil {
		return nil, errors.New("the transcript reservation has no output queue")
	}
	return queue.Append(writes...), nil
}

func (nop) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	if queue == nil {
		return nil, errors.New("the transcript reservation has no output queue")
	}
	return queue.Append(writes...), nil
}

func (sink *Sink) ValidateTranscriptOutput(ticket *agent.OutputTicket) error {
	return agent.ValidateTranscriptOutputTicket(ticket)
}

func (nop) ValidateTranscriptOutput(ticket *agent.OutputTicket) error {
	return agent.ValidateTranscriptOutputTicket(ticket)
}

func (owner *testTranscriptOwner) IsTranscriptFrameCurrent() bool {
	owner.sink.mu.Lock()
	defer owner.sink.mu.Unlock()
	return owner.currentNativeStateSourceLocked()
}

func (owner *testTranscriptOwner) TranscriptFrameSpans() agent.SpanServices {
	return owner.sink
}

var _ agent.TranscriptFrameOwner = (*testTranscriptOwner)(nil)

// SnapshotTranscriptFrame records geometry when an admitted frame executes.
func (owner *testTranscriptOwner) SnapshotTranscriptFrame(agent.SpanInfo) agent.TranscriptPublication {
	owner.sink.mu.Lock()
	defer owner.sink.mu.Unlock()
	snapshot := *owner
	snapshot.spans = owner.sink.liveSpansLocked()
	return &snapshot
}
