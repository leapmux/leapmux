package acp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// This file holds what the base does with a session that it stops serving. A
// context clear replaces the session on the running process, and the outgoing
// session must then do nothing that LeapMux does not show:
//
//   - Before the base opens the new session, it answers each control request
//     that the outgoing session holds open, and it cancels the turn that runs.
//   - After the swap, it closes each registry row that the outgoing session
//     opened, forgets the subagent sessions of that session, and asks the agent
//     to end the session and the work that the session left running.
//   - From then on, a control request of a session that the base does not serve
//     never reaches the reader. The base refuses it at once.

// MethodSessionClose ends a session and the work that it left running. An agent
// that offers it advertises `agentCapabilities.sessionCapabilities.close`.
const MethodSessionClose = "session/close"

// acpStaleSessionRequestError is the JSON-RPC code of the refusal of a control
// request that carries no cancel answer of its own: the request states a
// session that this client no longer serves.
const acpStaleSessionRequestError = -32602

// acpOpenRows holds the key of each registry row that this agent opened and did
// not close yet. A context clear closes what it holds, because no later update
// of the outgoing session reaches the base.
//
// It records accepted registry intent. Registry-only batches enter the output
// queue before this inventory changes, so retirement closes follow their writes.
// Ordinary child observations record their successful synchronous writes.
// It has its own lock because the reader opens rows while another goroutine clears the context.
type acpOpenRows struct {
	mu   sync.Mutex
	keys map[string]struct{}
}

// opened records a row that is open now.
func (r *acpOpenRows) opened(rowKey string) {
	if rowKey == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == nil {
		r.keys = make(map[string]struct{})
	}
	r.keys[rowKey] = struct{}{}
}

// closed forgets a row that has a final status now, and reports whether it was
// the last open row.
func (r *acpOpenRows) closed(rowKey string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, open := r.keys[rowKey]; !open {
		return false
	}
	delete(r.keys, rowKey)
	return len(r.keys) == 0
}

// renamed moves a row that the registry re-keyed.
func (r *acpOpenRows) renamed(from, to string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, open := r.keys[from]; !open || to == "" {
		return
	}
	delete(r.keys, from)
	r.keys[to] = struct{}{}
}

// any reports whether a row is open.
func (r *acpOpenRows) any() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.keys) > 0
}

// takeAll returns and forgets every open row.
func (r *acpOpenRows) takeAll() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, 0, len(r.keys))
	for key := range r.keys {
		keys = append(keys, key)
	}
	r.keys = nil
	return keys
}

// closeOpenRow forgets a row that has a final status now. When it was the last
// open row, no background work of the agent runs any more, and the
// BackgroundTasksEnded hook runs. A row that takeAll already took is not open,
// so a context clear does not run the hook.
func (b *Base) closeOpenRow(rowKey string) {
	if b.openRows.closed(rowKey) && b.hooks.BackgroundTasksEnded != nil {
		b.hooks.BackgroundTasksEnded()
	}
}

// ServesSession reports whether sessionID is a session whose traffic this agent
// shows: the current session, or the session of a subagent that a registry row
// routes. An empty sessionID states no session, so it counts as the current one.
//
// It takes no sessionMu, for the reason IsCurrentSession states: the reader
// goroutine calls it.
func (b *Base) ServesSession(sessionID string) bool {
	return sessionID == "" || b.IsCurrentSession(sessionID) || b.childSessionRow(sessionID) != ""
}

// storeTextBeforeControlRequest stores the text that the session sessionID
// assembled before one of its control requests. The main conversation owns a
// request of the current session and a request that states no session. The
// child conversation that a registry row routes owns a request of a subagent
// session.
//
// A control request is a chronology boundary, as a tool call is. The agent
// waits on the answer, and a segment that no update ends stays in the buffer
// until the turn ends, which is after the answer. An agent can stream the plan of
// Plan mode as the answer and then ask to leave Plan mode with a permission
// request that no tool call precedes. Without the store, the reader must
// approve or reject a plan that no row shows.
func (b *Base) storeTextBeforeControlRequest(sessionID string) {
	if sessionID == "" || b.IsCurrentSession(sessionID) {
		main := b.main()
		main.flushThoughtBuffer()
		main.flushAssistantBuffer()
		return
	}
	if rowKey := b.childSessionRow(sessionID); rowKey != "" {
		b.FinishChildTurn(rowKey)
	}
}

