package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// automationTimerTag identifies the one timer of the engine on the clock.
const automationTimerTag = "automations"

// commandRunner runs the command of a check or of a condition. automation.CheckRunner is the real one. An error means
// that ctx ended before the command did, so nobody knows an answer.
type commandRunner interface {
	Run(ctx context.Context, check *leapmuxv1.AutomationCheck, dir string) (*leapmuxv1.AutomationCommandOutcome, error)
	Ask(ctx context.Context, condition *leapmuxv1.AutomationCondition, dir string) (*leapmuxv1.AutomationCommandOutcome, error)
}

// The refusals of a round and of Run Now. A person reads them.
var (
	errAutomationGone     = &rpcStatusError{code: codes.NotFound, message: "This Automation does not exist any more."}
	errEventGone          = &rpcStatusError{code: codes.NotFound, message: "This Automation does not have this event any more."}
	errAutomationPaused   = &rpcStatusError{code: codes.FailedPrecondition, message: "This Automation is paused. Resume it first."}
	errNoWorkspaceYet     = &rpcStatusError{code: codes.Unavailable, message: "The workspace of this Automation does not exist yet. Try again in a moment."}
	errAutomationsOffline = &rpcStatusError{code: codes.Unavailable, message: "This machine has no connection to the Hub, so it can open no tab. Try again when it is online."}
	errRunOfCheckWorks    = &rpcStatusError{code: codes.FailedPrecondition, message: "A run of this check did not end yet. The check looks again 30 minutes after its end."}
	errFolderInUse        = &rpcStatusError{code: codes.FailedPrecondition, message: "Another run works in this folder."}
	errNothingToRetry     = &rpcStatusError{code: codes.FailedPrecondition, message: "The condition did not stop a run of this time."}
	// errRoundOver: the Automation changed during the round, or the connection went. The event is still due.
	errRoundOver = &rpcStatusError{code: codes.Aborted, message: "This Automation or the connection of this machine changed meanwhile, so nothing was decided. Try again."}
)

// eventKey identifies an event of an Automation.
type eventKey struct{ automationID, eventID string }

// round is the work of the engine on one due event: a check runs its command, the engine decides, it can ask the
// condition, and then it decides again. An event has at most one round, and a slow command holds up no other event.
//
// Nothing is stored before the transaction that decides. So when the round stops before, the event is still due, and its
// next round starts from the beginning. Its context ends with a pause, a save, a deletion, a lost connection, and with
// the Worker.
type round struct {
	key eventKey
	// automation, spec, event, and stored are what the round began with. The decision compares them with the present rows.
	automation *db.Automation
	spec       *leapmuxv1.AutomationSpec
	event      *leapmuxv1.AutomationEvent
	stored     db.AutomationEvent
	// askAgain is the line of a time whose condition failed. The round then handles the planned time of this line, and the
	// present moment of the event stays as it is. Nil for each other round.
	askAgain *db.AutomationRun
	// isRetry says that Retry began the round, and causedBy has the Automations whose runs led to that call.
	isRetry  bool
	causedBy stored.IDs

	ctx    context.Context
	cancel context.CancelFunc
	// waiters get the result of the round. after runs when the event has no round any more, under e.mu.
	waiters []chan<- error
	after   []func()
}

// StartAutomationLoop starts the one loop of the engine (see runLoop). The returned channel closes when it ended.
func (svc *Service) StartAutomationLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.automations.runLoop(ctx)
	}()
	return done
}

