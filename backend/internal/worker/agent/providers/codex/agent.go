package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/pathutil"
	"golang.org/x/sync/singleflight"
)

// How long a `turn/start` waits for its `turn/started` ack before it reports
// the delivery unconfirmed.
//
// This timeout limits the DELIVERY, not the turn. Codex emits `turn/started` as soon as it
// accepts the request, so this only has to cover the process being busy, not
// any model work. It is well inside the client's own RPC deadline, so an
// unacknowledged send surfaces as a stated failure rather than as the client
// giving up on a message the worker did deliver.
const turnStartAckTimeout = 10 * time.Second

// The tags of the ack timers. A test traps them on a mock clock.
const (
	codexTurnStartAckTimerTag  = "codex-turn-start-ack"
	codexCompactionAckTimerTag = "codex-compaction-ack"
)

type codexOpenCompaction struct {
	itemID string
	turnID string
}

// Agent manages a single Codex app-server process.
type Agent struct {
	resumeOutput               *agent.ResumeOutput
	resumeFrames               *providerkit.ResumeFrames
	providerkit.JSONRPCProcess // shared process lifecycle + JSON-RPC plumbing
	outputMu                   sync.Mutex
	// turnDispatchMu orders input writes, settings changes, and context replacement.
	// Response waits for input run after this mutex releases.
	turnDispatchMu sync.Mutex

	model string
	// effort is the selection: the effort that someone chose, a level or Auto, from
	// the launch options, an UpdateSettings request, or an accepted retry. It is ""
	// when nobody chose one. No reported level becomes the selection (see
	// configuredEffort and echoedEffort). Guarded by Mu.
	effort string
	// configuredEffort is the level that the thread's configuration selects:
	// model_reasoning_effort of the config TOML, as the thread/start, thread/resume
	// or thread/fork response reports it. "" when no configuration sets one. A turn
	// states it while the selection is "". Guarded by Mu.
	configuredEffort string
	// echoedEffort is the level that thread/settings/updated reported while the
	// selection was "": the configured level, or the level that Codex clamped it to
	// for the model. It is observed, never the selection. A model change, a new
	// thread or a selection change resets it. Guarded by Mu.
	echoedEffort     string
	workingDir       string
	additionalDirs   []string
	sink             agent.ProviderServices
	sideQuestion     bool
	sideQuestionText func(string)
	// resumingThread is true only while a thread/resume handshake is in flight.
	//
	// It is what tells a goal RESTATEMENT from a goal EVENT. Codex marks the
	// resume snapshot with a null turnId, but it uses null for every report made
	// outside a turn -- including the acknowledgement of a thread/goal/set this
	// worker issued -- so the null alone reads a user's own action as history.
	// Atomic because the read loop consults it from its own goroutine while the
	// handshake sets it.
	resumingThread atomic.Bool

	// Codex-specific state.
	threadID string // from thread/start or thread/resume
	// costThreadID and costMicros hold the last published cost and its thread.
	// Guarded by Mu.
	costThreadID       string
	costMicros         int64
	costWork           providerkit.CoalescingWork
	skillsWork         providerkit.CoalescingWork
	liveCommands       []agent.CommandEntry
	liveCommandsReady  bool
	liveCommandsRev    uint64
	turnRetrySupported bool // Confirmed durable paginated start with raw events.
	mainTurn           codexMainTurn
	// authenticationRecoveryRequired retains a confirmed authentication
	// failure (session.go) on THIS physical process: no later input may reach
	// it, and the Worker must replace it. Guarded by Mu.
	authenticationRecoveryRequired bool
	// inputAuthenticationChecked records the one account/read that this
	// process's first input paid (session.go). Guarded by Mu.
	inputAuthenticationChecked bool
	inputAuthenticationChecks  singleflight.Group
	steerLedger                providerkit.IdentifiedSteerLedger
	// Mu protects the requests and the held native turn end.
	pendingSteerCalls   map[providerkit.SteerTicket]struct{}
	pendingSteerTurnEnd json.RawMessage
	// outputMu protects notifications that follow the held turn end and their replay.
	deferredSteerOutput  []*providerkit.ParsedLine
	replayingSteerOutput bool
	// outputMu protects echoed steers whose native turn has yet to end.
	replySteers []agent.NativeInputReceipt
	// pendingStart keeps delivery ownership after a caller stops waiting.
	pendingStart     *codexPendingTurnStart
	replyStarts      map[string]*codexTrackedReply
	settingRevisions map[string]uint64
	// A contextCompaction item can confirm a compact request before its JSON-RPC
	// response arrives. Non-nil only while CompactContext waits for acceptance.
	compactionStartAck chan struct{}
	openCompactions    map[string]codexOpenCompaction

	// permissionMode is the LeapMux permission mode, such as "on-request" or
	// "auto-review". codexApprovalWire maps it to the native approval policy and
	// approvals reviewer.
	permissionMode string
	// permissionProfile is the Codex permission profile id, such as ":workspace".
	permissionProfile string
	// permissionsAcknowledged reports that Codex accepted the current permission
	// settings: a thread/start or thread/resume response, a thread/settings/update
	// reply, or the turn/started of a turn/start that carried them. A change clears it
	// until Codex accepts the new values. The standing approval waits for it (see
	// bypassActiveLocked). Guarded by Mu.
	permissionsAcknowledged bool
	// permissionProfiles is the profile catalog that permissionProfile/list reported,
	// with explicit availability. An unavailable query uses the static seed. Guarded by Mu.
	permissionProfiles codexPermissionProfileCatalog
	// refusedModes holds the permission modes that the managed requirements or the
	// config refuse. Empty when every mode is allowed. Guarded by Mu.
	refusedModes map[string]struct{}

	collaborationMode string // Codex collaboration mode ("default" or "plan")
	serviceTier       string // Codex service tier ("default" or "fast")
	turnSawPlan       bool   // whether the current turn produced a plan item
	turnPlanText      string // final text of the current turn's plan item
	turnAssistantText string // final assistant message text for the current turn
	// planPromptRequestID is the plan-approval card that is still open.
	//
	// ONE plan is stored for each agent, and UpdatePlan REPLACES it, so a card from
	// an earlier turn approves a plan it never showed. The card is keyed by turn, so
	// two of them can coexist -- and the composer renders the OLDEST, which makes the
	// newer one invisible. Guarded by a.Mu.
	planPromptRequestID string
	// reasoningStreamKind records, per reasoning itemId, which reasoning sub-stream
	// ("summary" or "raw") was seen first, so the token counter counts
	// only one of them. Codex can emit both summaryTextDelta and textDelta for the
	// SAME reasoning item (they are the same generation surfaced two ways), which
	// would otherwise double-count. Locking onto whichever arrives first keeps the
	// counter moving for models that stream only one of the two.
	reasoningStreamKind   map[string]string
	reasoningRetainedKind map[string]string
	reasoningSummaryIndex map[string]int
	reasoningSummarySeen  map[string]bool
	reasoningSummaryBreak map[string]bool
	generationBuffer      providerkit.GenerationBuffer
	retryResolution       providerkit.RetryResolution
	incompleteTools       map[string]*codexIncompleteTool
	incompleteToolOrder   uint64
	// closedSpans remembers tool item IDs force-closed by interrupt or teardown
	// so late output deltas and item/completed frames are dropped. Guarded by Mu.
	closedSpans     providerkit.ClosedSpanSet
	availableModels []*agent.ModelInfo
	// collabChildren is the durable in-process route from each Codex child
	// thread to its LeapMux transcript. The route survives completed runs, so
	// a follow-up turn reuses the same transcript. ClearContext removes it,
	// because the new root thread owns a different child tree.
	collabChildren map[string]*codexChildState
	// retiredCodexThreads prevents notifications from a replaced context from
	// creating routes or transcript rows in the new context.
	retiredCodexThreads map[string]struct{}
	// collabChildItems records the child thread that owns a tool item. Output
	// deltas carry only an item ID, so this index restores the transcript route.
	// Guarded by Mu.
	collabChildItems map[string]string
	// codexSpawnPrompts holds Multi-Agent V2 spawn arguments until the matching
	// subAgentActivity supplies the child thread ID.
	codexSpawnPrompts map[string]string
	// Raw execution state uses outputMu. Identities survive duplicates until turn cleanup or eviction.
	rawExecutionCalls map[codexRawExecutionKey]*codexRawExecutionCall
	rawExecutionOrder uint64
	// interruptCalls coalesces concurrent interrupts for one Codex turn. A
	// successful call stays cached until the turn ends, so a late retry cannot
	// send another request for an already interrupted turn. Guarded by Mu.
	interruptCalls map[codexInterruptKey]*codexInterruptCall
	// acceptedNoticeKeys records the notices that reached storage in this process.
	// A failed write leaves its key absent so the next copy can retry. Guarded by Mu.
	acceptedNoticeKeys map[string]struct{}
	// retryOffer is the live turn-retry offer. Guarded by Mu.
	retryOffer *codexTurnRetryOffer
	// retryOfferMu serializes each change of retryOffer with its broadcast, so
	// the broadcasts reach the sink in the order of the changes. The sink
	// caches the last value, and a stale offer that arrives last would stay
	// on the banner. Take it before Mu, never while Mu is held.
	retryOfferMu sync.Mutex
	// retry owns the gap between the stopped turn and its replacement. Mu protects it.
	// Each operation retains its own cancellation state after this pointer changes.
	retry *codexTurnRetry
	// accountIdentityKey holds the canonical non-secret usage identity key from
	// account/read or account/updated (e.g. "codex:acct:<id>"). Guarded by Mu.
	accountIdentityKey string
	// rateLimitsByLimitID holds the latest rate-limit windows per limit slot so
	// updates for one limitId (e.g. "codex_spark") never clobber another (e.g. "primary").
	// Guarded by Mu.
	rateLimitsByLimitID map[string]codexRateLimitSlotState
}

