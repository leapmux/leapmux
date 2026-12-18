package devin

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinGoalAdvertisedCommand is the slash command that Devin lists while the account
// may use goals.
const devinGoalAdvertisedCommand = "goal"

// Devin's goal status words.
const (
	devinGoalRunning  = "running"
	devinGoalPaused   = "paused"
	devinGoalBlocked  = "blocked"
	devinGoalComplete = "complete"
	devinGoalCleared  = "cleared"
)

// devinGoal is the goal that Devin reports.
type devinGoal struct {
	ID        string `json:"id"`
	Objective string `json:"objective"`
	Status    string `json:"status"`
	Turns     int32  `json:"turns"`
}

// goalState holds the goal of the session. Guarded by Agent.stateMu.
type goalState struct {
	// id identifies the goal in each request about it, and it is "" with no goal.
	id string
}

// SupportedGoalActions reports the four actions while Devin offers goals.
func (a *Agent) SupportedGoalActions() []agent.GoalAction {
	if !a.HasAvailableCommand(devinGoalAdvertisedCommand) {
		return nil
	}
	return []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}
}

// PerformGoalAction changes the goal of the session. Devin reports each change on
// `session_info_update`, so the report and not the request updates the goal card.
//
//   - Set and Resume run the rounds of the goal, and their replies arrive when the goal
//     stops. Each round is a turn that Devin starts by itself. Devin refuses both while
//     a turn runs.
//   - Devin has no request that pauses a goal. A cancelled turn pauses it.
func (a *Agent) PerformGoalAction(action agent.GoalAction, objective string) (agent.GoalOutcome, error) {
	if !a.HasAvailableCommand(devinGoalAdvertisedCommand) {
		return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
	}
	a.stateMu.Lock()
	goalID := a.goal.id
	a.stateMu.Unlock()
	switch action {
	case agent.GoalActionSet:
		return agent.GoalOutcome{}, a.runGoal(devinGoalSetMethod, map[string]any{"prompt": acp.BuildPromptBlocks(objective, nil)})
	case agent.GoalActionResume:
		if goalID == "" {
			return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
		}
		return agent.GoalOutcome{}, a.runGoal(devinGoalResumeMethod, map[string]any{"goalId": goalID})
	case agent.GoalActionPause:
		return agent.GoalOutcome{}, a.Interrupt(agent.StopContext{})
	case agent.GoalActionClear:
		return agent.GoalOutcome{}, a.clearGoal(goalID)
	default:
		return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
	}
}

// runGoal sends a request whose reply arrives when the goal stops.
func (a *Agent) runGoal(method string, fields map[string]any) error {
	if a.PromptActive() {
		return agent.ErrAgentBusy
	}
	return a.WithSessionID(func(sessionID string) error {
		if a.IsStopped() || sessionID == "" {
			return fmt.Errorf("agent has no active session")
		}
		fields["sessionId"] = sessionID
		params, err := json.Marshal(fields)
		if err != nil {
			return fmt.Errorf("marshal the Devin goal: %w", err)
		}
		return a.SendDetachedRequest(method, params, providerkit.DetachedRequestOptions{}, func(_ json.RawMessage, err error) {
			if err == nil || a.IsStopped() || !a.IsCurrentSession(sessionID) {
				return
			}
			slog.Warn("devin goal request failed", "agent_id", a.AgentID(), "method", method, "error", err)
			a.persistAgentError(fmt.Sprintf("Devin could not run the goal: %v", err))
		})
	})
}

func (a *Agent) clearGoal(goalID string) error {
	if goalID == "" {
		// Devin drops its goal when its process ends, and the card can outlive it.
		a.Sink().ClearGoal(false)
		return nil
	}
	return a.WithSessionID(func(sessionID string) error {
		params, err := json.Marshal(map[string]string{"sessionId": sessionID, "goalId": goalID})
		if err != nil {
			return fmt.Errorf("marshal the Devin goal: %w", err)
		}
		if _, err := a.SendRequest(devinGoalClearMethod, params, a.APITimeout()); err != nil {
			return fmt.Errorf("clear the Devin goal: %w", err)
		}
		return nil
	})
}

// handleGoalReport folds one goal report into the goal card.
func (a *Agent) handleGoalReport(raw json.RawMessage) {
	var goal devinGoal
	if err := json.Unmarshal(raw, &goal); err != nil {
		slog.Warn("devin goal unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.applyGoal(goal, false)
}

// applyGoal shows one goal. snapshot states that it restates what an earlier process
// reported, so the transcript gets no notice of it.
func (a *Agent) applyGoal(goal devinGoal, snapshot bool) {
	cleared := goal.ID == "" || goal.Status == devinGoalCleared
	a.stateMu.Lock()
	if cleared {
		a.goal.id = ""
	} else {
		a.goal.id = goal.ID
	}
	a.stateMu.Unlock()
	if cleared {
		a.Sink().ClearGoal(snapshot)
		return
	}
	status, detail := devinGoalStatus(goal.Status)
	turns := goal.Turns
	a.Sink().UpsertGoal(agent.GoalUpdate{
		NativeID: goal.ID, Objective: goal.Objective, Status: status, StatusDetail: detail, Iterations: &turns, Snapshot: snapshot,
	})
}

// devinGoalStatus maps a status word. A word that this build does not know stays visible
// as the detail, and the card then offers no Pause for it.
func devinGoalStatus(wire string) (status agent.GoalStatus, detail string) {
	switch wire {
	case devinGoalRunning:
		return agent.GoalStatusActive, ""
	case devinGoalPaused:
		return agent.GoalStatusPaused, ""
	case devinGoalBlocked:
		return agent.GoalStatusBlocked, ""
	case devinGoalComplete:
		return agent.GoalStatusDone, ""
	default:
		return agent.GoalStatusUnknown, wire
	}
}

// restoreGoal reads the goal of a resumed session. Devin keeps a goal in its process and
// not in its store, so a resume usually finds none, and the stored card must go.
func (a *Agent) restoreGoal() {
	sessionID := a.CurrentSessionID()
	params, err := json.Marshal(map[string]string{"sessionId": sessionID})
	if err != nil {
		return
	}
	err = a.SendDetachedRequest(devinGoalGetMethod, params, providerkit.DetachedRequestOptions{Timeout: a.APITimeout()}, func(raw json.RawMessage, err error) {
		if err != nil || a.IsStopped() || !a.IsCurrentSession(sessionID) {
			slog.Debug("devin goal not restored", "agent_id", a.AgentID(), "error", err)
			return
		}
		var reply struct {
			Goal devinGoal `json:"goal"`
		}
		if json.Unmarshal(raw, &reply) != nil {
			return
		}
		a.stateMu.Lock()
		reported := a.goal.id != ""
		a.stateMu.Unlock()
		// A report that arrived meanwhile is newer than this reply.
		if !reported {
			a.applyGoal(reply.Goal, true)
		}
	})
	if err != nil {
		slog.Debug("devin goal request failed", "agent_id", a.AgentID(), "error", err)
	}
}
