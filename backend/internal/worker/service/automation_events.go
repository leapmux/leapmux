package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// This file calculates when an event is due. automation_events has this moment, and the event stays due until a round
// decided about it (see automation_rounds.go).

const (
	// waitAfterRun is when a check looks again after the end of its run, whatever its interval is.
	waitAfterRun = contracts.AutomationWaitAfterRunSeconds * time.Second
	// lateAfter is how long after the end of its range a time still counts as on time.
	lateAfter = contracts.AutomationLateAfterSeconds * time.Second
)

const (
	workspaceCreating = leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_CREATING
	workspaceReady    = leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_READY
	workspaceDeleting = leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_DELETING
	workspaceDeleted  = leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_DELETED
)

// hubConnected reports whether the Worker has a connection to its Hub, so it can open a tab.
func (svc *Service) hubConnected() bool { return svc.HubConnected != nil && svc.HubConnected() }

// automationOf returns an Automation of the present owner at the present Hub, with its spec. A registration for another
// user or at another Hub keeps the rows of the earlier one. They do not exist for the caller, and the entry of a deleted
// Automation does not either. Nothing exists before the Worker knows its owner.
func (svc *Service) automationOf(ctx context.Context, automationID string) (*db.Automation, *leapmuxv1.AutomationSpec, error) {
	row, err := svc.shownAutomation(ctx, svc.Queries, automationID)
	if err == nil && row.WorkspaceState == workspaceDeleted {
		err = errAutomationGone
	}
	if err != nil {
		return nil, nil, err
	}
	spec, err := decodeAutomationSpec(row)
	return &row, spec, err
}

// shownAutomation returns the row that automationOf reads, also the entry of a deleted Automation. Only the lists, the
// levels, and SetAutomationNotice know such an entry.
func (svc *Service) shownAutomation(ctx context.Context, q *db.Queries, automationID string) (db.Automation, error) {
	ownerID, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return db.Automation{}, errAutomationGone
	}
	row, err := q.GetAutomation(ctx, automationID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && (row.OwnerUserID != ownerID || row.HubUrl != svc.sshHubScopeURL()):
		return db.Automation{}, errAutomationGone
	case err != nil:
		return db.Automation{}, fmt.Errorf("read an Automation: %w", err)
	}
	return row, nil
}

// eventOf returns the event of a spec with an ID, or nil.
func eventOf(spec *leapmuxv1.AutomationSpec, eventID string) *leapmuxv1.AutomationEvent {
	i := slices.IndexFunc(spec.GetEvents(), func(event *leapmuxv1.AutomationEvent) bool { return event.GetEventId() == eventID })
	if i < 0 {
		return nil
	}
	return spec.GetEvents()[i]
}

// timePlan is a time event: its schedule and its random delay.
type timePlan struct {
	schedule *automation.Schedule
	delay    time.Duration
}

func planOf(event *leapmuxv1.AutomationSchedule) (timePlan, error) {
	schedule, err := automation.ParseSchedule(event.GetExpression(), event.GetTimeZone())
	return timePlan{schedule: schedule, delay: time.Duration(event.GetRandomDelaySeconds()) * time.Second}, err
}

// start draws the moment at which the run of a planned time starts. It lies before the next planned time.
func (p timePlan) start(planned time.Time, random func(n int64) int64) time.Time {
	next, exists := p.schedule.Next(planned)
	if !exists { // The schedule has no time in the next years, so nothing limits the delay.
		next = planned.Add(p.delay + time.Second)
	}
	return automation.DrawStart(planned, next, p.delay, random)
}

// lastStart returns the last moment that start can draw.
func (p timePlan) lastStart(planned time.Time) time.Time {
	return p.start(planned, func(n int64) int64 { return n - 1 })
}

// plans reports whether the schedule has this planned time.
func (p timePlan) plans(planned time.Time) bool {
	next, exists := p.schedule.Next(planned.Add(-time.Nanosecond))
	return exists && next.Equal(planned)
}

// setPlanned gives a time event another planned time, and draws the moment of its start.
func (p timePlan) setPlanned(row *db.AutomationEvent, planned time.Time, random func(n int64) int64) {
	row.PlannedAt = sqltime.SQLiteNullTimeOf(planned)
	row.NextDueAt = sqltime.NewSQLiteTime(p.start(planned, random))
}

// setNextPlanned gives a time event the first planned time after a moment.
func (p timePlan) setNextPlanned(row *db.AutomationEvent, after time.Time, random func(n int64) int64) error {
	planned, exists := p.schedule.Next(after)
	if !exists {
		return errors.New("the schedule has no time in the next years")
	}
	p.setPlanned(row, planned, random)
	return nil
}

