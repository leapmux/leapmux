package accountstore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/tofupins"
)

// pass brings this machine to the head of the order, sends every copy that another machine
// waits for, and sends every change that waits here.
func (s *Store) pass(ctx context.Context) error {
	if err := s.begin(ctx); err != nil {
		return err
	}
	if !s.opts.Connected() {
		return ErrOffline
	}
	return s.advance(ctx, true)
}

// advance is a pass. A change that somebody waits for runs it without the copies.
//
// Each round reads first and sends then, so a change that the Hub refuses never stops the
// reading. The order of the changes of one round does not matter for the result: the Hub
// refuses each one that does not fit.
func (s *Store) advance(ctx context.Context, withCopies bool) error {
	s.upToDate = false
	var copyErr error
	// A round makes progress when the Hub takes a change. After a full copy, thousands of
	// them can go out again.
	for idle := 0; idle < maxRounds; idle++ {
		deletedWorkspaces, err := s.read(ctx)
		if err != nil {
			return err
		}
		if withCopies && copyErr == nil {
			// A copy that fails must not hold back the changes of this machine.
			copyErr = s.sendCopies(ctx)
		}
		if err := s.deleteWith(ctx, deletedWorkspaces); err != nil {
			return err
		}
		row, ok, err := s.settle(ctx)
		if err != nil {
			return err
		}
		if !ok {
			s.upToDate = copyErr == nil
			return copyErr
		}
		committed, err := s.sendWaiting(ctx, row)
		if err != nil {
			return err
		}
		if committed {
			idle = 0
		}
	}
	return errors.New("the hub accepts no change of this machine")
}

// read applies the changes of the other machines until this one stands at the head of the
// order. It returns the workspaces that the user deleted and that still have objects.
func (s *Store) read(ctx context.Context) (deletedWorkspaces []string, err error) {
	s.reading = true
	defer func() { s.reading = false }()
	var refusedCopy string
	var leftAfter uint64
	for range maxRounds {
		st, err := s.own(ctx)
		if err != nil {
			return nil, err
		}
		req := &leapmuxv1.SyncAccountStoreRequest{
			Held: st.proto(), NeedsCopy: st.needsCopy, RefusedCopyId: refusedCopy, LeftAfter: leftAfter,
			UntitledWorkspaceIds: s.opts.Kinds.UntitledWorkspaces(ctx, View{store: s, state: st}),
		}
		if st.proposed != nil {
			req.Proposed = st.proposed.proto()
		}
		resp, err := call(ctx, s, s.opts.Hub.SyncAccountStore, req)
		if err != nil {
			return nil, fmt.Errorf("ask the hub for the changes: %w", err)
		}
		if err := s.opts.fault("sync-answer"); err != nil {
			return nil, err
		}
		refusedCopy, leftAfter = "", 0
		hubTime := timestampOf(resp.GetHubTime())
		s.learn(ctx, resp.GetWorkers())
		if resp.GetProposalAccepted() && st.proposed != nil {
			// The answer to a rebuild got lost, and the Hub continues from it.
			if err := s.inTx(ctx, func(t *txn) error { t.moveTo(*st.proposed); return nil }); err != nil {
				return nil, err
			}
		}
		switch step := resp.GetStep().(type) {
		case *leapmuxv1.SyncAccountStoreResponse_Changes:
			done, err := s.apply(ctx, step.Changes, hubTime)
			if err != nil {
				return nil, err
			}
			if done {
				s.setStatus(func(st *status) { st.heard, st.waits = true, false })
				return step.Changes.GetDeletedWorkspaceIds(), nil
			}
		case *leapmuxv1.SyncAccountStoreResponse_Copy:
			usable, err := s.receiveCopy(ctx, step.Copy, hubTime)
			if err != nil {
				return nil, err
			}
			if !usable {
				refusedCopy = step.Copy.GetCopyId()
			}
		case *leapmuxv1.SyncAccountStoreResponse_WaitForCopy:
			s.setStatus(func(st *status) { st.heard, st.waits = true, true })
			return nil, ErrWaitsForCopy
		case *leapmuxv1.SyncAccountStoreResponse_Rebuild:
			if leftAfter, err = s.rebuild(ctx, step.Rebuild, leftAfter, hubTime); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("the hub gave no next step for the account store")
		}
	}
	return nil, errors.New("the reading of the account store does not end")
}

