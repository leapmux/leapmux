package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

// The lines of the list that say why an event started no run.
const (
	lineSkipped         = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED
	lineMissed          = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_MISSED
	lineConditionNotMet = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_NOT_MET
	lineConditionFailed = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_CONDITION_FAILED
	lineTooFewChanges   = leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_TOO_FEW_CHANGES
)

// Why a time started no run (AutomationRun.notice).
const (
	reasonRunBefore = "The run before it did not end yet."
	reasonMissed    = "This machine was off or had no connection to the Hub, or the workspace was archived."
)

const (
	answerOfNobody = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_UNSPECIFIED
	answerNoRun    = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_NO_RUN
	answerRun      = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_RUN
)

// The transaction of a decision ends with one of these errors when it must store nothing.
var (
	errAsksCondition = errors.New("a run would start, and nobody asked the condition yet")
	errStaysDue      = errors.New("the event stays due")
)

// closesFirst lets a decision end with a rollback, because the programs of these ended runs must close before the new run
// starts.
type closesFirst struct{ runs []db.AutomationRun }

func (closesFirst) Error() string { return "older runs with an open program are in the way" }

// decide stores what follows from the finding of a round: a run starts, or none starts. answer is what the condition said,
// or nil when nobody asked it yet. When a run would start and the Automation has a condition, decide stores nothing and
// returns true, so the decision before the question and the one after it are the same.
func (e *AutomationEngine) decide(r *round, found finding, answer *leapmuxv1.AutomationCommandOutcome) (asks bool, err error) {
	if !e.svc.hubConnected() {
		return false, errRoundOver
	}
	var made roundResult
	err = e.underLock(func() (then []func(), err error) {
		then, err = e.storeDecision(r.ctx, r.key.automationID, r.key.eventID, r.spec.GetLaunch(), func(q *db.Queries, open []db.AutomationRun) (err error) {
			made, err = e.decideIn(r.ctx, q, r, open, found, answer)
			return err
		})
		if err == nil && made.runID != "" {
			then = append(then, e.beginRun(r.key.automationID, made.runID))
		}
		return then, err
	})
	switch {
	case errors.Is(err, errAsksCondition):
		return true, nil
	case errors.Is(err, errStaysDue):
		return false, nil
	case err != nil:
		return false, err
	case made.runID != "" || made.lineID != "":
		e.publishRuns(r.key.automationID)
	default:
		e.publish(r.key.automationID)
	}
	if made.notice != noNotice {
		e.notice(made.notice, r.key.automationID, r.key.eventID, made.lineID)
		e.notifyDecisionFailure(r, made, found, answer)
	}
	return false, nil
}

func (e *AutomationEngine) notifyDecisionFailure(r *round, made roundResult, found finding, answer *leapmuxv1.AutomationCommandOutcome) {
	var title, body, tag string
	switch made.notice {
	case leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED:
		title = "An Automation check failed"
		body = automation.FailureText(found.look)
		tag = r.key.automationID + ":check:" + r.key.eventID
	case leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED:
		title = "An Automation condition failed"
		body = automation.FailureText(answer)
		tag = cmp.Or(made.lineID, r.key.automationID+":condition:"+r.key.eventID)
	default:
		return
	}
	var owner userid.UserID
	if r.automation != nil {
		owner, _ = userid.New(r.automation.OwnerUserID)
	}
	if owner.IsZero() {
		owner = e.svc.RegisteredBy()
	}
	e.svc.Notifications.Publish(notify.Event{
		Kind: notify.AutomationFailure, Owner: owner,
		Title: title, Body: body, URL: notificationTabLink(""), Tag: tag,
	})
}

const noNotice = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_UNSPECIFIED

// roundResult is what a round stored besides the next moment of its event. The zero value means nothing.
type roundResult struct {
	// runID is a new run. lineID is a line without a run that is new or that changed.
	runID, lineID string
	// notice says which entry in Needs Attention came with the decision.
	notice leapmuxv1.AutomationNoticeKind
}

// underLock calls step with e.mu, and then without it what step returned.
func (e *AutomationEngine) underLock(step func() (then []func(), err error)) error {
	e.mu.Lock()
	then, err := step()
	e.mu.Unlock()
	for _, next := range then {
		next()
	}
	return err
}

