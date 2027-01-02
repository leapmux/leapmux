package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/automation"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

// turnEndLimit is how long a turn may still work after the interrupt at the end of its run.
const turnEndLimit = time.Minute

// turnEndTimerTag identifies the timer of turnEndLimit on the clock.
const turnEndTimerTag = "automation-turn-end"

// runEnd is why the programs of a run close. The zero value closes the ones of a run that ended before.
type runEnd struct {
	status leapmuxv1.AutomationRunStatus
	// failure is the reason for the user.
	failure string
	// alert is the entry in Needs Attention, or UNSPECIFIED.
	alert leapmuxv1.AutomationRunAlertKind
	// nothingWorks is the only reason of this end. So an input that came since the decision keeps the run.
	nothingWorks bool
	commandExit  sql.NullInt64
}

// endOf is the end of a run in a state that is over. A failure and an interruption by LeapMux give an entry, and a stop
// by the user gives none.
func endOf(state runState) runEnd {
	end := runEnd{status: state.status, failure: state.failure, nothingWorks: state.settles, commandExit: state.commandExit}
	if state.status == runFailed || state.status == runInterrupted {
		end.alert = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED
	}
	return end
}

func endAtLimit(limit time.Duration) runEnd {
	return runEnd{
		status: runStopped, failure: "Stopped after " + automation.DurationText(limit) + ".",
		alert: leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT,
	}
}

// errRunWorksAgain ends the transaction of an end without a change, because an input came between the decision and this
// transaction. The caller decides again with the present row.
var errRunWorksAgain = &rpcStatusError{code: codes.Aborted, message: "This run got a message a moment ago, so it works again. Try again."}

// runEnding is the end of one run, from the decision until its last program is gone.
type runEnding struct {
	engine *AutomationEngine
	// run is the row that the decision read.
	run db.AutomationRun
	end runEnd
	at  time.Time
	// result comes with a finish. For every other end, the last program must be gone before somebody reads the result.
	result *runResult
	// staysOpen: a finished run keeps its programs for closesAfterWork.
	staysOpen bool
	// tabs are the tabs whose programs stop: the open ones of the run in the transaction that stores the end. A tab that
	// joins the run later is a reopened one, or the user continued the run (see refuseTabOfEndedRun). The stop must not
	// cancel the start of such a tab.
	tabs archiveTabSet
	// endStop is the result of beginRunStop, once the programs may stop.
	endStop func()
	// paused says that this end paused the Automation.
	paused bool
}

// store writes the end in the transaction tx, and that the programs of the run are closed. A run that ended before keeps
// its end. The error is errRunWorksAgain when the decision does not hold any more.
func (r *runEnding) store(ctx context.Context, tx *sql.Tx) error {
	q := r.engine.svc.Queries.WithTx(tx)
	if err := r.checkDecision(ctx, tx, q); err != nil {
		return err
	}
	at := sqltime.SQLiteNullTimeOf(r.at)
	if r.run.EndedAt.Valid {
		_, err := q.ReleaseAutomationRun(ctx, db.ReleaseAutomationRunParams{ID: r.run.ID, At: at})
		return err
	}
	var err error
	if r.result != nil {
		params := db.FinishAutomationRunParams{
			ID: r.run.ID, Finished: r.end.status, EndedAt: at,
			LastReply: r.result.lastReply, AddedLines: r.result.addedLines, DeletedLines: r.result.deletedLines,
		}
		if !r.staysOpen {
			params.ReleasedAt = at
		}
		_, err = q.FinishAutomationRun(ctx, params)
	} else {
		// The reason can come from Git or from a program.
		params := db.EndAutomationRunParams{ID: r.run.ID, Status: r.end.status, At: at, Failure: shellwrap.CleanOutput([]byte(r.end.failure))}
		if r.givesAlert() {
			params.Alert = &r.end.alert
		}
		_, err = q.EndAutomationRun(ctx, params)
	}
	if err == nil {
		if r.end.commandExit.Valid {
			if err := q.StoreRunCommandExit(ctx, db.StoreRunCommandExitParams{ID: r.run.ID, CommandExitCode: r.end.commandExit}); err != nil {
				return err
			}
		}
		r.paused, err = r.engine.afterRunEnd(ctx, q, &r.run, r.end.status, r.at)
	}
	return err
}

