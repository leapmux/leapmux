package devin

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Agent manages one Devin process.
type Agent struct {
	acp.Base

	// stateMu guards the state below. The reader goroutine writes most of it, and
	// the goroutines of the Worker read it. No caller holds it across a call into
	// the base or the sink.
	stateMu    sync.Mutex
	turns      turnState
	children   childState
	shells     shellState
	calls      callState
	compaction compactionState
	goal       goalState
	planExit   planExitState
	// scriptedTools is the launch option that this process started with.
	scriptedTools bool
	// forksSessions records that the agent advertises the steps of a session.
	forksSessions bool
	// lastUsageNodeID is the highest message_nodes.node_id already emitted or
	// seeded for the current session in sessions.db.
	lastUsageNodeID int64
	// promptFallbackRecorded guards fallback live usage capture (when
	// sessions.db is absent) against double-counting between agent_stopped and
	// session/prompt for a single prompt. Reset in PromptPrepared and
	// clearProviderState; autonomous turns (turnID != "") stay independent.
	promptFallbackRecorded bool
	// usageSessionGen increments on clearProviderState so in-flight async
	// sessions.db reads from an outgoing session cannot advance the new
	// session's watermark.
	usageSessionGen uint64
	// pendingUsageFallbacks holds queued fallback records for turns completed
	// when sessions.db may be absent. Drained or discarded by usageWork.
	pendingUsageFallbacks []agent.UsageRecord

	// usageWork serializes and coalesces asynchronous sessions.db usage reads
	// off Base.sessionMu.RLock. Kept outside turnState so clearProviderState
	// never overwrites it; drained in AfterWaitCleanup via CloseAndWait.
	usageWork providerkit.CoalescingWork

	steers acp.SteerEchoTracker
	// retries resolves the notice of a model request that Devin sent again.
	retries providerkit.RetryResolution
	// exits holds what the store source reads beside the base lock.
	exits terminalExits
	// homeDir is the home that the store paths fall back to.
	homeDir    string
	storeQuery func() agent.StoredSessionQuery
}

// These assertions make a missing method a compile error. The Manager reads each
// optional interface with a type assertion, and it reports no error when a
// provider stops implementing one.
var (
	_ agent.Agent                = (*Agent)(nil)
	_ agent.InputSteerer         = (*Agent)(nil)
	_ agent.SteerPreparer        = (*Agent)(nil)
	_ agent.SteerEchoReporter    = (*Agent)(nil)
	_ agent.PlanExitModeDeferrer = (*Agent)(nil)
	_ agent.SteerSurvivor        = (*Agent)(nil)
	_ agent.ContextCompactor     = (*Agent)(nil)
	_ agent.GoalWriter           = (*Agent)(nil)
	_ agent.ChildInterrupter     = (*Agent)(nil)
	_ agent.ForkCapable          = (*Agent)(nil)
	_ agent.SessionForker        = (*Agent)(nil)
	_ agent.LiveQuotaRefresher   = (*Agent)(nil)
)

// SteerDisposition waits for an echo. Devin echoes each user message when the model reads
// it, so the echo, and not the write, proves the delivery.
func (a *Agent) SteerDisposition() agent.InputDisposition { return agent.InputPendingEcho }

// PrepareSteer stores nothing. The base stores the open text as a complete answer before the Worker writes a steer, but the
// echo is the position of a Devin steer. The text that streams until then still belongs to the answer, and only the echo
// shows whether the steer cut it off (see handleUserMessage).
func (a *Agent) PrepareSteer() {}

// SteerSurvivesTurnEnd answers true. A steer that reaches Devin after the turn
// ended starts a turn of its own, and a cancelled steer states so in its reply.
func (a *Agent) SteerSurvivesTurnEnd() bool { return true }

const (
	devinSteerWriteLabel      = "record Devin steer outcome"
	devinEarlySteerWriteLabel = "record early Devin steer outcome"
)