func checkInterval(check *leapmuxv1.AutomationCheck) time.Duration {
	return time.Duration(check.GetIntervalSeconds()) * time.Second
}

// firstLook returns the first look of a check from now on. It lies at a fixed part of the interval, so the checks of one
// save and the checks that a restart met look at different moments.
func firstLook(eventID string, check *leapmuxv1.AutomationCheck, now time.Time) sqltime.SQLiteTime {
	return sqltime.NewSQLiteTime(now.Add(time.Duration(automation.Offset(eventID) * float64(checkInterval(check)))))
}

// nextLook returns the first moment after now in the rhythm of a check: its stored moment plus whole intervals. A look
// that came late does not move the rhythm.
func nextLook(dueAt time.Time, interval time.Duration, now time.Time) sqltime.SQLiteTime {
	passed := max(now.Sub(dueAt), 0)
	return sqltime.NewSQLiteTime(dueAt.Add(passed - passed%interval + interval))
}

// lookNow returns the moment of a check that must look at once: the last one in its rhythm that is not after now. So the
// looks after it stay in their rhythm.
func lookNow(dueAt time.Time, interval time.Duration, now time.Time) sqltime.SQLiteTime {
	if ahead := dueAt.Sub(now); ahead > 0 {
		back := ahead + interval - 1
		dueAt = dueAt.Add(back%interval - back)
	}
	return sqltime.NewSQLiteTime(dueAt)
}

// correctMoment calculates the moment of an active event again when the stored one is not right any more, and reports
// whether it changed. Nobody missed anything then:
//
//   - A newer planned time passed in an absence. Only the newest one counts, and it draws its own start.
//   - The clock was ahead, and it is right again. The event would otherwise wait until the time of that clock.
//   - The clock was behind, so the planned time lies before the creation of the Automation.
//
// It is the only place that corrects a time of an Automation. Every other stored time stays as it is.
func (e *AutomationEngine) correctMoment(row *db.AutomationEvent, event *leapmuxv1.AutomationEvent, createdAt, now time.Time) (changed bool, err error) {
	if check := event.GetCheck(); check != nil {
		if row.NextDueAt.Sub(now) <= max(checkInterval(check), waitAfterRun) {
			return false, nil
		}
		row.NextDueAt = firstLook(row.EventID, check, now)
		return true, nil
	}
	plan, err := planOf(event.GetTime())
	if err != nil {
		return false, err
	}
	planned := row.PlannedAt.Time
	if newest, passed := plan.schedule.Latest(planned, now); passed {
		planned = newest
	}
	beforeCreation := !planned.After(now) && planned.Before(createdAt) && !createdAt.After(now)
	if upcoming, exists := plan.schedule.Next(now); exists && (planned.After(upcoming) || beforeCreation) {
		planned = upcoming
	}
	if planned.Equal(row.PlannedAt.Time) {
		return false, nil
	}
	plan.setPlanned(row, planned, e.random)
	return true, nil
}

func storeEvent(ctx context.Context, q *db.Queries, row *db.AutomationEvent) error {
	if err := q.UpsertAutomationEvent(ctx, db.UpsertAutomationEventParams(*row)); err != nil {
		return fmt.Errorf("store the state of an event: %w", err)
	}
	return nil
}