// checkDecision refuses an end that does not hold any more: the run works again since the decision, or the user wrote
// before its time limit, or an input came to a run that ends because nothing works.
func (r *runEnding) checkDecision(ctx context.Context, tx *sql.Tx, q *db.Queries) error {
	present, err := q.GetAutomationRun(ctx, r.run.ID)
	if err != nil {
		return fmt.Errorf("read the run again: %w", err)
	}
	ofLimit := r.end.alert == leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT
	if present.EndedAt.Valid != r.run.EndedAt.Valid || ofLimit && present.UserInputAt.Valid {
		return errRunWorksAgain
	}
	if !r.end.nothingWorks {
		return nil
	}
	agents, err := q.ListOpenAgentIDsOfRun(ctx, r.run.ID)
	if err != nil {
		return fmt.Errorf("list the agents of a run: %w", err)
	}
	for _, agentID := range agents {
		queue, err := r.engine.svc.InputQueue.SnapshotIn(ctx, tx, agentID)
		if err != nil {
			return fmt.Errorf("read the queue of agent %s again: %w", agentID, err)
		}
		// This transaction paused the queue of the own agent itself, so this pause does not count.
		if queueWorks(queue, queue.Paused && agentID != r.run.AgentID) {
			return errRunWorksAgain
		}
	}
	return nil
}

func automationRunAlertTitle(end runEnd) string {
	switch {
	case end.alert == leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT:
		return "An Automation run reached its time limit"
	case end.status == runInterrupted:
		return "An Automation run was interrupted"
	default:
		return "An Automation run failed"
	}
}

func (r *runEnding) givesAlert() bool {
	return !r.run.EndedAt.Valid && r.end.alert != leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_UNSPECIFIED
}

// close tells the user about the end, and lets the programs stop in a goroutine. stops.wait waits for them. The caller
// does not hold e.mu. The end is stored, so nothing here ends with the request of a caller.
func (r *runEnding) close() {
	e := r.engine
	if r.givesAlert() {
		// One failure has one entry, and it stands at the Automation.
		e.svc.acknowledgeTabAttention(e.ctx, runTabType(&r.run), r.run.TabID)
	}
	e.publishRuns(r.run.AutomationID)
	if !r.run.EndedAt.Valid {
		e.endTidyRun(r.run.ID)
		e.noticeRun(leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_ENDED, r.run.AutomationID, r.run.ID)
		if r.givesAlert() {
			e.svc.Notifications.Publish(notify.Event{
				Kind: notify.AutomationFailure, Owner: e.svc.agentPublicationOwner(r.run.TabID),
				Title: automationRunAlertTitle(r.end), Body: shellwrap.CleanOutput([]byte(r.end.failure)),
				URL: notificationTabLink(r.run.TabID), Tag: r.run.ID,
			})
		}
	}
	if !e.start(r.closePrograms) {
		r.endStop() // The Worker stops, and with it every program.
	}
	if r.paused {
		if err := e.finishPause(e.ctx, r.run.AutomationID); err != nil {
			slog.Error("close the programs of a paused Automation failed", "automation_id", r.run.AutomationID, "error", err)
		}
	}
}

// afterRunEnd writes what follows each end of a run, also a finish, in the transaction that stores ended_at:
//
//   - The check of the run looks again after the wait. So a problem that is still there starts the next run then.
//   - The snooze of an entry goes with the entry.
//   - After several failed runs in a row, the Automation pauses.
func (e *AutomationEngine) afterRunEnd(ctx context.Context, q *db.Queries, run *db.AutomationRun, status leapmuxv1.AutomationRunStatus, at time.Time) (paused bool, err error) {
	if err := q.SetNextLookOfCheck(ctx, db.SetNextLookOfCheckParams{
		AutomationID: run.AutomationID, EventID: run.EventID,
		NextDueAt: sqltime.NewSQLiteTime(at.Add(waitAfterRun)),
	}); err != nil {
		return false, fmt.Errorf("store the next look of a check: %w", err)
	}
	if err := deleteRunSnooze(ctx, q, run); err != nil {
		return false, err
	}
	if status != runFailed {
		return false, nil
	}
	newest, err := q.ListNewestEndedRuns(ctx, db.ListNewestEndedRunsParams{AutomationID: run.AutomationID, Runs: contracts.AutomationFailedRunsBeforePause})
	if err != nil {
		return false, fmt.Errorf("read the newest runs: %w", err)
	}
	if len(newest) < contracts.AutomationFailedRunsBeforePause ||
		slices.ContainsFunc(newest, func(status leapmuxv1.AutomationRunStatus) bool { return status != runFailed }) {
		return false, nil
	}
	return pauseAutomation(ctx, q, run.AutomationID, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED, at)
}

