package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/protobuf/proto"
)

// errBlankTenant is returned by every journal method whose crdt-side
// `userID string` will not mint. This adapter is the boundary at which the
// store's typed owner params are minted: crdt keeps its actor ids string-keyed
// (see internal/audit/typing.go), so the conversion happens here, once per
// call, and refuses rather than writing a row whose owner no ownership
// predicate could ever bind.
//
// Nothing reaches it today. crdt.Registry.Get refuses a blank tenancy key, so a
// Manager's userID is non-empty by construction, and Manager.requireOwnState
// refuses a state payload naming any other tenant, so the payload-derived id
// CompactBatch mints agrees with it. That is precisely why this is an error
// rather than a silent no-op: reaching it means one of those invariants broke,
// and a silent skip would hide that.
var errBlankTenant = errors.New("crdt journal: blank user id; refusing to write a row no ownership predicate could reach")

// crdtJournal adapts store.Store to the crdt.Journal contract. It owns
// the per-batch transaction boundary so the manager's commit step lands
// AppendBatch + InsertRecentBatchID + ApplyDiff atomically.
type crdtJournal struct {
	now   func() time.Time
	store store.Store
}

// NewCRDTJournal returns a Journal backed by the supplied store using the real clock.
func NewCRDTJournal(st store.Store) crdt.Journal {
	return NewCRDTJournalWithClock(st, quartz.NewReal())
}

// NewCRDTJournalWithClock returns a Journal backed by the supplied store and clock.
func NewCRDTJournalWithClock(st store.Store, clock quartz.Clock) crdt.Journal {
	now := time.Now
	if clock != nil {
		now = func() time.Time { return clock.Now() }
	}
	return &crdtJournal{store: st, now: now}
}

// mintTenant binds a journal method's untyped tenancy key into the owner every
// store call beneath it takes, refusing a blank one with errBlankTenant.
//
// The refusal is the substance here, not the conversion. A blank key is not a
// benign "no tenant": it unwraps to "" and MATCHES every blank-owner row, so
// each entry point has to reject it before the first query rather than let the
// store answer (see userid.OwnerFilter). Naming that rule once keeps the five
// call sites from drifting on which error they raise, though it cannot make
// them remember to call it -- a new journal method still has to, which is why
// the audit in internal/audit, not this helper, is what enforces the guard.
//
// Callers differ only in how many zero values they pair with the error, so this
// returns the error rather than an ok bool.
func mintTenant(userID string) (userid.UserID, error) {
	owner, ok := userid.New(userID)
	if !ok {
		return userid.UserID{}, errBlankTenant
	}
	return owner, nil
}

func (j *crdtJournal) LoadState(ctx context.Context, userID string) (*leapmuxv1.UserCrdtState, []*leapmuxv1.OpBatch, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, nil, err
	}
	row, err := j.store.UserState().Get(ctx, owner)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, nil, fmt.Errorf("get user_state: %w", err)
	}
	var state *leapmuxv1.UserCrdtState
	if err == nil && row != nil {
		state = &leapmuxv1.UserCrdtState{}
		if uerr := proto.Unmarshal(row.StatePayload, state); uerr != nil {
			return nil, nil, fmt.Errorf("unmarshal state_payload: %w", uerr)
		}
	}
	var watermark *leapmuxv1.HLC
	if state != nil {
		watermark = state.GetCompactionWatermark()
	}
	// The boot policy (no budgets, no transitions, corrupt = fatal) is named by
	// scanForBoot rather than spelled as trailing booleans here; see its doc and
	// journalScan for why each half is what it is.
	tail, err := j.scanForBoot(ctx, owner, watermark)
	if err != nil {
		return nil, nil, err
	}
	batches := make([]*leapmuxv1.OpBatch, len(tail))
	for i, rb := range tail {
		batches[i] = rb.Batch
	}
	return state, batches, nil
}

// ListBatchesAfter is the resume entry point: it mints the tenant and delegates
// to the shared paged scan with the caller's maxOps/maxBytes budgets and the
// optional register-time until high-water. maxOps or maxBytes <= 0 means that
// ceiling is disabled; until nil means unbounded (LoadState). Each ResumeBatch
// pairs the batch with its persisted transitions so buildResumeDelta can
// replay them. A corrupt row stops the scan and returns crdt.ErrResumeCorrupt
// plus the CorruptRow list for logging; the caller FALLBACKs to a full snapshot
// (see scan's `recoverable` contract).
func (j *crdtJournal) ListBatchesAfter(ctx context.Context, userID string, after, until *leapmuxv1.HLC, maxOps, maxBytes int) ([]crdt.ResumeBatch, []crdt.CorruptRow, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, nil, err
	}
	return j.scanForResume(ctx, owner, after, until, maxOps, maxBytes)
}

