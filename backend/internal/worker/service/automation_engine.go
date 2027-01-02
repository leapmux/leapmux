package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/localzone"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/drain"
)

const (
	// settleTime is how long nothing must happen before a finished, a failed, or an interrupted turn ends its run, and
	// how long a question must stay open before the run stands in the alerts.
	settleTime = contracts.AutomationSettleSeconds * time.Second
	// limitStepMax is the most time that one look at the clock adds to a run, so the sleep of the machine counts for
	// nothing.
	limitStepMax = contracts.AutomationLimitStepMaxSeconds * time.Second
	// clockReadInterval is how often the engine reads the clock at least while the time of a run counts, or while an
	// event is ahead. A timer stands still during the sleep of the machine. It is shorter than limitStepMax, so no work
	// is lost.
	clockReadInterval = time.Minute
	// closesAfterWork is how long the programs of a finished run stay open after its work ended. An agent can have an alarm
	// of its own that LeapMux does not see, and the alarm wakes it up only in an open program.
	closesAfterWork = 10 * time.Minute
)

// AutomationEngine starts the runs of the Automations, it decides the state of each run that has an open program, and it
// ends the runs.
//
// The rows of automation_events and of automation_runs are the truth. The memory of the engine only has what no row
// holds: the rounds that run now, since when a state lasts, and how much time a run used. It starts empty with each
// start of the Worker (see decideAfterRestart).
//
// The Service tells the engine that something happened to an agent (note, noteWork, noteProgramEnd), and the engine then
// looks at the run of this agent. Everything that needs a moment comes from its one loop (see runLoop): the events, the
// deadlines of the runs, and a look at each open run once a minute. So nothing else tries again after a fault.
type AutomationEngine struct {
	svc *Service
	// commands runs the checks and the conditions.
	commands commandRunner
	// random gives a number from 0 up to n, without n, for the random delay of a time.
	random func(n int64) int64
	// machineZone gives the name of the time zone of this machine, for a time that states none.
	machineZone func() (string, error)

	// stops and claims have locks of their own that nobody holds for long. An input of the user reads them inside the
	// transaction of its queue.
	stops    runStops
	claims   runClaims
	notes    agentNotes
	keeps    keepCloses
	tidyRuns tidyRuns

	// mu makes each decision about a run and the transaction that stores it one step. Nobody holds it during a call to
	// the Hub, Git, a shell, or a stop of a program.
	mu sync.Mutex
	// watches has the memory of the engine about each run with an open program, by the ID of the run.
	watches map[string]*runWatch
	// tasksAtStop has the agents with a task in the background that the stop of the last Worker interrupted.
	tasksAtStop []string
	// rounds has the round of each event that has one now. See round.
	rounds map[eventKey]*round
	// faults has when the round of an event failed because of this machine, such as a full disk. The next round waits a
	// minute.
	faults map[eventKey]time.Time
	// openings has each run whose tab the engine opens now. Its channel closes when the opening is over. See openRun.
	openings map[string]chan struct{}
	webhooks webhookInbox

	// fetches lets the runs that start together share one fetch of their base.
	fetches singleflight.Group
	// deletions lets the user and each pass over the workspaces share one deletion of an Automation. See
	// Service.startDeletion.
	deletions singleflight.Group

	// sent has what the open apps know about each Automation, and repositories has the repository of each folder.
	sent         sentLevels
	repositories folderRepositories

	// cleanupDue gets a value when the cleanup of old runs must not wait for its next hour. See cleanUpSoon.
	cleanupDue chan struct{}

	// deadlineMoved gets a value when nextDeadline can have another answer, and eventsMoved gets one when startDueRounds
	// can.
	deadlineMoved, eventsMoved chan struct{}
	// changed hears of each Automation whose level can be another one now, and runsChanged of each one whose list of runs
	// is. They get the ID, and they run without a lock. Only publish and publishRuns call them.
	changed, runsChanged func(automationID string)

	// ctx ends with the shutdown of the Worker. work counts the goroutines of the engine.
	ctx    context.Context
	cancel context.CancelFunc
	work   drain.Gate
}