// pauseAutomation pauses an active Automation in the transaction of q, and reports whether it changed the pause. The
// first reason of a pause stays, with two exceptions:
//
//   - A deleted workspace replaces each reason. Resume then needs a new workspace, and the user must read this reason.
//   - Each other reason replaces the one of the archive, because this pause ends by itself (see resumeAfterArchive), and
//     only the user ends the other ones.
//
// After the commit, the caller calls finishPause.
func pauseAutomation(ctx context.Context, q *db.Queries, automationID string, reason leapmuxv1.AutomationPauseReason, now time.Time) (bool, error) {
	changed, err := q.PauseAutomation(ctx, db.PauseAutomationParams{
		ID: automationID, Reason: &reason, At: sqltime.NewSQLiteTime(now), OfArchive: new(pausedByArchive),
		ReplacesReason: reason == leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED,
	})
	if err != nil {
		return false, fmt.Errorf("pause an Automation: %w", err)
	}
	if changed == 0 {
		return false, nil
	}
	return true, deleteSnooze(ctx, q, automationID, pausedEntry)
}

// finishPause does what follows a pause after its commit: no round goes on, and the open programs of the ended runs
// close. A run that works goes on.
func (e *AutomationEngine) finishPause(ctx context.Context, automationID string) error {
	e.automationChanged(automationID)
	return e.closeEndedRuns(ctx, automationID)
}

// pause pauses an Automation for a reason that the engine found itself.
func (e *AutomationEngine) pause(ctx context.Context, automationID string, reason leapmuxv1.AutomationPauseReason) error {
	paused := false
	if err := e.svc.inTransaction(ctx, func(tx *sql.Tx) (err error) {
		paused, err = pauseAutomation(ctx, e.svc.Queries.WithTx(tx), automationID, reason, e.svc.Clock.Now())
		return err
	}); err != nil || !paused {
		return err
	}
	return e.finishPause(ctx, automationID)
}

func deleteRunSnooze(ctx context.Context, q *db.Queries, run *db.AutomationRun) error {
	return deleteSnooze(ctx, q, run.AutomationID, oneRunEntry+run.ID)
}

func deleteSnooze(ctx context.Context, q *db.Queries, automationID, entry string) error {
	if err := q.DeleteAutomationSnooze(ctx, db.DeleteAutomationSnoozeParams{AutomationID: automationID, Entry: entry}); err != nil {
		return fmt.Errorf("delete the snooze of %s: %w", entry, err)
	}
	return nil
}

// endRun ends a run and closes its programs. It is the one way to do so, for every reason except a finish. It returns
// when the end is stored; the programs stop afterwards, and stops.wait waits for them. It does nothing for a run whose
// programs are closed, and with the zero runEnd also nothing for a run that works. The error of a run that does not
// exist is sql.ErrNoRows.
func (e *AutomationEngine) endRun(ctx context.Context, runID string, end runEnd) error {
	return e.underLock(func() ([]func(), error) {
		for {
			run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
			if err != nil || run.ReleasedAt.Valid || !run.EndedAt.Valid && end == (runEnd{}) {
				return nil, err
			}
			then, err := e.endLocked(ctx, &run, end)
			if !errors.Is(err, errRunWorksAgain) {
				return then, err
			}
		}
	})
}

// stopRun is Stop of the user, or of an agent. A run that ended before keeps its end, and its program closes.
func (e *AutomationEngine) stopRun(ctx context.Context, runID string) error {
	return e.endRun(ctx, runID, runEnd{status: runStopped})
}

// closeEndedRuns closes the open programs of the ended runs of an Automation, as each pause does. A run that works
// goes on, and its programs close at its end.
func (e *AutomationEngine) closeEndedRuns(ctx context.Context, automationID string) error {
	runs, err := e.svc.Queries.ListOpenRunsOfAutomation(ctx, automationID)
	if err != nil {
		return fmt.Errorf("list the open runs of an Automation: %w", err)
	}
	var errs error
	for i := range runs {
		errs = errors.Join(errs, e.endRun(ctx, runs[i].ID, runEnd{})) // This changes no run that works.
	}
	return errs
}

