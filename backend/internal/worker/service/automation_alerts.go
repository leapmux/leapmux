package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// endedRunAlertsMax is how many runs that failed or reached their limit stand in the alerts of an Automation.
const endedRunAlertsMax = 50

// runAlerts returns the runs of an Automation that the user should look at, the newest first (Automation.run_alerts):
//
//   - WAITS_FOR_USER: no agent works, and one of them asks since settleTime. It ends with the answer.
//   - BLOCKS: the user wrote to an agent of the run, and the run holds back an event. It ends with the run.
//   - FAILED and TIME_LIMIT: automation_runs.alert has them. See dismissRunAlert.
//
// The open runs are the ones of ListOpenRunsOfAutomation.
func (e *AutomationEngine) runAlerts(ctx context.Context, automation *db.Automation, open []db.AutomationRun) ([]*leapmuxv1.AutomationRunAlert, error) {
	ended, err := e.svc.Queries.ListRunsWithAlert(ctx, automation.ID)
	if err != nil {
		return nil, fmt.Errorf("list the runs that failed: %w", err)
	}
	var alerts []*leapmuxv1.AutomationRunAlert
	for i := len(open) - 1; i >= 0; i-- {
		run := &open[i]
		if run.EndedAt.Valid {
			continue
		}
		if asking := e.askingAgents(run.ID); len(asking) > 0 {
			alerts = append(alerts, &leapmuxv1.AutomationRunAlert{
				RunId: run.ID, Title: run.Title, AgentIds: asking,
				Kind: leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_WAITS_FOR_USER,
			})
			continue
		}
		since, blocks, err := e.svc.blocksSince(ctx, automation, run)
		if err != nil {
			return nil, err
		}
		if blocks {
			alerts = append(alerts, &leapmuxv1.AutomationRunAlert{
				RunId: run.ID, Title: run.Title, AgentIds: []string{run.AgentID}, Since: timestamppb.New(since),
				Kind: leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_BLOCKS,
			})
		}
	}
	for i := range ended[:min(len(ended), endedRunAlertsMax)] {
		run := &ended[i]
		alert := &leapmuxv1.AutomationRunAlert{
			RunId: run.ID, Title: run.Title, TerminalId: run.TerminalID, Kind: *run.Alert, Text: run.Failure,
		}
		if run.AgentID != "" {
			alert.AgentIds = []string{run.AgentID}
		}
		alerts = append(alerts, alert)
	}
	return alerts, nil
}

// askingAgents returns the agents and the subagents of a run with an open question, once the run waits long enough.
func (e *AutomationEngine) askingAgents(runID string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if w := e.watches[runID]; w != nil && w.alerted {
		return w.state.asking
	}
	return nil
}

// liveRun returns what only the memory knows about a run with an open program: whether it waits for the user, and when
// LeapMux closes this program. No deadline exists while the run waits for an answer, and after an input of the user.
func (e *AutomationEngine) liveRun(run *db.AutomationRun) (waitsForUser bool, deadline *time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	w := e.watches[run.ID]
	if w == nil {
		return false, nil
	}
	if !run.UserInputAt.Valid && w.state.kind != runAsks {
		deadline = new(w.closesAt(run.EndedAt.Valid))
	}
	return !run.EndedAt.Valid && w.state.waitsForUser(), deadline
}

// blocksSince reports since when a run that the user continued holds back an event of its Automation. This is the first
// time that was skipped after the run, or a check that is due in the same shared folder. The check of the run itself
// does not count, because it never looks while its own run works.
func (svc *Service) blocksSince(ctx context.Context, automation *db.Automation, run *db.AutomationRun) (since time.Time, blocks bool, err error) {
	if !run.UserInputAt.Valid {
		return time.Time{}, false, nil
	}
	spec, err := decodeAutomationSpec(*automation)
	if err != nil {
		return time.Time{}, false, err
	}
	shared := runsShareFolder(spec.GetLaunch())
	earlier := func(at sqltime.SQLiteTime, readErr error) {
		if readErr != nil {
			if !errors.Is(readErr, sql.ErrNoRows) {
				err = errors.Join(err, fmt.Errorf("read what a run holds back: %w", readErr))
			}
			return
		}
		if !blocks || at.Before(since) {
			since, blocks = at.Time, true
		}
	}
	earlier(svc.Queries.GetFirstSkippedLine(ctx, db.GetFirstSkippedLineParams{
		AutomationID: run.AutomationID, AfterRun: run.Sequence, EventID: run.EventID, SharedFolder: shared,
		Skipped: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED,
	}))
	// A pause of the Automation holds back every event by itself.
	if shared && automation.PauseReason == nil {
		earlier(svc.Queries.GetFirstDueCheck(ctx, db.GetFirstDueCheckParams{
			AutomationID: run.AutomationID, EventID: run.EventID, Now: sqltime.NewSQLiteTime(svc.Clock.Now()),
		}))
	}
	return since, blocks, err
}

