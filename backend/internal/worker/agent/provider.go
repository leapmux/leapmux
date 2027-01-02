package agent

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/leapmux/leapmux/internal/util/optionmap"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/leapmux/leapmux/util/validate"
)

type NotificationKind string

const (
	NotificationKindNone               NotificationKind = ""
	NotificationKindStatus             NotificationKind = "status"
	NotificationKindAPIRetry           NotificationKind = "api_retry"
	NotificationKindCompactionBoundary NotificationKind = "compaction_boundary"
	NotificationKindProviderScoped     NotificationKind = "provider_scoped"
)

type NotificationClassification struct {
	kind                NotificationKind
	key                 string
	completedCompaction bool
	agentError          bool
}

func (c NotificationClassification) Consolidatable() bool {
	return c.kind != NotificationKindNone
}

// Kind returns the notification reduction kind.
func (c NotificationClassification) Kind() NotificationKind { return c.kind }

// Key returns the provider key. Only provider-scoped notifications have a key.
func (c NotificationClassification) Key() string { return c.key }

// CompletedCompaction reports whether a compaction boundary succeeded and
// deserves LANDMARK_KIND_COMPACTION.
func (c NotificationClassification) CompletedCompaction() bool { return c.completedCompaction }

// AgentError reports whether the native notification frame represents an agent
// error that deserves LANDMARK_KIND_AGENT_ERROR.
func (c NotificationClassification) AgentError() bool { return c.agentError }

// AgentErrorNotification marks a non-consolidatable native error notification
// frame so the notification reducer stamps LANDMARK_KIND_AGENT_ERROR on its row.
func AgentErrorNotification() NotificationClassification {
	return NotificationClassification{agentError: true}
}

// StatusNotification selects the transient status slot.
func StatusNotification() NotificationClassification {
	return NotificationClassification{kind: NotificationKindStatus}
}

// APIRetryNotification selects the API retry slot.
func APIRetryNotification() NotificationClassification {
	return NotificationClassification{kind: NotificationKindAPIRetry}
}

// CompactionBoundaryNotification ends the transient status and retains a
// completed compaction boundary.
func CompactionBoundaryNotification() NotificationClassification {
	return NotificationClassification{kind: NotificationKindCompactionBoundary, completedCompaction: true}
}

// IncompleteCompactionBoundaryNotification ends the transient status and
// retains a failed, aborted, or skipped compaction boundary without marking
// the row as a completed compaction landmark.
func IncompleteCompactionBoundaryNotification() NotificationClassification {
	return NotificationClassification{kind: NotificationKindCompactionBoundary}
}

// ProviderScopedNotification keeps the latest notice for a nonempty provider key.
func ProviderScopedNotification(key string) NotificationClassification {
	if key == "" {
		return NotificationClassification{}
	}
	return NotificationClassification{kind: NotificationKindProviderScoped, key: key}
}

type PlanModeControlKind int

const (
	PlanModeControlNone PlanModeControlKind = iota
	PlanModeControlEnter
	PlanModeControlExit
	PlanModeControlPrompt
)

// ChildCapabilities states the operations that a child accepts in its stored native mode.
type ChildCapabilities struct {
	AcceptsMessages  bool
	AcceptsInterrupt bool
}

// QuestionReplyItem pairs one stored non-blocking question payload with the
// user's answer to it.
type QuestionReplyItem struct {
	RequestPayload json.RawMessage
	Answer         string
}

// QuestionReplyResult is the single native input and transcript supplement
// built for one or more answered non-blocking questions.
type QuestionReplyResult struct {
	Text         string
	Supplemental json.RawMessage
}