// openedChange is a change of the order in readable form.
type openedChange struct {
	position    uint64
	changeID    string
	committedAt time.Time
	objects     []*leapmuxv1.StoredObject
}

// openChange opens one change with the key of this Worker.
func (s *Store) openChange(sealed *leapmuxv1.SealedAccountChange) (openedChange, error) {
	changeID := sealed.GetChangeId()
	if len(sealed.GetWrappedKey()) == 0 {
		return openedChange{}, errors.New("it has no key for this machine")
	}
	key, err := s.opts.Sealer.Unwrap(s.opts.WorkerID, seal.PurposeAccountChange, changeID, sealed.GetWrappedKey())
	if err != nil {
		return openedChange{}, err
	}
	message, err := s.opts.Sealer.Open(key, s.workingOwner.String(), seal.PurposeAccountChange, changeID, 0, sealed.GetSealed())
	if err != nil {
		return openedChange{}, err
	}
	change := &leapmuxv1.AccountChange{}
	if err := proto.Unmarshal(message, change); err != nil {
		// The error text of the decoder can quote the content.
		return openedChange{}, errors.New("its content is no change")
	}
	committedAt := timestampOf(sealed.GetCommittedAt())
	if committedAt.UnixMilli() <= 0 {
		return openedChange{}, errors.New("it has no valid commit time")
	}
	seen := make(map[string]struct{}, len(change.GetObjects()))
	for _, o := range change.GetObjects() {
		if err := seal.ValidateObjectID(o.GetObjectId()); err != nil {
			return openedChange{}, err
		}
		if o.GetFirstCommittedAt() != nil && timestampOf(o.GetFirstCommittedAt()).UnixMilli() <= 0 {
			return openedChange{}, errors.New("it has no valid first commit time")
		}
		if _, ok := seen[o.GetObjectId()]; ok {
			return openedChange{}, errors.New("it has one object twice")
		}
		seen[o.GetObjectId()] = struct{}{}
	}
	return openedChange{position: sealed.GetPosition(), changeID: changeID, committedAt: committedAt, objects: change.GetObjects()}, nil
}

// apply applies the changes of one answer in their order. done is true at the head of the
// order. A change that does not fit ends the reading here, and this machine then asks for a
// full copy. The changes before it stay.
func (s *Store) apply(ctx context.Context, changes *leapmuxv1.AccountChanges, hubTime time.Time) (done bool, err error) {
	// The keys take time, so they stay outside of the transaction.
	opened := make([]openedChange, 0, len(changes.GetChanges()))
	var broken error
	for _, sealed := range changes.GetChanges() {
		change, err := s.openChange(sealed)
		if err != nil {
			broken = fmt.Errorf("position %d: %w", sealed.GetPosition(), err)
			break
		}
		opened = append(opened, change)
	}
	err = s.inTx(ctx, func(t *txn) error {
		for _, change := range opened {
			if err := t.follows(change); err != nil {
				broken = fmt.Errorf("position %d: %w", change.position, err)
				break
			}
			if err := s.opts.fault("before-apply"); err != nil {
				return err
			}
			if err := t.apply(change); err != nil {
				return err
			}
		}
		t.hubTime = hubTime
		if broken != nil {
			t.needsCopy = true
			return nil
		}
		if changes.GetHasMore() {
			return nil
		}
		return t.forget(hubTime)
	})
	if err != nil {
		return false, err
	}
	if broken != nil {
		slog.Warn("this machine cannot continue from its position in the account store, so it asks for a full copy", "reason", broken)
		return false, nil
	}
	return !changes.GetHasMore(), nil
}

// follows checks that a change is the next one for the state of this machine.
func (t *txn) follows(change openedChange) error {
	if change.position != t.position+1 {
		return fmt.Errorf("this machine stands at %d", t.position)
	}
	for _, o := range change.objects {
		if present := t.objects[o.GetObjectId()].Object.GetRevision(); o.GetRevision() != present+1 {
			return fmt.Errorf("the object %s has the revision %d here, and %d in the change", o.GetObjectId(), present, o.GetRevision())
		}
	}
	return nil
}

