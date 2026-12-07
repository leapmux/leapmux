package crdt_test

import (
	"context"
	"errors"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"google.golang.org/protobuf/proto"
)

// fakeJournal is an in-memory crdt.Journal used by the manager
// integration tests. It mirrors the production crdtJournal shape but
// keeps every row in memory, no transactions; the ATOMIC contract is
// trivially satisfied because the fake serializes through its own
// mutex.
type fakeJournal struct {
	publications map[string]*crdt.PublicationReceipt
	mu           sync.Mutex
	state        *leapmuxv1.UserCrdtState
	stateRaw     bool // true once Upsert has happened (compaction)

	// batches and transitions are parallel slices: one entry per committed
	// batch, paired the way the production journal's user_op_batches row +
	// transitions_payload column are. Append-only under f.mu.
	batches     []*leapmuxv1.OpBatch
	transitions []*leapmuxv1.BatchTransitions
	dedup       map[string]crdt.RecentBatchRecord // batch_id → row
	indexRows   map[string]crdt.TabIndexRow       // workspace_tab_owned[tab_id] → row

	commitErr  error // injectable CommitBatch failure
	compactErr error // injectable CompactBatch failure (see failCompaction)
	lookupErr  error // injectable LookupRecentBatchID failure
	// compactCalls counts every CompactBatch call, failed ones included.
	compactCalls int
	listErr      error // injectable ListBatchesAfter failure (resume tail read)
	// corruptTransitions holds batch ids whose transitions_payload should be
	// reported as corrupt. The scan STOPS at that row and returns
	// ErrResumeCorrupt alongside the CorruptRow -- the batch's ops are NOT
	// shipped -- mirroring production, where continuing past the row would ship
	// a delta missing the batch while later frames still advanced the client's
	// watermark past it.
	corruptTransitions map[string]bool
	// listHold, when non-nil, blocks ListBatchesAfter until the channel is
	// closed before returning. Used by concurrency tests to hold a resume's
	// tail scan mid-flight and assert other manager operations are not stalled
	// on subscribeExpandMu / m.projection during the scan.
	listHold    chan struct{}
	listReached chan struct{} // closed when ListBatchesAfter enters the hold
}

func newFakeJournal() *fakeJournal {
	return &fakeJournal{
		dedup:     map[string]crdt.RecentBatchRecord{},
		indexRows: map[string]crdt.TabIndexRow{},
	}
}

func (f *fakeJournal) LoadState(_ context.Context, _ string) (*leapmuxv1.UserCrdtState, []*leapmuxv1.OpBatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var state *leapmuxv1.UserCrdtState
	if f.state != nil {
		state = crdt.CloneState(f.state)
	}
	tail := append([]*leapmuxv1.OpBatch(nil), f.batches...)
	return state, tail, nil
}