// Provider bundles the per-provider wire-format hooks the service
// layer invokes without holding a running-agent reference. Plugins are
// stateless and shared across goroutines — a single instance per provider.
//
// This is the backend counterpart to the frontend chat plugin: each agent
// provider has its own JSONL/JSON-RPC frame shape, and the service layer
// dispatches via this interface instead of OR-ing all formats together.
type Provider interface {
	// ResolveProviderData combines native supplemental fields without changing either source.
	ResolveProviderData(MessageContent) []byte
	// Classify categorizes a persisted notification frame for consolidation
	// in reduceNotificationThread. Frames the plugin does not recognize
	// return NotificationClassification{} (Consolidatable() == false).
	Classify(raw json.RawMessage) NotificationClassification
	// IsInterrupt reports whether raw input contains a provider interrupt
	// frame. The normal frontend path uses the InterruptAgent RPC instead.
	//
	// It must recognize the frame that the provider's own Interrupt writes. Each
	// provider pins that round trip in its
	// TestInterrupt_<Provider>WireFormatMatchesProviderClassifier, so a producer
	// and a detector that diverge fail a test rather than a first incident.
	IsInterrupt(content string) bool
	// ResolveOptionConflicts merges requested values over current values and
	// settles any pair of this provider's own option values that cannot hold at
	// once. The service calls it before it writes the optimistic option map, on
	// both the launch path and the settings-edit path.
	ResolveOptionConflicts(current, requested optionmap.Map) optionmap.Map
	// PlanModePermissionMode returns the permission mode an APPROVED plan-mode
	// transition of the given kind switches the agent to, when the user selected
	// none in the approval banner.
	//
	// This is a provider decision because the vocabulary is the provider's own:
	// Claude Code says `plan`/`default`, ZCode says `plan`/`build`, and Codex
	// says `on-request`. Shared code that stamped one provider's spelling would
	// persist a mode the others reject, and the agent would then report a mode its
	// session never entered.
	//
	// A running PlanExitModeReporter knows the exit mode better than this value,
	// which then serves only an agent that does not run.
	//
	// Returns "" when the provider has no plan-mode transition or when its
	// native result handler publishes a runtime-dependent mode. The caller
	// leaves the mode alone until the provider reports it.
	PlanModePermissionMode(kind PlanModeControlKind) string
	// IsSelfDisplayingControlTool reports whether a control response for the
	// named control request (`toolName` is a Claude tool name; other providers
	// ignore it) is ALREADY displayed by the provider's own transcript -- e.g.
	// Claude re-emits AskUserQuestion / ExitPlanMode answers as a user-envelope
	// tool_result. When true, the scroll rail marks that ingested row directly
	// and the service layer persists NO separate structured control-response row
	// (which would double the dot). Every provider except Claude has the service
	// synthesize the structured row and so returns false -- confirmed against the
	// Codex, OpenCode/ACP, and Pi wire protocols, none of which echo a control
	// answer back into their output stream.
	IsSelfDisplayingControlTool(toolName string) bool
	// PlanModeControl classifies a provider-native control request name into
	// the provider-neutral plan-mode operation the service layer should run.
	// Unknown or non-plan controls return PlanModeControlNone.
	PlanModeControl(toolName string) PlanModeControlKind
	// ResolveControlResponse interprets a control response against the
	// stored provider-native control request. It is pure: providers may normalize
	// the response bytes and prune the request into the minimal render context
	// persisted alongside it (plus plan-mode metadata), but the service owns
	// persistence, control-request deletion, option changes, and process I/O.
	ResolveControlResponse(ctx ControlResponseContext) ControlResponseResolution
	// QuestionReply turns the answers to one or more questions that the provider
	// published without waiting into the single input that the provider reads
	// and the supplement that the transcript displays. It is pure: no I/O.
	QuestionReply(items []QuestionReplyItem) (QuestionReplyResult, error)
	// ControlResponseRequestID extracts the stored-control-request lookup id from a raw
	// control response, so the service can find the pending control_request row to
	// answer. Both wire shapes it reads -- the neutral approve/reject envelope
	// ({response:{request_id, ...}}, emitted by AllowResponse/DenyResponse for EVERY
	// provider) and a top-level JSON-RPC id (used by the ACP family and Codex) -- are
	// cross-provider, so every provider delegates to ProviderDefaults.ControlResponseRequestID. The method
	// exists so the lookup is provider-owned dispatch rather than wire parsing in shared service
	// code; no provider narrows it, because narrowing to one shape would break the other's flows.
	ControlResponseRequestID(content []byte) string
	// ControlRequestKey derives the key that this provider publishes a control
	// request under (ControlRequest.RequestID) from what the Worker stores
	// beside that key: the request's payload, and the provider session that the
	// request belongs to. The session decides the key only for a request whose
	// payload states no key of its own, such as the workspace-trust question
	// that LeapMux asks once for each session. ok is false for a payload that
	// states no key.
	//
	// It must give the key that the provider's publication gives, for every
	// payload that the provider publishes. The Worker refuses each answer to a
	// stored request whose payload gives no key or another key
	// (StoredControlRequestAgrees), with RefusalUnreadableRequest, before a
	// provider reads the payload to answer it, because a disagreement means a
	// corrupt store or a fault in the key's derivation. So no provider checks
	// that agreement itself.
	//
	// It is pure: no I/O. The Worker calls it only with a payload that is a
	// JSON object. The default (ProviderDefaults) reads the control_request
	// envelope and a JSON-RPC request. A provider whose payload states its key in another way
	// overrides it.
	ControlRequestKey(payload []byte, agentSessionID string) (key string, ok bool)
	// PlanApprovalOptions resolves live settings for an approved plan prompt or
	// plan exit. An empty mode uses the provider's default exit mode.
	// Bypass requires the preset's exact mode.
	PlanApprovalOptions(permissionMode string) map[string]string
	// PlanApprovalOptionsPrecedeExit reports when the Worker applies
	// PlanApprovalOptions to the approval of a plan exit
	// (PlanModeControlExit):
	//
	//   - true: before it sends the approval, and it does not send the approval
	//     when the provider does not confirm the options. This is right for a
	//     provider that keeps the permission mode apart from plan mode: the exit
	//     leaves the new mode alone, and the first step after the exit already
	//     runs under it.
	//   - false: after the provider took the approval. This is right for a
	//     provider whose permission mode also holds plan mode: a mode that
	//     arrives first ends plan mode, and the exit then has nothing to end.
	//
	// It says nothing about a plan prompt (PlanModeControlPrompt), which has no
	// native exit. The Worker applies those options before it queues the plan.
	PlanApprovalOptionsPrecedeExit() bool
	// PlanExecutionOptions gives the settings that a FRESH session needs before
	// it runs an approved plan (Clear Context). That session takes over the
	// settings of the session that wrote the plan, and it never runs the native
	// exit, so these settings alone end plan mode in it. permissionMode is the
	// mode of the approval, or "" when the approval keeps the permission mode.
	PlanExecutionOptions(permissionMode string) map[string]string
	// SyntheticInterruptNotice returns the display text of the synthetic user row the service
	// persists when the frontend forwards this provider's interrupt frame as a raw message
	// (SendAgentRawMessage). Non-empty only for providers that consume the interrupt SILENTLY:
	// Codex resolves turn/interrupt internally and emits no transcript row for it, so without the
	// synthetic row the interrupt would leave no trace. A provider whose interrupt already
	// surfaces in its own transcript returns "" (no synthetic row).
	SyntheticInterruptNotice() string
	// PermissionModeFromRawInput extracts an eager permission-mode update from a raw control
	// frame in the provider's wire format (Claude's set_permission_mode control_request). The
	// service owns the DB write and the raw forward to the subprocess; the provider owns only the
	// parse. Returns ("", false) for providers whose mode changes never ride a raw control frame.
	PermissionModeFromRawInput(content string) (string, bool)
	// ValidateAttachment enforces the provider's attachment policy against a classified
	// attachment. A nil return accepts it; a non-nil error rejects the whole send. Providers with
	// no restrictions accept everything.
	ValidateAttachment(attachment ClassifiedAttachment) error
	// TurnEndToolUses reports how many tool calls the finished turn made, when
	// the provider's turn-end envelope carries the count. Clients suppress the
	// turn-end sound for a zero-tool turn, so a provider that cannot say must
	// return ok=false rather than 0.
	TurnEndToolUses(content []byte) (count int32, ok bool)
	// ChildCapabilities derives child operations from the child's stored native options.
	// The Worker uses these operations for child tabs and input validation.
	ChildCapabilities(options optionmap.Map) ChildCapabilities
	// ReportsDefaultModelSentinel reports whether this provider's own model
	// catalog lists DefaultModelSentinel as a selectable entry meaning "the
	// account default". Only such a provider gives that entry the default badge
	// (see defaultModelIDForList). Another provider may report an ordinary model
	// literally id'd "default", and its badge must stay where the catalog put it.
	// Defaults to false (ProviderDefaults); only Claude Code overrides it to true.
	ReportsDefaultModelSentinel() bool
	// ResolveResumeHandle checks the client-supplied handle and returns the
	// value that must reach argv, or reports why this provider cannot resume
	// from it.
	//
	// It RETURNS the handle rather than only judging it, and the caller must
	// pass on what it returns. A rule that NORMALIZES before it judges --
	// `validate.SanitizePath`, which the path shape uses, strips control
	// characters and trims whitespace -- otherwise approves one string while
	// the caller hands the process a different one. Pi opens a session file
	// without requiring that it exists, so that split silently started an empty
	// session at a filename nobody typed. One return value makes the checked
	// string and the sent string the same string.
	//
	// A resume handle is NOT one shape across providers, which is why this is a
	// provider decision rather than one rule in shared code. Claude, Codex and
	// the ACP providers issue an opaque TOKEN -- a UUID, a ULID, a thread id --
	// and Claude's reaches `claude --resume <id>` as its own argv element. Pi
	// accepts a session FILE PATH as well as a token, and the token rule
	// refuses a path by design: a Windows path holds `\\`, and any deep path
	// runs past the token byte cap. Applying the token rule to every provider
	// therefore refused a legitimate Pi resume with "session ID contains
	// invalid characters".
	//
	// The default is the token rule (ProviderDefaults), so a provider that issues a
	// token is covered by saying nothing, and only a provider whose handle is
	// something else has to say so.
	//
	// `homeDir` is for a provider whose handle is a PATH and therefore may open
	// with `~`. A token provider ignores it. The caller has it either way, and
	// OpenAgent already hands the same value to `normalizeWorkingDir`.
	ResolveResumeHandle(handle, homeDir string) (string, error)
	// ResumeFileIdentity reads the immutable ID from a resolved file handle.
	// A file whose identity cannot be read still returns isFile=true.
	ResumeFileIdentity(handle string) (id string, isFile bool, err error)
	// ListStoredSessions enumerates the resumable sessions this provider's OWN
	// storage holds for the query's working directory, newest first.
	//
	// A provider decision because every CLI keeps its history in a different
	// place and a different shape:
	//
	//   - A SQLite index: Codex, OpenCode, ZCode, Devin.
	//   - A directory named after a mangled copy of the working directory:
	//     Claude, Pi and Oh My Pi.
	//   - A sidecar beside each transcript: Copilot.
	//
	// Which of those to read, and where the title and the last-activity time
	// sit inside it, is exactly the knowledge that must not leak into shared
	// code.
	//
	// It reads files another program owns, so an implementation must never
	// write to one, and must report the empty result for a store that is
	// absent, unreadable, or shaped differently than the version it was written
	// against. An error is for a fault the caller could act on; the caller
	// still degrades to what it knows without this provider's answer.
	//
	// The default (ProviderDefaults) lists nothing, which is right for a provider
	// whose sessions this worker cannot enumerate.
	ListStoredSessions(ctx context.Context, q StoredSessionQuery) ([]StoredSession, error)
	// ExtractTodoEvent derives a to-do list mutation from one persisted message,
	// or reports that the message changes nothing.
	//
	// This is a provider decision because the to-do list rides each provider's own
	// message shape and nothing else: Claude's `TodoWrite` tool_use envelope and its
	// incremental `Task*` family, Codex's `turn/plan/updated` notification, an ACP
	// `sessionUpdate=plan`, and ZCode's `tool.updated` event. The default
	// (ProviderDefaults) reports nothing, which is right for a provider whose CLI states
	// no to-do list at all.
	//
	// It runs on EVERY persisted message, so each implementation states its own
	// cheap discriminator first -- a span-type switch, or a byte search for the
	// method name. There is no shared pre-filter: one would have to know every
	// provider's markers, which is the coupling this method removes.
	//
	// `spanType` is the message's span type (a tool name where the provider sets
	// one, empty for a top-level notification) and `content` is its decompressed
	// body. `pairedToolUse` resolves the body of the tool_use message that opened
	// this row's span, for a provider whose RESULT half does not repeat the input it
	// needs; it costs a database read, so it is a function that only the parsers
	// which need it call, and it returns nil when there is no such message.
	ExtractTodoEvent(spanType string, content []byte, pairedToolUse func() []byte) (todoevents.Event, bool)
	// ReplyText returns the text of the agent's reply that one native frame
	// holds, exactly as the browser's transcript shows it, and ok=false for a
	// frame that holds no reply text: a tool call, a reasoning block, a
	// status frame.
	//
	// `message.Original` is the frame after ResolveMessageContent,
	// `message.Supplemental` the provider section of the row's supplement,
	// and `message.AgentSessionID` the row's session: the three inputs that
	// the browser plugin reads. agent.ReplyText decides the LeapMux envelopes
	// first: it refuses a notification thread and a row of the reasoning or
	// plan kind, and it reads a valid assembled text row itself. An assembled
	// envelope that the browser refuses as malformed still reaches this
	// method, because the browser hands it to the plugin too. The default
	// (ProviderDefaults) reads nothing, which is right for a provider whose
	// text reaches the transcript only as assembled rows.
	//
	// This is the one stated exception to frontend-owns-message-extraction
	// (CONTRIBUTING.md): a CLI that waits for an agent's reply must not carry the
	// browser's plugins. testdata/reply_text_conformance.json pins each
	// implementation to the browser's extraction.
	ReplyText(message MessageContent) (text string, ok bool)
	// TurnEndText returns the final text that the frame of a turn end repeats,
	// and "" for a frame without one. A turn can end with this text alone, as
	// the answer of a local command does, or with an error of the agent. A
	// side chat shows the text of a failed turn as the cause of the failure. It
	// shows the text of any other turn as the answer when no message of the
	// turn held a reply. The Completion of the message, and not this text, tells
	// whether the turn failed.
	TurnEndText(message MessageContent) string
	// SearchText extracts typed searchable text parts (reply, thinking, plan,
	// tool_call, tool_output, error, notification) from one provider-native
	// transcript frame. Shared LeapMux envelopes (assembled_message, neutral
	// user prompts, notification_thread, artifact publications) are handled by
	// agent.SearchText before delegating here.
	//
	// This is the second stated exception to frontend-owns-message-extraction
	// (CONTRIBUTING.md), pinned to browser Layer 1 extraction by
	// testdata/search_text_conformance.json.
	SearchText(message MessageContent) []SearchPart
	// ReadControlRequest reads one control request of this provider into
	// the neutral prompt that a client draws: a permission with its options,
	// a plan, questions, an MCP elicitation form, or an extension dialog. It
	// never returns nil.
	//
	// A request that it does not recognize reads as GenericPermissionPrompt
	// only when the provider answers that prompt's allow and deny in a form
	// that its runtime reads. Otherwise it reads as UnrecognizedControlPrompt,
	// which offers no answer: a prompt whose answer ResolveControlResponse
	// refuses would fail only after the user chose it.
	//
	// A permission prompt always states its options. A runtime that states
	// none gets LeapMux's own (AllowDenyOptions, or a provider's own once,
	// session and deny), so every answer is the choice of one option.
	ReadControlRequest(input ControlRequestInput) *leapmuxv1.ControlPrompt
	// AnswerControlRequest builds this provider's answer to one decision
	// about the prompt that ReadControlRequest read. The Worker claims and
	// records the answer's content, and ResolveControlResponse then turns it
	// into the runtime's own answer. A decision that does not answer the
	// prompt fails with ErrInvalidControlDecision.
	AnswerControlRequest(input ControlAnswerInput) (ControlAnswer, error)
	// SplitUsageModel separates the model family and effort for Usage.
	SplitUsageModel(nativeID string) (family, effort string)
	// UsageModelVariants returns additional native IDs for a family filter.
	UsageModelVariants(family string) []string
	// ShellCommandOf returns the whole shell command that a permission request asks about. ok is
	// true only when an approval means "run exactly this command once". The Worker allows a plain
	// command of the shared memory in place of the user (memory.PlainCommand), and it decides
	// from this command alone. So a provider returns false for:
	//
	//   - a request that a person must answer
	//   - a request that asks for something else than the command
	//   - a command that the provider does not know for certain, such as one whose row does not
	//     exist yet
	ShellCommandOf(input ControlRequestInput) (command string, ok bool)
	// RevisesCall reports whether after can state another tool call than before. Both are the
	// row that opened one call, and after has a new supplement. A model can give two parallel
	// calls one ID, and the adapters of some programs take the second one for a new form of the
	// first one. An argument that before did not state yet only completes the call. An argument
	// with another value can be another call. No request reads such a row then.
	RevisesCall(before, after MessageContent) bool
	// ScanUsageHistory incrementally scans this provider's native on-disk
	// session transcripts or databases, emitting deduplicated UsageRecord and
	// UsageAccountInfo values and returning updated resumable cursors.
	ScanUsageHistory(ctx context.Context, q UsageScanQuery, emit func(UsageRecord) error, emitAccount func(UsageAccountInfo) error) (UsageScanResult, error)
	// PollUsageQuota queries this provider's stateless/CLI/HTTP quota and
	// account status when no live session implements LiveQuotaRefresher.
	PollUsageQuota(ctx context.Context, q StoredSessionQuery) (UsageQuotaPollResult, error)
	// CommandDiscoveryConfig declares this provider's on-disk skill/command roots,
	// built-in commands, trigger prefixes, and formatting rules.
	CommandDiscoveryConfig(ctx context.Context, q CommandDiscoveryQuery) CommandDiscoveryConfig
	// IsCommandText reports whether text begins with a provider-interpreted leading
	// command or a known multi-segment command, while returning false for POSIX paths.
	IsCommandText(text string, knownCommands []string) bool
	// CanSteerCommand reports whether text may be steered into a running turn.
	// Ordinary non-command prose returns true; leading commands return false unless
	// explicitly supported by the provider's live catalog.
	CanSteerCommand(text string, live []CommandEntry) bool
}