// endLocked stores the end of a run with an open program. It returns what must follow without the lock. With
// errRunWorksAgain, nothing changed, and the caller decides again.
func (e *AutomationEngine) endLocked(ctx context.Context, run *db.AutomationRun, end runEnd) (then []func(), err error) {
	return e.closeRun(ctx, &runEnding{engine: e, run: *run, end: end, at: e.svc.Clock.Now()})
}

// closeRun stores the end of a run, and that its programs are closed, in one transaction with the pause of the queue of
// its own agent. So no program of the run starts from this moment on, and an input of the user meets an ended run.
func (e *AutomationEngine) closeRun(ctx context.Context, r *runEnding) (then []func(), err error) {
	apply := func(tx *sql.Tx) error {
		if err := r.store(ctx, tx); err != nil {
			return err
		}
		tabs, err := openTabsOfRun(ctx, e.svc.Queries.WithTx(tx), r.run.ID)
		if err != nil {
			return fmt.Errorf("list the open tabs of the run: %w", err)
		}
		r.tabs = tabs
		r.endStop = e.svc.beginRunStop(r.run.ID) // The last step, so only a commit that fails ends the stop again.
		return nil
	}
	if r.run.AgentID != "" {
		_, err = e.svc.getAgentByID(ctx, r.run.AgentID)
	}
	switch {
	case r.run.AgentID == "" || errors.Is(err, sql.ErrNoRows):
		// A terminal run and a run without its agent tab have no queue to pause.
		err = e.svc.inTransaction(ctx, apply)
	case err == nil:
		inputs, readErr := e.inputsOfRun(ctx, &r.run)
		if readErr != nil {
			return nil, readErr
		}
		_, err = e.svc.InputQueue.EndAgentWork(ctx, r.run.AgentID, inputs, apply)
	}
	if err != nil {
		if r.endStop != nil {
			e.stops.end(r.run.ID)
		}
		return nil, fmt.Errorf("store the end of the run: %w", err)
	}
	e.forget(r.run.ID, r.run.AgentID)
	return []func(){r.close}, nil
}

// inputsOfRun selects the inputs that must not start another turn after the end of the run: the ones of the
// Automation, a planned retry, and a message that an agent of the run sent. A message of the user, and one of another
// agent, stay behind the pause.
func (e *AutomationEngine) inputsOfRun(ctx context.Context, run *db.AutomationRun) (func(inputqueue.ItemMetadata) bool, error) {
	agents, err := e.svc.Queries.ListAgentIDsOfRun(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("list the agents of a run: %w", err)
	}
	return func(item inputqueue.ItemMetadata) bool {
		return item.Kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION || inputqueue.IsAutoRetryKind(item.Kind) ||
			(item.Sender != nil && slices.Contains(agents, item.Sender.TabID)) ||
			(item.OriginTabID != "" && slices.Contains(agents, item.OriginTabID))
	}, nil
}

// closePrograms stops every program of a run whose end is stored, and it returns when each one is gone. The user can
// continue the run meanwhile: the stop still finishes, and then endStop starts the new program.
func (r *runEnding) closePrograms() {
	defer r.endStop()
	e, svc, run, tabs := r.engine, r.engine.svc, &r.run, r.tabs
	e.holdQueues(bgCtx(), run, tabs.agents)
	starts := cancelTabStarts(tabs, svc.AgentStartup.cancelForRunEnd, svc.TerminalStartup.cancelForRunEnd)
	e.endTurns(tabs.agents)
	svc.stopTabPrograms(tabs, starts)
	for _, agentID := range tabs.agents {
		if err := svc.InputQueue.WaitForRetiredDispatch(e.ctx, agentID); err != nil {
			return // The Worker stops. The next start repeats the rest.
		}
		// The old program can have taken an input that was on its way. No program is left that could end this turn. The
		// pause RUN_ENDED stays, because no other pause replaces it.
		if _, err := svc.InputQueue.Pause(bgCtx(), agentID, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Error("end the turn of an ended Automation run failed", "run_id", run.ID, "agent_id", agentID, "error", err)
		}
	}
	// Another input that was on its way is back now, or its delivery is uncertain, and the last turn can have planned a
	// retry.
	e.holdQueues(bgCtx(), run, tabs.agents)
	if r.result == nil {
		e.storeResult(run)
	}
}

// openTabsOfRun lists the open agents and terminals of a run.
func openTabsOfRun(ctx context.Context, q *db.Queries, runID string) (archiveTabSet, error) {
	agents, err := q.ListOpenAgentIDsOfRun(ctx, runID)
	if err != nil {
		return archiveTabSet{}, err
	}
	terminals, err := q.ListOpenTerminalIDsOfRun(ctx, runID)
	return archiveTabSet{agents: agents, terminals: terminals}, err
}