// runLoop starts the rounds of the due events, and looks at the runs whose deadline passed. Once a minute, it looks at
// each open run. It has one timer, for the earliest of these moments, and none while nothing is ahead.
func (e *AutomationEngine) runLoop(ctx context.Context) {
	var nextEvent, nextLook time.Time
	var timer <-chan time.Time
	stop := func() {}
	var armedNow, armedTarget time.Time
	clearTimer := func() {
		stop()
		timer = nil
		stop = func() {}
		armedNow, armedTarget = time.Time{}, time.Time{}
	}
	defer clearTimer()
	for readsEvents := true; ; {
		// Consume coalesced signals already buffered before this pass reads
		// state, so select does not wake for a notification this pass already observed.
		select {
		case <-e.deadlineMoved:
		default:
		}
		if readsEvents {
			select {
			case <-e.eventsMoved:
			default:
			}
		}
		e.handleDue()
		e.startDueWebhooks()
		if readsEvents {
			nextEvent = e.startDueRounds()
		}
		now := e.svc.Clock.Now()
		if wait := nextLook.Sub(now); wait <= 0 || wait > clockReadInterval { // The clock can go back.
			nextLook = time.Time{}
			if e.lookAtOpenRuns() {
				nextLook = now.Add(clockReadInterval)
			}
		}
		next, ahead := e.nextDeadline()
		for _, at := range []time.Time{nextEvent, nextLook} {
			if !at.IsZero() && (!ahead || at.Before(next)) {
				next, ahead = at, true
			}
		}
		if !ahead {
			clearTimer()
		} else {
			dur := min(max(next.Sub(now), 0), clockReadInterval)
			target := now.Add(dur)
			// Keep an already-armed timer when neither the clock nor the next
			// wakeup moved, so a coalesced signal cannot cancel and re-arm it
			// across a concurrent clock advance.
			if timer == nil || !armedNow.Equal(now) || !armedTarget.Equal(target) {
				clearTimer()
				t := e.svc.Clock.NewTimer(dur, automationTimerTag)
				timer, stop = t.C, func() { t.Stop(automationTimerTag) }
				armedNow, armedTarget = now, target
			}
		}
		readsEvents = true
		select {
		case <-ctx.Done():
			return
		case <-timer:
			clearTimer()
		case <-e.eventsMoved:
		case <-e.deadlineMoved:
			readsEvents = false
		}
	}
}

// lookAtOpenRuns looks at each run with an open program, and reports whether there is one. The time of a run counts from
// look to look, and every fault that lost a look or a note is repaired here. It does nothing before watchRuns.
func (e *AutomationEngine) lookAtOpenRuns() (open bool) {
	e.notes.mu.Lock()
	watches := e.notes.isOpen
	e.notes.mu.Unlock()
	if !watches {
		return false
	}
	runs, err := e.svc.Queries.ListOpenRuns(e.ctx)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Error("list the Automation runs with an open program failed", "error", err)
		}
		return true // The next minute tries again.
	}
	for i := range runs {
		e.look(runs[i].ID, false)
	}
	return len(runs) > 0
}

// startDueRounds starts a round for each due event that can have one now, and corrects the moment of an event when the
// clock or an absence made it wrong (see correctMoment). It returns when the loop must call it again without a sign, or
// the zero time when no event is ahead. Without a connection to the Hub, no event is handled at all.
func (e *AutomationEngine) startDueRounds() (next time.Time) {
	e.mu.Lock()
	next, held := e.startDueRoundsLocked()
	e.mu.Unlock()
	for automationID := range held {
		// When the user wrote to the run in the way, it blocks from this moment on (see runAlerts), and no commit says so.
		e.changed(automationID)
	}
	return next
}

// startDueRoundsLocked also returns the Automations with a due check that waits for a run in its folder.
func (e *AutomationEngine) startDueRoundsLocked() (next time.Time, held map[string]bool) {
	ownerID, ok := userid.OwnerFilter(e.svc.RegisteredBy())
	if !ok || !e.svc.hubConnected() {
		return time.Time{}, nil
	}
	now, hubURL := e.svc.Clock.Now(), e.svc.sshHubScopeURL()
	rows, err := e.svc.Queries.ListAutomationsOfOwner(e.ctx, db.ListAutomationsOfOwnerParams{OwnerUserID: ownerID, HubUrl: hubURL, Deleted: workspaceDeleted})
	var events []db.AutomationEvent
	if err == nil {
		events, err = e.svc.Queries.ListAutomationEventsOfOwner(e.ctx, db.ListAutomationEventsOfOwnerParams{OwnerUserID: ownerID, HubUrl: hubURL, Deleted: workspaceDeleted})
	}
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Error("read the events of the Automations failed", "error", err)
		}
		return now.Add(clockReadInterval), nil
	}
	type active struct {
		row  *db.Automation
		spec *leapmuxv1.AutomationSpec
	}
	actives := make(map[string]active, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.PauseReason != nil || row.WorkspaceState != workspaceReady {
			continue
		}
		spec, err := decodeAutomationSpec(*row)
		if err != nil {
			slog.Error("read an Automation failed", "error", err)
			continue
		}
		actives[row.ID] = active{row: row, spec: spec}
	}
	ahead := func(at time.Time) {
		// The clock can jump, so the loop reads it at least every minute while an event is ahead.
		if at = earlier(at, now.Add(clockReadInterval)); next.IsZero() || at.Before(next) {
			next = at
		}
	}
	for i := range events {
		stored := &events[i]
		key := eventKey{stored.AutomationID, stored.EventID}
		a, isActive := actives[key.automationID]
		event := eventOf(a.spec, key.eventID)
		if !isActive || event == nil || e.rounds[key] != nil {
			continue
		}
		if rest := e.faults[key].Add(clockReadInterval).Sub(now); 0 < rest && rest <= clockReadInterval {
			ahead(now.Add(rest))
			continue
		}
		due, err := e.isDue(stored, event, a.row, now)
		if err == nil && due {
			var reason *rpcStatusError
			if reason, err = e.noRound(e.ctx, a.row, a.spec, event); err == nil && reason == nil {
				e.beginRound(&round{key: key, automation: a.row, spec: a.spec, event: event, stored: *stored})
			}
			if reason == errFolderInUse {
				if held == nil {
					held = make(map[string]bool)
				}
				held[key.automationID] = true
			}
		}
		if err != nil {
			if e.ctx.Err() == nil {
				slog.Error("look at an event of an Automation failed", "automation_id", key.automationID, "event_id", key.eventID, "error", err)
			}
			e.faults[key] = now
			ahead(now.Add(clockReadInterval))
		} else if !due {
			ahead(stored.NextDueAt.Time)
		}
	}
	return next, held
}