// apply writes the next change of the order. It forgets by the time of the change first, so
// each machine keeps the same earlier versions.
func (t *txn) apply(change openedChange) error {
	if err := t.forget(change.committedAt); err != nil {
		return err
	}
	t.position++
	t.hash = seal.NextHistoryHash(t.hash, change.changeID, change.committedAt)
	for _, o := range change.objects {
		changeID, at := versionOf(o, change.changeID, change.committedAt)
		if err := t.replace(Version{Object: o, ChangeID: changeID, ChangedAt: at}, change.committedAt); err != nil {
			return err
		}
		switch {
		case strings.HasPrefix(o.GetObjectId(), seal.WorkspaceObjectPrefix):
			t.workspacePosition = t.position
		case strings.HasPrefix(o.GetObjectId(), seal.MemoryObjectPrefix):
			t.memoryPosition = t.position
		}
	}
	return t.endSent(change.changeID, change.objects)
}

// ---------------------------------------------------------------------------
// Sending
// ---------------------------------------------------------------------------

// settle puts each change that waits on the present versions, or ends it. It returns the
// first one that goes out. ok is false when none waits.
//
//   - A version that is there already leaves its row, also when it is an earlier one by now.
//   - A change that nobody confirmed goes out only while its objects have the versions that
//     its writer saw. Otherwise all of it ends, because its objects belong together. An
//     object that is new, and that somebody else created, leaves the row.
//   - A confirmed version goes out again when it replaces the present one, or when its first
//     commit is later.
func (s *Store) settle(ctx context.Context) (row outboxRow, ok bool, err error) {
	st, err := s.own(ctx)
	if err != nil || len(st.outbox) == 0 {
		return outboxRow{}, false, err
	}
	settled := settleOutbox(st)
	if slices.ContainsFunc(settled, func(r settledRow) bool { return r.ended || r.changed }) {
		err := s.inTx(ctx, func(t *txn) error {
			for _, r := range settled {
				switch {
				case r.ended:
					if err := t.endOutbox(r.row.changeID); err != nil {
						return err
					}
				case r.changed:
					if err := t.updateOutbox(r.row); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return outboxRow{}, false, err
		}
	}
	for _, r := range settled {
		if r.conflict {
			slog.Warn("a change that nobody confirmed ends, because another machine changed the same object", "change_id", r.row.changeID)
		}
	}
	for _, r := range settled {
		if !r.ended {
			return r.row, true, nil
		}
	}
	return outboxRow{}, false, nil
}

// settledRow is what settleOutbox decided about one row.
type settledRow struct {
	row     outboxRow
	changed bool
	ended   bool
	// conflict: the row ended although it was not empty.
	conflict bool
}

// tip is the version that an object has after the rows before.
type tip struct {
	revision uint64
	changeID string
	at       time.Time
}

func settleOutbox(st *state) []settledRow {
	tips := map[string]tip{}
	out := make([]settledRow, 0, len(st.outbox))
	for _, row := range st.outbox {
		own := map[string]tip{}
		var kept []*leapmuxv1.StoredObject
		changed, conflict := false, false
		for _, o := range row.objects {
			objectID := o.GetObjectId()
			present, ok := tips[objectID]
			if !ok {
				v := st.objects[objectID]
				present = tip{revision: v.Object.GetRevision(), changeID: v.ChangeID, at: v.ChangedAt}
			}
			mine, at := row.version(o)
			if present.changeID == mine || st.hasEarlier(objectID, mine) {
				changed = true
				continue
			}
			if o.GetReplacesChangeId() != present.changeID {
				if row.goesOutAgain(o) {
					if !isLater(at, mine, present.at, present.changeID) {
						changed = true
						continue
					}
				} else if o.GetReplacesChangeId() == "" {
					changed = true
					continue
				} else {
					conflict = true
					break
				}
			}
			if o.GetRevision() != present.revision+1 {
				o = proto.CloneOf(o)
				o.Revision = present.revision + 1
				changed = true
			}
			kept = append(kept, o)
			if at.IsZero() {
				at = st.hubTime
			}
			own[objectID] = tip{revision: o.GetRevision(), changeID: mine, at: at}
		}
		if conflict || len(kept) == 0 {
			out = append(out, settledRow{row: row, ended: true, conflict: conflict})
			continue
		}
		maps.Copy(tips, own)
		row.objects = kept
		out = append(out, settledRow{row: row, changed: changed})
	}
	return out
}

// sendWaiting sends one change that waits. Only an error stops the pass: after a refusal, the
// next round reads and decides again.
func (s *Store) sendWaiting(ctx context.Context, row outboxRow) (committed bool, err error) {
	answer, err := s.commit(ctx, row)
	if err != nil {
		return false, err
	}
	switch {
	case answer.invalid != nil:
		slog.Error("the hub refuses a change of this machine for good, so it ends", "change_id", row.changeID, "error", answer.invalid)
		return false, s.inTx(ctx, func(t *txn) error { return t.endOutbox(row.changeID) })
	case len(answer.missingWorkspaces) > 0:
		// The titles of deleted workspaces go, and the rest of the change can still count.
		row.objects = slices.DeleteFunc(slices.Clone(row.objects), func(o *leapmuxv1.StoredObject) bool {
			workspaceID, isTitle := strings.CutPrefix(o.GetObjectId(), seal.WorkspaceObjectPrefix)
			return isTitle && slices.Contains(answer.missingWorkspaces, workspaceID)
		})
		return false, s.inTx(ctx, func(t *txn) error {
			if len(row.objects) == 0 {
				return t.endOutbox(row.changeID)
			}
			return t.updateOutbox(row)
		})
	}
	if !answer.committed {
		return false, nil
	}
	st, err := s.own(ctx)
	if err != nil {
		return false, err
	}
	if answer.position <= st.position {
		// The Hub had the change before, and this machine has it already. So it never comes
		// back in the order to end the row, and what is left of the row needs another ID.
		return false, s.inTx(ctx, func(t *txn) error { return t.endSent(row.changeID, nil) })
	}
	return true, nil
}

// commitAnswer is what the Hub decided about a change. Without committed, the Hub does not
// have it.
type commitAnswer struct {
	committed bool
	position  uint64
	row       outboxRow // With the confirmed time.
	// missingWorkspaces are deleted, or they belong to another user.
	missingWorkspaces []string
	// invalid: no repetition can help.
	invalid error
}

// commit sends one row of the outbox. An error means that nobody knows the result.
func (s *Store) commit(ctx context.Context, row outboxRow) (commitAnswer, error) {
	st, err := s.own(ctx)
	if err != nil {
		return commitAnswer{}, err
	}
	req := &leapmuxv1.CommitAccountChangeRequest{ChangeId: row.changeID, Held: st.proto(), Objects: make([]*leapmuxv1.AccountChangeObject, len(row.objects))}
	for i, o := range row.objects {
		req.Objects[i] = changeObject(o)
	}
	message, err := encodeChange(row.changeID, row.wire())
	if err != nil {
		return commitAnswer{}, err
	}
	sealed, key, err := s.opts.Sealer.SealChange(st.owner.String(), row.changeID, message)
	if err != nil {
		return commitAnswer{}, fmt.Errorf("seal the change %s: %w", row.changeID, err)
	}
	req.Sealed = sealed
	for _, m := range s.machines() {
		keys, err := s.keysOf(m)
		if err != nil {
			return commitAnswer{}, err
		}
		if keys == nil {
			req.WithheldWorkerIds = append(req.WithheldWorkerIds, m.GetWorkerId())
			continue
		}
		wrapped, err := s.opts.Sealer.Wrap(keys, m.GetWorkerId(), seal.PurposeAccountChange, row.changeID, key)
		if err != nil {
			return commitAnswer{}, fmt.Errorf("seal the key of a change for the machine %s: %w", m.GetWorkerId(), err)
		}
		req.Keys = append(req.Keys, &leapmuxv1.WrappedAccountKey{WorkerId: m.GetWorkerId(), WrappedKey: wrapped})
	}
	resp, err := call(ctx, s, s.opts.Hub.CommitAccountChange, req)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeInvalidArgument {
			return commitAnswer{invalid: err}, nil
		}
		return commitAnswer{}, fmt.Errorf("send the change %s: %w", row.changeID, err)
	}
	if err := s.opts.fault("commit-answer"); err != nil {
		return commitAnswer{}, err
	}
	if missing := resp.GetMissingWorkspaces(); missing != nil {
		return commitAnswer{missingWorkspaces: missing.GetWorkspaceIds()}, nil
	}
	committed := resp.GetCommitted()
	if committed == nil {
		return commitAnswer{}, nil
	}
	if row.committedAt.IsZero() {
		row.committedAt = timestampOf(committed.GetCommittedAt())
		if err := s.inTx(ctx, func(t *txn) error { return t.updateOutbox(row) }); err != nil {
			return commitAnswer{}, err
		}
	}
	return commitAnswer{committed: true, position: committed.GetPosition(), row: row}, nil
}

func changeObject(o *leapmuxv1.StoredObject) *leapmuxv1.AccountChangeObject {
	return &leapmuxv1.AccountChangeObject{ObjectId: o.GetObjectId(), Revision: o.GetRevision(), Deleted: o.GetDeleted()}
}

// deleteWith puts the deletions into the outbox that follow from deleted workspaces. An
// object that waits for the sending stays: the next round sees the result.
func (s *Store) deleteWith(ctx context.Context, workspaceIDs []string) error {
	st, err := s.own(ctx)
	if err != nil {
		return err
	}
	var free []*leapmuxv1.StoredObject
	for _, o := range s.opts.Kinds.DeletionsFor(ctx, View{store: s, state: st}, workspaceIDs) {
		if !st.inOutbox(o.GetObjectId()) {
			o = proto.CloneOf(o)
			o.Deleted = true
			free = append(free, o)
		}
	}
	slices.SortFunc(free, func(a, b *leapmuxv1.StoredObject) int { return cmp.Compare(a.GetObjectId(), b.GetObjectId()) })
	for len(free) > 0 {
		n := batchLength(st, free)
		objects, err := prepare(st, free[:n])
		free = free[n:]
		if errors.Is(err, errNothingToDo) {
			continue
		}
		if err != nil {
			return fmt.Errorf("delete the objects of a deleted workspace: %w", err)
		}
		if err := s.inTx(ctx, func(t *txn) error { return t.appendOutbox(s.opts.newID(), objects) }); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// The other machines
// ---------------------------------------------------------------------------

// learn stores the machines of the user, and it compares the keys of each one with its pin.
func (s *Store) learn(ctx context.Context, workers []*leapmuxv1.AccountStoreWorker) {
	machines := make([]machine, len(workers))
	for i, w := range workers {
		machines[i] = machine{AccountStoreWorker: w}
		if w.GetWorkerId() == s.opts.WorkerID {
			continue
		}
		err := s.verify(ctx, w)
		switch {
		case errors.Is(err, tofupins.ErrKeyMismatch):
			machines[i].keyChanged = true
		case err != nil:
			machines[i].keyErr = err
		}
	}
	known := s.machines()
	s.setStatus(func(st *status) { st.machines = machines })
	for _, m := range machines {
		if m.keyChanged && !slices.ContainsFunc(known, func(k machine) bool { return k.GetWorkerId() == m.GetWorkerId() && k.keyChanged }) {
			slog.Warn("the keys of a machine differ from the ones that this machine knows, so it gets no workspace title and no shared memory from here", "worker_id", m.GetWorkerId())
		}
	}
}

// verify compares the keys of another Worker with its pin. The first contact stores the pin.
func (s *Store) verify(ctx context.Context, w *leapmuxv1.AccountStoreWorker) error {
	workerID, keys := w.GetWorkerId(), w.GetKeys()
	if keys == nil {
		return errors.New("the hub sent no keys for this machine")
	}
	if s.verified[workerID] != nil && proto.Equal(s.verified[workerID], keys) {
		return nil
	}
	if s.opts.Pins == nil {
		return errors.New("the file with the keys of the other machines is out of use")
	}
	commit, err := s.opts.Pins.Resolve(ctx, workerID, keys)
	if err != nil {
		return err
	}
	if err := commit(ctx); err != nil {
		return err
	}
	s.verified[workerID] = proto.CloneOf(keys)
	return nil
}

func (s *Store) machines() []machine {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if !sameOwner(s.status.owner, s.workingOwner) {
		return nil
	}
	return slices.Clone(s.status.machines)
}

// keysOf returns the keys that open a text for a machine. It returns nil for a machine that
// must get nothing. This Worker uses its own keys, whatever the Hub states for it.
func (s *Store) keysOf(m machine) (*leapmuxv1.WorkerPublicKeys, error) {
	switch {
	case m.GetWorkerId() == s.opts.WorkerID:
		return s.opts.Keys, nil
	case m.keyErr != nil:
		return nil, fmt.Errorf("compare the keys of the machine %s: %w", m.GetWorkerId(), m.keyErr)
	case m.keyChanged:
		return nil, nil
	}
	return m.GetKeys(), nil
}