// holdQueues pauses the queue of each agent of an ended run, and removes the inputs of inputsOfRun.
func (e *AutomationEngine) holdQueues(ctx context.Context, run *db.AutomationRun, agentIDs []string) {
	inputs, err := e.inputsOfRun(ctx, run)
	if err != nil {
		slog.Error("select the inputs of an ended Automation run failed", "run_id", run.ID, "error", err)
	}
	for _, agentID := range agentIDs {
		if _, err := e.svc.InputQueue.EndAgentWork(ctx, agentID, inputs, nil); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Error("pause the queue of an ended Automation run failed", "run_id", run.ID, "agent_id", agentID, "error", err)
		}
	}
}

// endTurns interrupts each turn of the agents, and waits until the turns ended, at most for turnEndLimit. So the agent
// can still store what it did.
//
// Nobody waits for an interrupt itself: a program that hangs reads nothing, so the interrupt can wait behind a full pipe.
// The stop of the program closes the pipe, and then the interrupt returns.
func (e *AutomationEngine) endTurns(agentIDs []string) {
	works := func(agentID string) bool { return e.svc.Output.TurnActive(agentID) && e.svc.Agents.AgentAlive(agentID) }
	if !slices.ContainsFunc(agentIDs, works) {
		return
	}
	limit := e.svc.Clock.NewTimer(turnEndLimit, turnEndTimerTag)
	defer limit.Stop(turnEndTimerTag)
	// An interrupt that did not begin before the turns ended must not meet a new program of the same agent.
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	for _, agentID := range agentIDs {
		if works(agentID) {
			e.start(func() {
				if _, err := e.svc.interruptAgentTurn(ctx, agentID); err != nil && ctx.Err() == nil {
					slog.Warn("interrupt the turn of an ended Automation run failed", "agent_id", agentID, "error", err)
				}
			})
		}
	}
	for {
		noted := e.notes.next()
		if !slices.ContainsFunc(agentIDs, works) {
			return
		}
		select {
		case <-noted:
		case <-limit.C:
			return
		case <-e.ctx.Done():
			return
		}
	}
}

// finish stores that a run is finished. Its program stays open for closesAfterWork, so an agent can wake up, except when the
// program is gone or the Automation is paused. w is the watch that asked for it.
func (e *AutomationEngine) finish(runID string, w *runWatch) {
	run, err := e.svc.Queries.GetAutomationRun(e.ctx, runID)
	var then []func()
	var result runResult
	if err == nil {
		result = e.svc.readRunResult(e.ctx, &run)
	}
	e.mu.Lock()
	w.finishing = false
	if err == nil {
		then, err = e.finishLocked(e.ctx, runID, w, result)
	}
	e.mu.Unlock()
	if err != nil && !errors.Is(err, errRunWorksAgain) && e.ctx.Err() == nil {
		slog.Error("store a finished Automation run failed", "run_id", runID, "error", err)
	}
	for _, step := range then {
		step()
	}
	signal(e.deadlineMoved)
}

func (e *AutomationEngine) finishLocked(ctx context.Context, runID string, w *runWatch, result runResult) (then []func(), err error) {
	now := e.svc.Clock.Now()
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	// The collection of the result takes time, and the run can work again meanwhile. A look noticed it then.
	if err != nil || run.EndedAt.Valid || e.watches[runID] != w || w.state.status != runFinished || !w.isOver(now) {
		return nil, err
	}
	automation, err := e.svc.Queries.GetAutomation(ctx, run.AutomationID)
	if err != nil {
		return nil, err
	}
	ending := &runEnding{
		engine: e, run: run, end: endOf(w.state), at: now, result: &result,
		staysOpen: !w.state.noProgram && automation.PauseReason == nil && automation.WorkspaceState != workspaceDeleting,
	}
	if !ending.staysOpen {
		return e.closeRun(ctx, ending)
	}
	if err := e.svc.inTransaction(ctx, func(tx *sql.Tx) error { return ending.store(ctx, tx) }); err != nil {
		return nil, err
	}
	w.plan(now, !run.UserInputAt.Valid, true)
	return []func(){func() {
		e.endTidyRun(runID)
		e.publishRuns(run.AutomationID)
		e.noticeRun(leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_ENDED, run.AutomationID, runID)
	}, e.cleanUpSoon}, nil
}
