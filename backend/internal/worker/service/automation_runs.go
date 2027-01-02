package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// The texts of a refusal because of an Automation run. A person reads them.
const (
	msgRunEndedForAgent = "This run has ended. Only the user can continue it."
	msgRunEndedForUser  = "This run has ended. Send a message to continue it."
	msgRunIsDeleted     = "LeapMux deletes this old run now. Open a new tab to go on."
)

// errRunMayNotStart refuses the start of a program that mayStartProgram does not allow. It is no failed start:
// the agent keeps its saved session, its input, and the state of its creation, and the program starts when the
// user continues the run. Each caller that handles a closed or an archived tab handles this error also (see
// isLaunchInterruptedError and interruptionOf).
var errRunMayNotStart = errors.New("the run of this tab does not allow a start of its program now")

// runStops holds the runs whose programs stop now. The end of a run is stored before its programs stop, so the
// user can continue the run while an old program still ends, and a new program must wait until the old one is
// gone. Only the memory has this set, because no old program exists after a restart of the Worker.
type runStops struct {
	mu   sync.Mutex
	runs map[string]*runStop
}

type runStop struct {
	count int
	done  chan struct{}
}

func (s *runStops) begin(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := s.runs[runID]
	if stop == nil {
		stop = &runStop{done: make(chan struct{})}
		if s.runs == nil {
			s.runs = make(map[string]*runStop)
		}
		s.runs[runID] = stop
	}
	stop.count++
}

func (s *runStops) end(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := s.runs[runID]
	if stop.count--; stop.count == 0 {
		delete(s.runs, runID)
		close(stop.done)
	}
}

func (s *runStops) isRunning(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[runID] != nil
}

// running returns the runs whose programs stop now.
func (s *runStops) running() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.runs))
}