// PlanExitModeDeferrer is a RUNNING provider that cannot apply the permission
// mode of an approved plan exit itself, because the exit must complete first.
//
// ZCode is the case: session/setMode turns the plan flag off, so a mode sent
// while its ExitPlanMode request still runs makes the exit fail with "You are not
// in plan mode". The provider holds the mode and sends it once its own
// event reports the exit turned the flag off.
//
// The provider publishes each mode that its session enters, so the service
// stores no mode for it: a mode that the provider cannot apply must not look
// like the mode that runs.
//
// The service type-asserts this on the agent it has running, because only the
// instance knows its session's native state; the static Provider interface
// carries no part of it. A provider that needs nothing here simply does not
// implement it.
type PlanExitModeDeferrer interface {
	// DeferPlanExitMode hands the provider the permission mode an approved plan
	// exit chose. The mode is a value of the provider's permission-mode axis
	// other than the plan value, and the provider owns applying it at its own
	// moment.
	//
	// The provider calls settled once, when it knows the mode that the session
	// runs: with nil when that is the chosen mode, and otherwise with the reason
	// why not. It drops settled without a call when something later replaced the
	// exit: a choice of the user, another plan, a new session, or the end of the
	// process. settled reads the agent's settings and writes to the store, so the
	// provider holds no lock across the call and does not run it on its reader.
	DeferPlanExitMode(mode string, settled func(refusal error))
}