// runsShareFolder reports whether each run of an Automation works in the same folder: without a new worktree and
// without Scratch. A new branch stands in the same checkout.
func runsShareFolder(launch *leapmuxv1.AgentLaunch) bool {
	return !launch.GetScratch() && launch.GetGitSetup().GetCreateWorktree() == nil
}

// The entries of AutomationSnooze and of SetAutomationNotice. The ID of the run or of the event follows a "/".
const (
	oneRunEntry        = "run/"
	runAndEarlierEntry = "runs/"
	failingCheckEntry  = "check/"
	pausedEventEntry   = "problem/"
	conditionEntry     = "condition"
	pausedEntry        = "paused"
	newsEntry          = "news"
)

var errUnknownAlertEntry = errors.New("the entry is not one of a run")

// dismissRunAlert ends the alert of one run that failed or reached its limit ("run/<id>"), or this one and the ones of
// each run that ended before it ("runs/<id>"). The alert of a run that ended later stays. It does nothing for a run
// without an alert.
func (e *AutomationEngine) dismissRunAlert(ctx context.Context, automationID, entry string) error {
	runID, one := strings.CutPrefix(entry, oneRunEntry)
	if !one {
		var known bool
		if runID, known = strings.CutPrefix(entry, runAndEarlierEntry); !known {
			return errUnknownAlertEntry
		}
	}
	ended := false
	if err := e.svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := e.svc.Queries.WithTx(tx)
		shown, err := q.GetAutomationRun(ctx, runID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (shown.AutomationID != automationID || !shown.EndedAt.Valid) {
			return nil // The run is gone, or it works again, so its entry is gone also.
		}
		if err != nil {
			return fmt.Errorf("read the run of the entry: %w", err)
		}
		runs, err := q.ListRunsWithAlert(ctx, automationID)
		if err != nil {
			return fmt.Errorf("list the runs that failed: %w", err)
		}
		for i := range runs {
			if runs[i].ID != runID && (one || endedAfter(&runs[i], &shown)) {
				continue
			}
			if err := endRunAlert(ctx, q, &runs[i]); err != nil {
				return err
			}
			ended = true
		}
		return nil
	}); err != nil {
		return err
	}
	if ended {
		e.publish(automationID)
	}
	return nil
}

// endedAfter reports whether a run ended after another one. The order of ListRunsWithAlert is the same.
func endedAfter(run, other *db.AutomationRun) bool {
	order := run.EndedAt.Time.Compare(other.EndedAt.Time)
	return order > 0 || order == 0 && run.Sequence > other.Sequence
}

func endRunAlert(ctx context.Context, q *db.Queries, run *db.AutomationRun) error {
	if _, err := q.ClearAutomationRunAlert(ctx, run.ID); err != nil {
		return fmt.Errorf("end the alert of a run: %w", err)
	}
	return deleteRunSnooze(ctx, q, run)
}

// dismissAlertOfClosedTab ends the alert of the run whose own tab the user closes. A close by an agent ends nothing, and
// neither does one that the Worker learns from its Hub. The close goes on after a fault, and the entry then stays.
func (e *AutomationEngine) dismissAlertOfClosedTab(ctx context.Context, caller channel.Caller, tab *leapmuxv1.TabIdent) {
	if len(caller.Agents) > 0 || (tab.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT && tab.GetTabType() != leapmuxv1.TabType_TAB_TYPE_TERMINAL) {
		return
	}
	run, err := runOfTab(ctx, e.svc.Queries, tab.GetTabId())
	if err == nil && run != nil && run.TabID == tab.GetTabId() && run.Alert != nil {
		err = e.dismissRunAlert(ctx, run.AutomationID, oneRunEntry+run.ID)
	}
	if err != nil {
		slog.Warn("end the alert of the Automation run of a closed tab failed", "agent_id", tab.GetTabId(), "error", err)
	}
}

// unsolvedRuns is how often a run did not solve the problem of a check since its last look without a problem.
type unsolvedRuns struct {
	count int
	// pausedSince is the end of the run after which the event paused, or the zero time.
	pausedSince time.Time
}

// readUnsolvedRuns counts the runs of an event that ended after solvedAfterRun (automation_events.solved_after_run). A
// run that works does not count, also when it ended before and works again.
func readUnsolvedRuns(ctx context.Context, q *db.Queries, automationID, eventID string, solvedAfterRun int64) (unsolvedRuns, error) {
	ends, err := q.ListUnsolvedEnds(ctx, db.ListUnsolvedEndsParams{AutomationID: automationID, EventID: eventID, SolvedAfterRun: solvedAfterRun})
	if err != nil {
		return unsolvedRuns{}, fmt.Errorf("list the runs that did not solve a problem: %w", err)
	}
	unsolved := unsolvedRuns{count: len(ends)}
	if unsolved.count >= contracts.AutomationUnsolvedRunsBeforePause {
		unsolved.pausedSince = ends[contracts.AutomationUnsolvedRunsBeforePause-1].Time
	}
	return unsolved, nil
}

// isPaused reports whether the event starts no run until the problem is gone or the user resumes it.
func (u unsolvedRuns) isPaused() bool { return !u.pausedSince.IsZero() }