// SteerInput sends a message into the running turn. Devin takes it as a second
// `session/prompt`:
//
//   - A model answer that streams ends early, and the model reads the message.
//   - A shell command that runs moves to the background.
//   - A foreground subagent finishes first.
//
// The reply to the prompt arrives only when the turn ends. LeapMux states the id of
// the message, so the echo of the message identifies the steer (see
// handleUserMessage).
func (a *Agent) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	active, sessionID := a.SteerTarget()
	if !active {
		return agent.InputDelivery{}, agent.ErrNoActiveTurn
	}
	if a.compactionActive() {
		// A prompt replaces a compaction that runs, so the message waits for its end.
		return agent.InputDelivery{}, &agent.AgentBusyError{Err: agent.ErrAgentBusy}
	}
	messageID := uuid.NewString()
	var dispatch *acp.SteerEchoDispatch
	if request.AttemptID != "" {
		var err error
		dispatch, err = a.steers.Begin(sessionID, agent.SteerResolution{InputID: request.InputID, AttemptID: request.AttemptID})
		if err != nil {
			return agent.InputDelivery{}, err
		}
		// Accept binds the id before the write, because the echo can arrive as soon
		// as Devin reads the message.
		if err := a.steers.Accept(&a.Base, "Devin", devinSteerWriteLabel, dispatch, messageID); err != nil {
			return agent.InputDelivery{}, err
		}
	}
	err := a.SendPromptDetachedUsing(sessionID, request.Input(), func(prepared acp.PreparedPrompt) error {
		params, err := json.Marshal(map[string]any{
			"sessionId": prepared.SessionID,
			"prompt":    prepared.Blocks,
			"_meta":     map[string]any{devinMetaClientMessageID: messageID},
		})
		if err != nil {
			return fmt.Errorf("marshal the Devin steer: %w", err)
		}
		return a.SendDetachedRequest(acp.MethodSessionPrompt, params, providerkit.DetachedRequestOptions{}, func(_ json.RawMessage, err error) {
			a.finishSteer(messageID, err)
		})
	})
	if err != nil {
		if dispatch != nil {
			a.steers.DiscardPending(dispatch)
		}
		return agent.InputDelivery{}, err
	}
	return agent.InputDelivery{Disposition: agent.InputPendingEcho}, nil
}

// finishSteer settles a steer whose reply arrived with no echo before it. Devin
// echoes a message before the model reads it, so a steer with no echo never reached
// the model: a stop cancelled it, or Devin refused it. The Worker then keeps the
// message for the next turn. A reply that never arrived proves nothing.
func (a *Agent) finishSteer(messageID string, err error) {
	outcome := agent.SteerOutcomeDropped
	var refused *providerkit.JSONRPCResponseError
	if err != nil && !errors.As(err, &refused) {
		outcome = agent.SteerOutcomeUncertain
	}
	a.steers.Resolve(&a.Base, devinSteerWriteLabel, devinEarlySteerWriteLabel, messageID, outcome)
}

// handleUserMessage reads the echo of one user message. Devin sends it at the point
// where the model reads the message, so it is the position of a steer in the
// transcript. The echo of any other message states what the Worker already stored.
func (a *Agent) handleUserMessage(metadata map[string]json.RawMessage) {
	messageID := providerkit.ObjectString(metadata, devinMetaClientMessageID)
	if messageID == "" {
		return
	}
	completion := agent.MessageCompletionComplete
	if a.setAnswering(false) {
		completion = agent.MessageCompletionInterrupted
	}
	a.FlushBufferedOutput(completion)
	a.steers.Resolve(&a.Base, devinSteerWriteLabel, devinEarlySteerWriteLabel, messageID, agent.SteerOutcomeEchoed)
}

// clearProviderState drops what belongs to the outgoing session when a context
// clear opens a new one.
func (a *Agent) clearProviderState() {
	a.steers.DropPending(&a.Base, devinSteerWriteLabel, agent.SteerOutcomeDropped)
	a.stateMu.Lock()
	a.turns = turnState{}
	a.children = childState{}
	a.shells = shellState{}
	a.calls = callState{}
	a.goal = goalState{}
	a.planExit = planExitState{}
	// The session swap ended the turn that a compaction held.
	a.compaction = compactionState{lastID: a.compaction.lastID}
	a.lastUsageNodeID = 0
	a.promptFallbackRecorded = false
	a.pendingUsageFallbacks = nil
	a.usageSessionGen++
	a.stateMu.Unlock()
	a.exits.reset()
}