// wrapCorruptRow wraps a per-row decode failure (batch_payload or
// transitions_payload) in the sentinel that matches THIS scan's verdict:
// crdt.ErrResumeCorrupt when the caller can fall back to a full snapshot,
// crdt.ErrBootJournalCorrupt when it cannot.
//
// The sentinel is the verdict, so it has to follow `recoverable` rather than
// being fixed at the wrap site. buildResumeDelta resolves ErrResumeCorrupt via
// errors.Is to route a corrupt row to FALLBACK instead of failing the
// connection, so the `%w` verb is load-bearing: `%v` / `%s` would make
// errors.Is return false and fail the connect outright. Handing that same
// sentinel to the boot path labelled a FATAL error as recoverable — see
// crdt.ErrBootJournalCorrupt.
//
// Centralized so both decode sites share one wrap form and the errors.Is
// contract has one home (and one test).
func wrapCorruptRow(recoverable bool, what, batchID string, cause error) error {
	sentinel := crdt.ErrBootJournalCorrupt
	if recoverable {
		sentinel = crdt.ErrResumeCorrupt
	}
	return fmt.Errorf("%w: %s %s: %v", sentinel, what, batchID, cause)
}

// journalScan names one paged scan's parameters.
//
// A struct rather than eight positionals because the last two were BOOLEANS OF
// THE SAME TYPE encoding two unrelated policies -- `j.listBatchesAfter(ctx,
// owner, watermark, nil, 0, 0, false, false)` said nothing at the call site
// about which corruption policy it had picked, and transposing them silently
// swapped "fatal at boot" for "recoverable at resume". The same reasoning
// already produced crdt.resumeRequest one layer up.
type journalScan struct {
	owner userid.UserID
	// cursor is the exclusive lower bound; nil scans from the beginning.
	cursor *leapmuxv1.HLC
	// until is the register-time high-water bound; nil is unbounded.
	until *leapmuxv1.HLC
	// maxOps / maxBytes cap the scan. <= 0 disables that ceiling.
	maxOps, maxBytes int
	// mode names WHICH scan this is, and both per-policy answers derive from it.
	//
	// It replaces a `decodeTransitions bool` + `recoverable bool` pair whose
	// product had four states and only two legal ones. That pair was introduced
	// to stop two same-typed booleans being transposed positionally -- but a
	// struct only stops the transposition at the CALL SITE; it still let an
	// illegal combination be constructed, and one already was: a test built
	// `{decodeTransitions: true}` (leaving recoverable false), and the
	// transitions arms of `scan` return crdt.ErrResumeCorrupt ignoring
	// `recoverable` entirely -- so that fourth state's behaviour contradicted the
	// field's own documentation. One enum makes both illegal pairings
	// unrepresentable instead of merely unconstructed.
	mode scanMode
}

// scanMode is which of the two journal scans is running. Both answers a scan
// needs -- whether to decode transitions, and what a corrupt row means -- are
// properties OF the scan, so they are derived here rather than passed
// independently.
type scanMode int

const (
	// scanBoot rebuilds state by replaying ops (Bootstrap). No budgets, no
	// transitions, and a corrupt row is fatal: there is no snapshot to fall back
	// to, because the snapshot is what this scan is building.
	scanBoot scanMode = iota
	// scanResume reads a post-cursor tail for a delta-resume. Budgets apply,
	// transitions are decoded (only resume consumes them), and a corrupt row
	// degrades that one catch-up to a full snapshot rather than aborting the
	// reconnect.
	scanResume
)

// decodesTransitions reports whether this scan unmarshals transitions_payload.
// Only the resume path consumes transitions, so boot skips the work.
func (m scanMode) decodesTransitions() bool { return m == scanResume }

// corruptRecoverable reports what a per-row decode failure MEANS to the caller.
// BOTH modes stop the scan at the bad row -- nothing is skipped and nothing is
// quarantined; they differ only in what the caller can do next.
func (m scanMode) corruptRecoverable() bool { return m == scanResume }

// scanForBoot reads the whole post-watermark tail for Bootstrap: no budgets, no
// transitions, and a corrupt row is FATAL because Bootstrap rebuilds state by
// replaying these ops and has nothing to fall back to.
func (j *crdtJournal) scanForBoot(ctx context.Context, owner userid.UserID, watermark *leapmuxv1.HLC) ([]crdt.ResumeBatch, error) {
	tail, _, err := j.scan(ctx, journalScan{owner: owner, cursor: watermark, mode: scanBoot})
	return tail, err
}

// scanForResume reads the post-cursor tail for a delta-resume: budgets apply,
// transitions are decoded (only resume consumes them), and a corrupt row
// degrades one batch's catch-up rather than aborting the reconnect.
func (j *crdtJournal) scanForResume(ctx context.Context, owner userid.UserID, after, until *leapmuxv1.HLC, maxOps, maxBytes int) ([]crdt.ResumeBatch, []crdt.CorruptRow, error) {
	return j.scan(ctx, journalScan{
		owner: owner, cursor: after, until: until,
		maxOps: maxOps, maxBytes: maxBytes,
		mode: scanResume,
	})
}

