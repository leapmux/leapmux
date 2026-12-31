package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

// SpanOpen describes one span opened alongside a persisted message.
// NoSpan marks a tool call (such as a subagent spawn) that tracks elapsed time
// through running_tool without opening a rail in SpanTracker.
type SpanOpen struct {
	SpanID       string
	ParentSpanID string
	SpanType     string
	Color        int32
	NoSpan       bool
}

// SpanInfo groups span-related metadata for a persisted message.
type SpanInfo struct {
	ParentSpanID    string
	ConnectorSpanID string
	SpanID          string
	SpanType        string
	SpanColor       int32
	Opening         bool
	Closing         bool
	ExtraOpens      []SpanOpen
	ExtraCloses     []string
	// NoSpan marks a row that carries a SpanID but deliberately owns no rail --
	// a subagent spawn. Its SpanColor of 0 is the ANSWER, not a gap to fill, so
	// the persist path must not substitute the connector's color for it. Without
	// this the spawn card takes a rail color that matches no rail anywhere,
	// whenever its ParentSpanID happens to identify a span that is still open.
	// When Opening or Closing is also true, the sink still tracks running_tool
	// elapsed time until the closing row arrives or the turn ends.
	NoSpan bool
}

// Clone returns a shallow copy of s with cloned ExtraOpens and ExtraCloses slices
// so deferred capture and queue writes remain immutable if callers reuse buffers.
func (s SpanInfo) Clone() SpanInfo {
	s.ExtraOpens = slices.Clone(s.ExtraOpens)
	s.ExtraCloses = slices.Clone(s.ExtraCloses)
	return s
}

// IsZero reports whether every field of s is unset.
func (s SpanInfo) IsZero() bool {
	return s.ParentSpanID == "" &&
		s.ConnectorSpanID == "" &&
		s.SpanID == "" &&
		s.SpanType == "" &&
		s.SpanColor == 0 &&
		!s.Opening &&
		!s.Closing &&
		!s.NoSpan &&
		len(s.ExtraOpens) == 0 &&
		len(s.ExtraCloses) == 0
}

// Transition builds the atomic SpanTracker transition carried by s.
func (s SpanInfo) Transition() spantrack.SpanTransition {
	var transition spantrack.SpanTransition
	if s.Opening && !s.NoSpan && s.SpanID != "" {
		transition.Open = append(transition.Open, spantrack.SpanOpen{
			SpanID:       s.SpanID,
			ParentSpanID: s.ParentSpanID,
			SpanType:     s.SpanType,
			Color:        s.SpanColor,
		})
	}
	for _, open := range s.ExtraOpens {
		if !open.NoSpan && open.SpanID != "" {
			transition.Open = append(transition.Open, spantrack.SpanOpen{
				SpanID:       open.SpanID,
				ParentSpanID: open.ParentSpanID,
				SpanType:     open.SpanType,
				Color:        open.Color,
			})
		}
	}
	if s.Closing && !s.NoSpan && s.SpanID != "" {
		transition.Close = append(transition.Close, s.SpanID)
	}
	for _, spanID := range s.ExtraCloses {
		if spanID != "" {
			transition.Close = append(transition.Close, spanID)
		}
	}
	return transition
}

// RunningCloses returns the distinct non-empty tool span IDs ended by this row,
// including NoSpan tool calls (such as subagent spawns) that carry Closing: true.
func (s SpanInfo) RunningCloses() []string {
	var closes []string
	appendUnique := func(id string) {
		if id == "" || slices.Contains(closes, id) {
			return
		}
		closes = append(closes, id)
	}
	if s.Closing {
		appendUnique(s.SpanID)
	}
	for _, spanID := range s.ExtraCloses {
		appendUnique(spanID)
	}
	return closes
}

// RunningStarts returns the distinct non-empty tool span IDs started by this
// row that remain open after it, excluding any ID that the same row also closes.
func (s SpanInfo) RunningStarts() []string {
	return s.RunningStartsExcluding(s.RunningCloses())
}

// RunningStartsExcluding returns the distinct non-empty tool span IDs started by
// this row, excluding any ID in closes so callers that already computed
// RunningCloses do not compute it twice.
func (s SpanInfo) RunningStartsExcluding(closes []string) []string {
	var starts []string
	appendUnique := func(id string) {
		if id == "" || slices.Contains(closes, id) || slices.Contains(starts, id) {
			return
		}
		starts = append(starts, id)
	}
	if s.Opening {
		appendUnique(s.SpanID)
	}
	for _, open := range s.ExtraOpens {
		appendUnique(open.SpanID)
	}
	return starts
}

// AutoRetryLease keeps a provider owner current through one queue mutation.
// Release it before observer delivery or provider calls.
type AutoRetryLease interface{ Release() }

// AutoRetryAdmission retains the owner that observed a retry operation.
// A nil lease refuses an operation from a retired owner.
type AutoRetryAdmission interface{ Acquire() AutoRetryLease }

// AutoRetrySchedule is the request that reaches the input queue for one
// automatic retry. The AutoRetryServices methods build it, so a provider never
// writes one: each method fixes the kind, and only a usage limit carries a
// reset instant. The queue, not the provider, owns the retry deadline policy:
// it adds jitter and, for a server error, applies the durable backoff.
type AutoRetrySchedule struct {
	// Admission is absent for trusted worker operations, and present for a
	// provider report whose original owner must remain current.
	Admission AutoRetryAdmission
	// Kind is one of the two automatic-retry AgentInputKind values.
	Kind leapmuxv1.AgentInputKind
	// ResetAt is the provider's reset instant of a usage limit. The queue
	// schedules the retry a jittered moment after it. A server-error retry
	// leaves it zero, because the queue derives that deadline from its
	// backoff.
	ResetAt time.Time
	// SourcePayload is the provider's own report of the failure. The accepted
	// retry keeps it as supplemental content.
	SourcePayload []byte
}

// TurnState is what a provider reports about its turn: whether one runs,
// whether that turn accepts steering, and whether an idle turn still expects
// an internal reactive wakeup before automatic queued input should dispatch.
type TurnState struct {
	Active    bool
	Steerable bool
	// WakeupPending reports that the foreground turn ended, but the provider
	// still expects an internal reactive wakeup (for example from a completing
	// background task, subagent, or timer) before automatic queued-input
	// dispatch or settlement should proceed. Ignored while Active is true.
	WakeupPending bool
	// TurnSequence identifies an active turn across publications. A provider
	// can change it when a successor starts without an inactive interval.
	// A zero value leaves the current active scope in place.
	TurnSequence uint64
}

// NativeInputReceipt identifies one dispatched input in the provider's session.
// The Worker records it when it accepts the dispatch.
type NativeInputReceipt struct {
	SessionID string
	InputID   string
	// TurnID binds the input during acceptance when dispatch already identifies its turn.
	TurnID string
	// WithoutMemory says that the program did not get Input.Memory: the retry of an uncertain
	// delivery had to repeat the bytes of the first one. The Worker then records no block.
	WithoutMemory bool
}

// InputDelivery separates the provider's decision about the input from the
// native IDs used to associate transcript messages with it.
type InputDelivery struct {
	Receipt     NativeInputReceipt
	Disposition InputDisposition
}

type InputDisposition uint8

const (
	// InputAdmitted records the input without opening a new turn.
	InputAdmitted InputDisposition = iota
	// InputStartedTurn keeps the turn claim unless the turn already ended.
	InputStartedTurn
	// InputCompleted records a synchronous result that expects no turn or echo.
	InputCompleted
	// InputPendingEcho leaves the transcript row to the provider's echo.
	InputPendingEcho
)

// WithReceipt attaches the provider's native identifiers on successful delivery.
func (d InputDisposition) WithReceipt(receipt NativeInputReceipt, err error) (InputDelivery, error) {
	if err != nil {
		return InputDelivery{}, err
	}
	return InputDelivery{Disposition: d, Receipt: receipt}, nil
}

// ValidateSteer checks the commitment the queue made before delivery.
// A completed command never waits for an echo or belongs to a native turn.
func (result InputDelivery) ValidateSteer(expected InputDisposition) error {
	r := result.Receipt
	switch result.Disposition {
	case InputStartedTurn:
		return errors.New("a steer cannot start another turn")
	case InputCompleted:
		if r.TurnID == "" && (r.SessionID == "") == (r.InputID == "") {
			return nil
		}
	case InputPendingEcho:
		if r != (NativeInputReceipt{}) {
			return errors.New("the provider returned a synchronous native input receipt for a steer awaiting an echo")
		}
		if expected == InputPendingEcho {
			return nil
		}
	case InputAdmitted:
		if expected == InputAdmitted {
			return nil
		}
	}
	return errors.New("the provider returned an inconsistent steer outcome")
}

// NativeReplyTurn describes a completed native turn in its canonical order.
type NativeReplyTurn struct {
	SessionID string
	TurnID    string
	Outcome   leapmuxv1.AgentInputTurnOutcome
	Items     []NativeReplyItem
	Inputs    []NativeReplyBoundary
	// ExclusiveItems replaces provisional transcript membership when native
	// evidence identifies every input that owns these items.
	ExclusiveItems bool
}

type NativeReplyItem struct {
	Ordinal    int64
	MessageKey string
}

type NativeReplyBoundary struct {
	InputID      string
	AfterOrdinal int64
}