// PlanExitModeReporter is a RUNNING provider whose runtime itself returns to the
// permission mode from before the plan. The provider publishes each mode that
// the runtime reports, so the service stores no mode for its approved plan exit.
type PlanExitModeReporter interface {
	// PlanExitMode is the permission mode that an approved plan exit returns to
	// when the approval states none, or "" when the session does not know it.
	PlanExitMode() string
}

// ForkCapable is an optional interface for a RUNNING agent whose provider
// discovers native conversation-history fork support dynamically (for example,
// an ACP provider advertising sessionCapabilities.fork during initialize).
//
// The service type-asserts this on the live Agent before falling back to
// Registration.Fork. A provider whose fork capability is purely static
// does not need to implement this interface.
type ForkCapable interface {
	// SupportsNativeFork reports whether this running agent currently supports
	// native conversation-history forking.
	SupportsNativeFork() bool
}

// ValidForkID requires the provider to identify a distinct conversation.
func ValidForkID(source, id string) bool { return id != "" && id != source }

// SessionForker lets the process that owns an active session fork it for another tab.
// Some providers require an active source or give only one process access to it.
type SessionForker interface {
	// ForkHeldSession forks sessionID and returns the id of the fork, or "" for a
	// session that holds no conversation. held is false when this process does not
	// hold the session, and the other results then state nothing.
	ForkHeldSession(ctx context.Context, sessionID string) (forkedID string, held bool, err error)
}