// applySpec stores what a save changes in the memory of the engine, in the transaction that stores the new spec. before is
// the spec that the Automation had, or nil for a new one. Each event of after has its ID (automationfile.KeepEventIDs).
// After the commit, the caller calls automationChanged.
//
//   - An event that is new gets its first moment, and the row of a removed one goes.
//   - A time draws again when its schedule, its zone, or its delay changed. A run of today that is still ahead stays when
//     the new schedule has its planned time.
//   - A check with another command, shell, or folder is a new check: no failures, and no earlier runs that count. A new
//     interval changes only its next look.
//   - The entry of a condition that fails goes when the condition goes.
func (e *AutomationEngine) applySpec(ctx context.Context, q *db.Queries, automationID string, before, after *leapmuxv1.AutomationSpec) error {
	stored, err := q.ListAutomationEvents(ctx, automationID)
	if err != nil {
		return fmt.Errorf("list the events of an Automation: %w", err)
	}
	newest, err := q.GetNewestSequence(ctx, automationID)
	if err != nil {
		return fmt.Errorf("read the newest run of an Automation: %w", err)
	}
	rows := make(map[string]*db.AutomationEvent, len(stored))
	for i := range stored {
		rows[stored[i].EventID] = &stored[i]
		next := eventOf(after, stored[i].EventID)
		if next == nil || next.GetWebhook() != nil {
			if err := q.DeleteAutomationEvent(ctx, db.DeleteAutomationEventParams{AutomationID: automationID, EventID: stored[i].EventID}); err != nil {
				return fmt.Errorf("delete the state of an event: %w", err)
			}
		}
	}
	for _, event := range before.GetEvents() {
		if signedWebhook(event.GetWebhook()) && !signedWebhook(eventOf(after, event.GetEventId()).GetWebhook()) {
			if err := q.DeleteAutomationWebhookSecret(ctx, db.DeleteAutomationWebhookSecretParams{AutomationID: automationID, EventID: event.GetEventId()}); err != nil {
				return fmt.Errorf("clear a removed webhook's signing secret: %w", err)
			}
		}
	}
	now := e.svc.Clock.Now()
	movedFolder := before.GetLaunch().GetWorkingDir() != after.GetLaunch().GetWorkingDir() || before.GetLaunch().GetScratch() != after.GetLaunch().GetScratch()
	for _, event := range after.GetEvents() {
		if event.GetWebhook() != nil {
			continue
		}
		row, old := rows[event.GetEventId()], eventOf(before, event.GetEventId())
		if row == nil || old == nil || (old.GetCheck() == nil) != (event.GetCheck() == nil) {
			row, old = &db.AutomationEvent{AutomationID: automationID, EventID: event.GetEventId()}, nil
		}
		changed := false
		if check := event.GetCheck(); check != nil {
			changed = saveCheck(row, old.GetCheck(), check, movedFolder, newest, now)
		} else if changed, err = e.saveTime(row, old.GetTime(), event.GetTime(), now); err != nil {
			return fmt.Errorf("plan the event %q: %w", automation.EventTitle(event), err)
		}
		if changed {
			if err := storeEvent(ctx, q, row); err != nil {
				return err
			}
		}
	}
	if before.GetOnlyIf() != nil && after.GetOnlyIf() == nil {
		return clearConditionFailure(ctx, q, automationID)
	}
	return nil
}

// saveCheck changes the row of a check for its new version, and reports whether it did. old is nil for a new check.
func saveCheck(row *db.AutomationEvent, old, check *leapmuxv1.AutomationCheck, movedFolder bool, newestRun int64, now time.Time) (changed bool) {
	switch {
	case old == nil, movedFolder, old.GetCommand() != check.GetCommand(), old.GetShell() != check.GetShell():
		*row = db.AutomationEvent{AutomationID: row.AutomationID, EventID: row.EventID, SolvedAfterRun: sql.NullInt64{Int64: newestRun, Valid: true}}
	case old.GetIntervalSeconds() == check.GetIntervalSeconds():
		return false
	}
	row.NextDueAt = firstLook(row.EventID, check, now)
	return true
}

// saveTime is saveCheck for a time.
func (e *AutomationEngine) saveTime(row *db.AutomationEvent, old, next *leapmuxv1.AutomationSchedule, now time.Time) (changed bool, err error) {
	if old != nil && old.GetExpression() == next.GetExpression() && old.GetTimeZone() == next.GetTimeZone() && old.GetRandomDelaySeconds() == next.GetRandomDelaySeconds() {
		return false, nil
	}
	plan, err := planOf(next)
	if err != nil {
		return false, err
	}
	if old != nil && !row.PlannedAt.Time.After(now) && plan.plans(row.PlannedAt.Time) {
		return false, nil // The run of this planned time did not start yet.
	}
	return true, plan.setNextPlanned(row, now, e.random)
}