// NativeControlInputs identifies one pending request and the inputs it blocks.
type NativeControlInputs struct {
	SessionID  string
	RequestID  string
	InstanceID string
	InputIDs   []string
}

// TurnStateLease keeps one accepted provider state current through a store mutation.
// Release the lease before a provider call or observer delivery.
type TurnStateLease interface{ Release() }

// TurnStateAdmission retains the exact authority that accepted a provider state.
// Acquire requires its exact sequence. IsCurrent permits a later identical report.
type TurnStateAdmission interface {
	Acquire() (TurnState, TurnStateLease)
	IsCurrent() bool
}

// MessageContent keeps provider bytes and supplemental data separate during persistence and extraction.
type MessageContent struct {
	// outputExecution carries the active queue admission through transparent sink decorators.
	outputExecution *outputExecution
	Original        []byte
	// IdempotencyKey identifies one immutable provider record within its native session.
	// An empty key preserves ordinary transcript writes.
	IdempotencyKey string
	// AgentSessionID identifies the provider session that produced these bytes.
	AgentSessionID string
	// NativeInputID identifies the verified input that owns this output.
	NativeInputID string
	// NativeTurnID identifies the provider turn that produced this output.
	NativeTurnID string
	// InputTurnOutcome is set only on the last record of a verified turn.
	InputTurnOutcome leapmuxv1.AgentInputTurnOutcome
	// Supplemental holds recovered provider data. Metadata holds worker-calculated fields.
	Supplemental []byte
	Metadata     []byte
	Completion   MessageCompletion
	// LandmarkKind is the stored landmark kind of the row. UNSPECIFIED stores
	// none. The service sets it itself for a turn end that passes
	// PersistTurnEnd or PersistTurnEndUnpublished, and derives every
	// notification landmark kind from the payload and Provider.Classify. On
	// PersistNotification only UNSPECIFIED is valid.
	LandmarkKind leapmuxv1.LandmarkKind
	// Publication retains the original live owner, including an unknown native session.
	Publication TranscriptPublication
	// WriteReceipt records the storage result of this captured write.
	WriteReceipt *TranscriptWriteReceipt
	// SupplementRead retains native lookup inputs for this exact captured row.
	// It returns data only and must not mutate the current provider session.
	SupplementRead CapturedMessageSupplement
	// AuthorityOnly requests capture of live ownership metadata without snapshotting
	// span lines or reading provider supplements. Callers that only check Publication
	// authority set this to avoid wasted snapshot marshaling.
	AuthorityOnly bool
}

type CapturedMessageSupplement interface {
	Read(context.Context) ([]byte, error)
}

// TranscriptOwner identifies the original live publication state of one record.
type TranscriptOwner interface {
	IsCurrent() bool
	// IsSessionCurrent ignores turn changes while preserving the original native session authority.
	IsSessionCurrent() bool
	PublishSessionInfo(info map[string]any) bool
}

// TranscriptPublication lets a provider decorate progress without replacing its owner.
type TranscriptPublication interface {
	Owner() TranscriptOwner
	ReportProgress(update ProgressUpdate)
}

// MessageEnrichment describes a conditional update to separate rendering data.
type MessageEnrichment struct {
	// Completion updates the rendering outcome when nonempty. It repeats no completion effects.
	Completion     MessageCompletion
	Publication    TranscriptPublication
	WriteReceipt   *MessageEnrichmentReceipt
	AgentSessionID string
	// Seq selects an exact stored row. Zero selects the latest row of SpanID.
	// A row without a span requires a positive sequence.
	Seq                 int64
	SpanID              string
	OriginalContent     []byte
	PreviousRevision    int64
	SupplementalContent []byte
}

// StoredMessage supplies the original content and its supplemental revision for a precise update.
type StoredMessage struct {
	Content  MessageContent
	Seq      int64
	Revision int64
}

// TranscriptServices persists provider output and turn boundaries.
type TranscriptServices interface {
	// ReserveTranscriptOutput admits all writes before capture. It invokes no callbacks.
	// A refusal leaves the queue unchanged.
	ReserveTranscriptOutput(queue *OutputQueue, writes ...OutputWrite) ([]*OutputTicket, error)
	// ValidateTranscriptOutput checks a captured writer against an existing reservation.
	// It invokes no callbacks and never appends another write.
	ValidateTranscriptOutput(ticket *OutputTicket) error
	// PersistWorkerNotification stores a captured worker envelope with its worker-specific reduction semantics.
	PersistWorkerNotification(content MessageContent) (bool, error)
	// CaptureMessage freezes the native session and live owner before a delayed write.
	// A supplied publication keeps its original owner. From now on, a control request about a
	// tool call that the span opens or ends no longer reads the row of an earlier call with its ID.
	CaptureMessage(content MessageContent, span SpanInfo) MessageContent
	// TranscriptScopeFor plans independent span geometry under the capture's original authority.
	// When the capture still owns the sink's live SpanTracker, the scope starts seeded with a
	// clone of the live active spans, colors, types, and parent ancestry; an expired capture
	// starts with an empty tracker.
	TranscriptScopeFor(CapturedTranscript) (TranscriptScope, error)
	// HistoricalTranscriptScopeFor preserves the captured destination and native session,
	// including an empty session, with independent spans and permanently historical authority.
	HistoricalTranscriptScopeFor(CapturedTranscript) (TranscriptScope, error)
	// ReadMessageByIdempotencyKey returns one immutable provider record.
	// The native session is exact, including an empty session. An empty key returns nil.
	ReadMessageByIdempotencyKey(sessionID, idempotencyKey string) (*StoredMessage, error)
	// RetractMessagesByIdempotencyKey deletes the exact stored rows of the given
	// native keys and records one eviction receipt per key, so a replayed frame
	// never reinserts a retracted message. It takes the immutable publication
	// captured at native frame admission and takes no new transcript authority:
	// a revoked capture changes nothing. The scoped delete runs in one store
	// transaction under the owning root's transcript mutation lock, and the
	// caller's queue keeps retry ownership on a storage failure. An empty key
	// list, or keys without a stored row, records no event.
	RetractMessagesByIdempotencyKey(captured MessageContent, keys []string) error
	// IsMessageRetracted reports whether the captured scope already retains an
	// eviction receipt for one key. It reads durable state through the supplied
	// captured owner and takes no new transcript authority. The lookup reports
	// storage failure for retry. An empty key is never retracted.
	IsMessageRetracted(captured MessageContent, key string) (bool, error)
	// ReadToolRequest resolves the persisted opener. A missing opener returns nil without an error.
	ReadToolRequest(spanID string) (*StoredMessage, error)
	// ReadToolResult resolves the LATEST persisted row of one tool-call span, which is
	// the row a result supplement enriches. ReadToolRequest resolves the FIRST row of
	// the same span, so the two answer different questions and neither substitutes for
	// the other. A span with no row returns nil without an error.
	ReadToolResult(spanID string) (*StoredMessage, error)
	// ReadToolResultBySeq reads the exact committed result row of this agent.
	// A nonpositive sequence or absent tool row returns nil.
	ReadToolResultBySeq(seq int64) (*StoredMessage, error)
	// ReadToolResultForSession keeps the supplied native session, including an empty session.
	ReadToolResultForSession(spanID, sessionID string) (*StoredMessage, error)
	PersistMessage(source leapmuxv1.MessageSource, content MessageContent, span SpanInfo) error
	// EnrichMessage stores rendering data separately from the original provider bytes.
	// It returns false when the original content or supplemental revision no longer matches.
	EnrichMessage(MessageEnrichment) (bool, error)
	// PersistNotification persists an agent notification (appending it to the
	// active notification thread when one is open). It returns whether the
	// notification produced a frontend-visible broadcast: a flapping notification
	// that collapses byte-identically into the existing thread tail is persisted
	// without a broadcast, and callers (the thinking-token reset decorator) use
	// this to stay in lockstep with the frontend, which only clears on a broadcast.
	PersistNotification(source leapmuxv1.MessageSource, content MessageContent) (broadcast bool, err error)
	// PersistTurnEnd persists the agent's turn-end divider envelope and
	// fires the sink-level git-status auto-broadcast. Each provider's
	// closing envelope (Claude type:"result", Codex turn/completed,
	// ACP prompt response, Pi agent_end) routes here so that turn-end-
	// specific side effects are explicit at the call site.
	//
	// A provider calls it BEFORE the SetTurnState that clears the turn. The two
	// calls are one event, and their order is a requirement: this call hands the
	// finished turn's tool-call count to the Worker's activity latch, and the clear
	// that follows is the settle edge that spends it. Clear first and the agent
	// settles with no count, so the client rings the completion sound for a turn
	// that used no tool -- the exact case the "skip a zero-tool turn" rule exists
	// to keep quiet. Each provider pins the order in its
	// TestTurnEndPrecedesTheClear_<Provider>, because each one reaches its turn
	// end through a different handler.
	PersistTurnEnd(content MessageContent, span SpanInfo) error
	// PersistTurnEndUnpublished stores a turn-end divider row with
	// LANDMARK_KIND_TURN_END and empty-completion validation, without emitting
	// live turn-end activity effects (AgentEvent_TurnEnd, git-status broadcast,
	// permission-check pruning, or running-tool pruning). Providers call this when
	// a turn ends while another turn still owns live activity, or when storing a
	// historical divider.
	PersistTurnEndUnpublished(content MessageContent, span SpanInfo) error
}