func newAutomationEngine(svc *Service, commands commandRunner, random func(n int64) int64) *AutomationEngine {
	ctx, cancel := context.WithCancel(context.Background())
	return &AutomationEngine{
		svc: svc, commands: commands, random: random, machineZone: localzone.Name,
		watches: make(map[string]*runWatch), rounds: make(map[eventKey]*round), faults: make(map[eventKey]time.Time),
		openings:      make(map[string]chan struct{}),
		deadlineMoved: make(chan struct{}, 1), eventsMoved: make(chan struct{}, 1), cleanupDue: make(chan struct{}, 1),
		changed: svc.publishAutomation, runsChanged: svc.publishAutomationRuns, ctx: ctx, cancel: cancel,
	}
}

// publish tells the app that an Automation changed, and lets the loop look at the events again: a check can wait for the
// end of a run. The caller does not hold e.mu.
func (e *AutomationEngine) publish(automationID string) {
	e.changed(automationID)
	signal(e.eventsMoved)
}

// publishRuns is publish after a change that the list of the runs shows. An open list reads its runs again then, so a look
// that wrote no line calls only publish.
func (e *AutomationEngine) publishRuns(automationID string) {
	e.runsChanged(automationID)
	e.publish(automationID)
}

// signal puts a value into a channel with one place. A value that waits there already says the same.
func signal(sign chan struct{}) {
	select {
	case sign <- struct{}{}:
	default:
	}
}

// runWatch is what the engine remembers about a run with an open program.
type runWatch struct {
	// limit is the time limit of the Automation at the start of this watch.
	limit time.Duration
	// used is the time that counted until readAt.
	used   time.Duration
	readAt time.Time
	// state is the answer of the last look, and since is the look that found it first.
	state runState
	since time.Time
	// alerted says that the run stands in the alerts because it waits for the user.
	alerted bool
	// finishing says that a goroutine collects the result of the run now.
	finishing bool
	// next is when the state settles or the programs of the run close, or the zero time.
	next time.Time
}

// count adds the time since the last look. The time stands still while the run waits for an answer.
func (w *runWatch) count(now time.Time) {
	if !w.readAt.IsZero() && w.state.kind != runAsks {
		w.used += min(max(now.Sub(w.readAt), 0), limitStepMax)
	}
	w.readAt = now
}

// see stores the answer of a look. worked says that the run did something since the last look, so the state starts anew
// although it is the same one.
func (w *runWatch) see(state runState, worked bool, now time.Time) {
	if w.state.kind == 0 || worked || !state.sameAs(w.state) {
		w.since = now
	}
	w.state = state
}

// isSettled reports whether the present state holds long enough to count.
func (w *runWatch) isSettled(now time.Time) bool { return now.Sub(w.since) >= settleTime }

// isOver reports whether nothing of the run works or waits, for long enough.
func (w *runWatch) isOver(now time.Time) bool {
	return w.state.kind == runIsOver && (!w.state.settles || w.isSettled(now))
}

// closesAt returns when the programs of a run with a time limit close: at this limit, and after the end of its work also
// after closesAfterWork. The first of the two counts.
func (w *runWatch) closesAt(ended bool) time.Time {
	limit := w.readAt.Add(w.limit - w.used)
	if ended {
		return earlier(w.since.Add(closesAfterWork), limit)
	}
	return limit
}

// plan sets the next deadline. limited says that the time limit counts for this run, and ended that its work is over.
func (w *runWatch) plan(now time.Time, limited, ended bool) {
	w.next = time.Time{}
	at := func(deadline time.Time) {
		if w.next.IsZero() || deadline.Before(w.next) {
			w.next = deadline
		}
	}
	if settled := w.since.Add(settleTime); (w.state.kind == runAsks || w.state.settles) && settled.After(now) {
		at(settled)
	}
	if closes := w.closesAt(ended); limited && closes.After(now) && w.state.kind != runAsks {
		at(closes)
	}
}

// decodeAutomationSpec returns the spec of a stored Automation.
func decodeAutomationSpec(row db.Automation) (*leapmuxv1.AutomationSpec, error) {
	spec := &leapmuxv1.AutomationSpec{}
	if err := proto.Unmarshal(row.Spec, spec); err != nil {
		return nil, fmt.Errorf("decode the Automation %s: %w", row.ID, err)
	}
	return spec, nil
}