// codexMainTurn owns one main turn's identity and retry state. Agent.Mu protects it.
// A retry keeps its own input copy and completion channel after this record ends.
type codexMainTurn struct {
	model string
	id    string
	input []map[string]any
	// memory is the shared memory that came with the turn, or with its last steer that
	// had one. A retry sends it again, because the revert of the turn removes it.
	memory              string
	agentMessageStarted bool
	ended               chan struct{}
	steers              int
}

func (turn *codexMainTurn) finish() {
	if turn.ended != nil {
		close(turn.ended)
	}
	*turn = codexMainTurn{}
}

// codexTurnRetryOffer is the retry the safety-buffering notice offers: send the
// running turn's input again on a faster model.
type codexTurnRetryOffer struct {
	turnID string
	model  string
}

type codexInterruptKey struct {
	threadID string
	turnID   string
}

type codexInterruptCall struct {
	commands map[string]struct{}
	done     chan struct{}
	err      error
	accepted bool
}

// startOrResumeThread sends thread/start, or thread/resume when the launch
// carries a stored thread ID. It returns the thread ID and effective model
// reported by Codex. A resume that does not hold fails the whole start; see
// providerkit.ResumeFailedError.
func (a *Agent) startOrResumeThread(
	threadParams map[string]any, resumeSessionID string, timeout time.Duration,
) (codexThreadResult, error) {
	if resumeSessionID != "" {
		threadParams["threadId"] = resumeSessionID
		// LeapMux reads transcript history from its own database.
		threadParams["excludeTurns"] = true
		return a.resumeThread(threadParams, resumeSessionID, timeout)
	}
	thread, err := a.startThread(threadParams, timeout)
	if err != nil {
		return codexThreadResult{}, err
	}
	if thread.ID == "" {
		return codexThreadResult{}, fmt.Errorf("codex thread/start: response did not contain a thread ID")
	}
	return thread, nil
}

type codexThreadResult struct {
	ID             string
	settings       map[string]*string
	retrySupported bool
}

type codexLifecyclePolicy uint8

const (
	codexLifecycleIgnored codexLifecyclePolicy = iota
	codexLifecycleAuthoritative
)