// ListBatchesAfter mirrors crdtJournal.ListBatchesAfter against the in-memory
// batch slice: it returns batches (paired with their persisted transitions)
// whose FIRST op's canonical HLC is strictly after `cursor` (the same tuple
// ordering the SQL cursor uses), honoring the maxOps AND maxBytes budgets, the
// ErrDeltaTooLarge sentinel, and the stop-on-corrupt ErrResumeCorrupt contract,
// so resume tests exercise the same decision surface as production.
//
// maxBytes is measured as proto.Size(batch) + proto.Size(transitions), the
// fake's stand-in for len(batch_payload) + len(transitions_payload). Ignoring
// it (as this fake used to) made every byte-budget FALLBACK structurally
// unreachable from any manager-level test.
func (f *fakeJournal) ListBatchesAfter(_ context.Context, _ string, cursor, until *leapmuxv1.HLC, maxOps, maxBytes int) ([]crdt.ResumeBatch, []crdt.CorruptRow, error) {
	// Block BEFORE taking f.mu so a held scan does not self-deadlock against
	// the test's other fake-journal calls (the test closes listHold to release).
	// Signal entry so a test can deterministically wait for the scan to start.
	if f.listHold != nil {
		if f.listReached != nil {
			close(f.listReached)
		}
		<-f.listHold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		// Injection hook for the recoverable sentinels (ErrDeltaTooLarge,
		// ErrResumeCorrupt) and for hard errors.
		return nil, nil, f.listErr
	}
	out := []crdt.ResumeBatch{}
	var corrupt []crdt.CorruptRow
	ops := 0
	bytes := 0
	for i, b := range f.batches {
		if len(b.GetOps()) == 0 {
			// A zero-op batch never matches (no HLC to order by) and would
			// panic the index below; the prod journal iterates GetOps() so it
			// is safe, and the manager rejects zero-op batches before they
			// reach the journal, but a test seeding batches directly must not
			// crash here.
			continue
		}
		first := b.GetOps()[0].GetCanonicalHlc()
		if crdt.HLCCmp(first, cursor) <= 0 {
			continue
		}
		if until != nil && crdt.HLCCmp(first, until) > 0 {
			return out, corrupt, nil
		}
		if maxOps > 0 && ops+len(b.GetOps()) > maxOps {
			return out, corrupt, crdt.ErrDeltaTooLarge
		}
		var trans *leapmuxv1.BatchTransitions
		if i < len(f.transitions) {
			trans = f.transitions[i]
		}
		// Byte budget, checked BEFORE appending (as production does) so an
		// over-budget row is never included in the returned prefix.
		rowBytes := proto.Size(b) + proto.Size(trans)
		if maxBytes > 0 && bytes+rowBytes > maxBytes {
			return out, corrupt, crdt.ErrDeltaTooLarge
		}
		// STOP-ON-CORRUPT: a seeded corrupt-transitions batch aborts the scan
		// with ErrResumeCorrupt so the manager FALLBACKs, mirroring production.
		// Substituting empty transitions and continuing would silently drop the
		// batch's ops while later frames advanced the client past it.
		if f.corruptTransitions[b.GetBatchId()] {
			corrupt = append(corrupt, crdt.CorruptRow{
				BatchID: b.GetBatchId(),
				Field:   "transitions_payload",
				Cause:   errors.Join(crdt.ErrResumeCorrupt, errors.New("fake: seeded corrupt transitions")),
			})
			return out, corrupt, crdt.ErrResumeCorrupt
		}
		ops += len(b.GetOps())
		bytes += rowBytes
		out = append(out, crdt.ResumeBatch{Batch: b, Transitions: trans})
	}
	return out, corrupt, nil
}

// seedState installs a compacted state payload, as if a previous compaction had
// written it. LoadState ignores the userID it is handed (the fake holds exactly
// one tenant's rows), which is what lets a test hand a manager a payload naming
// somebody else.
func (f *fakeJournal) seedState(state *leapmuxv1.UserCrdtState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
	f.stateRaw = true
}

func (f *fakeJournal) CommitBatch(_ context.Context, c crdt.CommitBatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitErr != nil {
		return f.commitErr
	}
	if c.Publication != nil {
		f.recordPublication(c.UserID, *c.Publication)
	}
	f.batches = append(f.batches, c.Batch)
	f.transitions = append(f.transitions, c.Transitions)
	// The dedup TABLE row is the commit envelope's context plus the batch's own
	// fields; crdt.CommitBatch states the former once, so reassemble it here
	// the way the real journal adapter does when it writes the row.
	f.dedup[c.Dedup.BatchID] = crdt.RecentBatchRecord{
		UserID:                   c.UserID,
		BatchID:                  c.Dedup.BatchID,
		BodyHash:                 c.Dedup.BodyHash,
		PrincipalID:              c.PrincipalID,
		CanonicalFirstHLC:        c.Dedup.CanonicalFirstHLC,
		OpCount:                  c.Dedup.OpCount,
		Epoch:                    c.Epoch,
		ExpiresAt:                c.Dedup.ExpiresAt,
		ClosedArtifactPlacements: c.Dedup.ClosedArtifactPlacements,
	}
	for _, row := range c.IndexDiff.Upserts {
		f.indexRows[row.TabID] = row
	}
	for _, key := range c.IndexDiff.Deletes {
		delete(f.indexRows, key.TabID)
	}
	return nil
}