// logCorruptBootRow reports a boot-fatal journal row at ERROR with everything
// an operator needs to act, because nothing in the system can clear it on its
// own.
//
// The row is above compaction_physical_ms, so the retention sweep's join
// excludes it by construction, and DeleteThrough needs a manager this user
// cannot bootstrap. Without this line the only symptom is an HTTP 500 on
// /ws/userevents and a failing SubmitOps, repeating forever with no indication
// of which row or which user.
func (p journalScan) logCorruptBootRow(batchID, field string, cause error) {
	slog.Error("crdt boot journal row is corrupt; this user cannot bootstrap until the row is removed",
		"user_id", p.owner.String(),
		"batch_id", batchID,
		"field", field,
		"err", cause,
		"remedy", "delete the named user_op_batches row after capturing it for diagnosis")
}

// scan pages through the journal forward by HLC tuple, starting strictly after
// `p.cursor`. p.until, when non-nil, stops the scan once a row's first-op HLC is
// > until (register-time high-water). p.maxOps / p.maxBytes <= 0 disables that
// budget; otherwise the scan aborts with ErrDeltaTooLarge as soon as the
// accumulated op count OR payload bytes would exceed it.
// scanBoot skips the Unmarshal of transitions_payload entirely.
//
// p.mode.corruptRecoverable() governs what a per-row decode failure means to the caller.
// Either way the scan STOPS at the bad row -- a delta that silently omits a
// committed batch is the one outcome neither caller can tolerate, because the
// frames after it would still advance the client's watermark past the hole and
// no later resume would ever re-request it.
//
//   - scanResume: return the rows read so far, the CorruptRow
//     list (for logging), and crdt.ErrResumeCorrupt. buildResumeDelta treats
//     that exactly like ErrDeltaTooLarge and FALLBACKs to a full snapshot,
//     which is always complete.
//   - scanBoot: fatal. Bootstrap replays ops to rebuild state,
//     so there is no snapshot to fall back to.
//
// This applies to a corrupt transitions_payload too, NOT just batch_payload:
// empty transitions make visibilityFor see {Pre:"", Post:""} for every op, so
// filterVisibleOps drops the entire batch and emitCatchUpFrames emits nothing
// for it -- indistinguishable, on the wire, from the batch never having existed.
func (j *crdtJournal) scan(ctx context.Context, p journalScan) ([]crdt.ResumeBatch, []crdt.CorruptRow, error) {
	owner, cursor, until := p.owner, p.cursor, p.until
	maxOps, maxBytes := p.maxOps, p.maxBytes
	decodeTransitions, recoverable := p.mode.decodesTransitions(), p.mode.corruptRecoverable()
	out := []crdt.ResumeBatch{}
	var corrupt []crdt.CorruptRow
	ops := 0
	bytes := 0
	cur := cursor
	for {
		rows, err := j.store.UserOpBatches().ListAfter(ctx, store.ListUserOpBatchesAfterParams{
			UserID:          owner,
			AfterPhysicalMs: cur.GetPhysical(),
			AfterLogical:    cur.GetLogical(),
			Limit:           store.CRDTBatchPageLimit,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("list user_op_batches after watermark: %w", err)
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			// The journal stores no client id: every canonical HLC carries
			// crdt.CanonicalClockID (CommitBatch refuses any other).
			rowHLC := &leapmuxv1.HLC{
				Physical: r.PhysicalMs,
				Logical:  r.Logical,
				ClientId: crdt.CanonicalClockID,
			}
			// Register-time high-water: batches with first-op HLC > until were
			// committed after the subscriber registered and are delivered via
			// live broadcast — do not also ship them in the delta.
			if until != nil && crdt.HLCCmp(rowHLC, until) > 0 {
				return out, corrupt, nil
			}
			rowBytes := len(r.BatchPayload) + len(r.TransitionsPayload)
			if maxBytes > 0 && bytes+rowBytes > maxBytes {
				return out, corrupt, crdt.ErrDeltaTooLarge
			}
			batch := &leapmuxv1.OpBatch{}
			if uerr := proto.Unmarshal(r.BatchPayload, batch); uerr != nil {
				corruptCause := wrapCorruptRow(p.mode.corruptRecoverable(), "unmarshal user_op_batch", r.BatchID, uerr)
				if !recoverable {
					// Boot path: fatal — Bootstrap replays ops, so skipping a
					// batch would rebuild a diverged state and there is no
					// snapshot to fall back to. See logCorruptBootRow for why
					// this is unrecoverable WITHOUT operator action.
					p.logCorruptBootRow(r.BatchID, "batch_payload", corruptCause)
					return nil, nil, corruptCause
				}
				// Resume path: STOP and signal FALLBACK. Continuing past the row
				// would ship a delta missing this batch entirely while later
				// batches still advance the client's max_hlc past it — the
				// client would persist a watermark above ops it never received
				// and never re-request them.
				corrupt = append(corrupt, crdt.CorruptRow{
					BatchID: r.BatchID,
					Field:   "batch_payload",
					Cause:   corruptCause,
				})
				return out, corrupt, crdt.ErrResumeCorrupt
			}
			// Decoding cleanly is not a completeness witness. A batch_payload
			// truncated at a repeated-`ops` element boundary -- including to
			// zero bytes -- unmarshals WITHOUT error into a short OpBatch, and
			// nothing downstream can tell that from a batch that legitimately
			// carried fewer ops: filterVisibleOps just emits the survivors, and
			// the BatchEnd still advances the client past the whole row, which
			// ListAfter's strictly-greater cursor then guarantees is never
			// re-sent. op_count is the independent witness that closes it --
			// written from len(ops) at commit and DB-constrained > 0 -- and this
			// is the batch_payload half of the same gate MissingTransitionOp
			// applies to transitions_payload below.
			//
			// TWO PER-COLUMN WITNESSES, NOT ONE ROW DIGEST -- a deliberate
			// choice, so it does not get re-litigated. A commit-time hash over
			// the marshalled bytes would cover every payload column at once and
			// also catch count-PRESERVING corruption, which neither witness
			// does. It was weighed and declined: it costs a column across
			// sqlite/postgres/mysql plus sqlc and the shared store suite, and
			// per-row hashing on the very resume read path #267 exists to speed
			// up -- to catch bit-rot inside a decoded field, which is what the
			// database's own page checksums are for. It also would NOT replace
			// MissingTransitionOp, since a commit-time incompleteness hashes
			// clean. Revisit only if real corruption is ever observed that these
			// two miss.
			nOps := len(batch.GetOps())
			if r.OpCount != int64(nOps) {
				corruptCause := wrapCorruptRow(p.mode.corruptRecoverable(), "incomplete batch_payload", r.BatchID,
					fmt.Errorf("op_count=%d but batch_payload decoded %d ops", r.OpCount, nOps))
				if !recoverable {
					// Boot path: fatal, for the same reason a failed unmarshal
					// is. Bootstrap replays these ops into the authoritative
					// state and the next maybeCompact persists the result, so a
					// short batch would bake the divergence in permanently.
					//
					// And fatal here is PERMANENT, not transient: this row sits
					// strictly ABOVE compaction_physical_ms, which is exactly
					// what the retention sweep refuses to delete below, and the
					// only other delete needs a bootstrapped manager -- which is
					// what cannot start. So every reconnect and every SubmitOps
					// for this user fails identically until an operator removes
					// the row. Nothing here can self-heal it (skipping would be
					// the silent divergence the gate exists to catch), so the
					// least this owes is a log that names the row and says so.
					p.logCorruptBootRow(r.BatchID, "batch_payload", corruptCause)
					return nil, nil, corruptCause
				}
				corrupt = append(corrupt, crdt.CorruptRow{
					BatchID: r.BatchID,
					Field:   "batch_payload",
					Cause:   corruptCause,
				})
				return out, corrupt, crdt.ErrResumeCorrupt
			}
			// Budget against the decoded op count, not the stored OpCount
			// column: the two are now known equal, and keeping the budget on
			// what was actually decoded keeps it honest if this gate ever moves.
			if maxOps > 0 && ops+nOps > maxOps {
				return out, corrupt, crdt.ErrDeltaTooLarge
			}
			transitions := &leapmuxv1.BatchTransitions{}
			if decodeTransitions {
				if uerr := proto.Unmarshal(r.TransitionsPayload, transitions); uerr != nil {
					// STOP and signal FALLBACK, same as a corrupt batch_payload.
					// Substituting empty transitions here is NOT the safe
					// degradation it looks like: visibilityFor would read
					// {Pre:"", Post:""} for every op, IsAllowed("") is false on
					// both sides, so filterVisibleOps returns nil and NO frame
					// (batch, materialized, or removed) is emitted for this
					// batch — the client cannot tell that from "this batch never
					// happened", yet its watermark still advances past it.
					corrupt = append(corrupt, crdt.CorruptRow{
						BatchID: r.BatchID,
						Field:   "transitions_payload",
						Cause:   wrapCorruptRow(p.mode.corruptRecoverable(), "unmarshal transitions_payload", r.BatchID, uerr),
					})
					return out, corrupt, crdt.ErrResumeCorrupt
				}
				// Decoding cleanly is not enough. A payload truncated at an
				// entry boundary -- or to zero bytes -- unmarshals without error
				// into a SHORT entry list, and the ops whose entries are missing
				// then hit exactly the invisible-on-both-sides path described
				// above. Only comparing the entries against the batch's own ops
				// distinguishes "this batch legitimately moved nothing" from
				// "this row lost the entries that said what it moved", so the
				// completeness check is what actually closes the hole the
				// unmarshal guard only half-covers.
				if ref, missing := crdt.MissingTransitionOp(batch, transitions); missing {
					corrupt = append(corrupt, crdt.CorruptRow{
						BatchID: r.BatchID,
						Field:   "transitions_payload",
						Cause: wrapCorruptRow(p.mode.corruptRecoverable(), "incomplete transitions_payload", r.BatchID,
							fmt.Errorf("no transition entry for %v", ref)),
					})
					return out, corrupt, crdt.ErrResumeCorrupt
				}
			}
			ops += nOps
			bytes += rowBytes
			out = append(out, crdt.ResumeBatch{Batch: batch, Transitions: transitions})
		}
		if len(rows) < store.CRDTBatchPageLimit {
			break
		}
		// The next page starts after the last row's own sort key,
		// (physical_ms, logical), which makes the keyset exact: no row is
		// skipped and none is returned twice.
		last := rows[len(rows)-1]
		cur = &leapmuxv1.HLC{
			Physical: last.PhysicalMs,
			Logical:  last.Logical,
			ClientId: crdt.CanonicalClockID,
		}
	}
	return out, corrupt, nil
}

func (j *crdtJournal) CommitBatch(ctx context.Context, c crdt.CommitBatch) error {
	// One mint for the committing tenant, minted here rather than per journal
	// row: every row a batch writes -- the journal row, the dedup row and the
	// tab-index rows -- belongs to this one transaction's user, which
	// crdt.CommitBatch states exactly once.
	owner, err := mintTenant(c.UserID)
	if err != nil {
		return err
	}
	// Serialize BEFORE opening the transaction. Neither payload depends on
	// anything the transaction reads, and the transitions blob can be sizeable
	// (it carries a full record snapshot per visibility-crossing entity), so
	// marshalling inside the closure held the write transaction — and whatever
	// locks and connection it owns — open across CPU work for no reason.
	payload, err := proto.Marshal(c.Batch)
	if err != nil {
		return fmt.Errorf("marshal batch %s: %w", c.Batch.GetBatchId(), err)
	}
	// A nil proto (a caller with no transitions) marshals to the empty
	// BatchTransitions, so the NOT NULL column always has a valid value.
	transitions := c.Transitions
	if transitions == nil {
		transitions = &leapmuxv1.BatchTransitions{}
	}
	transitionsPayload, err := proto.Marshal(transitions)
	if err != nil {
		return fmt.Errorf("marshal transitions %s: %w", c.Batch.GetBatchId(), err)
	}
	layoutPayloads, err := marshalLayoutFacts(c.LayoutFacts)
	if err != nil {
		return err
	}
	var lifecyclePayload []byte
	if c.LayoutLifecycle != nil {
		lifecyclePayload, err = proto.Marshal(c.LayoutLifecycle.Fact)
		if err != nil {
			return fmt.Errorf("encode the workspace lifecycle event: %w", err)
		}
	}
	// The journal stores no client id and rebuilds every canonical HLC with
	// crdt.CanonicalClockID, so an op stamped by any other clock would change
	// identity on the next read. Every op, not only the first: a dedup hit
	// rebuilds each committed op's HLC with one client id.
	ops := c.Batch.GetOps()
	if len(ops) == 0 {
		// The first op anchors the row's key, and op_count is CHECKed > 0.
		return fmt.Errorf("commit batch %s: the batch has no ops", c.Batch.GetBatchId())
	}
	for i, op := range ops {
		if id := op.GetCanonicalHlc().GetClientId(); id != crdt.CanonicalClockID {
			return fmt.Errorf("commit batch %s: op %d has canonical client id %q, want %q",
				c.Batch.GetBatchId(), i, id, crdt.CanonicalClockID)
		}
	}
	viewers, err := j.prepareArtifactViewerWrites(ctx, owner, c)
	if err != nil {
		return err
	}
	var closePlacementsPayload []byte
	if len(c.Dedup.ClosedArtifactPlacements) > 0 {
		closePlacementsPayload, err = proto.Marshal(&leapmuxv1.BatchCommitted{
			ClosedArtifactPlacements: c.Dedup.ClosedArtifactPlacements,
		})
		if err != nil {
			return fmt.Errorf("encode closed artifact placements: %w", err)
		}
	}
	return j.store.RunInTransaction(ctx, func(tx store.Store) error {
		if err := j.acceptPinEdit(ctx, tx, owner, ops[0]); err != nil {
			return err
		}
		if err := viewers.apply(ctx, tx, owner); err != nil {
			return err
		}
		opCount := int64(len(ops))
		first := ops[0].GetCanonicalHlc()
		if err := tx.UserOpBatches().Insert(ctx, store.InsertUserOpBatchParams{
			UserID:             owner,
			PhysicalMs:         first.GetPhysical(),
			Logical:            first.GetLogical(),
			BatchID:            c.Batch.GetBatchId(),
			BatchPayload:       payload,
			TransitionsPayload: transitionsPayload,
			OpCount:            opCount,
		}); err != nil {
			return fmt.Errorf("insert user_op_batch %s: %w", c.Batch.GetBatchId(), err)
		}
		// The dedup row's tenant, principal and epoch come off the commit
		// envelope, not off the entry: it is the same transaction's row.
		d := c.Dedup
		dCanon := d.CanonicalFirstHLC
		if err := tx.UserRecentBatchIDs().Insert(ctx, store.InsertUserRecentBatchIDParams{
			UserID:                   owner,
			BatchID:                  d.BatchID,
			BodyHash:                 d.BodyHash,
			PrincipalID:              c.PrincipalID,
			CanonicalPhysicalMs:      dCanon.GetPhysical(),
			CanonicalLogical:         dCanon.GetLogical(),
			OpCount:                  d.OpCount,
			Epoch:                    c.Epoch,
			ExpiresAt:                d.ExpiresAt,
			ClosedArtifactPlacements: closePlacementsPayload,
		}); err != nil {
			return fmt.Errorf("insert dedup row %s: %w", d.BatchID, err)
		}
		idx := txTabIndexWriter{tx: tx, owner: owner}
		if err := crdt.ApplyDiff(ctx, idx, c.IndexDiff); err != nil {
			return err
		}
		events := tx.LayoutEvents()
		payloads := layoutPayloads
		var closedWorkspace string
		if c.LayoutLifecycle != nil {
			claimed, err := events.ClaimLifecycle(ctx, owner, c.LayoutLifecycle.OutboxID)
			if err != nil {
				return fmt.Errorf("claim the workspace lifecycle event: %w", err)
			}
			if claimed {
				workspace := c.LayoutLifecycle.Fact.GetWorkspace()
				if workspace.GetOperation() == leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_CREATE {
					payloads = append([][]byte{lifecyclePayload}, payloads...)
				} else {
					payloads = append(payloads, lifecyclePayload)
					if workspace.GetOperation() == leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_DELETE {
						closedWorkspace = workspace.GetWorkspaceId()
					}
				}
			}
		}
		if err := appendLayoutEvents(ctx, events, owner, first.GetPhysical(), payloads, closedWorkspace); err != nil {
			return fmt.Errorf("append committed layout events: %w", err)
		}
		if c.Publication != nil {
			return insertTabPublication(ctx, tx, owner, *c.Publication)
		}
		return nil
	})
}

func (j *crdtJournal) LookupRecentBatchID(ctx context.Context, userID, batchID string) (*crdt.RecentBatchRecord, error) {
	// A blank tenant is uniquely dangerous HERE, which is why this refuses
	// rather than letting the store answer. The store maps an unminted owner to
	// ErrNotFound, and this method translates that to crdt.ErrNotFound -- which
	// crdt.Manager.runDedup reads as "no prior commit for this batch id,
	// proceed". A broken tenancy invariant would therefore be indistinguishable
	// from a legitimate dedup miss, and would silently DISABLE retry
	// idempotence (re-applying an already-committed batch) instead of surfacing.
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	row, err := j.store.UserRecentBatchIDs().Get(ctx, owner, batchID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, crdt.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var reply leapmuxv1.BatchCommitted
	if len(row.ClosedArtifactPlacements) > 0 {
		if err := proto.Unmarshal(row.ClosedArtifactPlacements, &reply); err != nil {
			return nil, fmt.Errorf("decode closed artifact placements: %w", err)
		}
	}
	return &crdt.RecentBatchRecord{
		UserID:                   row.UserID,
		BatchID:                  row.BatchID,
		BodyHash:                 row.BodyHash,
		PrincipalID:              row.PrincipalID,
		CanonicalFirstHLC:        &leapmuxv1.HLC{Physical: row.CanonicalPhysicalMs, Logical: row.CanonicalLogical, ClientId: crdt.CanonicalClockID},
		OpCount:                  row.OpCount,
		Epoch:                    row.Epoch,
		ExpiresAt:                row.ExpiresAt,
		ClosedArtifactPlacements: reply.GetClosedArtifactPlacements(),
	}, nil
}

func (j *crdtJournal) CompactBatch(ctx context.Context, c crdt.CompactBatch) error {
	// The state payload's own user_id keys both writes below, exactly as it did
	// before the retype -- crdt.Manager.requireOwnState has already refused a
	// payload naming any tenant other than the manager's, so this is that id.
	owner, err := mintTenant(c.State.GetUserId())
	if err != nil {
		return err
	}
	params, err := store.NewUpsertUserStateParams(c.State)
	if err != nil {
		return fmt.Errorf("prepare state: %w", err)
	}
	return j.store.RunInTransaction(ctx, func(tx store.Store) error {
		if err := tx.UserState().Upsert(ctx, params); err != nil {
			return fmt.Errorf("upsert user_state: %w", err)
		}
		// A nil DropThrough is a header-only pass (an epoch rotation, or the
		// first persist of a Bootstrap epoch stamp), which deletes no batch.
		if c.DropThrough != nil {
			if err := tx.UserOpBatches().DeleteThrough(ctx, store.DeleteUserOpBatchesThroughParams{
				UserID:            owner,
				ThroughPhysicalMs: c.DropThrough.GetPhysical(),
				ThroughLogical:    c.DropThrough.GetLogical(),
			}); err != nil {
				return fmt.Errorf("delete user_op_batches through: %w", err)
			}
		}
		return nil
	})
}

func (j *crdtJournal) CleanupExpiredRecentBatchIDs(ctx context.Context, userID string, before time.Time, oldestAcceptedEpoch int64) (int64, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return 0, err
	}
	return j.store.UserRecentBatchIDs().DeleteExpired(ctx, owner, before, oldestAcceptedEpoch)
}

// txTabIndexWriter is a thin adapter from crdt.TabIndexWriter to the
// transactional store.WorkspaceTabIndexStore. Both methods are
// bulk: crdt.ApplyDiff hands the writer the full per-batch slices in
// one call, and the underlying store chunks internally when the
// backend's parameter limit demands it.
//
// owner is the committing tenant, minted once by CommitBatch. It is the SOLE
// source of the owner column on the UPSERT paths: crdt.TabIndexRow carries no
// owner of its own, so there is nothing for this to disagree with. That is what
// makes "a commit only ever writes its own user's index rows" structural rather
// than data-dependent -- a projected row is derived from state.GetUserId() and
// crdt.Manager.requireOwnState refuses a state payload naming any other tenant,
// so the row's owner was always this one, and dropping the field removes the
// only way for the two to drift.
//
// The DELETE path is the asymmetry: crdt.TabKey DOES carry an owner, because
// a key names an EXISTING row whose owner is half the primary key. Those bind
// each key's own owner, so one unusable key does not cancel the deletes queued
// for its neighbours.
type txTabIndexWriter struct {
	tx    store.Store
	owner userid.UserID
}

func (w txTabIndexWriter) BulkUpsert(ctx context.Context, rows []crdt.TabIndexRow) error {
	if len(rows) == 0 {
		return nil
	}
	return w.tx.WorkspaceTabIndex().BulkUpsert(ctx, w.tabParams(rows))
}

func (w txTabIndexWriter) BulkDelete(ctx context.Context, keys []crdt.TabKey) error {
	storeKeys := tabIndexKeys(keys)
	if len(storeKeys) == 0 {
		return nil
	}
	return w.tx.WorkspaceTabIndex().BulkDelete(ctx, storeKeys)
}

// tabParams converts a diff's rows to store params, supplying the committing
// tenant as the owner column (a crdt.TabIndexRow carries none) and copying
// each row's Rendered flag.
func (w txTabIndexWriter) tabParams(rows []crdt.TabIndexRow) []store.UpsertTabParams {
	params := make([]store.UpsertTabParams, len(rows))
	for i, row := range rows {
		params[i] = store.UpsertTabParams{
			UserID:            w.owner,
			WorkspaceID:       row.WorkspaceID,
			TabType:           row.TabType,
			TabID:             row.TabID,
			WorkerID:          row.WorkerID,
			TileID:            row.TileID,
			Position:          row.Position,
			ParentTabID:       row.ParentTabID,
			NativeRootAgentID: row.NativeRootAgentID,
			Rendered:          row.Rendered,
		}
	}
	return params
}

// tabIndexKeys adapts CRDT tab keys to store keys. It is a pure shape
// conversion, and the mint is part of that shape: a crdt key carries an untyped
// `UserID string`, a store key carries a userid.UserID, and a blank one mints
// to the ZERO UserID rather than being refused here. Blank-owner refusal
// belongs to the store, which applies store.FilterTabIndexKeys at every site
// that binds an owner column (sqlutil.BulkDeleteTabs for sqlite/mysql, the
// postgres adapter directly) and SKIPS the zero keys there. Keeping the rule
// there rather than here means a future non-CRDT caller of BulkDelete
// inherits it instead of having to know to re-copy it -- and means one unusable
// key never cancels its neighbours, which an early refusal here would.
func tabIndexKeys(keys []crdt.TabKey) []store.TabIndexKey {
	out := make([]store.TabIndexKey, len(keys))
	for i, k := range keys {
		// The discarded ok is the point: the zero UserID IS the "unbindable"
		// marker store.FilterTabIndexKeys drops, so there is nothing to refuse.
		owner, _ := userid.New(k.UserID)
		out[i] = store.TabIndexKey{UserID: owner, TabID: k.TabID}
	}
	return out
}

func insertTabPublication(ctx context.Context, st store.Store, owner userid.UserID, receipt crdt.PublicationReceipt) error {
	payload, err := proto.Marshal(receipt.Response)
	if err != nil {
		return fmt.Errorf("encode tab publication result: %w", err)
	}
	params := store.InsertWorkerTabPublicationParams{WorkerTabPublicationKey: store.WorkerTabPublicationKey{UserID: owner, WorkerID: receipt.WorkerID, TabID: receipt.TabID}, WorkerTabPublication: store.WorkerTabPublication{RequestHash: receipt.RequestHash, ResponsePayload: payload}}
	return st.WorkerTabPublications().Insert(ctx, params)
}

func (j *crdtJournal) LookupTabPublication(ctx context.Context, userID, workerID, tabID string) (*crdt.PublicationReceipt, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	row, err := j.store.WorkerTabPublications().Get(ctx, store.WorkerTabPublicationKey{UserID: owner, WorkerID: workerID, TabID: tabID})
	if err != nil {
		return nil, publicationLookupError(err)
	}
	return decodeTabPublication(workerID, tabID, row)
}

func (j *crdtJournal) LookupTabPublicationByTabID(ctx context.Context, userID, tabID string) (*crdt.PublicationReceipt, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	row, err := j.store.WorkerTabPublications().GetByTabID(ctx, owner, tabID)
	if err != nil {
		return nil, publicationLookupError(err)
	}
	return decodeTabPublication(row.WorkerID, tabID, &row.WorkerTabPublication)
}

func (j *crdtJournal) LookupTabPublicationsByTabIDs(ctx context.Context, userID string, tabIDs []string) (map[string]*crdt.PublicationReceipt, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	rows, err := j.store.WorkerTabPublications().ListByTabIDs(ctx, owner, tabIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*crdt.PublicationReceipt, len(rows))
	for tabID, row := range rows {
		receipt, err := decodeTabPublication(row.WorkerID, tabID, &row.WorkerTabPublication)
		if err != nil {
			return nil, err
		}
		out[tabID] = receipt
	}
	return out, nil
}

func publicationLookupError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return crdt.ErrNotFound
	}
	return err
}