// watchRuns lets the engine look at the runs from now on, and it looks at each one with an open program. A run that did
// nothing yet goes on with its start. The Worker calls it after decideAfterRestart, each time that its Hub confirmed the
// tabs, and before it starts an agent again: a look can start a queue.
//
// The first call can come before the Worker knows its owner. Then every run counts as one of another owner, and none goes
// on. The Hub confirms the tabs again once the owner is there.
func (e *AutomationEngine) watchRuns(ctx context.Context) error {
	e.notes.open()
	runs, err := e.svc.Queries.ListOpenRuns(ctx)
	if err != nil {
		return fmt.Errorf("list the Automation runs with an open program: %w", err)
	}
	for i := range runs {
		if runs[i].TidiesMemory && (runs[i].Status == runStarting || runs[i].Status == runWorking) {
			e.tidyRuns.register(runs[i].ID, runs[i].AgentID)
		}
		if runs[i].Status == runStarting {
			e.mu.Lock()
			e.startOpening(runs[i].ID)
			e.mu.Unlock()
		}
		e.look(runs[i].ID, false)
	}
	return nil
}

// stop ends the work of the engine for the shutdown of the Worker. The next start decides about each run (see
// decideAfterRestart). The caller waits with drained before it closes the database.
func (e *AutomationEngine) stop() { e.work.Close(e.cancel) }

func (e *AutomationEngine) drained(limit time.Duration) bool {
	return e.work.Drain(limit, "a command, a start, or the end of an Automation run did not finish before the Worker stops")
}

// start runs work in a goroutine that the shutdown waits for. It returns false once the shutdown began.
func (e *AutomationEngine) start(work func()) bool {
	done, ok := e.work.Begin(nil)
	if ok {
		go func() {
			defer done()
			work()
		}()
	}
	return ok
}

// nextDeadline returns the moment at which the loop must call handleDue, or false when no run needs one. A receive
// from deadlineMoved says that the answer can be another one now.
func (e *AutomationEngine) nextDeadline() (time.Time, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := e.webhookDeadline()
	for _, w := range e.watches {
		if !w.next.IsZero() && (next.IsZero() || w.next.Before(next)) {
			next = w.next
		}
	}
	return next, !next.IsZero()
}

// handleDue looks at each run whose deadline passed: its state settled, or it reached its time limit. The look sets the
// next deadline.
func (e *AutomationEngine) handleDue() {
	e.mu.Lock()
	now := e.svc.Clock.Now()
	var due []string
	for runID, w := range e.watches {
		if !w.next.IsZero() && !w.next.After(now) {
			due = append(due, runID)
			w.next = time.Time{}
		}
	}
	e.mu.Unlock()
	for _, runID := range due {
		e.look(runID, false)
	}
}

// look reads the state of a run, and stores what changed. It is the one place that decides about a run in progress, so
// every note and every deadline comes here. worked says that an agent of the run worked since the last look, although this
// look can find it idle again.
func (e *AutomationEngine) look(runID string, worked bool) {
	e.mu.Lock()
	then, err := e.lookLocked(e.ctx, runID, worked)
	e.mu.Unlock()
	if err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) && e.ctx.Err() == nil {
		slog.Error("look at an Automation run failed", "run_id", runID, "error", err)
	}
	for _, step := range then {
		step()
	}
	signal(e.deadlineMoved)
}

// forget ends the memory about a run whose programs are closed. Its old reason must not end the run when the user
// continues it.
func (e *AutomationEngine) forget(runID, agentID string) {
	delete(e.watches, runID)
	e.notes.setProgramEnd(agentID, "")
}