// storeDecision calls decide in a transaction with the open runs of the Automation. When decide returns closesFirst, it
// closes the programs of these runs and calls decide again.
//
// Each older run ends in a transaction of its own, together with the pause of its queue, because no message may reach a
// program that stops. A stop of the Worker in between loses nothing: every program is gone then, and the event is still
// due. An input of the user can also continue such a run in between. Then its end changes nothing, and the next call of
// decide sees a run that works.
func (e *AutomationEngine) storeDecision(ctx context.Context, automationID, eventID string, launch *leapmuxv1.AgentLaunch, decide func(q *db.Queries, open []db.AutomationRun) error) (then []func(), err error) {
	// The agent of an ended run can work since a moment, and the note about it is on its way. A look stores it now.
	open, err := e.svc.Queries.ListOpenRunsOfAutomation(ctx, automationID)
	if err != nil {
		return nil, fmt.Errorf("list the open runs of an Automation: %w", err)
	}
	for _, run := range endedRuns(open, eventID, runsShareFolder(launch)) {
		steps, err := e.lookLocked(ctx, run.ID, false)
		then = append(then, steps...)
		if err != nil {
			return then, err
		}
	}
	for {
		err := e.svc.inTransaction(ctx, func(tx *sql.Tx) error {
			q := e.svc.Queries.WithTx(tx)
			open, err := q.ListOpenRunsOfAutomation(ctx, automationID)
			if err != nil {
				return fmt.Errorf("list the open runs of an Automation: %w", err)
			}
			return decide(q, open)
		})
		first, closes := errors.AsType[closesFirst](err)
		if !closes {
			return then, err
		}
		for i := range first.runs {
			steps, err := e.endLocked(ctx, &first.runs[i], runEnd{})
			then = append(then, steps...)
			if errors.Is(err, errRunWorksAgain) {
				break
			}
			if err != nil {
				return then, err
			}
		}
	}
}

// runInTheWay returns a run that did not end and that holds back a new run of an event: one of the same event, and with
// sharesFolder each run of the Automation. The ID of Run Now is "".
func runInTheWay(open []db.AutomationRun, eventID string, sharesFolder bool) *db.AutomationRun {
	for i := range open {
		if !open[i].EndedAt.Valid && (sharesFolder || open[i].EventID == eventID) {
			return &open[i]
		}
	}
	return nil
}

// endedRuns returns the ended runs with an open program that a new run of an event closes: the one of the same event, so
// two agents never work at one problem, and in a shared folder each one, because an agent that wakes up would change the
// files of the new run.
func endedRuns(open []db.AutomationRun, eventID string, sharesFolder bool) []db.AutomationRun {
	var ended []db.AutomationRun
	for i := range open {
		if open[i].EndedAt.Valid && (sharesFolder || open[i].EventID == eventID) {
			ended = append(ended, open[i])
		}
	}
	return ended
}