type ProviderDefaults struct{}

// ErrQuestionReplyUnsupported reports that the provider publishes no question
// that LeapMux owns.
var ErrQuestionReplyUnsupported = errors.New("the provider publishes no question that LeapMux owns")

// QuestionReply defaults to ErrQuestionReplyUnsupported: a provider that
// publishes no LeapMux-owned question receives no answer to one.
func (ProviderDefaults) QuestionReply([]QuestionReplyItem) (QuestionReplyResult, error) {
	return QuestionReplyResult{}, ErrQuestionReplyUnsupported
}

func (ProviderDefaults) ResolveProviderData(content MessageContent) []byte {
	return content.Original
}

// RevisesCall defaults to false, for a provider whose rows keep the arguments of their call.
func (ProviderDefaults) RevisesCall(MessageContent, MessageContent) bool { return false }

func (ProviderDefaults) Classify(json.RawMessage) NotificationClassification {
	return NotificationClassification{}
}

func (ProviderDefaults) IsInterrupt(string) bool { return false }

// ReplyText defaults to NO native reply text: a provider whose text reaches
// the transcript only as assembled rows says nothing, and agent.ReplyText
// reads those rows itself.
func (ProviderDefaults) ReplyText(MessageContent) (string, bool) { return "", false }

// TurnEndText defaults to none, for a provider whose turn end holds no text and no error.
func (ProviderDefaults) TurnEndText(MessageContent) string { return "" }

