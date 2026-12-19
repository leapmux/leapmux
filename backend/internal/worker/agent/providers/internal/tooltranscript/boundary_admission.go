package tooltranscript

import (
	"slices"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// boundaryAdmission holds the rows that one boundary owes its final pass, from the time
// that the output queue admits the boundary until the queue runs it to its end.
//
// A boundary is a turn end, FinalizePending, or a retirement. It reads the pending rows
// when the queue runs it. The queue can admit a boundary while another write of the
// queue is still in flight, as when an enrichment observer ends the turn during a slow
// sink write. An interim write can then settle a row of the turn and remove it from the
// pending rows before the queue runs the boundary. Without the admission, the final pass
// of the boundary would never read that row, while a boundary that runs at once reads it.
// The admission keeps each row that was pending when the queue admitted the boundary,
// and gives back each one that an interim write settled since.
type boundaryAdmission struct {
	// receipt identifies the turn end that owns the admission. It is nil for another
	// boundary, which holds its admission itself.
	receipt *agent.TranscriptWriteReceipt
	// epochs holds the epoch of each row that was pending at the admission, by span ID.
	epochs map[string]uint64
	// settled holds each of those rows that an interim write settled since the admission.
	settled map[string]pendingToolRow
}

// admitBoundaryLocked records the pending rows for a boundary that the output queue
// admits now. The caller holds mu.
func (s *Transcript) admitBoundaryLocked(receipt *agent.TranscriptWriteReceipt) *boundaryAdmission {
	admission := &boundaryAdmission{receipt: receipt, epochs: make(map[string]uint64, len(s.pending))}
	for id, row := range s.pending {
		admission.epochs[id] = row.epoch
	}
	s.admissions = append(s.admissions, admission)
	return admission
}

// admitBoundary records the pending rows for a boundary that holds its admission itself.
func (s *Transcript) admitBoundary() *boundaryAdmission {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admitBoundaryLocked(nil)
}

// admitTurnEnd records the pending rows for the turn end that receipt identifies. A turn
// end that the queue already admitted keeps its first admission.
func (s *Transcript) admitTurnEnd(receipt *agent.TranscriptWriteReceipt) *boundaryAdmission {
	s.mu.Lock()
	defer s.mu.Unlock()
	if admission := s.turnEndAdmissionLocked(receipt); admission != nil {
		return admission
	}
	return s.admitBoundaryLocked(receipt)
}

// turnEndAdmission returns the admission of the turn end that receipt identifies, or nil
// for a turn end that the queue admitted with no admission, such as a write of a captured
// batch.
func (s *Transcript) turnEndAdmission(receipt *agent.TranscriptWriteReceipt) *boundaryAdmission {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnEndAdmissionLocked(receipt)
}

func (s *Transcript) turnEndAdmissionLocked(receipt *agent.TranscriptWriteReceipt) *boundaryAdmission {
	if receipt == nil {
		return nil
	}
	for _, admission := range s.admissions {
		if admission.receipt == receipt {
			return admission
		}
	}
	return nil
}

// keepSettledRowLocked gives a row that a write settled to each admitted boundary that
// owes the row its final pass. The caller holds mu.
func (s *Transcript) keepSettledRowLocked(id string, row pendingToolRow) {
	for _, admission := range s.admissions {
		if epoch, owed := admission.epochs[id]; owed && epoch == row.epoch {
			if admission.settled == nil {
				admission.settled = make(map[string]pendingToolRow)
			}
			admission.settled[id] = row
		}
	}
}

// restoreSettledRowsLocked returns the rows that a write settled since the admission to
// the pending rows, so the final pass of the boundary reads them. A row stays settled
// when a newer row of its span is pending, or when a newer source replaced the
// generation of the row. The caller holds mu.
func (s *Transcript) restoreSettledRowsLocked(admission *boundaryAdmission) {
	if admission == nil {
		return
	}
	for id, row := range admission.settled {
		if _, pending := s.pending[id]; pending || s.sourceState == nil || row.sourceGeneration != s.sourceState.toolSourceGeneration {
			continue
		}
		s.pending[id] = row
	}
	admission.settled = nil
}

// settleBoundaryRowsLocked clears the rows that a completed boundary read from every
// admission. Their final pass ran, so no later boundary owes them another. The caller
// holds mu.
func (s *Transcript) settleBoundaryRowsLocked(boundary toolBoundary) {
	for id, row := range boundary.pending {
		for _, admission := range s.admissions {
			if epoch, owed := admission.epochs[id]; owed && epoch == row.epoch {
				delete(admission.epochs, id)
				delete(admission.settled, id)
			}
		}
	}
}

// releaseBoundary forgets an admission after the queue ran its boundary to the end, or
// when the boundary will never run.
func (s *Transcript) releaseBoundary(admission *boundaryAdmission) {
	if admission == nil {
		return
	}
	s.mu.Lock()
	s.admissions = slices.DeleteFunc(s.admissions, func(current *boundaryAdmission) bool { return current == admission })
	s.mu.Unlock()
}