// resumeAutomation is Resume of an Automation, in the transaction of q. It reports whether the Automation was paused.
// After the commit, the caller calls automationChanged, and Service.TriggerAutomationWorkspaces for a new workspace.
//
//   - Only the runs after this moment count for a pause after failed runs, and for one after runs that solved nothing.
//   - Each check looks at once. A time from the pause starts nothing, but a drawn start that is still ahead stays.
//   - An Automation whose workspace the user deleted gets a new one.
func (e *AutomationEngine) resumeAutomation(ctx context.Context, q *db.Queries, automationID string) (resumed bool, err error) {
	row, err := q.GetAutomation(ctx, automationID)
	if err != nil {
		return false, fmt.Errorf("read the Automation: %w", err)
	}
	spec, err := decodeAutomationSpec(row)
	if err != nil {
		return false, err
	}
	newest, err := q.GetNewestSequence(ctx, automationID)
	if err != nil {
		return false, fmt.Errorf("read the newest run of an Automation: %w", err)
	}
	now := e.svc.Clock.Now()
	changed, err := q.ResumeAutomation(ctx, db.ResumeAutomationParams{ID: automationID, ResumedAfterRun: newest, At: sqltime.NewSQLiteTime(now)})
	if err != nil {
		return false, fmt.Errorf("resume an Automation: %w", err)
	}
	if changed == 0 {
		return false, nil
	}
	if *row.PauseReason == leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED {
		if _, err := q.SetAutomationWorkspace(ctx, db.SetAutomationWorkspaceParams{
			ID: automationID, WorkspaceID: id.Generate(), State: workspaceCreating, OldWorkspaceID: row.WorkspaceID, OldState: row.WorkspaceState,
		}); err != nil {
			return false, fmt.Errorf("select a new workspace of an Automation: %w", err)
		}
	}
	events, err := q.ListAutomationEvents(ctx, automationID)
	if err != nil {
		return false, fmt.Errorf("list the events of an Automation: %w", err)
	}
	for i := range events {
		event := eventOf(spec, events[i].EventID)
		switch {
		case event == nil:
			continue
		case event.GetCheck() != nil:
			err = resumeCheck(ctx, q, &events[i], event.GetCheck(), newest, now)
		case events[i].NextDueAt.After(now):
			continue
		default:
			plan, planErr := planOf(event.GetTime())
			if planErr == nil {
				planErr = plan.setNextPlanned(&events[i], now, e.random)
			}
			if err = planErr; err == nil {
				err = storeEvent(ctx, q, &events[i])
			}
		}
		if err != nil {
			return false, fmt.Errorf("resume the event %s: %w", events[i].EventID, err)
		}
	}
	return true, deleteSnooze(ctx, q, automationID, pausedEntry)
}

// pausedByArchive is the reason of the pause that ends by itself when the workspace returns from the archive.
const pausedByArchive = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_ARCHIVED

// resumeAfterArchive ends the pause of an Automation whose workspace returned from the archive, in the transaction of q.
// After the commit, the caller calls automationChanged.
//
// The user decided nothing about the runs, so this changes less than resumeAutomation: the failed runs from before count
// on, and a paused event stays paused. Each check looks at once. A time that passed stays due, so it follows the rules for
// an absence.
func (e *AutomationEngine) resumeAfterArchive(ctx context.Context, q *db.Queries, row *db.Automation) error {
	spec, err := decodeAutomationSpec(*row)
	if err != nil {
		return err
	}
	now := e.svc.Clock.Now()
	if _, err := q.ResumeAutomation(ctx, db.ResumeAutomationParams{ID: row.ID, ResumedAfterRun: row.ResumedAfterRun, At: sqltime.NewSQLiteTime(now)}); err != nil {
		return fmt.Errorf("resume an Automation: %w", err)
	}
	events, err := q.ListAutomationEvents(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("list the events of an Automation: %w", err)
	}
	for i := range events {
		if check := eventOf(spec, events[i].EventID).GetCheck(); check != nil {
			events[i].NextDueAt = lookNow(events[i].NextDueAt.Time, checkInterval(check), now)
			if err := storeEvent(ctx, q, &events[i]); err != nil {
				return err
			}
		}
	}
	return deleteSnooze(ctx, q, row.ID, pausedEntry)
}

// resumeCheck makes a check look at once, and lets it start its next 3 runs. It is Resume of a paused event, and also Try
// Again of a check that fails.
func resumeCheck(ctx context.Context, q *db.Queries, row *db.AutomationEvent, check *leapmuxv1.AutomationCheck, newestRun int64, now time.Time) error {
	row.SolvedAfterRun = sql.NullInt64{Int64: newestRun, Valid: true}
	row.NextDueAt = lookNow(row.NextDueAt.Time, checkInterval(check), now)
	if err := storeEvent(ctx, q, row); err != nil {
		return err
	}
	return deleteSnooze(ctx, q, row.AutomationID, pausedEventEntry+row.EventID)
}

// sameEvent reports whether two reads of a row show the same state of an event.
func sameEvent(a, b *db.AutomationEvent) bool {
	return a.NextDueAt.Equal(b.NextDueAt.Time) && a.PlannedAt.Valid == b.PlannedAt.Valid && a.PlannedAt.Time.Equal(b.PlannedAt.Time) &&
		a.SolvedAfterRun == b.SolvedAfterRun
}