// PreparedTranscriptWriter owns preparation before the global output queue
// reserves a row. A transcript buffer uses it to admit a local position first.
// Implementations must retain the selected bytes and invoke prepare only once.
type PreparedTranscriptWriter interface {
	PersistPreparedMessage(source leapmuxv1.MessageSource, template MessageContent, span SpanInfo, prepare func() []byte) error
}

// TurnServices publishes the provider's turn state.
type TurnServices interface {
	BindNativeInputTurn(receipt NativeInputReceipt, nativeTurnID string) error
	RetireNativeInputTurn(receipt NativeInputReceipt, outcome leapmuxv1.AgentInputTurnOutcome) error
	PublishNativeReplyTurn(turn NativeReplyTurn) error
	SetNativeControlInputs(control NativeControlInputs) error
	// SetTurnState publishes whether a turn is active. It is the only signal for
	// that fact. Steerable states whether the active turn accepts steering.
	// The Worker derives two answers from this state.
	// The first answer states whether the agent is busy. A client renders it
	// without scanning the transcript. The second answer controls the input
	// queue, which holds a message until the running turn ends. Providers keep
	// this flag for their own control flow. SendInput refuses input from the same
	// value. Call this from the SAME site that mutates the flag, and the three
	// cannot drift.
	//
	// A publish that repeats the current state is SAFE, and every caller may
	// repeat it freely: the Worker deduplicates it, and the queue reconciles
	// idempotently and moves no revision. It is not free -- the queue answers
	// from one small write transaction -- so publish on a turn boundary or a
	// refusal, not once per provider event. A MISSING publish is the
	// only failure, and it hands the queue a turn it cannot see.
	//
	// seq ORDERS the publishes. A provider reads its flag under a lock and then
	// calls this without one, because the sink broadcasts and a broadcast can
	// block -- so two goroutines can reach the Worker with the older value
	// second. Take seq from the SAME critical section that reads the flag, and
	// the Worker drops what it overtook. Every provider gets it from
	// NextTurnSeq, so no call site chooses the number.
	//
	// Report the turn as active for as long as the agent owes the user a reply,
	// which is not always the same as "between one envelope and the next": a
	// provider that retries a failed attempt itself stays active across the
	// backoff, where nothing streams and no envelope arrives.
	//
	// A provider that never clears its flag leaves the agent busy for good: the
	// thinking indicator never stops, and both close guards refuse a tab that the
	// user can then close by no route. Nothing else derives the state -- the
	// browser's transcript-scanning heuristic was deleted when this became
	// authoritative -- so each provider's tests pin the clear on every path that
	// ends a turn.
	SetTurnState(state TurnState, seq uint64)
	// RequeueDroppedInput hands back a steer that the provider accepted into the
	// running turn and that the agent dropped before the model read it. dropped
	// is the request that the provider received in SteerInput or
	// SteerInputForSession, unchanged: the Worker finds the queue item by
	// dropped.InputID and queues it again as the reader's next input, under the
	// queue's own rules. A message from another agent comes back as that agent's
	// message, with its sender and the text that the sender wrote, never as the
	// user's. The Worker also states in the transcript why the input appears
	// again.
	//
	// The input id identifies the drop, so a second call for the same input
	// queues nothing and writes nothing. A provider that hands back a steer
	// declares SteerSurvivor. Without it, the queue returns a steer to the queue
	// itself when the turn ends during the steer, and a hand-back that came
	// before that return already queued a copy, so the input comes twice.
	//
	// An error means that the queue did not take the input, and the provider
	// must then tell the reader that the model never read it.
	RequeueDroppedInput(dropped SteerRequest) error
}

// SpanServices owns transcript span state.
type SpanServices interface {
	OpenSpan(spanID string, parentSpanID string)
	// CloseSpan frees a span's column and ends its live tool tracking (output
	// tail, permission checks, and running_tool elapsed time). The recorded span
	// type SURVIVES it (only ResetSpans clears types), because a provider's
	// closing message reads that type back through GetSpanType.
	CloseSpan(spanID string)
	// ReleaseSpanRail frees ONLY the span's visual display column while the tool
	// call keeps running. Live tool tracking (running_tool elapsed time,
	// permission checks, and output tail) and the recorded span type survive
	// until the tool's closing row or turn end. A provider that identifies a
	// spawn only AFTER its tool call started (Claude's task_started for a
	// Workflow or dynamic subagent, or ACP's late-recognized spawn) calls this.
	ReleaseSpanRail(spanID string)
	ResetSpans()
	SetSpanType(spanID, spanType string)
	GetSpanType(spanID string) string
	ReserveSpanColor(spanID, parentSpanID string) int32
}

// TranscriptScope plans captures without changing the live span tracker.
// Use one scope sequentially; a color reservation belongs to its next capture.
type TranscriptScope interface {
	SpanServices
	CaptureTranscript(MessageContent, SpanInfo) (CapturedTranscript, error)
}

// ProgressServices publishes live generation progress.
type ProgressServices interface {
	// ReportProgress sends one provider observation to the Worker's live counter.
	// The sink calculates aggregates and publication timing.
	ReportProgress(update ProgressUpdate)
}

// ControlRequest keeps the native payload separate from its optional transcript source.
// A NonBlocking request is one the agent does not wait for: the turn continues and the
// answer arrives later. The zero value is a blocking request, so every publisher that
// does not set the flag keeps today's behavior.
type ControlRequest struct {
	// AgentSessionID is the provider session that the request belongs to. The
	// worker accepts an answer only while the agent is in that session. An empty
	// value makes the sink store the session that it holds when it stores the
	// request, and that session is empty until the first UpdateSessionID.
	AgentSessionID string
	// NativeTurnID identifies the provider turn that owns this prompt.
	NativeTurnID string
	// NativeInputIDs identifies the inputs that this request blocks when the
	// provider can prove their ownership before their turn bindings are stored.
	NativeInputIDs []string
	RequestID      string
	// InstanceID optionally identifies this publication across asynchronous cancellation.
	// A provider that supplies it must use a fresh secure ID when the request
	// changes its payload, session, or blocking behavior.
	InstanceID string
	Payload    []byte
	// SourceSeq is the sequence of the transcript row that the request came from, or 0 for none.
	// While the call of SpanID runs, the Worker uses the row that opened this call instead.
	SourceSeq int64
	// SpanID identifies the open tool span that owns this control request, or
	// "" when the request has no active tool span on the publishing sink.
	SpanID string
	// NonBlocking marks a request that the agent does not wait for.
	NonBlocking bool
	// AutomaticAnswerFailed marks a request that the provider answered by itself, as in its Bypass
	// mode, without a confirmed result. The Worker then never answers it in place of the user.
	AutomaticAnswerFailed bool
	// Plan is the whole text of the plan that the request asks to approve, for a
	// provider whose payload states no plan text (PlanPrompt.Text). It stays blank
	// when the provider could not get that text. See RequestedPlan.
	Plan string
}

// ControlServices persists and broadcasts control requests.
type ControlServices interface {
	// PublishControlRequest stores the request before it broadcasts the request.
	// Storage failure leaves the pending state unchanged and returns an error.
	// Repeated announcements of the same request instance keep its claim token.
	// The Worker gives the request a new token when it is about another tool call,
	// when another call takes the ID of its call, or when a change of its transcript
	// row alters what the user sees. The instance ID of the provider stays the same
	// then.
	PublishControlRequest(request ControlRequest) error
	CancelControlRequest(requestID string)
	CancelControlRequestInstance(requestID, instanceID string)
}