// applyThreadResult folds a thread/start, thread/resume or thread/fork response into
// the agent. Caller holds a.Mu.
func (a *Agent) applyThreadResult(result codexThreadResult) {
	a.turnRetrySupported = result.retrySupported
	// thread/start states no effort, and a resume or a fork applies the configuration
	// again, so the response reports the level that the thread's configuration selects:
	// the configured level, never the selection. A null means that no configuration
	// sets one. The new thread forgets what the old one echoed.
	if value, present := result.settings[agent.OptionIDEffort]; present {
		a.configuredEffort = ""
		if value != nil {
			a.configuredEffort = *value
		}
		a.echoedEffort = ""
	}
	for _, axis := range codexAxes {
		value, present := result.settings[axis.id]
		if !present || axis.lifecyclePolicy == codexLifecycleIgnored {
			continue
		}
		if value == nil {
			if axis.lifecycleDefault != "" {
				axis.set(a, axis.lifecycleDefault)
			}
			continue
		}
		if *value != "" {
			axis.set(a, *value)
		}
	}
}

type codexThreadResponse struct {
	Cwd                   string   `json:"cwd"`
	RuntimeWorkspaceRoots []string `json:"runtimeWorkspaceRoots"`
	Thread                struct {
		ID          string `json:"id"`
		HistoryMode string `json:"historyMode"`
		Ephemeral   *bool  `json:"ephemeral"`
	} `json:"thread"`
	Model                   string          `json:"model"`
	Effort                  json.RawMessage `json:"reasoningEffort"`
	ServiceTier             json.RawMessage `json:"serviceTier"`
	ApprovalPolicy          json.RawMessage `json:"approvalPolicy"`
	ApprovalsReviewer       json.RawMessage `json:"approvalsReviewer"`
	ActivePermissionProfile json.RawMessage `json:"activePermissionProfile"`
}

func (a *Agent) sendThreadRequest(
	method string, params map[string]any, timeout time.Duration,
) (codexThreadResult, error) {
	// Codex restores saved extras when this field is absent, even after
	// the caller changes cwd. Send the primary for a single-root launch.
	cwd, _ := params["cwd"].(string)
	if cwd == "" {
		cwd = a.workingDir
	}
	roots := append([]string{cwd}, a.additionalDirs...)
	params = maps.Clone(params)
	if params == nil {
		params = make(map[string]any)
	}
	params["cwd"] = cwd
	params["runtimeWorkspaceRoots"] = roots
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return codexThreadResult{}, fmt.Errorf("marshal %s params: %w", method, err)
	}
	resp, err := a.SendRequest(method, paramsJSON, timeout)
	if err != nil {
		return codexThreadResult{}, err
	}
	var response codexThreadResponse
	var result codexThreadResult
	var threadID string
	if decodeErr := json.Unmarshal(resp, &response); decodeErr != nil {
		// A malformed result can still identify the thread that Codex subscribed.
		var identity struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if json.Unmarshal(resp, &identity) == nil {
			threadID = identity.Thread.ID
		}
		err = fmt.Errorf("codex %s: failed to parse response: %w", method, decodeErr)
	} else {
		threadID = response.Thread.ID
		result, err = parseCodexThreadResponse(method, response)
		if err == nil && (!sameRoot(cwd, response.Cwd) || !slices.EqualFunc(roots, response.RuntimeWorkspaceRoots, sameRoot)) {
			err = fmt.Errorf("codex %s returned different working folders", method)
		}
	}
	if err != nil {
		sourceThreadID, _ := params["threadId"].(string)
		if threadID != "" && threadID != a.currentThreadID() && threadID != sourceThreadID {
			a.unsubscribeCodexThread(threadID)
		}
		return codexThreadResult{}, err
	}
	return result, nil
}

// resumeThread sends `thread/resume` and returns the thread ID and effective
// model that Codex reported. An RPC error, a response that does not parse, and
// a response that carries no required field all fail: none of the three
// reopens the conversation.
func (a *Agent) resumeThread(
	threadParams map[string]any, resumeSessionID string, timeout time.Duration,
) (codexThreadResult, error) {
	threadResult, err := a.sendThreadRequest("thread/resume", threadParams, timeout)
	if err != nil {
		return codexThreadResult{}, providerkit.ResumeFailedError(resumeSessionID, err)
	}
	return threadResult, nil
}

// forkThread sends `thread/fork` for forkSessionID with the target cwd and
// settings from threadParams, and returns the newly forked thread identity and
// effective settings. It rejects a response whose thread ID is empty or matches
// the source thread ID.
func (a *Agent) forkThread(
	threadParams map[string]any, forkSessionID string, timeout time.Duration,
) (codexThreadResult, error) {
	params := maps.Clone(threadParams)
	if params == nil {
		params = make(map[string]any)
	}
	params["threadId"] = forkSessionID
	threadResult, err := a.sendThreadRequest("thread/fork", params, timeout)
	if err != nil {
		return codexThreadResult{}, fmt.Errorf("fork codex thread %q: %w", forkSessionID, err)
	}
	if threadResult.ID == forkSessionID {
		return codexThreadResult{}, fmt.Errorf("codex thread/fork: response returned the source thread ID %q", forkSessionID)
	}
	return threadResult, nil
}

// startThread sends `thread/start` and returns the new thread's effective model.
func (a *Agent) startThread(threadParams map[string]any, timeout time.Duration) (codexThreadResult, error) {
	params := maps.Clone(threadParams)
	if params == nil {
		params = make(map[string]any)
	}
	params["historyMode"], params["ephemeral"], params["experimentalRawEvents"] = "paginated", a.sideQuestion, true
	return a.sendThreadRequest("thread/start", params, timeout)
}

func sameRoot(want, got string) bool {
	return want != "" && got != "" && pathutil.SamePath(pathutil.Canonicalize(want), pathutil.Canonicalize(got))
}