// SearchText defaults to no native searchable parts. Concrete providers
// override this for their wire formats.
func (ProviderDefaults) SearchText(MessageContent) []SearchPart { return nil }

// ExtractTodoEvent defaults to NO to-do list. A provider whose CLI states one
// overrides this with the shape that carries it.
func (ProviderDefaults) ExtractTodoEvent(string, []byte, func() []byte) (todoevents.Event, bool) {
	return todoevents.Event{}, false
}

func (ProviderDefaults) ResumeFileIdentity(string) (string, bool, error) { return "", false, nil }

// ResolveResumeHandle defaults to the token rule. Pi and Oh My Pi also accept files.
// `validate.ValidateSessionID` states that rule and says why each
// half of it exists -- above all the leading hyphen, which one argv element is
// enough to turn into a flag. The token rule refuses rather than normalizes, so
// an accepted handle comes back exactly as it arrived.
func (ProviderDefaults) ResolveResumeHandle(handle, _ string) (string, error) {
	if err := validate.ValidateSessionID(handle); err != nil {
		return "", err
	}
	return handle, nil
}

// ListStoredSessions defaults to NO sessions: a provider whose store this
// worker cannot read is covered by saying nothing, and the caller still offers
// whatever the worker's own database recorded.
func (ProviderDefaults) ListStoredSessions(context.Context, StoredSessionQuery) ([]StoredSession, error) {
	return nil, nil
}