func (f *fakeJournal) LookupRecentBatchID(_ context.Context, _, batchID string) (*crdt.RecentBatchRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	row, ok := f.dedup[batchID]
	if !ok {
		return nil, crdt.ErrNotFound
	}
	clone := row
	return &clone, nil
}

func (f *fakeJournal) CompactBatch(_ context.Context, c crdt.CompactBatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compactCalls++
	if f.compactErr != nil {
		return f.compactErr
	}
	f.state = crdt.CloneState(c.State)
	f.stateRaw = true
	if c.DropThrough == nil {
		return nil
	}
	kept := f.batches[:0]
	keptTransitions := f.transitions[:0]
	for i, batch := range f.batches {
		// Drop the batch if its last canonical HLC is ≤ watermark. Guard
		// zero-op batches the way ListBatchesAfter does: a test seeding
		// batches directly must not crash here, and such a batch has no HLC
		// to order by (so it can never be strictly > the watermark anyway).
		ops := batch.GetOps()
		if len(ops) == 0 {
			continue
		}
		last := ops[len(ops)-1].GetCanonicalHlc()
		if crdt.HLCCmp(last, c.DropThrough) > 0 {
			kept = append(kept, batch)
			// Keep the parallel slices in lockstep by index: append the paired
			// transition when present, or a nil placeholder when the batch was
			// seeded without one, so post-compaction kept[k] always pairs with
			// keptTransitions[k] (ListBatchesAfter already tolerates a nil
			// Transitions via its own bounds guard).
			var trans *leapmuxv1.BatchTransitions
			if i < len(f.transitions) {
				trans = f.transitions[i]
			}
			keptTransitions = append(keptTransitions, trans)
		}
	}
	f.batches = kept
	f.transitions = keptTransitions
	return nil
}

func (f *fakeJournal) CleanupExpiredRecentBatchIDs(_ context.Context, userID string, before time.Time, oldestAcceptedEpoch int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	deleted := int64(0)
	for id, row := range f.dedup {
		if row.UserID == userID && row.ExpiresAt.Before(before) && row.Epoch < oldestAcceptedEpoch {
			delete(f.dedup, id)
			deleted++
		}
	}
	return deleted, nil
}

func (f *fakeJournal) putDedup(row crdt.RecentBatchRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dedup[row.BatchID] = row
}

// snapshotIndex returns the current index rows under lock: owned holds every
// row, and rendered the subset whose Rendered flag is set.
func (f *fakeJournal) snapshotIndex() (owned, rendered map[string]crdt.TabIndexRow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	owned = make(map[string]crdt.TabIndexRow, len(f.indexRows))
	rendered = make(map[string]crdt.TabIndexRow)
	for k, v := range f.indexRows {
		owned[k] = v
		if v.Rendered {
			rendered[k] = v
		}
	}
	return
}

// failCompaction makes every later CompactBatch fail with err and persist
// nothing; a nil err makes it succeed again.
func (f *fakeJournal) failCompaction(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compactErr = err
}

// compactionCalls returns how many times CompactBatch was called, failed calls
// included.
func (f *fakeJournal) compactionCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.compactCalls
}

// persistedState returns a clone of the state the last successful CompactBatch
// stored, or nil when none has.
func (f *fakeJournal) persistedState() *leapmuxv1.UserCrdtState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.stateRaw || f.state == nil {
		return nil
	}
	return crdt.CloneState(f.state)
}

// dedupCount returns the number of rows currently in the dedup table.
func (f *fakeJournal) dedupCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.dedup)
}