// SessionServices publishes provider session state and settings.
type SessionServices interface {
	// SessionObservationWriterFor captures native-session authority before deferred effects.
	SessionObservationWriterFor(CapturedTranscript) (CapturedSessionObservationWriter, error)
	// MessageSessionID is the session that this sink stamps on a row that states no AgentSessionID.
	// A provider resolves the child's sink before it broadcasts that child's session state.
	// The broadcast then identifies the same session as the child's rows.
	MessageSessionID() string
	UpdateSessionID(sessionID string)
	// NoteEarlierCompaction reports a compaction that no row of the transcript shows, because it ran
	// while the agent had no process. The conversation lost the shared memory, so the next input
	// states it again. A repeated call only repeats this.
	NoteEarlierCompaction()
	// NoteMemoryBlocksLost reports that nobody knows any more which blocks of the shared memory the
	// conversation has, such as after the provider removed a turn from the history. So the next
	// input states everything again. A repeated call only repeats this.
	NoteMemoryBlocksLost()
	// NoteUntrustedFolder reports that the agent works without a part of the project, because its
	// program does not trust the folder path and nobody was asked (Options.RunTrust). configuration
	// lists what does not load, each one in words that fit into "the ... of the project", such as
	// "MCP servers". A provider calls it only for a folder that holds such a part. A repeated call
	// only repeats this.
	NoteUntrustedFolder(path string, configuration []string)
	// UpdateSessionHandle updates the mutable resume handle (for example, a
	// relocated Pi or Oh My Pi session file path) without changing the immutable
	// agent_session_id, starting a new lifetime, invalidating in-flight
	// captures, rebinding spans, clearing session info, or retiring pending
	// controls.
	UpdateSessionHandle(handle string)
	// BindChildSessionID records a child's first native session. It is
	// idempotent for that session and refuses to replace a different one.
	BindChildSessionID(sessionID string) error
	// AdoptNativeSession starts a new publication lifetime, even when the ID
	// repeats. Call it before publishing the adopted session's output.
	AdoptNativeSession(sessionID string)
	UpdatePermissionMode(mode string)
	// NotifyPermissionModeChanged emits the chat-view settings_changed notification
	// for a permission-mode transition WITHOUT persisting the mode or broadcasting a
	// StatusChange. Used when a combined config_option_update already persisted and
	// broadcast the new settings (model/primary-agent together with the new mode) and
	// only the chat notification remains. A no-op when oldMode is empty or unchanged.
	NotifyPermissionModeChanged(oldMode, newMode string)
	// PersistSettingsRefresh folds the option values an agent reported back into the
	// persisted options row as an optionmap.Map DELTA -- the shared merge contract (a
	// non-empty value is set, an empty value DELETES the key, an ABSENT key is preserved;
	// see the optionmap package doc). A provider therefore omits an axis it cannot report
	// (Claude omits permissionMode to keep the stored value, including a startup-time
	// set_permission_mode; ACP omits effort) and sends concrete values for everything it manages.
	PersistSettingsRefresh(refresh optionmap.Map)
	BroadcastStatusActive(sessionID string)
	BroadcastSessionInfo(info map[string]any)
	// PublishInputProcessState reports a change in the feeding process's input
	// readiness. It changes no turn or input. Release provider state locks
	// before this call because publication reads current process state again.
	PublishInputProcessState()
	// NotifyCommandsChanged publishes an immutable snapshot of the session's live
	// commands so the Worker can update its lock-free steerable-command cache,
	// emit an AgentCommandsRevisionLevel pulse, and refresh queued CanSteer flags.
	NotifyCommandsChanged(commands []CommandEntry)
	PersistLeapMuxNotification(content map[string]any)
	// PersistSubagentReport stores one report in this transcript exactly once.
	PersistSubagentReport(write SubagentReportWrite) (stored bool, err error)
	// PersistChildSubagentReport resolves the required row through the durable registry.
	PersistChildSubagentReport(write ChildSubagentReportWrite) (stored bool, err error)
}

// CapturedSessionObservationWriter applies one complete observed state. A newer
// observation expires it. Ordinary turns retain its native-session authority.
type CapturedSessionObservationWriter interface {
	PersistSettingsRefresh(optionmap.Map)
	PublishSessionInfo(map[string]any) bool
	// Retire expires this writer under its effect-admission mutex. It is
	// idempotent and invokes no provider, watcher, logger, or transport callback.
	Retire()
}

// CapturedPlanWriter retains one native observation's authority to update the saved plan.
type CapturedPlanWriter interface {
	UpdatePlan([]byte, leapmuxv1.ContentCompression, string) error
}

// PlanServices stores the plan of the agent.
type PlanServices interface {
	PlanWriterFor(CapturedTranscript) (CapturedPlanWriter, error)
	UpdatePlan(content []byte, compression leapmuxv1.ContentCompression, title string)
}

// CapturedTodoSnapshot owns an immutable list and its original native source.
// Persist reports false without an error after that source expires. A current
// identical list reports true without changing the store or publishing an event.
type CapturedTodoSnapshot interface{ Persist() (bool, error) }

// TodoServices prepares state-only writes without adding transcript rows.
type TodoServices interface {
	PrepareTodoSnapshot(CapturedTranscript, []todoevents.Item) (CapturedTodoSnapshot, error)
}

// GoalServices owns the provider-neutral session goal.
type GoalServices interface {
	// UpsertGoal records the provider's current session goal (see goal.go for the
	// neutral shape and why there is only ever one).
	//
	// It takes the WHOLE goal every time, because every provider that reports one
	// restates it in full -- these are last-write-wins snapshots, not deltas.
	//
	// The sink splits the report by how fast each half changes. The objective,
	// the status and the identity are durable: they go to the agents row and, on
	// a real transition, to one neutral transcript notification. The progress
	// counters ride the ephemeral session-info broadcast. That split is the
	// point of this method: Codex reports after EVERY completed tool call, so a
	// design that persisted the counters would cost a database write and a
	// broadcast per tool call for state nobody keeps.
	//
	// A GoalUpdate marked Snapshot updates state and writes no transcript row.
	//
	// A ROOT sink only. This is where the goal parts company with every other
	// registry primitive on this interface: those redirect a CHILD sink's write
	// to its root owner, and this one REFUSES it and logs.
	//
	// Redirecting is the bug, not the service. Codex collab children are real
	// threads and can carry a goal of their own, so a redirect would replace the
	// session's objective with a subagent's -- under an agent that never had one.
	// A provider drops its child goals before calling this (the Codex handler
	// requires the main thread id), so a refusal here means that provider has a
	// bug, and the log is how it is found.
	//
	// A provider that later wants a per-child goal must change that decision
	// here, not work around it.
	UpsertGoal(update GoalUpdate)
	// UpdateGoalStatus changes the stored goal only when its status equals expected.
	// It replaces the status and clears the status detail under the goal mutex.
	// It preserves the objective and identity. An absent goal stays absent.
	// Only a root sink accepts this operation.
	UpdateGoalStatus(expected, status GoalStatus)
	// ClearGoal removes the session goal. A root sink only, like UpsertGoal.
	//
	// The WRITE is unconditional, and a caller must NOT skip it because its own
	// copy is already empty. Codex's thread/resume pushes thread/goal/cleared to
	// mean "this thread has no goal", which is exactly the case where the
	// worker's in-memory copy is cold and the DATABASE still holds a goal from a
	// previous process. Short-circuiting there would strand that goal forever.
	//
	// `snapshot` marks a clear that RESTATES the absence rather than announcing
	// a removal, the same distinction GoalUpdate.Snapshot draws for the upsert
	// half, and it exists for the same resume. Without it the clear that Codex
	// pushes on resume writes "Goal cleared: X" into the transcript, dated now,
	// for a goal the user removed before the restart. It suppresses the
	// transcript row only; the write and the broadcast still run.
	ClearGoal(snapshot bool)
	// PublishGoalCapabilities re-broadcasts the goal together with the actions
	// the now-registered process supports. A root sink only, like UpsertGoal.
	//
	// It exists because that capability is read from the LIVE agent, and the
	// agent is not reachable until the Manager registers it -- which happens
	// after the provider's start function returns. Every earlier chance
	// to answer (the cold-load response, the WatchEvents replay, the
	// status-active broadcast a provider makes during its own handshake) can run
	// before that, and each would report an agent that can do nothing.
	//
	// Getting this wrong is not a cosmetic loss: the goal card in the Goals &
	// To-dos section is the only route to a FIRST goal, and the card is hidden
	// for an agent that reports no goal capability -- so an answer that is
	// merely early leaves the feature unreachable for the life of the session.
	PublishGoalCapabilities()

	// GoalWriterFor builds the goal writer of one captured publication.
	//
	// A provider that defers its goal writes (Muse runs them after its dispatch
	// lock releases) must capture the writer when the native goal event ARRIVES,
	// not when the deferred write executes: a context replacement between the
	// two would give old native goal data the new session's authority. The
	// captured transcript freezes the publication owner and the native session
	// fact at observation; the returned writer refuses with an error once that
	// authority expires, and ordinary later turns in the same native session
	// keep it valid.
	//
	// The captured content's AgentSessionID must name the captured native
	// session fact: a capture whose expected session disagrees with the live
	// owner's session is not this observation's writer.
	//
	// The direct methods above stay capture-now operations through the same
	// admission machinery; a provider with no delay between observation and
	// write needs no factory.
	GoalWriterFor(captured CapturedTranscript) (CapturedGoalWriter, error)
}

// CapturedGoalWriter applies goal writes under one captured publication's
// authority. Both methods refuse with an error after that authority expires;
// the refusal and a failed persistence share one error policy, so a caller
// that retries treats them the same.
type CapturedGoalWriter interface {
	UpsertGoal(update GoalUpdate) error
	ClearGoal() error
}

// AutoRetryServices schedules and cancels the automatic retries that the
// input queue owns. Each method states its own kind, so a provider cannot ask
// for a kind that is not a retry kind, and a server-error retry carries no
// reset instant.
type AutoRetryServices interface {
	AutoRetryWriter
	// CaptureAutoRetry retains the current provider owner before an output
	// queue can delay the operation.
	CaptureAutoRetry() AutoRetryWriter
}

// UsageLimitMatch checks the native report of the currently queued retry.
// The queue calls it inside the cancellation transaction. A nil match
// clears any usage retry for this agent.
type UsageLimitMatch func(source []byte, updatedAt time.Time) bool

// AutoRetryWriter applies retry operations for one captured provider owner.
type AutoRetryWriter interface {
	// ScheduleUsageLimitRetry asks for a retry a jittered moment after the
	// provider's usage limit resets at resetAt.
	ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte)
	// ScheduleServerErrorRetry asks for a retry after the queue's durable
	// server-error backoff.
	ScheduleServerErrorRetry(sourcePayload []byte)
	// CancelUsageLimitRetry removes the pending usage-limit retry.
	CancelUsageLimitRetry(match UsageLimitMatch)
	// CancelServerErrorRetry removes the pending server-error retry and ends
	// its backoff cycle.
	CancelServerErrorRetry()
}