// wait returns when no stop of the run is left, or with the error of ctx.
func (s *runStops) wait(ctx context.Context, runID string) error {
	for {
		s.mu.Lock()
		stop := s.runs[runID]
		s.mu.Unlock()
		if stop == nil {
			return nil
		}
		select {
		case <-stop.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// beginRunStop says that the programs of a run stop now. The engine calls it as the last step of the transaction
// that stores the end of the run, so an input of the user that finds the end finds the stop also.
//
// The engine calls the result once, after the last program is gone and after its last EndAgentWork. When the
// user continued the run meanwhile, this releases its queues, so the messages reach a new program.
func (svc *Service) beginRunStop(runID string) (end func()) {
	svc.automations.stops.begin(runID)
	return sync.OnceFunc(func() {
		svc.automations.stops.end(runID)
		svc.finishContinuation(runID)
		svc.automations.cleanUpSoon()
	})
}

// runClaims holds the runs that the cleanup deletes now. An input of the user reads the claim in its write
// transaction and is refused.
//
// The cleanup claims a run first. Then it reads the run in a write transaction, and it gives the claim back
// when the user wrote to the run. So one of the two always sees the other. Only the memory has the claims:
// after a restart of the Worker, the cleanup chooses its runs again.
type runClaims struct {
	mu   sync.Mutex
	runs map[string]struct{}
}

func (c *runClaims) claim(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs == nil {
		c.runs = make(map[string]struct{})
	}
	c.runs[runID] = struct{}{}
}

func (c *runClaims) release(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.runs, runID)
}

func (c *runClaims) isClaimed(runID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, claimed := c.runs[runID]
	return claimed
}

// runOfTab returns the run that owns a tab, or nil. A run owns its main terminal or agent tab, and each agent and
// each terminal that this agent opened, directly or through other agents. A subagent has no opener of its own,
// so a caller asks for its root agent.
func runOfTab(ctx context.Context, q *db.Queries, tabID string) (*db.AutomationRun, error) {
	run, err := q.GetRunOfTab(ctx, tabID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find the Automation run of a tab: %w", err)
	}
	return &run, nil
}

// replaceOwnAgent gives a run another own agent: the one of a reopened tab, or the one of a failover. The caller also
// replaces the former agent as the opener of what it opened.
func replaceOwnAgent(ctx context.Context, q *db.Queries, run *db.AutomationRun, agent channel.CallingAgent) error {
	formerID := run.AgentID
	// The ID in a folder stays, because a file in the worktree has it also (see markWorktree).
	if i := stored.FolderOfTab(run.Folders, formerID); i >= 0 {
		run.Folders[i].IsOwn = true
	}
	if err := q.ReplaceOwnAgentOfRun(ctx, db.ReplaceOwnAgentOfRunParams{ID: run.ID, AgentID: agent.ID, Folders: run.Folders}); err != nil {
		return fmt.Errorf("give a run another agent: %w", err)
	}
	// The former agent stays a part of the run: a page of the browser and a message that it sent still refer to it.
	if err := q.SetOpenersOfAgent(ctx, db.SetOpenersOfAgentParams{ID: formerID, OpenedByAgents: channel.CallingAgents{agent}}); err != nil {
		return fmt.Errorf("keep the former agent in its run: %w", err)
	}
	return nil
}

// mayStartProgram reports whether the program of a tab may start. The tab is an agent or a terminal. It says no
// for a tab of an Automation run whose programs are closed, or close now. An ended run with an open program is
// not such a run: an agent that wakes up may open a helper.
//
// It also says no while old programs of the run still stop, although the user continued the run meanwhile. The stop would
// end the new program also. The end of the stop starts what waits (see finishContinuation).
func (svc *Service) mayStartProgram(ctx context.Context, tabID string) (bool, error) {
	run, err := runOfTab(ctx, svc.Queries, tabID)
	return err == nil && svc.runAllowsStart(run), err
}

func (svc *Service) runAllowsStart(run *db.AutomationRun) bool {
	return run == nil || !run.ReleasedAt.Valid && !svc.automations.stops.isRunning(run.ID)
}

// checkProgramStart is mayStartProgram for a function that starts a program: the error is errRunMayNotStart, or
// a fault of the database, which starts nothing either. The fault leaves the input and the session for a later
// try.
func (svc *Service) checkProgramStart(ctx context.Context, tabID string) error {
	may, err := svc.mayStartProgram(ctx, tabID)
	if err != nil {
		return fmt.Errorf("%w: %w", errAgentProcessStartBlocked, notReadyStoreFault(err))
	}
	if !may {
		return errRunMayNotStart
	}
	return nil
}

// refuseProgramStart returns the refusal of a call that would start a program of the tab, or nil when the run of
// the tab allows the start.
func (svc *Service) refuseProgramStart(ctx context.Context, caller channel.Caller, tabID string) error {
	run, err := runOfTab(ctx, svc.Queries, tabID)
	if err != nil {
		return err
	}
	if run != nil && run.TerminalID != "" {
		// Replacing the command would attribute the second shell's exit to this run.
		return &rpcStatusError{code: codes.FailedPrecondition, message: "This terminal belongs to an Automation. Use Run Now to start another run."}
	}
	if !svc.runAllowsStart(run) {
		return refusalOfEndedRun(caller)
	}
	return nil
}

func refusalOfEndedRun(caller channel.Caller) *rpcStatusError {
	text := msgRunEndedForUser
	if len(caller.Agents) > 0 {
		text = msgRunEndedForAgent
	}
	return &rpcStatusError{code: codes.FailedPrecondition, message: text}
}

// refuseTabOfEndedRun refuses to store a new tab for a run whose programs are closed. The transaction of the tab asks it.
// So the end of a run finds each tab, or the tab does not come into being.
func refuseTabOfEndedRun(ctx context.Context, q *db.Queries, caller channel.Caller, tabID string) error {
	run, err := runOfTab(ctx, q, tabID)
	if err != nil {
		return err
	}
	if run != nil && run.ReleasedAt.Valid {
		return refusalOfEndedRun(caller)
	}
	return nil
}

// refuseOpenerOfEndedRun refuses to open a terminal for an agent of a run whose programs are closed. The new terminal
// would belong to that run, so its program would never start, and nothing would tell the caller so. The transaction of a
// tab asks the same (see refuseTabOfEndedRun), but a Quake terminal has no such transaction.
func (svc *Service) refuseOpenerOfEndedRun(ctx context.Context, caller channel.Caller) error {
	for _, opener := range caller.Agents {
		if err := svc.refuseProgramStart(ctx, caller, opener.ID); err != nil {
			return err
		}
	}
	return nil
}

// releaseQueuesOfRun ends the pause RUN_ENDED of every agent of a run that works again, and the queues start. It
// does nothing for a queue without this pause, for a run whose programs are closed, and for one whose programs
// stop now. The engine also calls it when a look at a run with an open program finds this pause (see
// runState.heldByEnd). This repairs a stop of the Worker between the continuation of a run and the release of its last
// queue.
func (svc *Service) releaseQueuesOfRun(ctx context.Context, runID string) error {
	if svc.automations.stops.isRunning(runID) {
		return nil // The end of the stop releases the queues.
	}
	owner := leapmuxv1.AgentInputQueuePauseOwner_AGENT_INPUT_QUEUE_PAUSE_OWNER_RUN_ENDED
	held, err := svc.Queries.ListHeldAgentsOfRun(ctx, db.ListHeldAgentsOfRunParams{RunID: runID, RunEnded: &owner})
	if err != nil {
		return fmt.Errorf("list the held queues of a run: %w", err)
	}
	var errs error
	for _, agentID := range held {
		_, err := svc.InputQueue.ContinueEndedRun(ctx, agentID, func(tx *sql.Tx) (bool, error) {
			run, err := svc.Queries.WithTx(tx).GetAutomationRun(ctx, runID)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return err == nil && !run.ReleasedAt.Valid, err
		})
		if err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			errs = errors.Join(errs, fmt.Errorf("continue the queue of agent %s: %w", agentID, err))
		}
	}
	return errs
}
