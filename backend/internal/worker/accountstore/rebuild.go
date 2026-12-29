package accountstore

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// rebuild starts the order again from this machine, because the Hub returned from a backup, or
// because no other machine can send a copy. It takes over the changes that the Hub still
// holds. While more of them follow, it returns the position to continue from. It returns
// ErrWaitsForCopy when the new order could lose a change that another machine has.
//
// The order of the steps matters: the changes and the proposal stand in the database before
// the Hub hears of the proposal. Otherwise a lost answer would lose them.
func (s *Store) rebuild(ctx context.Context, step *leapmuxv1.AccountRebuild, prevLeftAfter uint64, hubTime time.Time) (leftAfter uint64, err error) {
	if prevLeftAfter == 0 && !s.canSendToEveryone() {
		st, err := s.own(ctx)
		if err != nil {
			return 0, err
		}
		missedDropped := (len(step.GetLeft()) > 0 && step.GetLeft()[0].GetPosition() > st.position+1) ||
			(len(step.GetLeft()) == 0 && step.GetHeadPosition() > st.position)
		if missedDropped {
			slog.Warn("earlier changes of the account store were dropped before this machine read them, and a machine whose keys this machine cannot confirm can have them, so this machine waits")
			s.setStatus(func(st *status) { st.heard, st.waits = true, true })
			return 0, ErrWaitsForCopy
		}
	}
	var left []openedChange
	for _, sealed := range step.GetLeft() {
		change, err := s.openChange(sealed)
		if err != nil {
			// The Hub lets no machine rebuild while another one can open more. So nobody can open
			// this change, or another machine has it already. That one sends the change again after
			// it gets a copy of the new order. This machine sends no copy to a machine whose keys
			// it cannot confirm, so with such a machine the change could stay there for good. Then
			// this machine waits, and the removal of the other one asks the user.
			if s.canSendToEveryone() {
				slog.Warn("a change of the account store does not open here, so the new order starts without it", "change_id", sealed.GetChangeId(), "reason", err)
				continue
			}
			slog.Warn("a change of the account store does not open here, and a machine whose keys this machine cannot confirm can have it, so this machine waits", "change_id", sealed.GetChangeId(), "reason", err)
			s.setStatus(func(st *status) { st.heard, st.waits = true, true })
			return 0, ErrWaitsForCopy
		}
		left = append(left, change)
	}
	if step.GetHasMore() {
		if len(step.GetLeft()) == 0 {
			return 0, fmt.Errorf("the hub announced more changes, and it sent none")
		}
		leftAfter = step.GetLeft()[len(step.GetLeft())-1].GetPosition()
	}
	var proposed historyPosition
	err = s.inTx(ctx, func(t *txn) error {
		t.hubTime = hubTime
		// From the first answer on, the objects do not belong to the present position any more.
		t.needsCopy = true
		for _, change := range left {
			if err := t.take(change); err != nil {
				return err
			}
		}
		if step.GetHasMore() {
			return nil
		}
		proposed = historyPosition{position: max(step.GetHeadPosition(), t.position) + 1}
		_, _ = rand.Read(proposed.hash[:]) // It never returns an error. The program ends instead.
		t.proposed = &proposed
		return nil
	})
	if err != nil || step.GetHasMore() {
		return leftAfter, err
	}
	if err := s.opts.fault("before-rebuild"); err != nil {
		return 0, err
	}
	st, err := s.own(ctx)
	if err != nil {
		return 0, err
	}
	req := &leapmuxv1.RebuildAccountStoreRequest{Held: st.proto(), Proposed: proposed.proto(), SeenHeadPosition: step.GetHeadPosition()}
	for _, objectID := range slices.Sorted(maps.Keys(st.objects)) {
		req.Objects = append(req.Objects, changeObject(st.objects[objectID].Object))
	}
	resp, err := call(ctx, s, s.opts.Hub.RebuildAccountStore, req)
	if err != nil {
		return 0, fmt.Errorf("start the order of the account store again: %w", err)
	}
	if err := s.opts.fault("rebuild-answer"); err != nil {
		return 0, err
	}
	if !resp.GetRebuilt() {
		return 0, nil // Another machine was faster, or a change arrived.
	}
	slog.Info("the order of the account store starts again from this machine", "position", proposed.position)
	return 0, s.inTx(ctx, func(t *txn) error { t.moveTo(proposed); return nil })
}

// canSendToEveryone reports whether this machine can seal a copy for each other machine.
func (s *Store) canSendToEveryone() bool {
	return !slices.ContainsFunc(s.machines(), func(m machine) bool {
		keys, err := s.keysOf(m)
		return err != nil || keys == nil
	})
}

// take joins a change that the Hub still holds with the objects of this machine, by the rule
// for a full copy. A repetition finds each version there and changes nothing.
func (t *txn) take(change openedChange) error {
	for _, o := range change.objects {
		objectID := o.GetObjectId()
		changeID, at := versionOf(o, change.changeID, change.committedAt)
		mine, known := t.objects[objectID]
		if known && t.hadVersion(objectID, changeID) {
			continue
		}
		v := Version{Object: o, ChangeID: changeID, ChangedAt: at}
		if !known || isLater(at, changeID, mine.ChangedAt, mine.ChangeID) {
			if next := mine.Object.GetRevision() + 1; o.GetRevision() < next {
				v.Object = proto.CloneOf(o)
				v.Object.Revision = next
			}
			if err := t.replace(v, at); err != nil {
				return err
			}
			continue
		}
		if !mine.forgotten() {
			v.Object = withoutFirst(o)
			if err := t.addEarlier(v, mine.ChangedAt); err != nil {
				return err
			}
		}
	}
	return t.endSent(change.changeID, change.objects)
}
