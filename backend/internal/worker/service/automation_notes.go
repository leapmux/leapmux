package service

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// agentNotes collects what happens to the agents until a goroutine of the engine reads it. A note only locks a mutex, so
// each callback of the Service can write one, also for each output of each agent. It is only a hint to look at a run now:
// the loop looks at each open run once a minute, so a note that gets lost costs a minute.
type agentNotes struct {
	mu sync.Mutex
	// isOpen: the engine looks at the runs. Before that, each note is dropped (see watchRuns).
	isOpen bool
	// reading: a goroutine reads the notes, and it takes each one that arrives meanwhile.
	reading bool
	// agents has each agent with a note. The value says that the agent worked, although a look can find it idle again.
	agents map[string]bool
	runs   map[string]struct{}
	// programEnds has the reason why the program of an agent is gone, when LeapMux did not end it. It is no note, because
	// a look can begin before a crash and then find the queue that the crash paused. The reason stands here before that
	// pause, and a look reads it after the queue, so the look always knows both.
	programEnds map[string]string
	// strangers has each agent that belongs to no run. So such an agent costs one query, and not one for each output. The
	// run of a tab exists before the tab, so only the replacement of a failover joins a run later (see joinsRun).
	strangers map[string]struct{}
	// joins counts the calls of joinsRun. A query that began before such a call can have an old answer.
	joins uint64
	// noted closes with the next note, when somebody waits for it.
	noted chan struct{}
}

func (n *agentNotes) open() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.isOpen = true
}

// next returns a channel that closes with the next note about any agent.
func (n *agentNotes) next() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.noted == nil {
		n.noted = make(chan struct{})
	}
	return n.noted
}

// write stores a note, and reports whether the caller must start the goroutine that reads the notes.
func (n *agentNotes) write(agentID, runID string, worked bool) (startReader bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.noted != nil {
		close(n.noted)
		n.noted = nil
	}
	if !n.isOpen {
		return false
	}
	switch {
	case runID != "":
		if n.runs == nil {
			n.runs = make(map[string]struct{})
		}
		n.runs[runID] = struct{}{}
	default:
		if _, stranger := n.strangers[agentID]; stranger {
			return false
		}
		if n.agents == nil {
			n.agents = make(map[string]bool)
		}
		n.agents[agentID] = n.agents[agentID] || worked
	}
	startReader = !n.reading
	n.reading = true
	return startReader
}

// take returns the notes, or false when no note is left. After false, the next note starts a new reader.
func (n *agentNotes) take() (agents map[string]bool, runs map[string]struct{}, ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	agents, runs = n.agents, n.runs
	n.agents, n.runs = nil, nil
	n.reading = len(agents)+len(runs) > 0
	return agents, runs, n.reading
}

// addStranger stores that an agent belongs to no run. joins is the count from before the query that found this.
func (n *agentNotes) addStranger(agentID string, joins uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.joins != joins {
		return
	}
	if n.strangers == nil {
		n.strangers = make(map[string]struct{})
	}
	n.strangers[agentID] = struct{}{}
}

func (n *agentNotes) joinCount() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.joins
}

// joinsRun says that an agent belongs to a run from now on, although its program started before. The caller stored it.
func (n *agentNotes) joinsRun(agentID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.joins++
	delete(n.strangers, agentID)
}

// setProgramEnd stores why the program of an agent is gone. An empty reason forgets it.
func (n *agentNotes) setProgramEnd(agentID, reason string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if reason == "" {
		delete(n.programEnds, agentID)
		return
	}
	if n.programEnds == nil {
		n.programEnds = make(map[string]string)
	}
	n.programEnds[agentID] = reason
}

func (n *agentNotes) programEnd(agentID string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.programEnds[agentID]
}

// note tells the engine that something about an agent or a subagent changed that can change the state of its run. It
// never blocks, and it does nothing for an agent without a run.
func (e *AutomationEngine) note(agentID string) { e.writeNote(agentID, "", false) }

