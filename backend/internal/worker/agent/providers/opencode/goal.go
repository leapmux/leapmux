package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OpenCode's session goal.
//
// OpenCode 2.5.1 has a built-in goal plugin, `opencode.goal`
// (packages/core/src/plugin/goal.ts). Its `/goal` command sets a goal and
// starts a turn, and `/goal pause`, `/goal resume` and `/goal clear` change
// it; resume starts a turn too. When the session goes idle with an active
// goal, a reviewer on the session's own model decides whether the goal is
// met, and continues the work until it is, up to 50 rounds. The plugin keeps
// the goal in OpenCode's database, and a restart pauses an active goal.
//
// LeapMux runs the command through the session command route, and reads the
// goal from the plugin's RPC: `get` reads it, and the `changed` event, which
// the event stream carries as rpc.opencode.goal.changed, follows each write.
// The browser never reads these words, so they stay in Go.
const (
	openCodeGoalCommand      = "goal"
	openCodeGoalReadRoute    = "/api/rpc/opencode.goal/get"
	openCodeGoalChangedEvent = "rpc.opencode.goal.changed"
)

// The arguments of the goal command that change an existing goal.
const (
	openCodeGoalPause  = "pause"
	openCodeGoalResume = "resume"
	openCodeGoalClear  = "clear"
)

// openCodeGoalState is the goal that the plugin reports
// (packages/schema/src/goal.ts).
type openCodeGoalState struct {
	ID        string `json:"id"`
	Objective string `json:"objective"`
	Status    string `json:"status"`
	// Reason states why the goal last changed: the reviewer's reason, or what
	// paused it.
	Reason string `json:"reason"`
	// Rounds counts the continuations since the goal was set or resumed.
	Rounds *int32 `json:"rounds"`
}

// openCodeGoalStatuses maps the plugin's status words. Any other word keeps
// the goal with an unknown status.
var openCodeGoalStatuses = map[string]agent.GoalStatus{
	"active":   agent.GoalStatusActive,
	"paused":   agent.GoalStatusPaused,
	"complete": agent.GoalStatusDone,
}

// update converts the reported goal. A report without an objective is not a
// goal that the plugin writes, so it is refused.
func (state openCodeGoalState) update(snapshot bool) (agent.GoalUpdate, error) {
	if strings.TrimSpace(state.Objective) == "" {
		return agent.GoalUpdate{}, errors.New("the OpenCode goal has no objective")
	}
	status, known := openCodeGoalStatuses[state.Status]
	if !known {
		status = agent.GoalStatusUnknown
	}
	return agent.GoalUpdate{
		NativeID:     state.ID,
		Objective:    state.Objective,
		Status:       status,
		StatusDetail: state.Reason,
		Iterations:   state.Rounds,
		Snapshot:     snapshot,
	}, nil
}

var _ agent.GoalWriter = (*Agent)(nil)

// SupportedGoalActions reports the four actions while the root session runs.
// OpenCode refuses an action that does not fit the current goal, such as a
// pause without an active goal, and PerformGoalAction states its reason.
func (a *Agent) SupportedGoalActions() []agent.GoalAction {
	if _, err := a.rootRun(); err != nil {
		return nil
	}
	return []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}
}

// PerformGoalAction runs the goal command on the root session. The command
// takes effect at once, and the changed event reports the new goal.
func (a *Agent) PerformGoalAction(action agent.GoalAction, objective string) (agent.GoalOutcome, error) {
	var text string
	switch action {
	case agent.GoalActionSet:
		objective = strings.TrimSpace(objective)
		if openCodeGoalControlWord(objective) {
			return agent.GoalOutcome{}, agent.ErrGoalObjectiveIsCommand
		}
		// OpenCode removes one pair of matching quotes around the argument
		// (unquote in packages/core/src/plugin/goal.ts). Quoting the objective
		// keeps the quotes of an objective that has them.
		text = `"` + objective + `"`
	case agent.GoalActionPause:
		text = openCodeGoalPause
	case agent.GoalActionResume:
		text = openCodeGoalResume
	case agent.GoalActionClear:
		text = openCodeGoalClear
	default:
		return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
	}
	run, err := a.rootRun()
	if err != nil {
		return agent.GoalOutcome{}, err
	}
	ctx, cancel := context.WithTimeout(a.Context(), a.APITimeout())
	defer cancel()
	if err := a.rpc.command(ctx, run.id, openCodeCommandRequest{Name: openCodeGoalCommand, Text: text}); err != nil {
		return agent.GoalOutcome{}, openCodeCommandError(openCodeGoalCommand, err)
	}
	return agent.GoalOutcome{}, nil
}

// openCodeGoalControlWord reports whether OpenCode reads the trimmed objective
// as a control word, or as no objective, once it removes the quotes that
// PerformGoalAction adds. OpenCode compares the control words without case.
func openCodeGoalControlWord(objective string) bool {
	return objective == "" || slices.Contains([]string{openCodeGoalPause, openCodeGoalResume, openCodeGoalClear}, strings.ToLower(objective))
}

// openCodeCommandError states the reason that OpenCode gives for a refused
// command, such as "No active goal to pause.", and keeps the error otherwise.
func openCodeCommandError(command string, err error) error {
	if status, ok := errors.AsType[*providerkit.HTTPStatusError](err); ok {
		var reply struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(status.Body), &reply) == nil && strings.TrimSpace(reply.Message) != "" {
			return fmt.Errorf("OpenCode refused the %s command: %s", command, strings.TrimSpace(reply.Message))
		}
	}
	return fmt.Errorf("OpenCode could not run the %s command: %w", command, err)
}

// observeGoalLocked applies one changed event of the goal plugin. Only the
// root session's goal reaches the sink, which refuses the goal of a child.
// The caller holds a.dispatch.
func (a *Agent) observeGoalLocked(run *openCodeRun, event openCodeEvent) error {
	var data struct {
		Goal *openCodeGoalState `json:"goal"`
	}
	if err := event.decodeData(&data); err != nil {
		return err
	}
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if run != root {
		return nil
	}
	return a.publishGoal(data.Goal, false)
}

// restoreGoal reads the root session's goal, which outlives a restart of
// OpenCode, and restates it without a transcript row. A failed read leaves the
// stored goal as it is.
func (a *Agent) restoreGoal(ctx context.Context) error {
	run, err := a.rootRun()
	if err != nil {
		return err
	}
	var reply struct {
		Output *openCodeGoalState `json:"output"`
	}
	request := map[string]any{"input": map[string]string{"sessionID": run.id}}
	if err := a.rpc.call(ctx, http.MethodPost, openCodeGoalReadRoute, request, &reply); err != nil {
		return fmt.Errorf("read the OpenCode goal: %w", err)
	}
	return a.publishGoal(reply.Output, true)
}

// restoreGoalOrLog restores the goal and logs a failure, which keeps the
// stored goal.
func (a *Agent) restoreGoalOrLog(ctx context.Context) {
	if err := a.restoreGoal(ctx); err != nil {
		slog.Warn("OpenCode could not read the session goal", "agent_id", a.AgentID(), "error", err)
	}
}

func (a *Agent) publishGoal(state *openCodeGoalState, snapshot bool) error {
	if state == nil {
		a.sink.ClearGoal(snapshot)
		return nil
	}
	update, err := state.update(snapshot)
	if err != nil {
		return err
	}
	a.sink.UpsertGoal(update)
	return nil
}