// ChildAgentSpec supplies a native child identity and its initial stored options.
// A child without a known spawn span must supply its exact provider key.
type ChildAgentSpec struct {
	RegistryRole bgtask.Role
	// SpawnSpanID records the parent tool origin. Several native children may share it.
	SpawnSpanID string
	// ProviderChildKey identifies one exact native child independently of its origin.
	ProviderChildKey string
	Title            string
	Options          optionmap.Map
	// AgentSessionID supplies the initial native session for a new child.
	// A nonempty value must match an existing child's stored session.
	AgentSessionID string
}

// ChildServices owns child transcripts and their in-memory state.
type ChildServices interface {
	// AcquireChildSink creates one child service lifetime without invoking callbacks.
	// Activate publishes its captured progress reset after the caller installs the sink.
	AcquireChildSink(childAgentID string) ChildSinkLease
	// AcquireChildStateSink supersedes cleanup authority while preserving the
	// current activity scope, spans and progress. Activate promotes it to a
	// transcript lifetime when a native turn starts. Activation is idempotent.
	AcquireChildStateSink(childAgentID string) ChildSinkLease

	// --- Subagent transcripts and the background-task registry ---

	// EnsureChildAgent resolves the virtual child that spec identifies in this sink's transcript.
	// It creates an absent child and stores its initial options before publication.
	// Replays and Worker restarts resolve the same stored child.
	// A nonempty ProviderChildKey supplies the registry key also.
	// A span-only lookup refuses an origin that several children share.
	//
	// The sink cleans the model's Title with the common validate.CleanName rule.
	// The provider must supply its original title without a separate cap or character filter.
	// An empty Title preserves the registry title and gives a new agent a pooled fallback title.
	EnsureChildAgent(spec ChildAgentSpec) (childAgentID string, err error)

	// ChildSpawnSpan returns the stored spawn span for childAgentID under this sink.
	// It returns the SpawnSpanID that EnsureChildAgent received, or an empty string for an absent child.
	// The stored child preserves this link after the provider's in-memory index disappears during a Worker restart.
	// A provider uses the link when its CLI restarts a completed child under a different native ID.
	// Claude uses this link to route resumed child output.
	// A read failure returns an error. It differs from an absent row, as LookupBackgroundTask specifies.
	ChildSpawnSpan(childAgentID string) (spawnSpanID string, err error)

	// ChildSink returns a ProviderServices value for the child transcript.
	// The child sink has its OWN span tracker; transcript primitives act on the
	// child. Registry primitives on a child sink write under the same ROOT owner.
	ChildSink(childAgentID string) ProviderServices

	// PersistChildMessage / PersistChildTurnEnd are shorthands for
	// ChildSink(id).PersistMessage / PersistTurnEnd.
	//
	// A DECORATOR of this interface must override these two, because they are the
	// AGENT-source writes its ChildSink override exists to intercept. It need not
	// override PersistChildPrompt or PersistChildUserMessage, and CANNOT usefully:
	// the implementation resolves ChildSink on its own receiver, so those two reach
	// the raw sink whatever a decorator declares. Both write MESSAGE_SOURCE_USER and
	// nothing else, so no decorator acts on them today, and a differential test in
	// tool_transcript_test.go fails the suite the moment that stops being true.
	//
	// A write that must be intercepted therefore has to be an AGENT-source write, or
	// go through ChildSink(id) at the call site rather than through these shorthands.
	PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span SpanInfo) error
	PersistChildTurnEnd(childAgentID string, content MessageContent, span SpanInfo) error

	// PersistChildPrompt writes the spawn prompt as the FIRST message of the
	// child transcript, so the subagent tab opens on the instruction the
	// subagent was given instead of on its first reply. Persisted as a USER
	// message carrying {"content": prompt}, which is the same envelope a typed
	// message uses -- so it renders as markdown, in full, with no per-provider
	// shape for the frontend to learn.
	//
	// Idempotent by emptiness: a no-op when the child transcript already holds
	// a message, and when prompt is blank. A re-attach after a worker restart
	// therefore cannot duplicate the prompt, and a provider that learns the
	// prompt only AFTER the subagent has started talking does not wedge it
	// below the transcript it is supposed to introduce.
	//
	// A valid submission reserves the child's output queue before reading stored
	// emptiness. A retained error means that queue owns the original assignment;
	// later child output waits behind it. Do not submit another copy after a
	// retained error. Concurrent repeats join the first pending assignment.
	PersistChildPrompt(childAgentID, prompt string) error

	// PersistChildUserMessage APPENDS text to a child transcript as a USER
	// message, in the same {"content": text} envelope PersistChildPrompt uses.
	// For a message the parent delivered to a subagent mid-transcript, where
	// PersistChildPrompt cannot help: that one opens the transcript and is a
	// no-op once the subagent spoke.
	//
	// Carries LANDMARK_KIND_USER_MESSAGE, as PersistChildPrompt does, so both
	// the opening prompt and each later message start an episode on the rail.
	//
	// A no-op for a blank text or an empty child id. The envelope shape stays
	// here, with the other transcript primitives, so no provider encodes it.
	PersistChildUserMessage(childAgentID, text string) error

	// CleanupChildAgent releases the per-child service state (span tracker,
	// todos cache, cached child sink) for a child that has reached a final
	// state. A provider calls this once a subagent closes for good so a
	// long-running root that cycles many children does not accumulate a stale
	// SpanTracker + sink ref per closed child until the root itself closes.
	// Idempotent. The child AGENT row and its transcript survive (they live
	// under the root and re-hydrate on reopen); only the in-memory caches are
	// reclaimed. A no-op for an unknown child id.
	CleanupChildAgent(childAgentID string)
}

// ChildSinkLease binds capture and cleanup to one physical child's service lifetime.
// Native session adoption and ordinary turn changes preserve this lifetime.
type ChildSinkLease struct {
	Sink           ProviderServices
	CaptureMessage func(MessageContent, SpanInfo) MessageContent
	// RetainTranscriptSpans keeps mutable span geometry for admitted frames after lease replacement.
	// It returns false if the lease already expired.
	RetainTranscriptSpans func() bool
	Activate              func()
	Cleanup               func() bool
}

// BackgroundTaskServices owns the provider-neutral task registry.
// ChildIdentity is the durable half of a registry row's child linkage: the
// child agent id, and the provider's own native key exactly as first observed.
// The native key is the bytes the provider recognizes on its own wire; the
// registry spelling of the same row can be a derived or escaped digest, which
// no provider command accepts.
type ChildIdentity struct {
	AgentID string
	// ProviderChildKey is the provider's own key bytes; empty for a span-only child.
	ProviderChildKey string
}