// noteWork is note for an agent that works at this moment.
func (e *AutomationEngine) noteWork(agentID string) { e.writeNote(agentID, "", true) }

// programEndedText is why a run failed whose program ended by itself.
const programEndedText = "The program of the agent ended."

// noteProgramEnd tells the engine why the program of an agent is gone although LeapMux did not stop it. The caller pauses
// the queue of the agent only afterwards.
func (e *AutomationEngine) noteProgramEnd(agentID, reason string) {
	e.notes.setProgramEnd(agentID, reason)
	e.note(agentID)
}

// noteRun is note for a run whose row changed.
func (e *AutomationEngine) noteRun(runID string) { e.writeNote("", runID, false) }

// noteQueue is note for a queue that changed.
func (e *AutomationEngine) noteQueue(snapshot inputqueue.Snapshot) {
	if queueWorks(snapshot, snapshot.Paused) {
		e.noteWork(snapshot.AgentID)
		return
	}
	e.note(snapshot.AgentID)
}

// noteExit tells the engine that a program ended. LeapMux stopped it when exit.Stopped is true, and then a new start or
// the end of the run follows.
func (e *AutomationEngine) noteExit(exit agent.ProcessExit) {
	if exit.Stopped {
		e.note(exit.AgentID)
		return
	}
	reason := programEndedText
	if exit.Err != nil {
		reason = fmt.Sprintf("The program of the agent ended: %s.", exit.Err)
	}
	e.noteProgramEnd(exit.AgentID, reason)
}

// noteStart tells the engine that a program starts now, and the result tells it how the start ended. The old reason goes
// before the start and not after it, because the new program can end by itself before its start returns.
func (e *AutomationEngine) noteStart(agentID string) (ended func(err error)) {
	e.notes.setProgramEnd(agentID, "")
	return func(err error) {
		if err != nil && !isLaunchInterruptedError(err) {
			e.noteProgramEnd(agentID, err.Error())
			return
		}
		e.note(agentID)
	}
}

func (e *AutomationEngine) writeNote(agentID, runID string, worked bool) {
	if e.notes.write(agentID, runID, worked) {
		e.start(e.readNotes)
	}
}

// readNotes looks at the run of each agent with a note, until no note is left.
func (e *AutomationEngine) readNotes() {
	for {
		agents, noted, ok := e.notes.take()
		if !ok {
			return
		}
		runs := make(map[string]bool, len(agents)+len(noted))
		for runID := range noted {
			runs[runID] = false
		}
		for agentID, worked := range agents {
			runID, err := e.runOfNote(agentID)
			if err != nil {
				if e.ctx.Err() == nil {
					slog.Error("find the Automation run of an agent failed", "agent_id", agentID, "error", err)
				}
				continue
			}
			if runID != "" {
				runs[runID] = runs[runID] || worked
			}
		}
		for runID, worked := range runs {
			e.look(runID, worked)
		}
	}
}

// runOfNote returns the ID of the run of an agent or a subagent, or "".
func (e *AutomationEngine) runOfNote(agentID string) (string, error) {
	joins := e.notes.joinCount()
	rootID, err := e.svc.Queries.GetRootAgentID(e.ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	run, err := runOfTab(e.ctx, e.svc.Queries, rootID)
	if err != nil {
		return "", err
	}
	if run == nil {
		e.notes.addStranger(agentID, joins)
		return "", nil
	}
	return run.ID, nil
}

// noteUntrustedFolder stores the notice of a run whose program does not trust its folder and nobody was asked (see
// runTrust). The provider calls it on a goroutine of its own work, so it returns at once. A program can report the same
// folder again, and also after the end of the run.
func (e *AutomationEngine) noteUntrustedFolder(agentID string, provider leapmuxv1.AgentProvider, path string, configuration []string) {
	e.start(func() {
		if err := e.svc.storeUntrustedFolder(e.ctx, agentID, provider, path, configuration); err != nil && e.ctx.Err() == nil {
			slog.Error("store the notice of an Automation run failed", "agent_id", agentID, "error", err)
		}
	})
}