// isDue corrects the moment of an event, stores a change, and reports whether the event is due now.
func (e *AutomationEngine) isDue(stored *db.AutomationEvent, event *leapmuxv1.AutomationEvent, automation *db.Automation, now time.Time) (bool, error) {
	changed, err := e.correctMoment(stored, event, automation.CreatedAt.Time, now)
	if err == nil && changed {
		err = storeEvent(e.ctx, e.svc.Queries, stored)
	}
	return !stored.NextDueAt.After(now), err
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// noRound says why no round of an event can start now, or returns nil. The event stays due. As soon as no reason is left,
// a check looks at once, and for a time the rule "On time or late" decides.
//
// A run of the Automation in the way holds back only a check: a time gets the line "Skipped" from its round.
func (e *AutomationEngine) noRound(ctx context.Context, automation *db.Automation, spec *leapmuxv1.AutomationSpec, event *leapmuxv1.AutomationEvent) (*rpcStatusError, error) {
	switch {
	case automation.WorkspaceState != workspaceReady:
		return errNoWorkspaceYet, nil
	case automation.PauseReason != nil:
		return errAutomationPaused, nil
	case !e.svc.hubConnected():
		return errAutomationsOffline, nil
	case event.GetCheck() == nil:
		return nil, nil
	}
	open, err := e.svc.Queries.ListOpenRunsOfAutomation(ctx, automation.ID)
	switch {
	case err != nil:
		return nil, fmt.Errorf("list the open runs of an Automation: %w", err)
	case runInTheWay(open, event.GetEventId(), false) != nil:
		return errRunOfCheckWorks, nil
	case runInTheWay(open, event.GetEventId(), runsShareFolder(spec.GetLaunch())) != nil:
		return errFolderInUse, nil
	}
	return nil, nil
}

// beginRound starts a round, and returns false when the Worker stops. The caller holds e.mu, and the event has no round.
func (e *AutomationEngine) beginRound(r *round) bool {
	r.ctx, r.cancel = context.WithCancel(e.ctx)
	e.rounds[r.key] = r
	if !e.start(func() { e.endRound(r, e.handleEvent(r)) }) {
		delete(e.rounds, r.key)
		r.cancel()
		return false
	}
	return true
}

// endRound gives the event free, begins what waits for it, and tells the waiters the result.
func (e *AutomationEngine) endRound(r *round, err error) {
	over := err != nil && (r.ctx.Err() != nil || errors.Is(err, errRoundOver))
	if over {
		err = errRoundOver
	}
	r.cancel()
	e.mu.Lock()
	delete(e.rounds, r.key)
	delete(e.faults, r.key)
	if err != nil && !over {
		e.faults[r.key] = e.svc.Clock.Now()
	}
	for _, begin := range r.after {
		begin()
	}
	e.mu.Unlock()
	if err != nil && !over {
		slog.Error("handle an event of an Automation failed", "automation_id", r.key.automationID, "event_id", r.key.eventID, "error", err)
	}
	for _, waiter := range r.waiters {
		waiter <- err
	}
	signal(e.eventsMoved)
}

// handleEvent is the work of a round. Its error is errRoundOver, or a fault of this machine.
func (e *AutomationEngine) handleEvent(r *round) error {
	found, err := e.findOut(r)
	if err != nil {
		return err
	}
	asks, err := e.decide(r, found, nil)
	if err != nil || !asks {
		return err
	}
	answer, err := e.askCondition(r.ctx, r.spec.GetOnlyIf(), r.spec.GetLaunch())
	if err != nil {
		return err
	}
	_, err = e.decide(r, found, answer)
	return err
}

// finding is what a round knows about its event before the engine decides.
type finding struct {
	// planned is the planned time of a time, and lateBy is how late it is, or 0 when it is on time.
	planned time.Time
	lateBy  time.Duration
	// look is what a check found.
	look *leapmuxv1.AutomationCommandOutcome
	// tidy is what a time event of a tidies_memory Automation found, read outside e.mu.
	tidy tidyTimeStatus
}

// findOut looks at the event. A time gets its answer to "late" here, so the minute that a condition can take makes no
// time late.
func (e *AutomationEngine) findOut(r *round) (finding, error) {
	if check := r.event.GetCheck(); check != nil {
		look, err := e.runCheck(r.ctx, check, r.spec.GetLaunch())
		return finding{look: look}, err
	}
	plan, err := planOf(r.event.GetTime())
	if err != nil {
		return finding{}, err
	}
	found := finding{planned: r.stored.PlannedAt.Time}
	if r.askAgain != nil {
		found.planned = r.askAgain.PlannedAt.Time
	}
	rangeEnd := plan.lastStart(found.planned)
	if r.askAgain == nil && r.stored.NextDueAt.After(rangeEnd) {
		rangeEnd = r.stored.NextDueAt.Time // A save made the delay smaller after the draw.
	}
	if late := e.svc.Clock.Since(rangeEnd); late > lateAfter {
		found.lateBy = late
	}
	if r.spec.GetTidiesMemory() {
		found.tidy = e.svc.tidyTimeCheck(r.ctx)
	}
	return found, nil
}

// runCheck runs a check as a round does, and stores nothing. The outcome has an answer, or a failure. The error says that
// ctx ended before the command did.
func (e *AutomationEngine) runCheck(ctx context.Context, check *leapmuxv1.AutomationCheck, launch *leapmuxv1.AgentLaunch) (*leapmuxv1.AutomationCommandOutcome, error) {
	return e.inCommandFolder(launch, func(dir string) (*leapmuxv1.AutomationCommandOutcome, error) { return e.commands.Run(ctx, check, dir) })
}

// askCondition is runCheck for a condition.
func (e *AutomationEngine) askCondition(ctx context.Context, condition *leapmuxv1.AutomationCondition, launch *leapmuxv1.AgentLaunch) (*leapmuxv1.AutomationCommandOutcome, error) {
	return e.inCommandFolder(launch, func(dir string) (*leapmuxv1.AutomationCommandOutcome, error) {
		return e.commands.Ask(ctx, condition, dir)
	})
}

// inCommandFolder runs a command in the folder of the launch, or in the home folder with Scratch. A path that is no path
// any more is a failure of the command, as a folder that does not exist.
func (e *AutomationEngine) inCommandFolder(launch *leapmuxv1.AgentLaunch, run func(dir string) (*leapmuxv1.AutomationCommandOutcome, error)) (*leapmuxv1.AutomationCommandOutcome, error) {
	dir, err := e.svc.commandFolder(launch)
	if err != nil {
		return &leapmuxv1.AutomationCommandOutcome{Failure: shellwrap.CleanOutput([]byte(err.Error()))}, nil
	}
	return run(dir)
}

func (svc *Service) commandFolder(launch *leapmuxv1.AgentLaunch) (string, error) {
	return svc.openGitWorkingDir(launch.GetWorkingDir(), nil, channel.Caller{})
}

// Retry handles an event now, and waits until its round ended. It is Resume of a paused event, and Try Again of a check
// and of the condition. An empty eventID means each event whose newest line is a failed condition.
//
//   - A check looks at once, and its next 3 runs count anew.
//   - A time asks the condition again for the planned time of its line, also when this time is old now.
//
// A run of this Automation cannot do that, as for RunNow. The error is an *rpcStatusError with a text for the caller, or a
// fault of this machine. When ctx ends, the round goes on.
func (e *AutomationEngine) Retry(ctx context.Context, caller channel.Caller, automationID, eventID string) error {
	_, spec, err := e.svc.automationOf(ctx, automationID)
	if err != nil {
		return err
	}
	causedBy, err := e.svc.causeOfCall(ctx, caller, automationID)
	if err != nil {
		return err
	}
	if eventID != "" && eventOf(spec, eventID) == nil {
		return errEventGone
	}
	var results []<-chan error
	for _, event := range spec.GetEvents() {
		if eventID != "" && event.GetEventId() != eventID {
			continue
		}
		stopped, err := newestLineOfEvent(ctx, e.svc.Queries, automationID, event.GetEventId())
		if err != nil {
			return err
		}
		if stopped != nil && stopped.Status != lineConditionFailed {
			stopped = nil
		}
		switch {
		case stopped == nil && eventID == "":
			continue
		case event.GetCheck() != nil:
			stopped = nil // It looks again.
		case stopped == nil:
			return errNothingToRetry
		}
		results = append(results, e.retryEvent(eventKey{automationID, event.GetEventId()}, stopped, causedBy))
	}
	var errs error
	for _, result := range results {
		select {
		case err := <-result:
			errs = errors.Join(errs, err)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errs
}

// retryEvent begins a round of an event as soon as it has no other one. askAgain is the line of a time, and nil for a
// check. A look that the engine began itself ends without an answer, because it started before the user asked. Several
// callers share one round.
func (e *AutomationEngine) retryEvent(key eventKey, askAgain *db.AutomationRun, causedBy stored.IDs) <-chan error {
	result := make(chan error, 1)
	joinOrBegin := func() {
		r := e.rounds[key]
		if r == nil {
			var err error
			if r, err = e.beginRetry(key, askAgain, causedBy); err != nil {
				result <- err
				return
			}
		}
		r.waiters = append(r.waiters, result)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if r := e.rounds[key]; r != nil && !r.isRetry {
		if askAgain == nil {
			r.cancel()
		}
		r.after = append(r.after, joinOrBegin)
	} else {
		joinOrBegin()
	}
	return result
}

// beginRetry stores that a check is due now, and begins the round. The caller holds e.mu, and the event has no round.
func (e *AutomationEngine) beginRetry(key eventKey, askAgain *db.AutomationRun, causedBy stored.IDs) (*round, error) {
	automation, spec, err := e.svc.automationOf(e.ctx, key.automationID)
	if err != nil {
		return nil, err
	}
	event := eventOf(spec, key.eventID)
	if event == nil {
		return nil, errEventGone
	}
	reason, err := e.noRound(e.ctx, automation, spec, event)
	if err != nil {
		return nil, err
	}
	if reason != nil {
		return nil, reason
	}
	r := &round{key: key, automation: automation, spec: spec, event: event, askAgain: askAgain, isRetry: true, causedBy: causedBy}
	err = e.svc.inTransaction(e.ctx, func(tx *sql.Tx) error {
		q := e.svc.Queries.WithTx(tx)
		if r.stored, err = q.GetAutomationEvent(e.ctx, db.GetAutomationEventParams{AutomationID: key.automationID, EventID: key.eventID}); err != nil || event.GetCheck() == nil {
			return err
		}
		newest, err := q.GetNewestSequence(e.ctx, key.automationID)
		if err != nil {
			return err
		}
		return resumeCheck(e.ctx, q, &r.stored, event.GetCheck(), newest, e.svc.Clock.Now())
	})
	if err != nil {
		return nil, fmt.Errorf("make an event due: %w", err)
	}
	if !e.beginRound(r) {
		return nil, errRoundOver
	}
	return r, nil
}

// automationChanged stops the rounds of an Automation, tells the app, and lets the loop start with the present state. The
// caller stored a save, a pause, a resume, or the start of a deletion before.
func (e *AutomationEngine) automationChanged(automationID string) {
	e.stopRounds(func(key eventKey) bool { return key.automationID == automationID })
	e.publish(automationID)
}

func (e *AutomationEngine) stopRounds(match func(eventKey) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, r := range e.rounds {
		if match(key) {
			r.cancel()
		}
	}
}

// NoteHubConnection tells the engine that the connection to the Hub came or went. Without one, no round goes on, because
// a run could open no tab.
func (svc *Service) NoteHubConnection(connected bool) {
	if !connected {
		svc.automations.stopRounds(func(eventKey) bool { return true })
		return
	}
	signal(svc.automations.eventsMoved)
	svc.NoteAutomationNudge(nil)
	svc.automations.cleanUpSoon()
	svc.TriggerAutomationWorkspaces()
}