func parseCodexThreadResponse(method string, response codexThreadResponse) (codexThreadResult, error) {
	if response.Thread.ID == "" {
		return codexThreadResult{}, fmt.Errorf("codex %s: response carried no thread ID", method)
	}
	if response.Model == "" {
		return codexThreadResult{}, fmt.Errorf("codex %s: response carried no effective model", method)
	}
	result, err := newCodexThreadResult(response)
	result.retrySupported = method == "thread/start" && response.Thread.HistoryMode == "paginated" && response.Thread.Ephemeral != nil && !*response.Thread.Ephemeral
	return result, err
}

func newCodexThreadResult(response codexThreadResponse) (codexThreadResult, error) {
	model := response.Model
	result := codexThreadResult{
		ID:       response.Thread.ID,
		settings: map[string]*string{agent.OptionIDModel: &model},
	}
	for _, target := range []struct {
		raw   json.RawMessage
		id    string
		label string
	}{
		{response.Effort, agent.OptionIDEffort, "reasoningEffort"},
		{response.ServiceTier, contracts.CodexOptionServiceTier, "serviceTier"},
	} {
		switch providerkit.RawKindOf(target.raw) {
		case providerkit.RawAbsent:
			continue
		case providerkit.RawNull:
			result.settings[target.id] = nil
			continue
		case providerkit.RawValue:
			// Decode the explicit setting below.
		}
		var value string
		if err := json.Unmarshal(target.raw, &value); err != nil {
			return codexThreadResult{}, fmt.Errorf("codex thread response field %s was not a string: %w", target.label, err)
		}
		result.settings[target.id] = &value
	}
	if mode, present := codexThreadPermissionMode(response.ApprovalPolicy, response.ApprovalsReviewer); present {
		result.settings[agent.OptionIDPermissionMode] = mode
	}
	profile, present, err := codexThreadPermissionProfile(response.ActivePermissionProfile)
	if err != nil {
		return codexThreadResult{}, err
	}
	if present {
		result.settings[contracts.CodexOptionPermissionProfile] = profile
	}
	return result, nil
}

// codexThreadPermissionMode reads the permission mode that a thread response states
// through its approval policy and its approvals reviewer. present is false when the
// response says nothing usable: no policy, or a granular policy object, which has no
// LeapMux mode, so the prior value stays. A null policy reads as a nil mode.
func codexThreadPermissionMode(policyRaw, reviewerRaw json.RawMessage) (mode *string, present bool) {
	switch providerkit.RawKindOf(policyRaw) {
	case providerkit.RawAbsent:
		return nil, false
	case providerkit.RawNull:
		return nil, true
	case providerkit.RawValue:
		// Decode the explicit policy below.
	}
	var policy string
	if json.Unmarshal(policyRaw, &policy) != nil {
		return nil, false
	}
	// An absent or unreadable reviewer reads as the user, which leaves the policy alone.
	var reviewer string
	_ = json.Unmarshal(reviewerRaw, &reviewer)
	value := codexPermissionModeFromWire(policy, reviewer)
	return &value, true
}

// codexThreadPermissionProfile reads the id of the active permission profile that a
// thread response states. A null profile reads as a nil value, which keeps the
// requested profile: Codex reports null for a thread on the legacy sandbox settings.
func codexThreadPermissionProfile(raw json.RawMessage) (profile *string, present bool, err error) {
	switch providerkit.RawKindOf(raw) {
	case providerkit.RawAbsent:
		return nil, false, nil
	case providerkit.RawNull:
		return nil, true, nil
	case providerkit.RawValue:
		// Decode the explicit profile below.
	}
	var active struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &active); err != nil {
		return nil, false, fmt.Errorf("codex thread response field activePermissionProfile was invalid: %w", err)
	}
	if active.ID == "" {
		return nil, false, nil
	}
	return &active.ID, true, nil
}

// Interrupt aborts the active Codex turn by sending a `turn/interrupt`
// JSON-RPC request with the current threadId and turnId. Codex responds to
// this request only after it emits TurnAborted, so this method waits for the
// response that confirms the turn stopped. A notification is ignored by
// Codex because the app server handles this method only as a request.
//
// Returns nil when there's nothing to interrupt (no active turn) so callers
// can invoke this safely without tracking turn lifecycle.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	a.Mu.Lock()
	stopped := a.StoppedLocked()
	threadID := a.threadID
	turnID := a.mainTurn.id
	held := a.retry != nil || a.pendingStart != nil || a.pendingSteerTurnEnd != nil
	if !stopped {
		// The user's stop overrides a running retry: its next phase sends no
		// turn/start. A stop in the gap before the retry's turn/started finds no
		// turn to stop, so the retry stops its own turn when that turn starts.
		//
		// The cancel shares the critical section that reads turnID. A retry
		// turn/started between two sections could detach the retry after this read
		// found no turn, and the stop would then reach neither turn.
		if a.retry != nil {
			a.retry.cancelled = true
		}
		if a.pendingStart != nil {
			a.pendingStart.cancelled = true
		}
	}
	a.Mu.Unlock()
	if stopped {
		return fmt.Errorf("agent is stopped")
	}
	a.withdrawTurnRetryOffer()
	if turnID != "" || held {
		_, err := a.interruptMainTurn(threadID, turnID)
		return err
	}
	a.AnswerOutstandingControlRequests()
	if threadID == "" {
		return nil
	}
	return a.interruptIdleThread(threadID, true)
}

