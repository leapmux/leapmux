package grok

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

// Grok changes its session goal only through the `/goal` prompt command, and it
// reports every change of the goal on `goal_updated`. Grok Build 2.0.15 reads
// the command this way:
//
//	goal  "<objective> | status | pause | resume"
//
// `/goal <objective>` runs Grok's goal skill as a model turn, and the skill
// asks the model to call `CreateGoal` with the objective. Grok creates no goal
// without that call. Grok answers the other words itself. It answers
// `/goal clear` that clearing a goal is not supported, and keeps the goal.
//
// The report is the source of truth for the card, so LeapMux does not observe
// the command it sends. A text route that observed would state a goal before
// Grok accepted it, and a refused command would leave that goal on the card.
//
// The command goes to Grok's own prompt queue at once (sendGoalCommand), not
// to the worker's queue. Grok runs each goal round as a turn of its own and
// starts the next round as soon as one ends, so the agent is never idle while
// the goal runs. The worker's queue waits for an idle agent, so a command in it
// would never reach a running goal. Grok queues a prompt that arrives during a
// turn, and it runs that prompt before the next round.
const (
	grokGoalCommand           = "/goal"
	grokGoalAdvertisedCommand = "goal"
)

// grokGoalRoute is Grok's user-message goal vocabulary. Grok has no verb that
// clears a goal. `status` and `clear` are words that Grok answers with a host
// message and that change no goal, so the route reads them as queries: an
// objective of that one word would reach Grok as the word.
var grokGoalRoute = providerkit.GoalTextRoute{
	Provider:   "grok",
	Command:    grokGoalCommand,
	PauseArgs:  []string{"pause"},
	ResumeArgs: []string{"resume"},
	QueryArgs:  []string{"status", "clear"},
}

var _ agent.GoalWriter = (*Agent)(nil)

// SupportedGoalActions reports Set, Pause and Resume, and only while Grok
// advertises the command. `[goal] enabled = false` removes it, and the browser
// then draws no goal control rather than one that does nothing. Grok cannot
// clear a goal, so Clear is never offered.
func (a *Agent) SupportedGoalActions() []agent.GoalAction {
	if !a.HasAvailableCommand(grokGoalAdvertisedCommand) {
		return nil
	}
	return []agent.GoalAction{agent.GoalActionSet, agent.GoalActionPause, agent.GoalActionResume}
}

// PerformGoalAction builds the prompt that changes Grok's goal and sends it to
// Grok's own queue (sendGoalCommand). It queues nothing in the worker, and
// `goal_updated` then reports what Grok did with the command.
func (a *Agent) PerformGoalAction(action agent.GoalAction, objective string) (agent.GoalOutcome, error) {
	if !a.HasAvailableCommand(grokGoalAdvertisedCommand) {
		return agent.GoalOutcome{}, agent.ErrGoalControlUnsupported
	}
	command, err := grokGoalRoute.CommandText(action, objective)
	if err != nil {
		return agent.GoalOutcome{}, err
	}
	return agent.GoalOutcome{}, a.sendGoalCommand(command)
}