// agentSessionOfControlRequest returns the provider session to store with a
// control request that states sessionID, or "" to make the sink store the
// session that it holds.
//
//   - A request of the main session belongs to that session. So does a request
//     that arrives before the base knows its main session: the agent can raise
//     one while it opens the session, before its answer to session/new gives
//     the id (Grok Build asks for folder trust there). The sink learns a new
//     main session only after the base does. Until then it holds no session at
//     the start, and the replaced session at a context clear. A request stored
//     under that session is one whose every answer the worker refuses.
//   - A request of a subagent session, and a request that states no session,
//     return "". The request does not state which main session owns it, so the
//     session that the sink holds is the best record.
func (b *Base) agentSessionOfControlRequest(sessionID string) string {
	if sessionID != "" && b.IsCurrentSession(sessionID) {
		return sessionID
	}
	return ""
}

// controlRequestSessionID reads the session that a control request states. It
// returns "" for a request that states none.
func controlRequestSessionID(params json.RawMessage) string {
	return providerkit.StringField(params, "sessionId")
}

// refuseControlRequest answers a control request of a session that the agent
// does not serve, with the cancel answer of the request. A request that carries
// no cancel answer takes a JSON-RPC error: the protocol defines no outcome for
// it, and an error releases the agent without a decision that the reader never
// made.
//
// The write does not wait. The reader goroutine calls this, and it must not
// wait for a stdin write (see SendResponseDetached).
func (b *Base) refuseControlRequest(line *providerkit.ParsedLine, sessionID string, cancelAnswer any) {
	slog.Info("acp refused a control request of a session that it does not serve",
		"provider", b.ProviderName(), "agent_id", b.AgentID(), "method", line.Method, "session_id", sessionID)
	b.replyToRefusedControlRequest(line, cancelAnswer, fmt.Sprintf("session %s is no longer active in this client", sessionID))
}

func (b *Base) replyToRefusedControlRequest(line *providerkit.ParsedLine, cancelAnswer any, reason string) {
	if !line.HasID() {
		return
	}
	if cancelAnswer == nil {
		b.SendErrorResponseDetached(line.ID, acpStaleSessionRequestError, reason, "refuse "+line.Method)
		return
	}
	b.SendResponseDetached(line.ID, cancelAnswer, "refuse "+line.Method)
}

// withdrawTurnControls answers and retires the control requests that the
// running turn owns.
//
// By default that is every open request. A provider whose answerless requests
// ask about something other than the turn keeps those open, because a stop or a
// context clear leaves the question as valid as it was (see
// Hooks.AnswerlessControlsOutliveTurns).
func (b *Base) withdrawTurnControls() {
	b.Mu.Lock()
	b.urlElicitations = nil
	b.Mu.Unlock()
	if b.hooks.AnswerlessControlsOutliveTurns {
		b.AnswerOutstandingControlRequests()
		return
	}
	b.WithdrawAllControlRequests()
}

// releaseOutgoingSession ends what the outgoing session of a context clear
// waits on, before the clear opens the new session. The caller holds sessionMu.
//
//   - It answers each control request that the session holds open, idle or
//     not: a subagent of the session can wait on one while the main turn is
//     idle, and nothing could answer it after the clear.
//   - It cancels the turn that runs, with session/cancel. A session that runs
//     no turn takes no cancel, because session/cancel ends a prompt turn and
//     there is none.
//
// The answers go FIRST, because the agent blocks on them, and a cancel that
// arrives while one is open stops nothing until the block is released. The stop
// is noted BEFORE the cancel goes out, so a result that the agent sends the
// instant it receives one is already known to belong to a stop.
func (b *Base) releaseOutgoingSession(sessionID string) error {
	b.noteACPInterruptRequested()
	if b.hooks.CancelBeforeControlWithdrawal && b.PromptActive() {
		if err := b.sendSessionCancel(sessionID); err != nil {
			return err
		}
		b.withdrawTurnControls()
		return nil
	}
	b.withdrawTurnControls()
	if !b.PromptActive() {
		return nil
	}
	return b.sendSessionCancel(sessionID)
}

// sendSessionCancel sends the session/cancel notification for sessionID. The
// caller chooses the session: Interrupt through WithSessionID, and a context
// clear under the sessionMu that it already holds.
func (b *Base) sendSessionCancel(sessionID string) error {
	params, err := encodeSessionCancel(sessionID)
	if err != nil {
		return err
	}
	return b.SendNotification(MethodSessionCancel, params)
}

func encodeSessionCancel(sessionID string) ([]byte, error) {
	params, err := json.Marshal(map[string]string{"sessionId": sessionID})
	if err != nil {
		return nil, fmt.Errorf("marshal cancel params: %w", err)
	}
	return params, nil
}

