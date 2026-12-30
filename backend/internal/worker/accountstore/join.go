package accountstore

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// fullCopy is the readable content of a full copy of another machine.
type fullCopy struct {
	held     historyPosition
	present  map[string]Version
	versions map[string][]Version // The earlier ones.
}

// join replaces the objects of this machine with the ones of a full copy, and it keeps what
// only this machine has:
//
//   - An object that only this machine has goes out again, also the mark of a deletion.
//   - A version that the copy knows, as the present one or as an earlier one, needs nothing.
//   - A version that replaced the one of the copy goes out again.
//   - When nobody knows the version of the other one, the later one counts. The own one goes
//     out again, or it becomes an earlier version.
//
// So an object that is absent on one side never counts as deleted.
func (s *Store) join(ctx context.Context, c fullCopy, hubTime time.Time) error {
	return s.inTx(ctx, func(t *txn) error {
		mine, mineEarlier := t.objects, t.history
		if err := t.replaceAll(c); err != nil {
			return err
		}
		t.moveTo(c.held)
		t.hubTime = hubTime

		var again []Version
		for objectID, m := range mine {
			theirs, known := t.objects[objectID]
			if known && t.hadVersion(objectID, m.ChangeID) {
				continue
			}
			replacedTheirs := slices.ContainsFunc(mineEarlier[objectID], func(v earlierVersion) bool { return v.changeID == theirs.ChangeID })
			if !known || replacedTheirs || isLater(m.ChangedAt, m.ChangeID, theirs.ChangedAt, theirs.ChangeID) {
				again = append(again, m)
				continue
			}
			if hubTime.Sub(m.ChangedAt) <= retention && !m.forgotten() && !theirs.forgotten() {
				if err := t.addEarlier(m, theirs.ChangedAt); err != nil {
					return err
				}
			}
		}
		return t.prependOutbox(s.sendAgain(again))
	})
}

// sendAgain makes changes of versions that the order does not have. The versions of one first
// change stay together, and the earliest change goes first.
func (s *Store) sendAgain(versions []Version) []outboxRow {
	slices.SortFunc(versions, func(a, b Version) int {
		return cmp.Or(a.ChangedAt.Compare(b.ChangedAt), strings.Compare(a.ChangeID, b.ChangeID), strings.Compare(a.Object.GetObjectId(), b.Object.GetObjectId()))
	})
	var rows []outboxRow
	for i, v := range versions {
		if i == 0 || versions[i-1].ChangeID != v.ChangeID {
			rows = append(rows, outboxRow{changeID: s.opts.newID()})
		}
		o := proto.CloneOf(v.Object)
		o.FirstChangeId, o.FirstCommittedAt = v.ChangeID, timestamppb.New(v.ChangedAt)
		row := &rows[len(rows)-1]
		row.objects = append(row.objects, o)
	}
	return rows
}

// replaceAll writes the objects of a full copy in place of every present one.
func (t *txn) replaceAll(c fullCopy) error {
	owner, ok := userid.OwnerFilter(t.owner)
	if !ok {
		return ErrNoOwner
	}
	if err := t.q.DeleteAccountObjects(t.ctx, owner); err != nil {
		return fmt.Errorf("replace the objects of the account store: %w", err)
	}
	if err := t.q.DeleteAccountObjectVersions(t.ctx, owner); err != nil {
		return fmt.Errorf("replace the earlier versions of the account store: %w", err)
	}
	t.objects, t.history, t.forgetFrom = make(map[string]Version, len(c.present)), make(map[string][]earlierVersion, len(c.versions)), time.Time{}
	for _, v := range c.present {
		if err := t.setPresent(v); err != nil {
			return err
		}
	}
	for _, versions := range c.versions {
		for _, v := range versions {
			if err := t.addEarlier(v, v.SupersededAt); err != nil {
				return err
			}
		}
	}
	return nil
}

// storedVersion is the form of a version in a full copy.
func storedVersion(v Version) *leapmuxv1.StoredVersion {
	stored := &leapmuxv1.StoredVersion{Object: v.Object, ChangeId: v.ChangeID, ChangedAt: timestamppb.New(v.ChangedAt)}
	if !v.SupersededAt.IsZero() {
		stored.SupersededAt = timestamppb.New(v.SupersededAt)
	}
	return stored
}