type BackgroundTaskServices interface {

	// Registry writes. All are keyed under the ROOT owner of this sink.

	// UpsertBackgroundTask cleans Title with validate.CleanName, the rule that
	// every title column in the worker shares. A command handed over as the
	// title keeps every character of itself, quoting included, so the row
	// labels the command that ran. A Title that the rule empties says what a
	// blank Title says: the row keeps the title it already holds. A provider
	// that has a better fallback for that case applies it BEFORE it calls
	// (acpBridge's terminal/create falls back to "shell").
	UpsertBackgroundTask(task bgtask.Upsert) error
	// UpdateBackgroundTaskDescription changes only descriptive text on an
	// existing row. It preserves lifecycle, linkage and display admission.
	UpdateBackgroundTaskDescription(rowKey, description string) error
	UpdateBackgroundTaskStatus(rowKey string, status bgtask.Status, activeForm string) error
	CloseBackgroundTask(rowKey string, status bgtask.Status) error
	// RenameBackgroundTask atomically re-keys a row from oldKey to newKey,
	// preserving its status, child linkage, and final state. Used when a
	// provider learns the stable child id only on the final update (OpenCode:
	// the row opens under the toolCallId and the session id surfaces late). A
	// no-op when oldKey is absent or newKey is empty.
	RenameBackgroundTask(oldKey, newKey string) error

	// LookupBackgroundTask resolves a provider row key to the child transcript it
	// owns and the row's current status. ok is false when the root's registry
	// holds no such row, and the returned status is meaningless then -- it is the
	// zero Status, StatusUnspecified.
	//
	// err is non-nil when the registry could not be READ at all, which is a third
	// answer and not a miss. A caller must not treat it as "no such row": the two
	// are indistinguishable in the return values, and the decisions that turn on
	// a miss (this is a first start; there is nothing to revive) are all wrong
	// when the truth is "unknown".
	//
	// This is how a provider turns an id the MODEL supplied into one of its own
	// subagents. The registry is the right index for it: it is keyed by row key,
	// it carries the child linkage, and it survives a provider's own bookkeeping
	// being dropped at task end, a worker restart, AND the display cap -- a row
	// that carries a child transcript outlives the capped list the sidebar
	// shows, so the thousandth subagent of a session resolves exactly like the
	// first. A key that identifies nothing (a display name, another session, a
	// foreign address) simply misses.
	LookupBackgroundTask(rowKey string) (childAgentID string, status bgtask.Status, ok bool, err error)

	// LookupChildIdentity resolves a STORED registry key to its durable child:
	// the child agent id and the provider's own native key bytes. The identity
	// arrives typed because its spelling is already stored: re-deriving it as
	// fresh provider input would ESCAPE a derived key and address a row that
	// exists nowhere, so this is the one registry read that takes
	// bgtask.RowIdentity instead of a fresh provider key.
	//
	// ok is false when the root's registry holds no row under that exact
	// spelling or the row owns no child transcript. A span-only child exists
	// with an empty ProviderChildKey: the child is durable, its native key is
	// not. A caller that needs a native key for a wire command treats the empty
	// ProviderChildKey as "no native route" and must not fall back to the
	// registry spelling.
	LookupChildIdentity(identity bgtask.RowIdentity) (ChildIdentity, bool, error)

	// ReviveBackgroundTask returns a FINISHED row to Running, clears its
	// ended_at, and lets the reopened transcript be closed again by the next
	// completion. A no-op for an absent row and for one that is already active,
	// so a duplicate revive is harmless.
	//
	// Call this ONLY with positive evidence that the provider restarted the task.
	// Every other registry write treats a final status as absorbing, because a
	// replayed running update cannot prove a restart and honoring it would leave
	// a row Running that nothing closes -- which pins the parent's thinking
	// indicator for good. This method is the one deliberate exception, and the
	// burden of proof sits with its caller.
	ReviveBackgroundTask(rowKey string) error

	// Registry groups. A group is the set of the root's rows that share a
	// group key; the sidebar heads it with the first label among its rows.

	// LookupBackgroundTaskGroupLabel returns the group label of the newest row
	// (highest seq) of the root that has groupKey and states a label, read from
	// the table, so a row past the display cap counts. A row with no label
	// never hides the label of an older row. ok is false when no row of the
	// root has that key and a label. err is non-nil when the registry could not
	// be read, which is not a miss.
	LookupBackgroundTaskGroupLabel(groupKey string) (label string, ok bool, err error)
	// RelabelBackgroundTaskGroup sets label on every row of the root that has
	// groupKey, in the table and in the cache, and keeps each row's status and
	// every other field. It shares the registry lock and transaction with every
	// other registry write, and it publishes one snapshot when a displayed row
	// changed. A label that validate.CleanNameTo empties, or an empty groupKey,
	// changes nothing.
	RelabelBackgroundTaskGroup(groupKey, label string) error
	// ListBackgroundTaskGroupRowKeys returns the row key of every row of the
	// root that has groupKey, oldest first (by seq), read from the table, so a
	// row past the display cap counts. An empty groupKey returns none. err is
	// non-nil when the registry could not be read.
	//
	// Each key is the stored spelling, the key that ChildSteerer receives as
	// childKey. A provider may send it on its own wire only when the registry
	// stores its native keys as they stand: bgtask.NewRowKey keeps a valid key
	// without a reserved prefix as its own bytes, and derives or escapes any
	// other key.
	ListBackgroundTaskGroupRowKeys(groupKey string) ([]string, error)
}

// SteerOutcome states what the provider knows about one steer.
type SteerOutcome uint8

const (
	// SteerOutcomePending means that the provider still waits for evidence.
	SteerOutcomePending SteerOutcome = iota
	// SteerOutcomeEchoed means that the model read the steer.
	SteerOutcomeEchoed
	// SteerOutcomeDropped means that the provider removed the steer before the model read it.
	SteerOutcomeDropped
	// SteerOutcomeUncertain means that the provider cannot prove delivery or removal.
	SteerOutcomeUncertain
)

// SteerResolution reports the delivery outcome of one queue dispatch.
// A consumed input can carry the receipt of its receiving turn.
type SteerResolution struct {
	InputID   string
	AttemptID string
	Outcome   SteerOutcome
	Receipt   NativeInputReceipt
}

// SteerEchoServices reports delivery outcomes in the order of accepted steers.
type SteerEchoServices interface {
	// ReportSteersEchoed follows the output before the steer and precedes the output after it.
	ReportSteersEchoed(count int)
	// ReportSteersDropped selects the oldest pending steers and writes no transcript row.
	ReportSteersDropped(count int)
	// ReportSteersUncertain retains the oldest inputs and prevents their automatic replay.
	ReportSteersUncertain(count int)
}

// OutputEffectServices captures effects that can wait behind pending transcript rows.
type OutputEffectServices interface {
	// OutputQueue returns the lifetime owner of this transcript's pending writes.
	// It invokes no provider, persistence, progress, or transport callback.
	OutputQueue() *OutputQueue
	// CaptureSteerReport retains the original publisher so a failed effect can be retried.
	// Span lines are snapshotted live inside the input-queue SQLite transaction when the report executes.
	CaptureSteerReport(count int, outcome SteerOutcome) func() error
	// CaptureSteerResolution retains the original publisher for a report about one dispatch.
	// Span lines are snapshotted live inside the input-queue SQLite transaction when the resolution executes.
	CaptureSteerResolution(resolution SteerResolution) func() error
	// CaptureBackgroundTaskExit retains the original physical registry owner and exit decision.
	// A nil operation means that no process-exit registry write is admitted.
	CaptureBackgroundTaskExit(stopped bool) func() error
	// CaptureBackgroundTaskStartFailure retains only the invoked failed attempt's physical writer.
	CaptureBackgroundTaskStartFailure() func() error
}

type ServiceFacets interface {
	OutputEffectServices
	SteerEchoServices
	TranscriptServices
	TurnServices
	SpanServices
	ProgressServices
	ControlServices
	SessionServices
	PlanServices
	TodoServices
	GoalServices
	AutoRetryServices
	ChildServices
	BackgroundTaskServices
	UsageServices
}

// ProviderServices gives a provider one opaque set of focused services.
// NewProviderServices keeps all facets on one underlying agent identity.
type ProviderServices interface {
	ServiceFacets
	providerServices()
}

type providerServices struct {
	OutputEffectServices
	SteerEchoServices
	TranscriptServices
	TurnServices
	SpanServices
	ProgressServices
	ControlServices
	SessionServices
	PlanServices
	TodoServices
	GoalServices
	AutoRetryServices
	ChildServices
	BackgroundTaskServices
	UsageServices
}

func (providerServices) providerServices() {}

func (p providerServices) directForQueue(queue *OutputQueue) (ProviderServices, bool) {
	inner, ok := p.OutputEffectServices.(ProviderServices)
	if !ok {
		return p, false
	}
	if _, isOrdered := inner.(*orderedProviderServices); !isOrdered {
		if _, isProvider := inner.(directForQueueProvider); !isProvider {
			return p, false
		}
	}
	if rt := reflect.TypeOf(inner); rt == nil || !rt.Comparable() {
		return p, false
	}
	if p.SteerEchoServices != inner ||
		p.TranscriptServices != inner ||
		p.TurnServices != inner ||
		p.SpanServices != inner ||
		p.ProgressServices != inner ||
		p.ControlServices != inner ||
		p.SessionServices != inner ||
		p.PlanServices != inner ||
		p.TodoServices != inner ||
		p.GoalServices != inner ||
		p.AutoRetryServices != inner ||
		p.ChildServices != inner ||
		p.BackgroundTaskServices != inner ||
		p.UsageServices != inner {
		return p, false
	}
	direct, _ := directForQueue(queue, inner)
	return direct, true
}

// NewProviderServices composes one implementation into opaque provider facets.
func NewProviderServices(services ServiceFacets) ProviderServices {
	return providerServices{
		OutputEffectServices: services, SteerEchoServices: services,
		TranscriptServices:     services,
		TurnServices:           services,
		SpanServices:           services,
		ProgressServices:       services,
		ControlServices:        services,
		SessionServices:        services,
		PlanServices:           services,
		TodoServices:           services,
		GoalServices:           services,
		AutoRetryServices:      services,
		ChildServices:          services,
		BackgroundTaskServices: services,
		UsageServices:          services,
	}
}

// OptionSettlementState identifies a confirmed or unresolved option.
type OptionSettlementState uint8

const (
	OptionSettlementConfirmed OptionSettlementState = iota + 1
	OptionSettlementUnresolved
)

// OptionSettlement reports whether the provider confirmed one option. A
// confirmed settlement with a nil value removes the option.
type OptionSettlement struct {
	State OptionSettlementState
	Value *string
}

type OptionSettlements map[string]OptionSettlement

// SettingsApplyResult reports whether the provider applied a change without a
// restart. SurfacedOptions is the provider's complete live snapshot.
type SettingsApplyResult struct {
	AppliedLive     bool
	Settlements     OptionSettlements
	SurfacedOptions optionmap.Map
}

func (r SettingsApplyResult) ConfirmedOptions() optionmap.Map {
	confirmed := make(optionmap.Map)
	for id, settlement := range r.Settlements {
		if settlement.State == OptionSettlementConfirmed && settlement.Value != nil && *settlement.Value != "" {
			confirmed[id] = *settlement.Value
		}
	}
	return confirmed
}

// UnconfirmedOptions lists the ids of requested whose exact value the provider did not
// confirm, in ascending order. An id without a settlement is unconfirmed too, because the
// provider said nothing about it. A result without a live snapshot confirms nothing.
func (r SettingsApplyResult) UnconfirmedOptions(requested optionmap.Map) []string {
	var unconfirmed []string
	for _, id := range slices.Sorted(maps.Keys(requested)) {
		settlement := r.Settlements[id]
		if !r.AppliedLive || r.SurfacedOptions == nil || settlement.State != OptionSettlementConfirmed ||
			settlement.Value == nil || *settlement.Value != requested[id] {
			unconfirmed = append(unconfirmed, id)
		}
	}
	return unconfirmed
}