func (a *Agent) interruptIdleThread(threadID string, isMain bool) error {
	childFilter := threadID
	if isMain {
		childFilter = ""
	}
	stillIdleLocked := func() bool {
		if a.StoppedLocked() {
			return false
		}
		if isMain {
			return a.threadID == threadID && a.mainTurn.id == "" && a.retry == nil && a.pendingStart == nil && a.pendingSteerTurnEnd == nil
		}
		state := a.collabChildren[threadID]
		return state != nil && state.turnID == ""
	}

	// Lock order: outputMu -> Mu. rawExecutionCalls is guarded by outputMu.
	a.outputMu.Lock()
	a.Mu.Lock()
	if !stillIdleLocked() {
		a.Mu.Unlock()
		a.outputMu.Unlock()
		return nil
	}
	snapshotTools := make(map[string]struct{})
	for itemID, tool := range a.incompleteTools {
		if tool != nil && tool.childThreadID == childFilter {
			snapshotTools[itemID] = struct{}{}
		}
	}
	snapshotCommands := a.commandIDsForThreadLocked(threadID)
	snapshotRawKeys := make(map[codexRawExecutionKey]struct{})
	for key := range a.rawExecutionCalls {
		if key.threadID == threadID {
			snapshotRawKeys[key] = struct{}{}
		}
	}
	a.Mu.Unlock()
	a.outputMu.Unlock()

	var stopErr error
	if len(snapshotCommands) > 0 {
		stopErr = a.stopCodexCommands(threadID, snapshotCommands)
	}

	a.outputMu.Lock()
	if len(snapshotTools) > 0 {
		a.persistMatchingCodexTools(func(itemID string, tool *codexIncompleteTool) bool {
			_, ok := snapshotTools[itemID]
			return ok && tool.childThreadID == childFilter
		}, agent.MessageCompletionInterrupted)
	}
	if len(snapshotRawKeys) > 0 {
		a.finishMatchingCodexRawExecutions(agent.MessageCompletionInterrupted, func(key codexRawExecutionKey) bool {
			_, ok := snapshotRawKeys[key]
			return ok
		})
	}
	hasOpenRaw := false
	for key := range a.rawExecutionCalls {
		if key.threadID == threadID {
			hasOpenRaw = true
			break
		}
	}
	a.Mu.Lock()
	hasOpenTools := false
	for _, tool := range a.incompleteTools {
		if tool != nil && tool.childThreadID == childFilter {
			hasOpenTools = true
			break
		}
	}
	reset := stillIdleLocked() && !hasOpenTools && !hasOpenRaw
	a.Mu.Unlock()
	if reset {
		if isMain {
			if a.sink != nil {
				providerkit.ResetSpansAndProgress(a.sink)
			}
		} else if route, ok := a.lookupCodexChildRoute(threadID); ok {
			providerkit.ResetSpansAndProgress(route.childSink)
		}
	}
	a.outputMu.Unlock()
	return stopErr
}

// interruptMainTurn stops one main-thread turn and retires the control
// requests that wait on it. Interrupt and the turn retry share it, so a retry
// leaves no request behind that a plain stop would retire.
//
// An empty threadID or turnID means that no turn runs. The answers still go,
// and the call returns false and nil, so a caller can stop without a check of
// the turn state first. accepted reports that Codex accepted the turn/interrupt.
// An error with accepted true means that the turn stops, but a command process
// that the turn started did not stop.
func (a *Agent) interruptMainTurn(threadID, turnID string) (accepted bool, err error) {
	// The answers go FIRST, as Base.Interrupt sends them: a request the runtime
	// still waits on outlives the turn that raised it. Codex is the one publisher
	// that registers a real cancel answer -- the MCP elicitation at
	// output.go's MCPElicitationMethodCodex case -- because Codex retires its
	// own approval requests but defines no outcome for an elicitation the client
	// withdraws. Without this drain that answer can never be delivered: the
	// elicitation stays blocked inside the CLI for the rest of the session, well
	// past the point the user believes the turn ended.
	a.AnswerOutstandingControlRequests()
	if threadID == "" || turnID == "" {
		return false, nil
	}
	accepted, err = a.interruptCodexTurn(threadID, turnID)
	// The ANSWERLESS requests go last, and only once the interrupt is accepted.
	// Codex's four approval methods register a nil cancel answer, because Codex
	// retires its own approval requests -- so withdrawing one sends the CLI nothing
	// and only deletes the reader's card. Retiring them before `turn/interrupt` meant
	// that a turn/interrupt which timed out or was refused left the CLI still blocked
	// on an approval with the card already gone: the reader had no control that could
	// answer it, no later SendRawInput could route one, and the thinking indicator
	// never stopped.
	if accepted {
		a.WithdrawAllControlRequests()
	}
	return accepted, err
}

// Stop stops the process, then retains unfinished model output.
func (a *Agent) Stop() {
	a.Process.Stop()
	a.costWork.CloseAndWait()
	a.skillsWork.CloseAndWait()
	a.finalizeCodexExit()
}

// Wait retains unfinished model output after an unexpected process exit.
func (a *Agent) Wait() error {
	err := a.Process.Wait()
	a.costWork.CloseAndWait()
	a.skillsWork.CloseAndWait()
	a.finalizeCodexExit()
	return err
}

func (a *Agent) finalizeCodexExit() {
	completion := a.ProcessExitCompletion()
	a.outputMu.Lock()
	a.finishCodexSteersAfterExit()
	a.flushAllCodexGeneration(completion)
	a.persistIncompleteCodexTools("", true, completion)
	a.finishAllCodexRawExecutions(completion)
	a.retireCodexInputAfterExit()
	a.retireCodexInputReplies("")
	a.rawExecutionOrder = 0
	a.outputMu.Unlock()
	providerkit.ResetSpansAndProgress(a.sink)
}

// PublishTurnActive publishes the current turn and pending input state.
// Call it after each critical section that changes those states.
// It reads the current fields so an older caller cannot publish stale state.
// The sink ignores repeated state and rejects older sequence numbers.
// Do not hold Mu here. A slow transport can block the sink's broadcast.
func (a *Agent) PublishTurnActive() agent.TurnState {
	a.Mu.Lock()
	running := a.mainTurn.id != ""
	held := a.retry != nil || a.pendingStart != nil || a.pendingSteerTurnEnd != nil
	seq := a.NextTurnSeq()
	a.Mu.Unlock()
	// Each child route tracks its own turn. The background-task registry supplies
	// that state to the child tab. This method reports the main thread only.
	//
	// A pending retry keeps the queue active until the history change and replacement input settle.
	// The queue must not send input while native history can still change.
	// That interval is not steerable because the retry resends the retained input.
	return providerkit.PublishTurnStateTo(a.sink, agent.TurnState{Active: running || held, Steerable: running && !held}, seq)
}