func (ProviderDefaults) SplitUsageModel(nativeID string) (string, string) { return nativeID, "" }

func (ProviderDefaults) UsageModelVariants(string) []string { return nil }

func (ProviderDefaults) ScanUsageHistory(context.Context, UsageScanQuery, func(UsageRecord) error, func(UsageAccountInfo) error) (UsageScanResult, error) {
	return UsageScanResult{}, nil
}

func (ProviderDefaults) PollUsageQuota(context.Context, StoredSessionQuery) (UsageQuotaPollResult, error) {
	return UsageQuotaPollResult{}, nil
}

func (ProviderDefaults) CommandDiscoveryConfig(_ context.Context, q CommandDiscoveryQuery) CommandDiscoveryConfig {
	return DefaultCommandDiscoveryConfig(q)
}

func (ProviderDefaults) IsCommandText(text string, knownCommands []string) bool {
	return DefaultIsCommandText(text, knownCommands)
}

func (ProviderDefaults) CanSteerCommand(text string, live []CommandEntry) bool {
	return DefaultCanSteerCommand(text, live)
}

// ResolveOptionConflicts defaults to a plain merge: a provider whose option axes are
// independent has no conflict to settle.
func (ProviderDefaults) ResolveOptionConflicts(current, requested optionmap.Map) optionmap.Map {
	return current.Merge(requested)
}

