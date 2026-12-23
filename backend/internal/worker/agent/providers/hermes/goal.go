package hermes

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// nativeGoal is the goal of the session, as session.control states it. After each
// turn a judge of Hermes decides whether the goal holds, and Hermes starts the
// next turn until it does.
type nativeGoal struct {
	Title        string  `json:"title"`
	Status       string  `json:"status"`
	TurnsUsed    int64   `json:"turns_used"`
	CreatedAt    float64 `json:"created_at"`
	PausedReason string  `json:"paused_reason"`
	LastReason   string  `json:"last_reason"`
}

// controlSnapshot is the state of the session's automation.
type controlSnapshot struct {
	Goal *nativeGoal `json:"goal"`
}

// applyControlSnapshot publishes the goal. snapshot marks a state that the agent
// read when it attached, which is no news for the transcript.
func (a *Agent) applyControlSnapshot(payload json.RawMessage, snapshot bool) {
	var report struct {
		Control controlSnapshot `json:"control"`
	}
	if json.Unmarshal(payload, &report) != nil {
		return
	}
	goal := nativeGoal{}
	if report.Control.Goal != nil {
		goal = *report.Control.Goal
	}
	a.mu.Lock()
	a.goal = goal
	a.mu.Unlock()
	if goal.Title == "" || goal.Status == goalStatusCleared {
		a.sink.ClearGoal(snapshot)
		return
	}
	a.sink.UpsertGoal(goal.update(snapshot))
}

func (g nativeGoal) update(snapshot bool) agent.GoalUpdate {
	update := agent.GoalUpdate{Objective: g.Title, Snapshot: snapshot, StatusDetail: g.LastReason}
	switch g.Status {
	case goalStatusActive:
		update.Status = agent.GoalStatusActive
	case goalStatusPaused:
		update.Status, update.StatusDetail = agent.GoalStatusPaused, g.PausedReason
	case goalStatusDone:
		update.Status = agent.GoalStatusDone
	default:
		update.Status, update.StatusDetail = agent.GoalStatusUnknown, g.Status
	}
	if g.CreatedAt > 0 {
		update.CreatedAt = time.UnixMicro(int64(g.CreatedAt * 1e6))
	}
	if g.TurnsUsed >= 0 && g.TurnsUsed <= math.MaxInt32 {
		turns := int32(g.TurnsUsed)
		update.Iterations = &turns
	}
	return update
}

// SupportedGoalActions returns every action: Hermes has a command for each one.
func (a *Agent) SupportedGoalActions() []agent.GoalAction {
	return []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}
}

// PerformGoalAction changes the goal. Hermes stores a new or a resumed goal and
// returns the prompt that starts the work, which its client must submit. So the
// prompt goes to the input queue.
func (a *Agent) PerformGoalAction(action agent.GoalAction, objective string) (agent.GoalOutcome, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if a.IsStopped() {
		return agent.GoalOutcome{}, errAgentStopped
	}
	if action == agent.GoalActionSet {
		return a.setGoal(objective)
	}
	control, known := map[agent.GoalAction]string{
		agent.GoalActionClear: goalControlClear, agent.GoalActionPause: goalControlPause, agent.GoalActionResume: goalControlResume,
	}[action]
	if !known {
		return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
	}
	var answer struct {
		Dispatch dispatchResult `json:"dispatch"`
	}
	if err := a.gateway.call(a.ctx, methodSessionControl, map[string]any{"session_id": a.session(), "action": control}, &answer); err != nil {
		return agent.GoalOutcome{}, err
	}
	return agent.GoalOutcome{QueuedInput: goalPrompt(answer.Dispatch)}, nil
}

func (a *Agent) setGoal(objective string) (agent.GoalOutcome, error) {
	objective = strings.TrimSpace(objective)
	if objective == "" {
		return agent.GoalOutcome{}, errors.New("the objective of a Hermes goal is empty")
	}
	// After `--`, Hermes reads the rest as the objective, so an objective that
	// starts with one of its verbs, such as "stop the server", stays an objective.
	answer, err := a.execSlash(a.session(), "/goal -- "+objective)
	if err != nil {
		return agent.GoalOutcome{}, err
	}
	prompt := goalPrompt(answer)
	if prompt == "" {
		return agent.GoalOutcome{}, fmt.Errorf("the goal is not set: %s", answer.Output)
	}
	return agent.GoalOutcome{QueuedInput: prompt}, nil
}

// goalPrompt returns the prompt that starts the work on a goal, or "".
//
// Hermes returns the objective itself, and the input queue delivers the prompt as an
// ordinary input. deliverInput runs an input that looks like a command, so without the
// word in front of it the goal "/yolo" would turn off the approvals of the agent.
func goalPrompt(answer dispatchResult) string {
	prompt := answer.prompt()
	if _, _, command := slashCommand(prompt); command {
		return "Goal: " + prompt
	}
	return prompt
}