// SendInput starts a new turn with the current settings. It refuses an active
// turn because only SteerInput can add input to that turn.
//
// SendInput sends the text and nothing else. It reads no command out of the
// text. The queue classifies "/compact" and "/summarize" before dispatch and
// calls CompactContext instead, so CompactContext is the single entry point to
// a native compaction.
//
// Do not add a second command check here. It disagrees with the one in the
// queue, which classifies only a plain user message: a control response whose
// text is "/compact" keeps its kind, reaches this method, and a check here
// starts a compaction in place of the answer that the agent waits for.
func (a *Agent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputWithTracking(nil, input))
}

func (a *Agent) sendInputWithTracking(expected *string, message agent.Input) (agent.NativeInputReceipt, error) {
	// Refuse known busy state before waiting for a context transition.
	// Dispatch checks again under its lock before it writes any bytes.
	a.Mu.Lock()
	err := a.checkCodexInputLocked(expected)
	a.Mu.Unlock()
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	input, err := a.prepareCodexInput(message.Text, message.Attachments, false)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	pending, err := a.dispatchInputForSession(expected, input, message.Memory)
	if pending != nil {
		a.PublishTurnActive()
	}
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	if err := a.awaitCodexTurnStart(pending); err != nil {
		return agent.NativeInputReceipt{}, err
	}
	return pending.reply.receipt, nil
}

func (a *Agent) CompactContext() error {
	a.Mu.Lock()
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return fmt.Errorf("agent is stopped")
	}
	threadID := a.threadID
	if threadID == "" {
		a.Mu.Unlock()
		return fmt.Errorf("codex agent has no active thread")
	}
	if a.authenticationRecoveryRequired {
		a.Mu.Unlock()
		return errCodexInputRecoveryRequired()
	}
	if a.compactionStartAck != nil {
		a.Mu.Unlock()
		return fmt.Errorf("context compaction request is already pending")
	}
	ack := make(chan struct{})
	a.compactionStartAck = ack
	a.Mu.Unlock()
	clearAck := func() {
		a.Mu.Lock()
		if a.compactionStartAck == ack {
			a.compactionStartAck = nil
		}
		a.Mu.Unlock()
	}
	params, err := json.Marshal(map[string]any{"threadId": threadID})
	if err != nil {
		clearAck()
		return fmt.Errorf("marshal thread/compact/start params: %w", err)
	}
	response := make(chan error, 1)
	go func() {
		// An acknowledgment can end the caller's wait before the RPC reply.
		// The reply observer retains a later authentication rejection.
		_, requestErr := a.SendRequestObserved("thread/compact/start", params, 0, func(_ json.RawMessage, replyErr error) {
			if codexAuthenticationRejection(replyErr) {
				a.markAuthenticationRecoveryRequired()
			}
		})
		response <- requestErr
	}()
	timer := a.Clock().NewTimer(turnStartAckTimeout, codexCompactionAckTimerTag)
	defer timer.Stop(codexCompactionAckTimerTag)
	select {
	case <-ack:
		return nil
	case requestErr := <-response:
		clearAck()
		if requestErr != nil {
			return classifyCodexCompactionRequestError(requestErr)
		}
		return nil
	case <-timer.C:
		clearAck()
		return classifyCodexCompactionRequestError(fmt.Errorf("no response or contextCompaction start within %s", turnStartAckTimeout))
	}
}

func classifyCodexCompactionRequestError(err error) error {
	if codexAuthenticationRejection(err) {
		err = fmt.Errorf("%w: %w", agent.ErrInputProcessRestartRequired, err)
	}
	return providerkit.ClassifyJSONRPCDeliveryError("thread/compact/start", err)
}

// Agent steers. Manager.SupportsSteering answers false, with no build error, for a
// provider that stops satisfying InputSteerer, so this assertion makes that
// regression a compile error.
var _ agent.InputSteerer = (*Agent)(nil)
var _ agent.SessionInputSteerer = (*Agent)(nil)

// SupportsSteering always reports true. The Codex app-server accepts turn/steer
// for any active turn, so the capability needs no handshake discovery.
func (a *Agent) SupportsSteering() bool { return true }

func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputPendingEcho.WithReceipt(agent.NativeInputReceipt{}, a.steerInput(nil, request))
}

// SteerInputForSession delivers the answer to a LeapMux-owned question. The
// queue owns that answer's row and accepts it at the steer, so this delivery
// joins no steer ledger: the native echo that later repeats the answer is not
// news the queue waits for.
func (a *Agent) SteerInputForSession(sessionID string, request agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputPendingEcho.WithReceipt(agent.NativeInputReceipt{}, a.steerInput(&sessionID, request))
}