// lookLocked returns what must follow without the lock.
func (e *AutomationEngine) lookLocked(ctx context.Context, runID string, worked bool) (then []func(), err error) {
	now := e.svc.Clock.Now()
	run, err := e.svc.Queries.GetAutomationRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && run.ReleasedAt.Valid {
		e.forget(runID, run.AgentID)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	w, err := e.watch(ctx, &run)
	if err != nil {
		return nil, err
	}
	w.count(now)
	// While the engine opens the tab, nothing about the agent is certain. The end of the opening looks again.
	state := runState{kind: runStays}
	if _, opens := e.openings[runID]; !opens {
		if state, err = e.svc.readRunState(ctx, &run); err != nil {
			return nil, err
		}
	}
	if state.heldByEnd {
		// While the old programs still stop, this does nothing, and the end of the stop releases the queues.
		then = append(then, func() {
			if err := e.svc.releaseQueuesOfRun(ctx, runID); err != nil {
				slog.Warn("release the queues of a run that works failed", "run_id", runID, "error", err)
			}
		})
	}
	ends := func(end runEnd) ([]func(), error) {
		steps, err := e.endLocked(ctx, &run, end)
		if errors.Is(err, errRunWorksAgain) {
			err = nil // The note about this input comes after it, so the next look decides with it.
		}
		return append(then, steps...), err
	}
	waited := w.state.waitsForUser()
	w.see(state, worked, now)
	limited := !run.UserInputAt.Valid
	ended := run.EndedAt.Valid && !worked && !state.bringsBack()
	w.plan(now, limited, ended)
	closes := limited && !w.closesAt(ended).After(now)

	if ended {
		if w.isOver(now) && state.noProgram || closes {
			return ends(runEnd{})
		}
		return then, nil
	}
	started, err := e.storeWork(ctx, &run)
	if err != nil {
		return then, err
	}
	alerted, err := e.updateWaitAlert(ctx, &run, w, now)
	if err != nil {
		return then, err
	}
	if started || alerted || waited != state.waitsForUser() {
		then = append(then, func() { e.publishRuns(run.AutomationID) })
	}
	switch {
	case w.isOver(now) && state.status == runFinished && run.AgentID != "":
		if !w.finishing {
			w.finishing = e.start(func() { e.finish(runID, w) })
		}
		return then, nil
	case w.isOver(now):
		return ends(endOf(state))
	case closes:
		return ends(endAtLimit(w.limit))
	}
	return then, nil
}

// storeWork stores that a run works, and reports whether it did not work before. A run starts until its agent takes an
// input or its terminal starts. An ended run that comes here works again, with the same row, and it loses its end.
func (e *AutomationEngine) storeWork(ctx context.Context, run *db.AutomationRun) (started bool, err error) {
	if run.Status == runWorking {
		return false, nil
	}
	if run.Status == runStarting && run.TerminalID != "" {
		if !e.svc.Terminals.HasTerminal(run.TerminalID) {
			return false, nil
		}
	} else if run.Status == runStarting {
		if _, err := e.svc.Queries.GetLastAcceptedInput(ctx, run.AgentID); errors.Is(err, sql.ErrNoRows) {
			return false, nil
		} else if err != nil {
			return false, fmt.Errorf("look for the first input of the run: %w", err)
		}
	}
	if _, err := e.svc.Queries.SetAutomationRunWorking(ctx, db.SetAutomationRunWorkingParams{ID: run.ID, Working: runWorking}); err != nil {
		return false, fmt.Errorf("store that the run works: %w", err)
	}
	run.Status, run.EndedAt = runWorking, sqltime.SQLiteNullTime{}
	return true, nil
}

// updateWaitAlert puts a run into the alerts once its question is open long enough, and takes it out after the answer. It
// reports whether the alerts changed.
func (e *AutomationEngine) updateWaitAlert(ctx context.Context, run *db.AutomationRun, w *runWatch, now time.Time) (changed bool, err error) {
	alerted := w.state.kind == runAsks && w.isSettled(now)
	if alerted == w.alerted {
		return false, nil
	}
	if !alerted {
		if err := deleteRunSnooze(ctx, e.svc.Queries, run); err != nil {
			return false, err
		}
	}
	w.alerted = alerted
	return true, nil
}

// watch returns the memory about a run with an open program. The time of a run counts from the first look on.
func (e *AutomationEngine) watch(ctx context.Context, run *db.AutomationRun) (*runWatch, error) {
	if w := e.watches[run.ID]; w != nil {
		return w, nil
	}
	row, err := e.svc.Queries.GetAutomation(ctx, run.AutomationID)
	if err != nil {
		return nil, fmt.Errorf("read the Automation of the run: %w", err)
	}
	spec, err := decodeAutomationSpec(row)
	if err != nil {
		return nil, err
	}
	w := &runWatch{limit: time.Duration(spec.GetRunLimitMs()) * time.Millisecond}
	e.watches[run.ID] = w
	return w, nil
}
