package hermes

import (
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The gateway also compacts a session by itself, before a turn whose context is
// almost full and while the session is idle. It announces neither. The agent finds
// such a compaction in the stored transcript, where each one leaves a row.

const (
	// transcriptPage is the number of rows that the agent reads to find the row of
	// the last compaction. Hermes keeps a short tail behind that row.
	transcriptPage     = 100
	rowKindCompaction  = "compaction"
	transcriptNewest   = "latest"
	compactionReadWork = "compaction"
)

// compactionTrace is what the agent knows of the session's compactions. The event
// handler owns it.
type compactionTrace struct {
	// row is the stored row of the last compaction that the agent knows. It is
	// negative until the agent read a session that existed before.
	row int64
	// announced marks a compaction that a native event showed, whose row the agent
	// did not read yet.
	announced bool
	// turnStarts marks a turn whose model was not called yet.
	turnStarts bool
}

// noteCompaction records a compaction that a native event states.
func (a *Agent) noteCompaction() {
	a.out.compaction.announced = true
	a.work.Run(compactionReadWork, a.findCompaction)
}

// applyStep looks for a compaction that the gateway ran before the turn. Only a
// context that is at least half full can be the reason of one, so a short session
// costs no request.
func (a *Agent) applyStep() {
	if !a.out.compaction.turnStarts {
		return
	}
	a.out.compaction.turnStarts = false
	a.mu.Lock()
	full := a.usage.max > 0 && a.usage.used*2 >= a.usage.max
	a.mu.Unlock()
	if full {
		a.work.Run(compactionReadWork, a.findCompaction)
	}
}

// findCompaction reads the row of the last compaction, and shows the compaction
// that no event announced.
func (a *Agent) findCompaction() {
	last, ok := a.lastCompaction()
	if !ok {
		return
	}
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	a.applyCompactionRow(last)
}

// lastCompaction returns the row of the last compaction, and 0 without one.
func (a *Agent) lastCompaction() (last int64, ok bool) {
	var page struct {
		Rows []struct {
			Kind  string `json:"row_kind"`
			RowID int64  `json:"row_id"`
		} `json:"rows"`
	}
	if err := a.gateway.call(a.ctx, methodTranscript, map[string]any{
		"session_id": a.session(), "limit": transcriptPage, "order": transcriptNewest,
	}, &page); err != nil {
		slog.Debug("hermes did not give the rows of its session", "agent_id", a.agentID, "error", err)
		return 0, false
	}
	for _, row := range page.Rows {
		if row.Kind == rowKindCompaction {
			last = max(last, row.RowID)
		}
	}
	return last, true
}

// applyCompactionRow compares the last compaction with the known one. The caller
// holds dispatchMu.
func (a *Agent) applyCompactionRow(last int64) {
	trace := &a.out.compaction
	known, announced := trace.row, trace.announced
	if known >= 0 && last <= known {
		return
	}
	trace.row, trace.announced = last, false
	if known < 0 {
		// The gateway outlives the agent, and it compacts an idle session. Nobody can
		// say whether this one is older than the last input.
		if last > 0 {
			a.sink.NoteEarlierCompaction()
		}
		return
	}
	if announced || a.discard.Load() {
		return
	}
	a.closeGeneration(agent.MessageCompletionComplete)
	providerkit.PersistCompactionEnded(a.sink, providerkit.CompactionEndCompleted, "")
}

// endCompaction ends a compaction that Hermes did not report as finished.
func (a *Agent) endCompaction(completion agent.MessageCompletion) {
	a.out.compacting = false
	providerkit.EndCompaction(a.sink)
	var outcome providerkit.CompactionEndOutcome
	switch completion {
	case agent.MessageCompletionComplete, agent.MessageCompletionFinished:
		outcome = providerkit.CompactionEndCompleted
	case agent.MessageCompletionInterrupted:
		outcome = providerkit.CompactionEndAborted
	case agent.MessageCompletionError:
		outcome = providerkit.CompactionEndFailed
	}
	if !a.discard.Load() {
		providerkit.PersistCompactionEnded(a.sink, outcome, "")
	}
}

// compacted reports whether a native row states a compaction that Hermes stored.
func compacted(raw json.RawMessage) bool {
	return hermesProvider{}.Classify(raw) == agent.CompactionBoundaryNotification()
}