// IsSelfDisplayingControlTool defaults to false: a provider that doesn't echo control
// answers into its own transcript relies on the service layer's synthetic display row.
// The ACP-based providers inherit this via their ProviderDefaults embedding.
func (ProviderDefaults) IsSelfDisplayingControlTool(string) bool { return false }

func (ProviderDefaults) PlanModeControl(string) PlanModeControlKind { return PlanModeControlNone }

// PlanModePermissionMode defaults to "", which pairs with the PlanModeControlNone above:
// a provider that recognizes no plan-mode tool never reaches a transition, so it has no
// target mode to state. A provider that overrides PlanModeControl must override this too.
func (ProviderDefaults) PlanModePermissionMode(PlanModeControlKind) string { return "" }

// PlanApprovalOptions defaults to none: a provider with no plan-mode-prompt flow settles no
// options on approval. The ACP-based providers inherit this via their ProviderDefaults embedding.
func (ProviderDefaults) PlanApprovalOptions(string) map[string]string { return nil }

// PlanApprovalOptionsPrecedeExit defaults to false: the permission mode of most providers also
// holds plan mode, so only the native exit may end it.
func (ProviderDefaults) PlanApprovalOptionsPrecedeExit() bool { return false }

// PlanExecutionOptions defaults to the permission mode alone: the permission mode of most
// providers also holds plan mode, so the mode of the approval ends it.
func (ProviderDefaults) PlanExecutionOptions(permissionMode string) map[string]string {
	if permissionMode == "" {
		return nil
	}
	return map[string]string{OptionIDPermissionMode: permissionMode}
}

// SyntheticInterruptNotice defaults to "": a provider whose interrupt surfaces in its own
// transcript (or that is interrupted via the InterruptAgent RPC rather than a raw frame) needs no
// synthetic notice. The ACP-based providers inherit this via their ProviderDefaults embedding.
func (ProviderDefaults) SyntheticInterruptNotice() string { return "" }

// PermissionModeFromRawInput defaults to ("", false): a provider whose permission-mode changes
// don't ride raw control frames carries no eager-parse path. The ACP-based providers inherit this
// via their ProviderDefaults embedding.
func (ProviderDefaults) PermissionModeFromRawInput(string) (string, bool) { return "", false }

func (ProviderDefaults) TurnEndToolUses(content []byte) (int32, bool) {
	return DefaultTurnEndToolUses(content)
}

// ChildCapabilities disables child input and interrupt unless the provider supplies them.
func (ProviderDefaults) ChildCapabilities(optionmap.Map) ChildCapabilities {
	return ChildCapabilities{}
}

// ReportsDefaultModelSentinel defaults to false: a provider whose CLI reports
// concrete model ids only must keep the default badge on the entry its own
// catalog designates, even when one of those ids happens to be "default".
func (ProviderDefaults) ReportsDefaultModelSentinel() bool { return false }

// DefaultTurnEndToolUses reads a top-level "num_tool_uses" number. Every
// provider shipped today puts it there, but the decision stays behind the
// interface. When a provider puts it elsewhere, that provider overrides the
// method, and no package-level helper adds a switch on the provider (see
// CONTRIBUTING.md).
func DefaultTurnEndToolUses(content []byte) (int32, bool) {
	var env struct {
		NumToolUses *int32 `json:"num_tool_uses"`
	}
	if err := json.Unmarshal(content, &env); err != nil || env.NumToolUses == nil {
		return 0, false
	}
	return *env.NumToolUses, true
}

// ProviderOrDefault resolves the provider a request asked for to the provider
// the worker will actually run.
//
// One site, because two handlers that answer for the same tab must agree about
// which CLI a request means. OpenAgent spawns Claude Code for a request that
// omits the field, so a listing handler that took the field literally would
// report no resumable sessions and then let OpenAgent resume one of them.
func ProviderOrDefault(provider leapmuxv1.AgentProvider) leapmuxv1.AgentProvider {
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	}
	return provider
}