func decodeTabPublication(workerID, tabID string, row *store.WorkerTabPublication) (*crdt.PublicationReceipt, error) {
	response := &leapmuxv1.PublishTabResponse{}
	if err := proto.Unmarshal(row.ResponsePayload, response); err != nil {
		return nil, fmt.Errorf("decode tab publication result: %w", err)
	}
	if response.GetOutcome() == nil {
		return nil, errors.New("stored tab publication has no result")
	}
	return &crdt.PublicationReceipt{WorkerID: workerID, TabID: tabID, RequestHash: row.RequestHash, Response: response}, nil
}

func (j *crdtJournal) LookupOwnedTabIdentity(ctx context.Context, userID, tabID string) (crdt.TabRef, string, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return crdt.TabRef{}, "", err
	}
	row, err := j.store.WorkspaceTabIndex().GetOwned(ctx, store.GetOwnedTabParams{UserID: owner, TabID: tabID})
	if err != nil {
		return crdt.TabRef{}, "", publicationLookupError(err)
	}
	return crdt.TabRef{TabID: row.TabID, TabType: row.TabType}, row.WorkerID, nil
}

func (j *crdtJournal) LookupOwnedTabIdentities(ctx context.Context, userID string, tabIDs []string) (map[string]crdt.OwnedTabIdentity, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	rows, err := j.store.WorkspaceTabIndex().ListOwnedByIDs(ctx, store.ListOwnedTabsByIDsParams{UserID: owner, TabIDs: tabIDs})
	if err != nil {
		return nil, err
	}
	out := make(map[string]crdt.OwnedTabIdentity, len(rows))
	for _, row := range rows {
		out[row.TabID] = crdt.OwnedTabIdentity{
			Tab:      crdt.TabRef{TabID: row.TabID, TabType: row.TabType},
			WorkerID: row.WorkerID,
		}
	}
	return out, nil
}