// sendGoalCommand sends one `/goal` command to Grok as a prompt of its own,
// outside the one-prompt slot of the base. The command never waits for the
// running turn. Grok queues it behind that turn and runs it before the next
// round of a goal.
//
// The command carries no prompt id of LeapMux. The queue notification that
// starts it therefore opens it as a turn of Grok (handleQueueChanged), and its
// turn_completed ends that turn. Suppose it starts while a prompt of LeapMux
// waits for its response. The base then queues the turn of the command behind
// that prompt. This is the order in which Grok answers the two. The response of
// the command states only a refusal. Grok writes the reply to the command
// inside its turn.
//
// acp.Base.SendPromptDetached is impossible here. It runs the PromptParams hook
// (adjustPromptParams). The hook states an id and makes the command a prompt of
// LeapMux. handleQueueChanged then opens no turn for it, and the reader sees an
// idle agent while Grok runs the goal.
func (a *Agent) sendGoalCommand(command string) error {
	return a.WithSessionID(func(sessionID string) error {
		// A prompt of the base refuses a stopped agent in the same words.
		if a.IsStopped() {
			return fmt.Errorf("agent is stopped")
		}
		if sessionID == "" {
			return fmt.Errorf("agent has no active session")
		}
		params, err := json.Marshal(map[string]any{
			"sessionId": sessionID,
			"prompt":    acp.BuildPromptBlocks(command, nil),
		})
		if err != nil {
			return fmt.Errorf("marshal the Grok goal command: %w", err)
		}
		return a.SendDetachedRequest(acp.MethodSessionPrompt, params, providerkit.DetachedRequestOptions{}, func(_ json.RawMessage, err error) {
			if err == nil || !a.IsCurrentSession(sessionID) || a.IsStopped() {
				return
			}
			// No command in the log: it contains the objective, which is text
			// of the user. The notification below shows it.
			slog.Warn("grok goal command failed", "agent_id", a.AgentID(), "error", err)
			a.Sink().PersistLeapMuxNotification(map[string]any{
				contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
				contracts.NotificationFieldError: fmt.Sprintf("%s failed: %v", command, err),
			})
		})
	})
}

// grokGoalUpdate is the part of `goal_updated` that the goal card shows.
type grokGoalUpdate struct {
	GoalID       string `json:"goal_id"`
	Objective    string `json:"objective"`
	Status       string `json:"status"`
	TokenBudget  *int64 `json:"token_budget"`
	TokensUsed   *int64 `json:"tokens_used"`
	ElapsedMs    *int64 `json:"elapsed_ms"`
	WorkerRounds *int32 `json:"total_worker_rounds"`
	PauseMessage string `json:"pause_message"`
	// autoPausedAfter is the number of rounds without a tool call after which
	// Grok paused the goal by itself, as `_x.ai/agent_host/goal` states it.
	// goal_updated reports that pause as `user_paused`, the word of the
	// reader's own pause. Zero states no such pause.
	autoPausedAfter int
}

// grokAgentHostGoal is the part of `_x.ai/agent_host/goal` that LeapMux
// reads: the run of the goal that just ended. Grok Build 2.0 sends it beside
// each goal_updated, for its own TUI. An auto-pause states `autoPausedAfter`,
// and a pause by the reader does not.
type grokAgentHostGoal struct {
	Ended *struct {
		End             string `json:"end"`
		AutoPausedAfter int    `json:"autoPausedAfter"`
	} `json:"ended"`
}

// grokGoalRunPaused is the `end` of a goal run that a pause ended.
const grokGoalRunPaused = "paused"

// Grok's goal status words.
const (
	grokGoalStatusActive           = "active"
	grokGoalStatusUserPaused       = "user_paused"
	grokGoalStatusBackOffPaused    = "back_off_paused"
	grokGoalStatusNoProgressPaused = "no_progress_paused"
	grokGoalStatusInfraPaused      = "infra_paused"
	grokGoalStatusBlocked          = "blocked"
	grokGoalStatusBudgetLimited    = "budget_limited"
	grokGoalStatusComplete         = "complete"
	grokGoalStatusCleared          = "cleared"
)

// grokGoalStatus maps Grok's eight status words onto the four neutral ones.
//
// Every paused word maps to PAUSED, because `/goal resume` continues each of
// them. An unknown word maps to blocked for the reason Codex's does: a status
// this build cannot read is one it must not offer Pause for.
func grokGoalStatus(wire string) agent.GoalStatus {
	switch wire {
	case grokGoalStatusActive:
		return agent.GoalStatusActive
	case grokGoalStatusUserPaused, grokGoalStatusBackOffPaused, grokGoalStatusNoProgressPaused,
		grokGoalStatusInfraPaused:
		return agent.GoalStatusPaused
	case grokGoalStatusComplete:
		return agent.GoalStatusDone
	default:
		return agent.GoalStatusBlocked
	}
}

