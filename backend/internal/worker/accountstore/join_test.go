package accountstore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// made is a version of the object "a" for the tables of this file.
func made(value, changeID string, minutes int, replaces string) Version {
	return Version{Object: replacing(text(noteA, value), 3, replaces), ChangeID: changeID, ChangedAt: at(minutes)}
}

func deleted(changeID string, minutes int) Version {
	v := made("x", changeID, minutes, "")
	v.Object.Deleted = true
	return v
}

func mark(changeID string, minutes int) Version {
	v := deleted(changeID, minutes)
	v.Object = markOnly(v.Object)
	return v
}

func earlierOf(v Version, minutes int) Version {
	v.SupersededAt = at(minutes)
	return v
}

// joined joins a copy with what a machine has of the object "a", and returns the machine.
// mine and theirs start with the present version. The time of the join is minute 100.
func joined(t *testing.T, mine, theirs []Version, waiting ...outboxRow) *labMachine {
	t.Helper()
	m := newTestLab(t).machine()
	m.store(func(tx *txn) error {
		for i, v := range mine {
			if i == 0 {
				require.NoError(t, tx.setPresent(v))
				continue
			}
			require.NoError(t, tx.addEarlier(v, v.SupersededAt))
		}
		for _, row := range waiting {
			require.NoError(t, tx.appendOutbox(row.changeID, row.objects))
			if !row.committedAt.IsZero() {
				row.sequence = tx.outbox[len(tx.outbox)-1].sequence
				require.NoError(t, tx.updateOutbox(row))
			}
		}
		return nil
	})
	c := fullCopy{held: historyPosition{position: 7, hash: [32]byte{7}}, present: map[string]Version{}, versions: map[string][]Version{}}
	for i, v := range theirs {
		if i == 0 {
			c.present[noteA] = v
			continue
		}
		c.versions[noteA] = append(c.versions[noteA], v)
	}
	require.NoError(t, m.join(context.Background(), c, at(100)))
	return m
}

// TestJoin has each row of the rule for joining (Section 3.6 of the plan).
func TestJoin(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mine, theirs []Version
		want         string
		wantAgain    bool // The own version goes out again.
		wantEarlier  []string
	}{
		"only in the copy": {
			theirs: []Version{made("theirs", "t", 10, "")}, want: "theirs",
		},
		"only here": {
			mine: []Version{made("mine", "m", 10, "")}, want: "(absent)", wantAgain: true,
		},
		"only here, and deleted": {
			mine: []Version{mark("m", 10)}, want: "(absent)", wantAgain: true,
		},
		"the same change": {
			mine: []Version{made("both", "b", 10, "")}, theirs: []Version{made("both", "b", 10, "")}, want: "both",
		},
		"the copy replaced the own one": {
			mine:   []Version{made("mine", "m", 50, "")},
			theirs: []Version{made("theirs", "t", 10, "m"), earlierOf(made("mine", "m", 50, ""), 60)},
			want:   "theirs", wantEarlier: []string{"mine"},
		},
		"the own one replaced the one of the copy, although its time is earlier": {
			mine:   []Version{made("mine", "m", 10, "t"), earlierOf(made("theirs", "t", 50, ""), 60)},
			theirs: []Version{made("theirs", "t", 50, "")},
			want:   "theirs", wantAgain: true,
		},
		"nobody knows the other one, and the own one is later": {
			mine: []Version{made("mine", "m", 20, "")}, theirs: []Version{made("theirs", "t", 10, "")}, want: "theirs", wantAgain: true,
		},
		"nobody knows the other one, and the own one is earlier": {
			mine: []Version{made("mine", "m", 10, "")}, theirs: []Version{made("theirs", "t", 20, "")}, want: "theirs", wantEarlier: []string{"mine"},
		},
		"nobody knows the other one, the times are equal, and the change ID decides": {
			mine: []Version{made("mine", "z", 10, "")}, theirs: []Version{made("theirs", "a", 10, "")}, want: "theirs", wantAgain: true,
		},
		"the own one lost, and it is older than 30 days": {
			mine: []Version{made("mine", "m", -31*24*60, "")}, theirs: []Version{made("theirs", "t", 20, "")}, want: "theirs",
		},
		"the others deleted it later": {
			mine: []Version{made("mine", "m", 10, "")}, theirs: []Version{deleted("t", 20)}, want: "(deleted)", wantEarlier: []string{"mine"},
		},
		"the others deleted it, and only the mark is left": {
			mine: []Version{made("mine", "m", 10, "")}, theirs: []Version{mark("t", 20)}, want: "(deleted)",
		},
		"this machine changed it after the others deleted it": {
			mine: []Version{made("mine", "m", 30, "")}, theirs: []Version{deleted("t", 20)}, want: "(deleted)", wantAgain: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := joined(t, tc.mine, tc.theirs)
			assert.Equal(t, tc.want, m.value(noteA))
			assert.Subset(t, m.earlier(noteA), tc.wantEarlier)
			assert.Len(t, m.earlier(noteA), len(tc.wantEarlier))
			st := m.st()
			assert.Equal(t, historyPosition{position: 7, hash: [32]byte{7}}, st.historyPosition)
			assert.EqualValues(t, 7, st.workspacePosition)
			assert.EqualValues(t, 7, st.memoryPosition)
			if !tc.wantAgain {
				assert.Empty(t, st.outbox)
				return
			}
			require.Len(t, st.outbox, 1)
			row := st.outbox[0]
			assert.NotEqual(t, tc.mine[0].ChangeID, row.changeID, "a second sending has its own ID")
			assert.True(t, row.committedAt.IsZero())
			o := row.objects[0]
			assert.Equal(t, tc.mine[0].ChangeID, o.GetFirstChangeId())
			assert.True(t, tc.mine[0].ChangedAt.Equal(o.GetFirstCommittedAt().AsTime()))
			assert.Equal(t, tc.mine[0].Object.GetReplacesChangeId(), o.GetReplacesChangeId())
			m.restart()
			assert.Len(t, m.st().outbox, 1, "the row stands in the database")
		})
	}
}