// enqueueStopCancellation attributes the interrupt before admitting a
// notification for the captured prompt. Neither a stalled writer nor a full
// queue can block the pre-stop hook.
func (b *Base) enqueueStopCancellation(sessionID string, target *acpTranscriptTarget) {
	params, err := encodeSessionCancel(sessionID)
	if err != nil {
		return
	}
	if !b.turnMu.TryLock() {
		return
	}
	b.Mu.Lock()
	if b.sessionID != sessionID || b.promptTarget != target || !b.promptActive ||
		b.promptOutputDrained || b.interruptRequested {
		b.Mu.Unlock()
		b.turnMu.Unlock()
		return
	}
	b.interruptRequested = true
	_, err = b.EnqueueNotification(MethodSessionCancel, params)
	if err != nil {
		b.interruptRequested = false
	}
	b.Mu.Unlock()
	b.turnMu.Unlock()
	if err != nil {
		slog.Debug("could not queue ACP cancellation before shutdown", "agent_id", b.AgentID(), "session_id", sessionID, "error", err)
	}
}

// retireSession ends what the outgoing session of a context clear left behind.
// ClearContext calls it after the swap, when sessionID is no longer current.
//
//   - Each registry row that the base opened and did not close ends as
//     stopped, with the transcript of its child. No later update of the old
//     session reaches the base, so nothing else would ever close it.
//   - The routes to the subagent sessions go, so a late update of one reaches
//     no transcript and a late control request of one is refused.
//   - An agent that advertises session/close receives it, which ends the
//     subagents and the background work of the session. It goes out
//     detached: the new session is ready now, and nothing waits on the answer.
//   - The provider's own RetireSession hook runs last, for an agent that
//     offers another route to that work.
func (b *Base) retireSession(sessionID string) {
	defer b.FlushRegistryObservations()
	for _, rowKey := range b.openRows.takeAll() {
		if b.childIdentityRefused(rowKey) {
			continue
		}
		b.finishChildConversation(rowKey, bgtask.StatusStopped)
		if err := b.main().closeRegistryRow(rowKey, bgtask.StatusStopped); err != nil {
			slog.Warn("acp close a row of a retired session", "provider", b.ProviderName(), "agent_id", b.AgentID(), "row_key", rowKey, "error", err)
		}
		b.forgetChild(rowKey)
	}
	// A registry-restored child also ends with the session unless identity validation refused it.
	// Refused conversations keep earlier accepted output for process completion.
	b.finishUnrefusedChildConversations()
	b.forgetChildSessions()

	b.Mu.Lock()
	closes := b.closesSessions
	b.Mu.Unlock()
	if closes {
		b.sendSessionClose(sessionID)
	}
	if b.hooks.RetireSession != nil {
		b.hooks.RetireSession(sessionID)
	}
}

// sendSessionClose sends session/close for sessionID without waiting for the
// answer. A failure is logged: the session is already out of LeapMux's view.
func (b *Base) sendSessionClose(sessionID string) {
	fields := map[string]any{"sessionId": sessionID}
	if len(b.hooks.CloseSessionMeta) > 0 {
		fields["_meta"] = b.hooks.CloseSessionMeta
	}
	params, err := json.Marshal(fields)
	if err != nil {
		slog.Warn("acp marshal session/close", "provider", b.ProviderName(), "agent_id", b.AgentID(), "error", err)
		return
	}
	logFailure := func(_ json.RawMessage, err error) {
		if err != nil {
			slog.Warn("acp session/close failed", "provider", b.ProviderName(), "agent_id", b.AgentID(), "session_id", sessionID, "error", err)
		}
	}
	if err := b.SendDetachedRequest(MethodSessionClose, params, providerkit.DetachedRequestOptions{}, logFailure); err != nil {
		logFailure(nil, err)
	}
}

var _ agentapi.ForkCapable = (*Base)(nil)

// SupportsNativeFork reports whether the ACP server advertised
// agentCapabilities.sessionCapabilities.fork during initialize.
func (b *Base) SupportsNativeFork() bool {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	return b.forksSessions
}

// hasSessionCapability reports whether a JSON capability value from
// agentCapabilities.sessionCapabilities is enabled. The capability is an
// object, so an absent member, `null`, and `false` all mean no.
func hasSessionCapability(raw json.RawMessage) bool {
	switch string(raw) {
	case "", "null", "false":
		return false
	default:
		return true
	}
}

// readSessionCapabilities reports whether an initialize response advertises
// session close, fork and additional directories. Only an object explicitly
// advertises support for additional directories.
func readSessionCapabilities(initializeResponse []byte) (closeSupported, forkSupported, additionalDirectories bool) {
	var response struct {
		AgentCapabilities struct {
			SessionCapabilities struct {
				AdditionalDirectories json.RawMessage `json:"additionalDirectories"`
				Close                 json.RawMessage `json:"close"`
				Fork                  json.RawMessage `json:"fork"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(initializeResponse, &response) != nil {
		return false, false, false
	}
	caps := response.AgentCapabilities.SessionCapabilities
	return hasSessionCapability(caps.Close), hasSessionCapability(caps.Fork), len(caps.AdditionalDirectories) > 0 && caps.AdditionalDirectories[0] == '{'
}
