package devin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinCompactCommand is the prompt that compacts the context.
const devinCompactCommand = "/compact"

// devinCompactionStarted is the status that opens a compaction. The statuses that
// end one are in the contract.
const devinCompactionStarted = "started"

// compactionState follows the running compaction. Guarded by Agent.stateMu.
//
// Devin answers the prompt `/compact` before the compaction starts, and a prompt that
// arrives before the end replaces the compaction. So the turn of the compaction is a
// turn that LeapMux holds open, and the input queue waits for its end.
type compactionState struct {
	// id identifies the compaction that holds a turn, and it is 0 when none does.
	id uint64
	// lastID is the id of the last compaction. Ids never repeat, so a late reply
	// finds another id, or none.
	lastID uint64
	// started records that Devin reported the start of the compaction.
	started bool
	// interrupted records that the reader stopped the compaction.
	interrupted bool
	// skipDisplay drops the text that the CLI shows its own user after the end. The
	// row of the compaction already states it.
	skipDisplay bool
}

// compactionActive reports whether a compaction holds a turn.
func (a *Agent) compactionActive() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.compaction.id != 0
}

// CompactContext asks Devin to compact the context. It returns when the request is
// written, because a compaction takes as long as a model call.
func (a *Agent) CompactContext() error {
	if a.PromptActive() {
		return agent.ErrAgentBusy
	}
	compactionID, ok := a.holdCompactionTurn(false)
	if !ok {
		return agent.ErrAgentBusy
	}
	// No start row: the compaction is live state until Devin reports its end.
	providerkit.PublishCompaction(a.Sink(), "manual")
	sessionID := a.CurrentSessionID()
	err := a.SendPromptDetachedUsing(sessionID, agent.Input{Text: devinCompactCommand}, func(prepared acp.PreparedPrompt) error {
		params, err := prepared.MarshalParams()
		if err != nil {
			return err
		}
		return a.SendDetachedRequest(acp.MethodSessionPrompt, params, providerkit.DetachedRequestOptions{}, func(_ json.RawMessage, err error) {
			a.finishCompactionRequest(compactionID, err)
		})
	})
	if err != nil {
		a.endCompactionTurn(compactionID)
		return err
	}
	return nil
}

// holdCompactionTurn opens the turn of a compaction, so the Worker sends no input
// before its end. started states that Devin already reported the start.
func (a *Agent) holdCompactionTurn(started bool) (uint64, bool) {
	a.stateMu.Lock()
	if a.compaction.id != 0 {
		a.stateMu.Unlock()
		return 0, false
	}
	compactionID := a.compaction.lastID + 1
	a.compaction = compactionState{id: compactionID, lastID: compactionID, started: started}
	a.stateMu.Unlock()
	if !a.BeginAgentTurn() {
		a.takeCompaction(compactionID)
		return 0, false
	}
	return compactionID, true
}

// takeCompaction forgets one compaction and returns its state. ok is false for a
// compaction that already ended.
func (a *Agent) takeCompaction(compactionID uint64) (state compactionState, ok bool) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if compactionID == 0 || a.compaction.id != compactionID {
		return compactionState{}, false
	}
	state = a.compaction
	a.compaction = compactionState{lastID: state.lastID}
	return state, true
}

// endCompactionTurn ends the live state and the turn of one compaction.
func (a *Agent) endCompactionTurn(compactionID uint64) {
	if _, ok := a.takeCompaction(compactionID); !ok {
		return
	}
	providerkit.EndCompaction(a.Sink())
	a.EndAgentTurnWithoutRow()
}

// finishCompactionRequest reads the reply to the prompt `/compact`. A successful
// reply states nothing: the compaction starts after it.
func (a *Agent) finishCompactionRequest(compactionID uint64, err error) {
	if err == nil {
		return
	}
	if _, ok := a.takeCompaction(compactionID); !ok {
		return
	}
	defer a.EndAgentTurnWithoutRow()
	providerkit.EndCompaction(a.Sink())
	if a.IsStopped() {
		return
	}
	a.persistAgentError(fmt.Sprintf("Devin could not compact the context: %v", err))
}

// handleCompaction reads one `_cognition.ai/compaction` notification. Devin sends it
// for a compaction that the reader asked for and for one that it starts by itself
// when the context window is almost full.
func (a *Agent) handleCompaction(line *providerkit.ParsedLine) {
	var compaction struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(line.Params, &compaction); err != nil {
		slog.Warn("devin compaction unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	switch compaction.Status {
	case devinCompactionStarted:
		a.handleCompactionStarted()
	case contracts.DevinCompactionStatusCompleted, contracts.DevinCompactionStatusFailed:
		a.handleCompactionEnded(compaction.Status, line.Raw)
	default:
		slog.Warn("devin compaction of an unknown status", "agent_id", a.AgentID(), "status", compaction.Status)
	}
}

func (a *Agent) handleCompactionStarted() {
	a.stateMu.Lock()
	requested := a.compaction.id != 0
	a.compaction.started = true
	a.stateMu.Unlock()
	if requested {
		return
	}
	// The reader can also type `/compact` with text behind it, which reaches Devin as
	// an ordinary prompt. Its reply ended the turn, so this holds the queue. A
	// compaction inside a turn needs no turn of its own.
	if a.RootReplyTurnID(a.CurrentSessionID()) == "" {
		a.holdCompactionTurn(true)
	}
	providerkit.PublishCompaction(a.Sink(), "auto")
}

func (a *Agent) handleCompactionEnded(status string, raw []byte) {
	a.stateMu.Lock()
	compactionID, interrupted := a.compaction.id, a.compaction.interrupted
	a.stateMu.Unlock()
	a.FlushBufferedOutput(agent.MessageCompletionComplete)
	if interrupted && status == contracts.DevinCompactionStatusFailed {
		// Devin reports a stopped compaction as a failed one.
		providerkit.PersistCompactionEnded(a.Sink(), providerkit.CompactionEndAborted, "")
	} else {
		a.persistNativeNotification(raw)
	}
	a.endCompactionTurn(compactionID)
	// The end of a compaction inside a turn has no turn to close.
	providerkit.EndCompaction(a.Sink())
	a.stateMu.Lock()
	a.compaction.started = false
	a.compaction.skipDisplay = status == contracts.DevinCompactionStatusCompleted || interrupted
	a.stateMu.Unlock()
}

// handleCompactionDisplay reads one text of the CLI itself while a compaction needs
// it. It returns true for a text that it used.
//
//   - A text between the request and the start is the answer of a compaction that
//     never starts, such as "Nothing to compact."
//   - The text right after the end repeats what the row of the compaction states.
func (a *Agent) handleCompactionDisplay(text string) bool {
	a.stateMu.Lock()
	compactionID, started, skip := a.compaction.id, a.compaction.started, a.compaction.skipDisplay
	a.compaction.skipDisplay = false
	a.stateMu.Unlock()
	if skip {
		return true
	}
	if compactionID == 0 || started {
		return false
	}
	if text = strings.TrimSpace(text); text != "" {
		a.persistStatus(text)
	}
	a.endCompactionTurn(compactionID)
	return true
}

// Interrupt stops the running turn. A compaction that runs ends with it, and Devin
// reports that end as a failure, so the state records who caused it.
func (a *Agent) Interrupt(stop agent.StopContext) error {
	a.stateMu.Lock()
	a.compaction.interrupted = a.compaction.id != 0
	a.stateMu.Unlock()
	return a.Base.Interrupt(stop)
}