// batchCount returns the number of journaled batches.
func (f *fakeJournal) batchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.batches)
}

// errCommitFailed is the canonical commit-failure used by tests that
// inject a journal error.
var errCommitFailed = errors.New("test: commit failed")

// errLookupFailed is the canonical dedup-lookup failure used by tests that
// inject a transient LookupRecentBatchID error.
var errLookupFailed = errors.New("test: dedup lookup failed")

func (f *fakeJournal) recordPublication(userID string, r crdt.PublicationReceipt) {
	if f.publications == nil {
		f.publications = make(map[string]*crdt.PublicationReceipt)
	}
	copy := r
	copy.RequestHash = append([]byte(nil), r.RequestHash...)
	copy.Response = proto.CloneOf(r.Response)
	f.publications[userID+"/"+r.TabID] = &copy
}
func (f *fakeJournal) LookupTabPublication(ctx context.Context, userID, workerID, tabID string) (*crdt.PublicationReceipt, error) {
	receipt, err := f.LookupTabPublicationByTabID(ctx, userID, tabID)
	if err != nil {
		return nil, err
	}
	if receipt.WorkerID != workerID {
		return nil, crdt.ErrNotFound
	}
	return receipt, nil
}

func (f *fakeJournal) LookupTabPublicationByTabID(_ context.Context, userID, tabID string) (*crdt.PublicationReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.publications[userID+"/"+tabID]
	if r == nil {
		return nil, crdt.ErrNotFound
	}
	copy := *r
	copy.RequestHash = append([]byte(nil), r.RequestHash...)
	copy.Response = proto.CloneOf(r.Response)
	return &copy, nil
}

func (f *fakeJournal) LookupTabPublicationsByTabIDs(_ context.Context, userID string, tabIDs []string) (map[string]*crdt.PublicationReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]*crdt.PublicationReceipt, len(tabIDs))
	for _, tabID := range tabIDs {
		r := f.publications[userID+"/"+tabID]
		if r == nil {
			continue
		}
		copy := *r
		copy.RequestHash = append([]byte(nil), r.RequestHash...)
		copy.Response = proto.CloneOf(r.Response)
		out[tabID] = &copy
	}
	return out, nil
}
func (f *fakeJournal) CommitRejectedTabPublication(_ context.Context, userID string, r crdt.PublicationReceipt) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitErr != nil {
		return f.commitErr
	}
	f.recordPublication(userID, r)
	return nil
}

func (f *fakeJournal) LookupHostedTabState(_ context.Context, _, workerID, tabID string) (*leapmuxv1.WorkerTabState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.indexRows[tabID]
	if !ok || row.WorkerID != workerID {
		return nil, crdt.ErrNotFound
	}
	return &leapmuxv1.WorkerTabState{Tab: &leapmuxv1.TabIdent{TabType: row.TabType, TabId: tabID}, ArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE}, nil
}
func (*fakeJournal) ConfirmArtifactViewerClose(context.Context, string, string, string) error {
	return crdt.ErrArtifactViewerDenied
}

func (f *fakeJournal) LookupOwnedTabIdentity(_ context.Context, _, tabID string) (crdt.TabRef, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.indexRows[tabID]
	if !ok {
		return crdt.TabRef{}, "", crdt.ErrNotFound
	}
	return crdt.TabRef{TabID: row.TabID, TabType: row.TabType}, row.WorkerID, nil
}

func (f *fakeJournal) LookupOwnedTabIdentities(_ context.Context, _ string, tabIDs []string) (map[string]crdt.OwnedTabIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]crdt.OwnedTabIdentity, len(tabIDs))
	for _, tabID := range tabIDs {
		row, ok := f.indexRows[tabID]
		if !ok {
			continue
		}
		out[tabID] = crdt.OwnedTabIdentity{
			Tab:      crdt.TabRef{TabID: row.TabID, TabType: row.TabType},
			WorkerID: row.WorkerID,
		}
	}
	return out, nil
}