func ConfirmedSettings(options map[string]string) SettingsApplyResult {
	settlements := make(OptionSettlements, len(options))
	surfaced := make(optionmap.Map, len(options))
	for id, value := range options {
		surfaced[id] = value
		settlements[id] = OptionSettlement{State: OptionSettlementConfirmed, Value: &value}
	}
	return SettingsApplyResult{AppliedLive: true, Settlements: settlements, SurfacedOptions: surfaced}
}

func RestartRequiredSettings(options optionmap.Map) SettingsApplyResult {
	settlements := make(OptionSettlements, len(options))
	for id := range options {
		settlements[id] = OptionSettlement{State: OptionSettlementUnresolved}
	}
	return SettingsApplyResult{Settlements: settlements}
}

// RawInput is one frame that an agent receives in the provider's own wire
// format, without the user-message envelope (Agent.SendRawInput).
type RawInput struct {
	// Data is the frame.
	Data []byte
	// Stop is the user stop that the frame delivers, such as the interrupt
	// frame of SendAgentRawMessage. The zero value delivers no stop.
	Stop StopContext
	// ControlInstanceID identifies the control request instance that the frame
	// answers: ControlRequest.InstanceID, or the first claim token that the
	// Worker stored when the provider stated none. Only the Worker's
	// delivery of an answer states it, and every other frame leaves it empty.
	//
	// A provider can replace a waiting request with another instance under the
	// same request ID, for example when the runtime asks something else in the
	// same place. An answer to the replaced instance must not reach the
	// replacement. So a provider that states its own instances delivers an
	// answer only while the instance that the answer states is the request's
	// current instance. It refuses an answer that states no instance, because
	// that answer cannot prove which instance it is for
	// (ControlInstanceRefusal).
	ControlInstanceID string
}

// Input is what LeapMux sends to an agent as one message.
type Input struct {
	// Text is what the user, another agent, or LeapMux wrote.
	Text string
	// Memory is the block of the shared memory that goes before the text, or empty. The transcript
	// and the title of a session never show it.
	Memory string
	// Attachments are the files of the message.
	Attachments []*leapmuxv1.Attachment
}

// Agent is the interface that all coding agent providers must implement.
type Agent interface {
	AgentID() string
	// SendInput delivers a user message and returns once it is DELIVERED --
	// never when the resulting turn ends. Every provider states delivery the
	// same way, whatever its wire protocol:
	//
	//   - A protocol with no acknowledgement (Claude, over stdin): the write to
	//     the process IS the delivery. Return once it lands.
	//   - A protocol that acknowledges (Codex's `turn/started`): return on the
	//     ack, or report the delivery unconfirmed after a limited wait. Send the
	//     request itself without waiting on its response, because a protocol
	//     whose response arrives at TURN END answers a different question.
	//
	// Nothing here may block for the length of a turn. The worker acks the
	// client's RPC and broadcasts the user's message only after this returns, so
	// a provider that waits for the turn makes the browser -- whose deadline is
	// far shorter -- label a delivered message "Failed to deliver", and shows
	// every watcher the assistant's reply before the message that caused it.
	// It also parks the caller's goroutine, and any lifecycle work behind it,
	// for the same span.
	//
	// A turn-level failure is reported afterwards, out of band, through the
	// provider's own error notification -- not by holding this call open.
	// The returned receipt carries the provider identity needed to follow the
	// input through its own turn, or a zero value when the provider assigns none.
	SendInput(input Input) (InputDelivery, error)
	// SendInputForSession validates the supplied session while constructing its native request.
	// It rejects empty and replaced session IDs without sending input, and returns
	// the native receipt when the provider supplies one.
	SendInputForSession(sessionID string, input Input) (InputDelivery, error)
	// PublishTurnActive republishes this provider's turn flag through its sink.
	// It re-reads the flag, so a caller states nothing. The return value is the
	// turn kind that it published, or UNSPECIFIED when it cannot classify it.
	//
	// Manager.SendInput calls it on ErrAgentBusy. That refusal is PROOF that the
	// Worker's view of the turn was wrong -- the Worker dispatched into a turn
	// the provider was already running -- and the one moment both the activity
	// state and the input queue's dispatch guard are known to need repair. It
	// lives on the interface rather than in each provider's SendInput so a new
	// provider cannot leave it out.
	PublishTurnActive() TurnState
	// SendRawInput writes one frame in the provider's own wire format, without
	// the user-message envelope. The Worker writes two kinds of frame through
	// it: the answer to a control request, which states the request instance
	// that it answers, and a frame of SendAgentRawMessage, such as an
	// interrupt, which can carry a user stop. RawInput states which.
	SendRawInput(input RawInput) error
	Stop()
	IsStopped() bool
	DiscardOutput()
	Wait() error
	Stderr() string
	// RootPID returns the PID of the process at the root of this agent's
	// process tree while that process runs. It returns 0 when no process
	// runs: before the start, after the exit, and between the turns of a
	// provider that starts one process for each turn.
	RootPID() int
	HandleOutput(content []byte)
	// OptionGroups returns every agent configuration axis (model, effort,
	// permission mode, and provider-specific options) as option groups,
	// each carrying its current value, default, mutability, and display order.
	// It is the single source for both the read model (catalog + current value)
	// and the persisted settings (via CurrentOptions).
	OptionGroups() []*leapmuxv1.AvailableOptionGroup
	SettingsSnapshot() SettingsApplyResult
	// UpdateSettings applies each included non-empty option to the running agent.
	// Omitted and empty options do not change the live state. The result distinguishes
	// confirmed values from values that need a restart or a later acknowledgement.
	UpdateSettings(options optionmap.Map) SettingsApplyResult
	// ClearContext starts a fresh thread or session on the running process.
	// memoryStartText is the MemoryStartText of the new session (see Options). A
	// failed clear leaves the session before in place, with its own start text.
	// Only ErrContextClearUnsupported permits a restart. Cancellation and failures preserve their errors.
	ClearContext(memoryStartText string) (sessionID string, err error)
	// Interrupt aborts the agent's current turn using the provider-
	// specific signal (SIGINT, JSON-RPC stop, control payload, etc.).
	// Returns nil on success or if the agent is not currently in a turn;
	// returns a non-nil error only when the interrupt mechanism itself
	// failed (e.g. stdin write error).
	Interrupt(stop StopContext) error
}

// ContextCompactor runs a provider-native context compaction. Providers that
// do not expose compaction do not implement this interface.
type ContextCompactor interface {
	CompactContext() error
}

// AutoReviewDenialApprover records authorization for an action that the automatic reviewer denied.
// Recording approval does not execute the action.
// Providers without an automatic reviewer do not implement this interface.
//
// entries are the raw entries of the transcript row that holds the denied review,
// in order. The service reads that row from its own store and unwraps a
// consolidated notification thread, so the provider receives no browser content.
// reviewID selects the review among the entries. The provider owns the wire shape
// of the entries, so it alone finds the review in them.
type AutoReviewDenialApprover interface {
	ApproveAutoReviewDenial(entries []json.RawMessage, reviewID string) error
}

var (
	// ErrAutoReviewApprovalUnsupported reports a provider that has no automatic
	// reviewer whose denial the user can approve.
	ErrAutoReviewApprovalUnsupported = errors.New("agent provider does not support approving an automatic review denial")
	// ErrAutoReviewNotFound reports a review ID that the row does not hold.
	ErrAutoReviewNotFound = errors.New("the transcript row holds no such automatic review")
	// ErrAutoReviewNotDenied reports a review that the reviewer did not deny.
	ErrAutoReviewNotDenied = errors.New("the automatic reviewer did not deny this action")
	// ErrAutoReviewThreadRetired reports a review from a provider thread that the
	// agent no longer runs, for example one that a context clear replaced.
	ErrAutoReviewThreadRetired = errors.New("the automatic review belongs to a thread that the agent no longer runs")
)

// NativeTurnRestarter reports a change that only a new process applies: a
// launch-only change that a native tool made, or a workspace trust that a
// running session does not load. The Worker replaces the process with the same
// session before it sends queued input.
type NativeTurnRestarter interface {
	NativeTurnRestartRequired() bool
}

// InputProcessPreparer reports whether a running process can accept input, and
// prepares it when it can. The Worker calls it before it delivers any native
// input, after it confirms that a process exists. A provider that does not
// implement this interface keeps its current behavior: a running process
// receives input with no preparation step.
//
// The method returns nil when the process is ready. Any error means the
// provider did NOT accept input: the Worker delivers nothing and retains the
// input for a later attempt. ErrInputProcessRestartRequired states the stronger
// fact that no preparation can make this process ready -- the authentication
// state it holds cannot recover -- and asks the Worker to request recovery
// approval. Approval must identify this process and its current conversation.
// The provider must state a restart ONLY from state a fresh process cannot
// inherit: the flag belongs to the physical process, and a replacement starts
// clean.
//
// The call can wait for a native response, so the Worker releases its
// lifecycle lock first. A close or a shutdown that stops the process during
// the wait must surface as the method's own error, never as a stuck lock.
type InputProcessPreparer interface {
	PrepareInputProcess() error
	// InputProcessRecoveryRequired reads process health without native I/O.
	// The flag describes this physical process and does not authorize its stop.
	InputProcessRecoveryRequired() bool
}