// grokGoalStatusDetail keeps what the neutral status loses: the reason for a
// pause or a block. A plain `active`, `user_paused` or `complete` needs no word,
// but a `user_paused` that Grok's own auto-pause caused states its reason.
func grokGoalStatusDetail(update grokGoalUpdate) string {
	switch update.Status {
	case grokGoalStatusUserPaused:
		if update.autoPausedAfter > 0 {
			return fmt.Sprintf("auto-paused after %d rounds in a row without a tool call", update.autoPausedAfter)
		}
		return ""
	case grokGoalStatusActive, grokGoalStatusComplete:
		return ""
	}
	word := strings.ReplaceAll(update.Status, "_", " ")
	if message := strings.TrimSpace(update.PauseMessage); message != "" {
		return word + ": " + message
	}
	return word
}

// handleGoalUpdated folds one goal report into the card. `cleared` and an empty
// goal id state that no goal exists.
func (a *Agent) handleGoalUpdated(raw json.RawMessage) {
	var update grokGoalUpdate
	if err := json.Unmarshal(raw, &update); err != nil {
		slog.Warn("grok goal_updated unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	if update.Status == grokGoalStatusCleared || update.GoalID == "" {
		a.rememberGoal(nil)
		a.Sink().ClearGoal(false)
		return
	}
	a.rememberGoal(&update)
	a.upsertGoal(update)
}

// handleAgentHostGoal adds the reason of an auto-pause to the paused goal of
// the main session. goal_updated reported that pause just before, as the
// `user_paused` of the reader's own pause.
func (a *Agent) handleAgentHostGoal(sessionID string, params json.RawMessage) {
	if !a.IsCurrentSession(sessionID) {
		return
	}
	var notice grokAgentHostGoal
	if err := json.Unmarshal(params, &notice); err != nil {
		slog.Warn("grok agent_host/goal unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	if notice.Ended == nil || notice.Ended.End != grokGoalRunPaused || notice.Ended.AutoPausedAfter <= 0 {
		return
	}
	a.stateMu.Lock()
	if a.goal == nil || a.goal.Status != grokGoalStatusUserPaused {
		a.stateMu.Unlock()
		return
	}
	update := *a.goal
	update.autoPausedAfter = notice.Ended.AutoPausedAfter
	a.goal = &update
	a.stateMu.Unlock()
	a.upsertGoal(update)
}

// rememberGoal records the goal that goal_updated reported, or nil for none.
func (a *Agent) rememberGoal(update *grokGoalUpdate) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.goal = update
}

// upsertGoal shows one goal report on the card.
func (a *Agent) upsertGoal(update grokGoalUpdate) {
	var seconds *int64
	if update.ElapsedMs != nil {
		value := *update.ElapsedMs / 1000
		seconds = &value
	}
	a.Sink().UpsertGoal(agent.GoalUpdate{
		NativeID:        update.GoalID,
		Objective:       update.Objective,
		Status:          grokGoalStatus(update.Status),
		StatusDetail:    grokGoalStatusDetail(update),
		TokensUsed:      update.TokensUsed,
		TokenBudget:     update.TokenBudget,
		TimeUsedSeconds: seconds,
		Iterations:      update.WorkerRounds,
	})
}

// seedAvailableCommands reads the command set that Grok states in its
// initialize response. The session's own available_commands_update arrives
// only later, and the goal control would wait for it otherwise.
func (a *Agent) seedAvailableCommands(response []byte) {
	var initialize struct {
		Meta struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		} `json:"_meta"`
	}
	if json.Unmarshal(response, &initialize) != nil || len(initialize.Meta.AvailableCommands) == 0 {
		return
	}
	names := make([]string, 0, len(initialize.Meta.AvailableCommands))
	for _, command := range initialize.Meta.AvailableCommands {
		names = append(names, command.Name)
	}
	a.ReplaceAvailableCommands(names)
}