func TestJoin_TheOwnVersionGoesOutBeforeAWaitingChange(t *testing.T) {
	t.Parallel()
	waiting := outboxRow{changeID: "next", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "next"), 4, "m")}}
	m := joined(t, []Version{made("mine", "m", 20, "")}, []Version{made("theirs", "t", 10, "")}, waiting)
	settled := settleOutbox(m.st())
	require.Len(t, settled, 2)
	assert.Equal(t, "m", settled[0].row.objects[0].GetFirstChangeId())
	assert.False(t, settled[1].ended, "the waiting change builds on the own version, so it still fits")
	assert.EqualValues(t, 5, settled[1].row.objects[0].GetRevision())
	assert.Negative(t, settled[0].row.sequence-settled[1].row.sequence)
}

func TestJoin_TwoOwnersShareOneDatabase(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	first := newLab(t, b)
	m := first.machine()
	m.store(func(tx *txn) error {
		require.NoError(t, tx.setPresent(made("mine", "m", 20, "")))
		return nil
	})
	empty := func() fullCopy {
		return fullCopy{held: historyPosition{position: 1}, present: map[string]Version{}, versions: map[string][]Version{}}
	}
	require.NoError(t, m.join(context.Background(), empty(), at(100)))
	require.Len(t, m.st().outbox, 1)

	second := newLab(t, b)
	other := &labMachine{lab: second, db: m.db, pins: m.pins}
	second.register(other)
	other.store(func(tx *txn) error { return tx.setPresent(made("mine", "m", 20, "")) })
	require.NoError(t, other.join(context.Background(), empty(), at(100)), "the place of a row is unique for all owners")
	assert.Len(t, other.st().outbox, 1)
	m.restart()
	assert.Len(t, m.st().outbox, 1, "the rows of the first owner stay")
}

func TestJoin_KeepsTheVersionsOfOneChangeTogether(t *testing.T) {
	t.Parallel()
	m := newTestLab(t).machine()
	m.store(func(tx *txn) error {
		for objectID, change := range map[string]string{noteA: "two", noteB: "one", noteC: "two"} {
			minutes := 10
			if change == "two" {
				minutes = 20
			}
			require.NoError(t, tx.setPresent(Version{Object: replacing(text(objectID, "x"), 1, ""), ChangeID: change, ChangedAt: at(minutes)}))
		}
		return nil
	})
	require.NoError(t, m.join(context.Background(), fullCopy{held: historyPosition{position: 1}}, at(100)))
	st := m.st()
	require.Len(t, st.outbox, 2)
	assert.Len(t, st.outbox[0].objects, 1, "the earlier change goes first")
	assert.Equal(t, noteB, st.outbox[0].objects[0].GetObjectId())
	require.Len(t, st.outbox[1].objects, 2)
	assert.Equal(t, noteA, st.outbox[1].objects[0].GetObjectId())
}

// A second sending has a new change ID. With the ID of the first one, the writer would end
// its own row with the objects that the second sending leaves out.
func TestJoin_ASecondSendingNeverEndsTheRowOfTheWriter(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	writer, other := l.machine(), l.machine()
	one := func(objectID string) *leapmuxv1.StoredObject { return replacing(text(objectID, "one"), 1, "") }
	// The Hub confirmed a change of two objects to its writer, and then it lost the change.
	writer.store(func(tx *txn) error {
		require.NoError(t, tx.appendOutbox("both", []*leapmuxv1.StoredObject{one(noteA), one(noteB)}))
		row := tx.outbox[0]
		row.committedAt = at(1)
		return tx.updateOutbox(row)
	})
	// Another machine has only one of the objects, and it sends it again.
	other.store(func(tx *txn) error {
		return tx.setPresent(Version{Object: one(noteB), ChangeID: "both", ChangedAt: at(1)})
	})
	require.NoError(t, other.join(context.Background(), fullCopy{}, at(2)))
	other.mustPass()
	assert.EqualValues(t, 1, l.Head().Position)

	l.passAll()
	for _, each := range []*labMachine{writer, other} {
		assert.Equal(t, "one", each.value(noteA))
		assert.Equal(t, "one", each.value(noteB))
		assert.Equal(t, "both", each.st().objects[noteA].ChangeID)
		assert.True(t, at(1).Equal(each.st().objects[noteA].ChangedAt), "the time of the first commit counts")
		assert.Empty(t, each.st().outbox)
	}
}