// SteerRequest is one input that the Worker's queue steers into a running turn.
type SteerRequest struct {
	// InputID identifies the queue item that the steer delivers. A provider
	// that drops the steer before the model reads it hands the whole request
	// back through RequeueDroppedInput, and the Worker reads the item by this
	// id. The Manager refuses a request without one, so every steer that a
	// provider receives states its item.
	InputID string
	// AttemptID is set when the queue waits for an echo. A new dispatch of the
	// same input gets a new ID, so a late native report cannot resolve it.
	AttemptID string
	// Content is the text of the item. The Worker builds it: a control reply holds
	// the words that state what it answers, and every other input holds the text as
	// its writer wrote it, a message from another agent included.
	Content string
	// Memory is the block of the shared memory that goes before the text, or empty.
	Memory string
	// Attachments are the files of the item, after the provider's attachment
	// policy normalized them.
	Attachments []*leapmuxv1.Attachment
}

// Input returns what the model reads.
func (r SteerRequest) Input() Input {
	return Input{Text: r.Content, Memory: r.Memory, Attachments: r.Attachments}
}

// validate refuses a request that states no queue item. A provider that
// dropped such a steer could not hand it back.
func (r SteerRequest) validate() error {
	if r.InputID == "" {
		return errors.New("the steer request states no queue item")
	}
	return nil
}

// InputSteerer adds input to an active turn. The queue calls it only for an
// explicit Steer operation or a queued answer to an active request.
type InputSteerer interface {
	// SteerInput delivers a steer to the active turn and returns the provider's
	// durable admission receipt when the provider assigns one.
	SteerInput(request SteerRequest) (InputDelivery, error)
	// SupportsSteering reports whether this provider can steer the running
	// process right now. The Manager publishes the answer to the client, which
	// shows or hides the Steer control, so a provider that cannot steer must
	// answer false. A provider that discovers the capability at the handshake
	// answers false until the discovery succeeds. The method belongs to the
	// interface, not to an optional one, so a new provider cannot forget it and
	// claim a capability that it does not have.
	SupportsSteering() bool
}

// SteerPreparer persists buffered output before the queue reserves the steer's position.
// PrepareSteer takes only provider locks and must not wait for a turn to end.
type SteerPreparer interface {
	PrepareSteer()
}

// SteerEchoReporter declares the expected disposition before the provider
// receives a steer. The queue must prepare for an echo that can arrive before
// the call returns. A synchronous command can still finish during the call.
type SteerEchoReporter interface{ SteerDisposition() InputDisposition }

// SteerSurvivor declares whether an accepted steer survives a turn end.
// The answer is constant and takes no lock.
type SteerSurvivor interface{ SteerSurvivesTurnEnd() bool }

// SteerPolicy states when a steer gets its row and whether it survives a turn end.
type SteerPolicy struct {
	Disposition     InputDisposition
	SurvivesTurnEnd bool
}

// SessionInputSteerer validates a recorded question's session while it selects the native target.
// A provider without this capability cannot steer an answer to a recorded question.
type SessionInputSteerer interface {
	InputSteerer
	SteerInputForSession(sessionID string, request SteerRequest) (InputDelivery, error)
}

var (
	ErrContextClearUnsupported = errors.New("agent provider does not support native context clearing")
	ErrContextClearCancelled   = errors.New("the agent provider cancelled context clearing")
	ErrCompactionUnsupported   = errors.New("agent provider does not support native context compaction")
	ErrSteeringUnsupported     = errors.New("the agent cannot take this steer")
	ErrNoActiveTurn            = errors.New("agent has no active turn to steer")
	ErrDeliveryUncertain       = errors.New("agent input delivery is uncertain")

	// ErrAgentBusy reports the opposite condition to ErrNoActiveTurn: the agent
	// already runs a turn, so it refuses input that starts another turn. A
	// provider returns it from SendInput.
	//
	// The condition is transient. The queue must hold the item and dispatch it
	// again after the turn ends. The queue must not record a permanent failure,
	// because the agent works and the text is still deliverable.
	ErrAgentBusy = errors.New("agent is already running a turn")

	// ErrInputSessionChanged is what SendInputForSession returns when the session
	// that it states is empty or is no longer the provider's current session. The
	// provider sends nothing in that case.
	ErrInputSessionChanged = errors.New("the input belongs to a different provider session")

	// ErrInputProcessRestartRequired is what InputProcessPreparer returns when
	// the running process can no longer accept new input, so the Worker must
	// request approval to replace it before delivery. Validated answers may
	// still reach existing questions. The provider accepted no new input, so a
	// replacement cannot duplicate delivery. Codex's expired or
	// replaced ChatGPT login is the case: the process keeps its cached account
	// after an external login, and no account refresh adopts another account.
	ErrInputProcessRestartRequired = errors.New("the agent process must be replaced before it can accept input")
)

// AgentBusyError adds the provider's current turn classification to an
// ErrAgentBusy refusal. The input queue uses it after it releases the dispatch
// identity that collided with the provider's existing turn.
type AgentBusyError struct {
	Err                 error
	ActiveTurnSteerable bool
}

func (e *AgentBusyError) Error() string {
	if e == nil || e.Err == nil {
		return ErrAgentBusy.Error()
	}
	return e.Err.Error()
}

func (e *AgentBusyError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ChildInput carries one user message and its readiness notification.
type ChildInput struct {
	InputID     string
	Content     string
	Attachments []*leapmuxv1.Attachment
	// Ready asks the Worker to reconsider this child's queue. The capture
	// retains the original physical and native source across delayed receipts.
	// Call it outside provider locks. An expired source is a successful no-op.
	Ready func(CapturedTranscript) error
}

// InputReadinessAdmission retains the source of a native readiness observation.
// Acquire returns nil after that source retires.
type InputReadinessAdmission interface{ Acquire() InputReadinessLease }

// InputReadinessLease protects scheduling only. Release it before dispatch.
type InputReadinessLease interface{ Release() }

// ErrInputPending means a prior input awaits native admission without a turn.
// Its readiness notification, rather than a turn event, releases queued input.
var ErrInputPending = errors.New("an earlier input awaits native admission")

// ChildRouteReporter checks an existing child route without activating it.
type ChildRouteReporter interface{ ChildRouteReady(key string) bool }

// ChildSteerer lets a provider send input to a child conversation in its
// process. Queue dispatch resolves the child registry row and drives the owner.
// Providers that cannot send direct child input do not implement this interface.
type ChildSteerer interface {
	// SendChildInput sends a user message to a child conversation identified by
	// childKey (the provider linkage key stored in the registry row_key). Returns
	// ErrChildOperationUnsupported only via the Manager's capability check.
	SendChildInput(childKey string, input ChildInput) (InputDelivery, error)
	// SteerChildInput adds input to the child's active turn and returns any
	// durable native receipt confirmed on admission.
	SteerChildInput(childKey string, request SteerRequest) (InputDelivery, error)
	// ChildSteerPolicy declares when a child steer gets its row and whether it
	// survives a turn end. The answer is constant and takes no lock.
	ChildSteerPolicy() SteerPolicy
	// ActiveChildTurnState classifies the child's current turn after
	// SendChildInput returns ErrAgentBusy.
	ActiveChildTurnState(childKey string) TurnState
}

// ChildInterrupter lets a provider stop a child turn without claiming that the
// provider can send direct input to that child.
type ChildInterrupter interface {
	InterruptChild(childKey string, stop StopContext) error
}

// ErrChildOperationUnsupported is returned when a running agent lacks the
// requested child capability. Input uses ChildSteerer. Interrupt uses
// ChildInterrupter.
//
// Each caller maps it on its own, and the three mappings differ. The
// InterruptChild handler maps it to FailedPrecondition, so the client shows the
// reason. Queue steer maps it to inputqueue.ErrSteeringUnsupported, through
// classifyQueueSteerError. Queue dispatch (SendChildInput) has no case for it
// and passes it to classifyQueueDeliveryError with every other delivery error.
var ErrChildOperationUnsupported = errors.New("agent provider does not support this subagent operation")

// ErrChildRouteNotReady is returned by a child capability when the owner
// process does not yet know the child thread. A worker restart empties the
// in-memory child routes, so the registry row resolves before the provider
// reports the spawn again. The condition is transient: the same call
// succeeds after the owner process reports the spawn.
//
// ErrChildOperationUnsupported is the opposite condition. The provider lacks
// the requested capability. This provider supports it, but its route is not ready.
//
// Each caller maps it on its own. The InterruptChild handler maps it to
// UNAVAILABLE, so the client sends the interrupt again. Queue dispatch
// (SendChildInput) passes it to classifyQueueDeliveryError, which decides how
// the queue records the failed delivery.
var ErrChildRouteNotReady = errors.New("subagent route is not ready in the running owner process; retry")

// ErrChildIdentityRefused reports a conflict with the child's stored identity.
// A later successful identity check can authorize the route again.
var ErrChildIdentityRefused = errors.New("subagent identity does not match the stored child")