func (a *Agent) steerInput(expected *string, request agent.SteerRequest) error {
	a.Mu.Lock()
	if err := providerkit.CheckInputSession(expected, a.threadID); err != nil {
		a.Mu.Unlock()
		return err
	}
	threadID, turnID := a.threadID, a.mainTurn.id
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return fmt.Errorf("agent is stopped")
	}
	// A steer with no validated session is a NEW prompt, so input recovery
	// refuses it: it must not reach a process whose login cannot accept input.
	// A session-validated answer (SteerInputForSession) passes, so the turn
	// that asked the question can still finish on this process.
	if a.authenticationRecoveryRequired && expected == nil {
		a.Mu.Unlock()
		return errCodexInputRecoveryRequired()
	}
	if a.retry != nil || a.pendingStart != nil || a.pendingSteerTurnEnd != nil {
		a.Mu.Unlock()
		// Pending input or turn completion keeps the queue active. This refusal must not report an idle turn.
		return fmt.Errorf("%w: input delivery or turn completion is pending", agent.ErrAgentBusy)
	}
	if threadID == "" || turnID == "" {
		a.Mu.Unlock()
		return agent.ErrNoActiveTurn
	}
	// Retry acceptance must wait until every earlier steer resolves.
	a.mainTurn.steers++
	a.Mu.Unlock()
	input, err := a.prepareCodexInput(request.Content, request.Attachments, true)
	var ticket providerkit.SteerTicket
	if err == nil {
		ticket, err = a.sendTurnSteer(threadID, turnID, input, request, expected != nil)
	}
	a.outputMu.Lock()
	defer a.outputMu.Unlock()
	a.retryOfferMu.Lock()
	a.Mu.Lock()
	delete(a.pendingSteerCalls, ticket)
	stillActive := a.threadID == threadID && a.mainTurn.id == turnID
	withdraw := false
	if stillActive {
		a.mainTurn.steers--
		if errors.Is(err, agent.ErrDeliveryUncertain) {
			// The provider might hold this input. Neither possible outcome permits
			// a complete replay until the delivery becomes known.
			a.mainTurn.input = nil
			withdraw = a.retryOffer != nil && a.retryOffer.turnID == turnID
			if withdraw {
				a.retryOffer = nil
			}
		} else if err == nil && a.turnInputRetainedLocked(turnID) {
			// Append only to a turn whose original input remains replayable.
			// A steer alone cannot reconstruct an autonomous turn's request.
			a.mainTurn.input = append(a.mainTurn.input, map[string]any{"type": "text", "text": "\n"})
			a.mainTurn.input = append(a.mainTurn.input, input...)
			if request.Memory != "" {
				a.mainTurn.memory = request.Memory
			}
		}
	}
	a.Mu.Unlock()
	if withdraw {
		a.broadcastTurnRetryOffer(nil)
	}
	a.retryOfferMu.Unlock()
	if err != nil || !stillActive {
		a.steerLedger.Forget(ticket)
	}
	a.finishDeferredCodexSteerOutput()
	if err != nil {
		return err
	}
	if !stillActive {
		return agent.ErrNoActiveTurn
	}
	return nil
}

var _ agent.SteerEchoReporter = (*Agent)(nil)