// decideIn decides in the transaction of q. The first case that holds counts:
//
//  1. The Automation or the event changed since the start of the round: errRoundOver.
//  2. The check failed, found no problem, or found one that 3 runs did not solve: no run.
//  3. The time is late, and it does not run after an absence: the line "Missed".
//  4. A run is in the way: the line "Skipped" for a time. A check stays due.
//  5. The Automation tidies up the memory, and too few entries changed (or memory is off / store not ready): no run.
//  6. The Automation has a condition: errAsksCondition without an answer, and no run when it is not met or failed.
//  7. A run starts.
//
// Every case except 1 and the waits stores the next moment of the event.
func (e *AutomationEngine) decideIn(ctx context.Context, q *db.Queries, r *round, open []db.AutomationRun, found finding, answer *leapmuxv1.AutomationCommandOutcome) (made roundResult, err error) {
	automationID, eventID := r.key.automationID, r.key.eventID
	row, err := q.GetAutomation(ctx, automationID)
	if errors.Is(err, sql.ErrNoRows) {
		return made, errRoundOver
	}
	if err != nil {
		return made, fmt.Errorf("read the Automation: %w", err)
	}
	next, err := q.GetAutomationEvent(ctx, db.GetAutomationEventParams{AutomationID: automationID, EventID: eventID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return made, fmt.Errorf("read the event: %w", err)
	}
	if err != nil || row.Revision != r.automation.Revision || row.PauseReason != nil || row.WorkspaceState != workspaceReady ||
		r.askAgain == nil && !sameEvent(&next, &r.stored) {
		return made, errRoundOver
	}

	now := e.svc.Clock.Now()
	cause := runCause{eventID: eventID, title: automation.EventTitle(r.event), causedBy: r.causedBy}
	solvedAfterRun := next.SolvedAfterRun.Int64
	isTime := r.event.GetTime() != nil
	store := func() error {
		if r.askAgain != nil {
			return nil // The round handled another planned time than the present one.
		}
		return storeEvent(ctx, q, &next)
	}
	if isTime {
		cause.plannedAt = sqltime.SQLiteNullTimeOf(found.planned)
		plan, err := planOf(r.event.GetTime())
		if err != nil {
			return made, err
		}
		if err := plan.setNextPlanned(&next, next.PlannedAt.Time, e.random); err != nil {
			return made, err
		}
		if found.lateBy > 0 && !r.event.GetTime().GetRunAfterAbsence() && r.askAgain == nil {
			made.lineID, err = e.addLine(ctx, q, automationID, lineMissed, cause, "", reasonMissed, now)
			return made, errors.Join(err, store())
		}
	} else {
		cause.exitCode = sql.NullInt64{Int64: int64(found.look.GetExitCode()), Valid: found.look.ExitCode != nil}
		cause.text = found.look.GetOutput()
		starts, err := e.applyLook(ctx, q, &next, r.event.GetCheck(), found.look, now)
		if err != nil {
			return made, err
		}
		if !starts {
			if found.look.GetAnswer() == answerOfNobody && next.Failures == contracts.AutomationCheckFailuresBeforeNotice {
				made.notice = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED
			}
			return made, store()
		}
	}

	sharesFolder := runsShareFolder(r.spec.GetLaunch())
	if busy := runInTheWay(open, eventID, sharesFolder); busy != nil {
		if !isTime {
			return made, errStaysDue
		}
		reason := reasonRunBefore
		if busy.EventID != eventID {
			reason = errFolderInUse.message
		}
		made.lineID, err = e.addLine(ctx, q, automationID, lineSkipped, cause, "", reason, now)
		return made, errors.Join(err, store())
	}
	if isTime && r.spec.GetTidiesMemory() && found.tidy.checked {
		switch {
		case found.tidy.notReady:
			made.lineID, err = e.addLine(ctx, q, automationID, lineMissed, cause, "", reasonMissed, now)
			return made, errors.Join(err, store())
		case found.tidy.memoryOff:
			return made, store()
		case found.tidy.entries < memory.TidyMinChanges:
			reason := fmt.Sprintf("Skipped. Only %d %s changed since the last tidying. A run starts with %d.",
				found.tidy.entries, pluralWord(found.tidy.entries, "entry", "entries"), memory.TidyMinChanges)
			made.lineID, err = e.addLine(ctx, q, automationID, lineTooFewChanges, cause, "", reason, now)
			return made, errors.Join(err, store())
		default:
			cause.notice = fmt.Sprintf("%d changed %s in %d %s",
				found.tidy.entries, pluralWord(found.tidy.entries, "entry", "entries"),
				found.tidy.levels, pluralWord(found.tidy.levels, "level", "levels"))
		}
	}
	if r.spec.GetOnlyIf() != nil {
		if answer == nil {
			return made, errAsksCondition
		}
		met := false
		if met, made, err = e.applyAnswer(ctx, q, automationID, cause, solvedAfterRun, answer, now); err != nil {
			return made, err
		}
		if !met {
			return made, store()
		}
	}
	if older := endedRuns(open, eventID, sharesFolder); len(older) > 0 {
		return made, closesFirst{older}
	}
	if found.lateBy > 0 {
		cause.title += " · Late by " + automation.DurationText(found.lateBy.Truncate(time.Minute))
	}
	made.runID = id.Generate()
	if err := e.insertRun(ctx, q, automationID, made.runID, r.spec, cause, now); err != nil {
		return made, err
	}
	return made, store()
}

// applyLook writes what a check found into its row, and reports whether a run would start. next gets the next look also.
func (e *AutomationEngine) applyLook(ctx context.Context, q *db.Queries, next *db.AutomationEvent, check *leapmuxv1.AutomationCheck, look *leapmuxv1.AutomationCommandOutcome, now time.Time) (starts bool, err error) {
	next.NextDueAt = nextLook(next.NextDueAt.Time, checkInterval(check), now)
	if look.GetAnswer() == answerOfNobody {
		next.Failures++
		next.Failure = automation.FailureText(look)
		if !next.FailingSince.Valid {
			next.FailingSince = sqltime.SQLiteNullTimeOf(now)
		}
		return false, nil
	}
	if next.Failures > 0 {
		next.Failures, next.Failure, next.FailingSince = 0, "", sqltime.SQLiteNullTime{}
		if err := deleteSnooze(ctx, q, next.AutomationID, failingCheckEntry+next.EventID); err != nil {
			return false, err
		}
	}
	if look.GetAnswer() == answerRun {
		unsolved, err := readUnsolvedRuns(ctx, q, next.AutomationID, next.EventID, next.SolvedAfterRun.Int64)
		return err == nil && !unsolved.isPaused(), err
	}
	newest, err := q.GetNewestSequence(ctx, next.AutomationID)
	if err != nil {
		return false, fmt.Errorf("read the newest run of an Automation: %w", err)
	}
	next.SolvedAfterRun.Int64 = newest
	return false, deleteSnooze(ctx, q, next.AutomationID, pausedEventEntry+next.EventID)
}

// applyAnswer stores the answer of the condition, and reports whether it is met. Otherwise the list gets a line, or the
// line of the same problem gets the new answer, and made has the ID of this line. solvedAfterRun belongs to a check: a line after this number is about the
// problem that is still there. A time asks again only for the planned time of its line.
//
// A condition that fails gets an entry in Needs Attention with each new line, and when a line changes to "failed". A
// further failure of the same line changes only the text of an entry that still stands, so it does not bring back an
// entry that the user dismissed. Each answer of the condition ends the entry.
func (e *AutomationEngine) applyAnswer(ctx context.Context, q *db.Queries, automationID string, cause runCause, solvedAfterRun int64, answer *leapmuxv1.AutomationCommandOutcome, now time.Time) (met bool, made roundResult, err error) {
	if answer.GetAnswer() != answerOfNobody {
		if err := clearConditionFailure(ctx, q, automationID); err != nil {
			return false, made, err
		}
	}
	if answer.GetAnswer() == answerRun {
		return true, made, nil
	}
	status, failure := lineConditionNotMet, ""
	if answer.GetAnswer() == answerOfNobody {
		status, failure = lineConditionFailed, automation.FailureText(answer)
		cause.text = ""
	}
	line, err := newestLineOfEvent(ctx, q, automationID, cause.eventID)
	if err != nil {
		return false, made, err
	}
	if line != nil && (line.Status != lineConditionNotMet && line.Status != lineConditionFailed ||
		cause.plannedAt.Valid && !line.PlannedAt.Time.Equal(cause.plannedAt.Time) || !cause.plannedAt.Valid && line.Sequence <= solvedAfterRun) {
		line = nil
	}
	if line == nil {
		made.lineID, err = e.addLine(ctx, q, automationID, status, cause, failure, "", now)
	} else if made.lineID, err = line.ID, q.UpdateConditionLine(ctx, db.UpdateConditionLineParams{
		ID: line.ID, Status: status, ExitCode: cause.exitCode, CauseText: cause.text, Failure: failure, At: sqltime.SQLiteNullTimeOf(now),
	}); err != nil {
		err = fmt.Errorf("store the answer of the condition: %w", err)
	}
	if err != nil || status != lineConditionFailed {
		return false, made, err
	}
	isNew := line == nil || line.Status != status
	if err := q.SetConditionFailure(ctx, db.SetConditionFailureParams{
		ID: automationID, At: sqltime.SQLiteNullTimeOf(now), Failure: failure, IsNew: isNew,
	}); err != nil {
		return false, made, fmt.Errorf("store that the condition fails: %w", err)
	}
	if isNew {
		made.notice = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED
	}
	return false, made, nil
}

func clearConditionFailure(ctx context.Context, q *db.Queries, automationID string) error {
	if err := q.ClearConditionFailure(ctx, automationID); err != nil {
		return fmt.Errorf("end the entry of the condition: %w", err)
	}
	return deleteSnooze(ctx, q, automationID, conditionEntry)
}

// newestLineOfEvent returns the newest run of an event, or its newest line without a run. It returns nil without one.
func newestLineOfEvent(ctx context.Context, q *db.Queries, automationID, eventID string) (*db.AutomationRun, error) {
	line, err := q.GetNewestLineOfEvent(ctx, db.GetNewestLineOfEventParams{AutomationID: automationID, EventID: eventID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the newest line of an event: %w", err)
	}
	return &line, nil
}

// addLine stores a line without a run, and returns its ID. reason says in words why no run started, and failure has the
// text of a command.
func (e *AutomationEngine) addLine(ctx context.Context, q *db.Queries, automationID string, status leapmuxv1.AutomationRunStatus, cause runCause, failure, reason string, now time.Time) (lineID string, err error) {
	lineID = id.Generate()
	if err := q.InsertAutomationLine(ctx, db.InsertAutomationLineParams{
		ID: lineID, AutomationID: automationID, EventID: cause.eventID, Status: status, Title: cause.title,
		PlannedAt: cause.plannedAt, ExitCode: cause.exitCode, CauseText: cause.text, Failure: failure, Notice: reason,
		At: sqltime.NewSQLiteTime(now),
	}); err != nil {
		return "", fmt.Errorf("store why no run started: %w", err)
	}
	return lineID, nil
}