func (j *crdtJournal) CommitRejectedTabPublication(ctx context.Context, userID string, receipt crdt.PublicationReceipt) error {
	owner, err := mintTenant(userID)
	if err != nil {
		return err
	}
	if receipt.Response.GetRejected() == nil {
		return errors.New("a rejection receipt is required")
	}
	return j.store.RunInTransaction(ctx, func(tx store.Store) error { return insertTabPublication(ctx, tx, owner, receipt) })
}

func (j *crdtJournal) LookupHostedTabState(ctx context.Context, userID, workerID, tabID string) (*leapmuxv1.WorkerTabState, error) {
	owner, err := mintTenant(userID)
	if err != nil {
		return nil, err
	}
	row, err := j.store.WorkspaceTabIndex().GetOwnedState(ctx, store.GetWorkerOwnedTabStateParams{UserID: owner, WorkerID: workerID, TabID: tabID})
	if errors.Is(err, store.ErrNotFound) {
		return nil, crdt.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.WorkerTabState{Tab: &leapmuxv1.TabIdent{TabType: row.TabType, TabId: row.TabID}, ArchiveState: row.ArchiveState}, nil
}

// The workspace row serializes archive with both kinds of pin edit. Only
// additions spend a reservation, in the same transaction as the journal.
func (j *crdtJournal) acceptPinEdit(ctx context.Context, tx store.Store, owner userid.UserID, op *leapmuxv1.CrdtOp) error {
	add := op.GetAddCheckoutPin()
	if add == nil && op.GetRemoveCheckoutPin() == nil {
		return nil
	}
	wsID := crdt.OpTarget(op).WorkspaceID
	ws, err := tx.Workspaces().LockForArtifactViewer(ctx, wsID)
	if errors.Is(err, store.ErrNotFound) {
		return crdt.ErrPinUnavailable
	}
	if err != nil {
		return err
	}
	if ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID) {
		return crdt.ErrPinUnavailable
	}
	if err := refuseArchivedWorkspace(ctx, tx, wsID, owner, "change pins in"); err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return crdt.ErrPinUnavailable
		}
		return err
	}
	if add == nil {
		return nil
	}
	ok, err := tx.Workspaces().ConsumePin(ctx, store.PinReservation{
		OwnerUserID: owner, WorkerID: add.WorkerId, PinID: add.PinId, ExpiresMS: j.now().UnixMilli(),
	})
	if err != nil {
		return err
	}
	if !ok {
		return crdt.ErrPinUnavailable
	}
	return nil
}