// SteerDisposition requests queue rows at the native echo.
func (a *Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

// turnInputRetainedLocked reports whether the agent retains input for turnID,
// which a turn retry needs to send the turn again. Call it with a.Mu held.
func (a *Agent) turnInputRetainedLocked(turnID string) bool {
	return a.mainTurn.id == turnID && len(a.mainTurn.input) > 0
}

func (a *Agent) prepareCodexInput(content string, attachments []*leapmuxv1.Attachment, steer bool) ([]map[string]any, error) {
	plan, err := providerkit.PlanPDFInput(a.workingDir, content, attachments)
	if err != nil {
		return nil, err
	}
	input, err := buildCodexInputBlocks(plan.Content, plan.Attachments)
	if err != nil {
		return nil, err
	}
	if plan.HasPDFs() {
		// Reject a known model mismatch before writing. Dispatch rechecks the model under its lock.
		a.Mu.Lock()
		model := a.model
		if steer {
			model = a.mainTurn.model
		}
		err = a.validateCodexAudioInputLocked(input, model)
		a.Mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	return input, plan.Write()
}

// buildCodexInputBlocks converts text + classified attachments into Codex's
// input format. Images and audio use data URIs; text attachments are inlined.
func buildCodexInputBlocks(content string, classified []agent.ClassifiedAttachment) ([]map[string]any, error) {
	for _, attachment := range classified {
		if err := (codexProvider{}).ValidateAttachment(attachment); err != nil {
			return nil, err
		}
	}
	var input []map[string]any
	if content != "" {
		input = append(input, map[string]any{"type": "text", "text": content})
	}
	for _, attachment := range classified {
		switch attachment.Kind {
		case contracts.AttachmentMediaKindText:
			input = append(input, map[string]any{
				"type": "text",
				"text": providerkit.BuildInlineTextAttachmentBlock(attachment),
			})
		case contracts.AttachmentMediaKindImage:
			input = append(input, map[string]any{
				"type": "image",
				"url":  providerkit.EncodeDataURI(attachment.MIMEType, attachment.Data),
			})
		case contracts.AttachmentMediaKindAudio:
			input = append(input, map[string]any{
				"type": "audio",
				"url":  providerkit.EncodeDataURI(attachment.MIMEType, attachment.Data),
			})
		case contracts.AttachmentMediaKindPdf, contracts.AttachmentMediaKindBinary:
			return nil, providerkit.ValidateTextAndImageAttachment("codex", attachment)
		}
	}
	return input, nil
}

// turnSettings is the snapshot of agent state that every later turn uses. turn/start
// carries it for its own turn, and thread/settings/update carries it for the turns
// that follow.
type turnSettings struct {
	model             string
	effort            string
	permissions       codexPermissionSettings
	collaborationMode string
	serviceTier       string
}

// turnSettingsLocked snapshots the agent's turn settings. Caller holds a.Mu.
func (a *Agent) turnSettingsLocked() turnSettings {
	return turnSettings{
		model:             a.model,
		effort:            a.turnEffortLocked(),
		permissions:       a.permissionSettingsLocked(),
		collaborationMode: a.collaborationMode,
		serviceTier:       a.serviceTier,
	}
}

// addCodexTurnSettingsParams writes every turn setting into the params of turn/start
// or thread/settings/update. Both requests carry the complete snapshot: Codex states
// the thread's complete settings in its thread/settings/updated echo, so an update that
// omitted an axis would make the echo restate the thread's earlier value of that axis.
func addCodexTurnSettingsParams(params map[string]any, s turnSettings) {
	if !agent.UsesAccountDefaultModel(s.model) {
		params["model"] = s.model
	}
	if e, ok := codexEffortValue(s.effort); ok {
		params["effort"] = e
	}
	addCodexPermissionParams(params, s.permissions)
	if cm := codexCollaborationModeObject(s.collaborationMode, s.model, s.effort); cm != nil {
		params["collaborationMode"] = cm
	}
	// Codex keeps the thread's previous tier when the override is absent.
	// An explicit null clears Fast when the user selects Default.
	params["serviceTier"] = codexServiceTierValue(s.serviceTier)
}

// codexCollaborationModeObject converts a simple collaboration mode string to
// the object format expected by turn/start's collaborationMode field.
// We send developer_instructions: null so Codex applies its built-in mode
// instructions, matching the native Codex TUI/Desktop behavior.
func codexCollaborationModeObject(mode, model, effort string) map[string]any {
	if mode == "" {
		return nil
	}
	switch mode {
	case CollaborationDefault, CollaborationPlan:
	default:
		return nil
	}
	// EffortAuto and an absent effort send null. Codex replaces the thread's whole
	// selection with this object, so the null clears the selected effort, and Codex
	// runs the model's default level, whatever the config TOML sets. A concrete tier
	// is passed through.
	reasoningEffort := any(nil)
	if e, ok := codexEffortValue(effort); ok {
		reasoningEffort = e
	}
	// settings.model is a required non-empty string: Codex answers an omitted field
	// with "missing field 'model'", a null with "invalid type: null, expected a
	// string", and an empty string with the same unknown-model error as any other
	// unknown id. So this field cannot carry the account-default rule that
	// codexThreadParams applies. The caller must supply a concrete model, which
	// UpdateSettings enforces by requiring a relaunch to reach the account default.
	return map[string]any{
		"mode": mode,
		"settings": map[string]any{
			"model":                  model,
			"reasoning_effort":       reasoningEffort,
			"developer_instructions": nil,
		},
	}
}

// turnEffortLocked returns the effort that a turn states: the selection when someone
// chose one, else the configured level. Codex clamps a configured level that the
// model lacks, as it does by itself, so the configuration decides an unset effort.
// "" (a null effort) runs the model's default. Caller holds a.Mu.
func (a *Agent) turnEffortLocked() string {
	if a.effort != "" {
		return a.effort
	}
	return a.configuredEffort
}

// codexEffortValue normalizes a stored effort for the Codex wire. EffortAuto (and
// empty) mean "run the model's default effort", so they map to ("", false) -- the
// caller omits the top-level field, which cannot clear a level, and sends a null
// reasoning_effort in the collaboration mode, which does; a concrete tier maps to
// (tier, true). Single source of the auto-means-omit rule for both turn/start's
// top-level effort and the nested collaborationMode reasoning_effort.
func codexEffortValue(effort string) (string, bool) {
	if effort == "" || effort == agent.EffortAuto {
		return "", false
	}
	return effort, true
}

// codexThreadParams builds the params shared by thread/start and thread/resume.
// Start and ClearContext both call it, so the launch path and the
// clear-context path construct the thread the same way and a new thread field is
// added once, here.
//
// It omits an account-default model so Codex can resolve it. It includes a concrete
// model so a resumed thread keeps its effective or user-selected model. It never
// sets threadId: startOrResumeThread adds that for the resume case.
//
// instructions come from developerInstructions. Codex reads them again after a compaction,
// and a resume and a fork state them again.
func codexThreadParams(model, cwd string, permissions codexPermissionSettings, serviceTier, instructions string) map[string]any {
	params := map[string]any{
		"cwd": cwd,
		// Request detailed summaries so app-server emits reasoning summary items.
		"config": map[string]any{
			"model_reasoning_summary": "detailed",
		},
	}
	addCodexPermissionParams(params, permissions)
	if instructions != "" {
		params["developerInstructions"] = instructions
	}
	if !agent.UsesAccountDefaultModel(model) {
		params["model"] = model
	}
	if st := codexServiceTierValue(serviceTier); st != nil {
		params["serviceTier"] = *st
	}
	return params
}

// developerInstructions returns the instructions of a thread: the ones of the user's
// configuration, and then the start text of the shared memory. A value in the request replaces
// the one of the configuration, so the request must have both. Without a start text, it is empty,
// and Codex reads the configuration itself.
func (a *Agent) developerInstructions(cwd, memoryStartText string, timeout time.Duration) string {
	if memoryStartText == "" {
		return ""
	}
	own, err := a.configuredInstructions(cwd, timeout)
	if err != nil {
		slog.Warn("cannot read the developer instructions of the Codex configuration; the session starts without them", "agent_id", a.AgentID(), "error", err)
	}
	if own == "" {
		return memoryStartText
	}
	return own + "\n\n" + memoryStartText
}

func (a *Agent) configuredInstructions(cwd string, timeout time.Duration) (string, error) {
	params, err := json.Marshal(map[string]any{"cwd": cwd})
	if err != nil {
		return "", err
	}
	raw, err := a.SendRequest("config/read", params, timeout)
	if err != nil {
		return "", err
	}
	var response struct {
		Config struct {
			DeveloperInstructions string `json:"developer_instructions"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", fmt.Errorf("decode config/read: %w", err)
	}
	return strings.TrimSpace(response.Config.DeveloperInstructions), nil
}

// codexMemoryContextKey is the key of the shared memory in the additional context of a
// thread. Codex wraps the value in a tag with this name, which is also the tag of the
// block (see memory.Block).
const codexMemoryContextKey = "leapmux-memory"

// addCodexMemoryParams adds the shared memory of an input to turn/start or turn/steer.
// Codex keeps the last value, also through a compaction and a resume, and an earlier value
// stays in the history until the next compaction. A request without the field keeps the
// present value.
//
// The kind "application" gives the text the same weight as the start text, which stands in
// the developer instructions. Codex shows an "untrusted" value as the output of a tool, and
// the instructions of the user would then count as data.
func addCodexMemoryParams(params map[string]any, block string) {
	if block == "" {
		return
	}
	params["additionalContext"] = map[string]any{
		codexMemoryContextKey: map[string]string{"kind": "application", "value": memory.BlockContent(block)},
	}
}

// codexServiceTierValue converts a stored service tier to a native override.
// A nil result uses the normal tier. The caller controls omission or explicit null.
func codexServiceTierValue(tier string) *string {
	// Fast supplies a tier override. Every other value uses the normal tier.
	// A new thread omits nil; a later turn sends nil as an explicit null.
	if tier == ServiceTierFast {
		return &tier
	}
	return nil
}

func (a *Agent) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendInputWithTracking(&sessionID, input))
}
