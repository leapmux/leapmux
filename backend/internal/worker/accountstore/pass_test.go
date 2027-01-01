package accountstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

const (
	noteA = seal.MemoryObjectPrefix + "a"
	noteB = seal.MemoryObjectPrefix + "b"
	noteC = seal.MemoryObjectPrefix + "c"
)

func newTestLab(t *testing.T) *lab {
	t.Helper()
	return newLab(t, newBench(t))
}

// machines returns machines that are ready.
func (l *lab) readyMachines(count int) []*labMachine {
	l.t.Helper()
	machines := make([]*labMachine, count)
	for i := range machines {
		machines[i] = l.machine()
	}
	l.passAll()
	return machines
}

// at is a moment on the clock of the Hub, in minutes after the start.
func at(minutes int) time.Time {
	return accountstoretest.Start.Add(time.Duration(minutes) * time.Minute)
}

// again is an object of a change that goes out again.
func again(o *leapmuxv1.StoredObject, replaces, first string, firstAt time.Time) *leapmuxv1.StoredObject {
	o.ReplacesChangeId, o.FirstChangeId, o.FirstCommittedAt = replaces, first, timestamppb.New(firstAt)
	return o
}

func replacing(o *leapmuxv1.StoredObject, revision uint64, replaces string) *leapmuxv1.StoredObject {
	o.Revision, o.ReplacesChangeId = revision, replaces
	return o
}

// TestSettle has each row of the table for a change that waits (Section 3.6 of the plan).
// The object "a" has the present version "now" of minute 10, and it had "before".
func TestSettle(t *testing.T) {
	t.Parallel()
	base := func(rows ...outboxRow) *state {
		return &state{
			hubTime: at(20),
			objects: map[string]Version{noteA: {Object: replacing(text(noteA, "now"), 4, "before"), ChangeID: "now", ChangedAt: at(10)}},
			history: map[string][]earlierVersion{noteA: {{changeID: "before", supersededAt: at(10)}}},
			outbox:  rows,
		}
	}
	for name, tc := range map[string]struct {
		row      outboxRow
		want     []uint64 // The revisions that go out. Empty: the row ends.
		conflict bool
	}{
		"its version is the present one": {
			row: outboxRow{changeID: "now", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 4, "before")}},
		},
		"its version is an earlier one": {
			row: outboxRow{changeID: "before", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 3, "")}},
		},
		"a new object that somebody else created meanwhile": {
			row: outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 1, "")}},
		},
		"a new object that somebody else created leaves the row, and the rest goes out": {
			row:  outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 1, ""), replacing(text(noteB, "x"), 1, "")}},
			want: []uint64{1},
		},
		"it goes out again, and its first commit is later": {
			row:  outboxRow{changeID: "copy", objects: []*leapmuxv1.StoredObject{again(replacing(text(noteA, "x"), 9, "other"), "other", "mine", at(11))}},
			want: []uint64{5},
		},
		"it goes out again, and it replaces the present version, although its first commit is earlier": {
			row:  outboxRow{changeID: "copy", objects: []*leapmuxv1.StoredObject{again(replacing(text(noteA, "x"), 9, "now"), "now", "mine", at(5))}},
			want: []uint64{5},
		},
		"it goes out again, and the present version is later": {
			row: outboxRow{changeID: "copy", objects: []*leapmuxv1.StoredObject{again(replacing(text(noteA, "x"), 9, "other"), "other", "mine", at(9))}},
		},
		"it goes out again with an equal time, and the change ID decides for it": {
			row:  outboxRow{changeID: "copy", objects: []*leapmuxv1.StoredObject{again(replacing(text(noteA, "x"), 9, "other"), "other", "z", at(10))}},
			want: []uint64{5},
		},
		"it goes out again with an equal time, and the change ID decides against it": {
			row: outboxRow{changeID: "copy", objects: []*leapmuxv1.StoredObject{again(replacing(text(noteA, "x"), 9, "other"), "other", "a", at(10))}},
		},
		"the Hub confirmed it, and it did not come back": {
			row:  outboxRow{changeID: "mine", committedAt: at(11), objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 9, "other")}},
			want: []uint64{5},
		},
		"nobody confirmed it, and the present version is the one that it replaces": {
			row:  outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 3, "now")}},
			want: []uint64{5},
		},
		"nobody confirmed it, and somebody changed the object: all of it ends": {
			row:      outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteB, "x"), 1, ""), replacing(text(noteA, "x"), 4, "before")}},
			conflict: true,
		},
		"nobody confirmed it, and its object is not here": {
			row:      outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteC, "x"), 4, "gone")}},
			conflict: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			settled := settleOutbox(base(tc.row))
			require.Len(t, settled, 1)
			assert.Equal(t, len(tc.want) == 0, settled[0].ended)
			assert.Equal(t, tc.conflict, settled[0].conflict)
			if settled[0].ended {
				return
			}
			var got []uint64
			for _, o := range settled[0].row.objects {
				got = append(got, o.GetRevision())
			}
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("a later row builds on an earlier one", func(t *testing.T) {
		t.Parallel()
		settled := settleOutbox(base(
			outboxRow{changeID: "one", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 5, "now")}},
			outboxRow{changeID: "two", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "y"), 5, "one")}},
			outboxRow{changeID: "three", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "z"), 6, "one")}},
		))
		assert.False(t, settled[0].ended)
		assert.EqualValues(t, 6, settled[1].row.objects[0].GetRevision())
		assert.True(t, settled[2].conflict)
	})

	t.Run("a row that ends leaves nothing for the next one", func(t *testing.T) {
		t.Parallel()
		settled := settleOutbox(base(
			outboxRow{changeID: "one", objects: []*leapmuxv1.StoredObject{replacing(text(noteB, "x"), 1, ""), replacing(text(noteA, "x"), 4, "before")}},
			outboxRow{changeID: "two", objects: []*leapmuxv1.StoredObject{replacing(text(noteB, "y"), 1, "")}},
		))
		assert.True(t, settled[0].conflict)
		assert.False(t, settled[1].ended)
	})

	t.Run("the caller sees no change of its own objects", func(t *testing.T) {
		t.Parallel()
		st := base(outboxRow{changeID: "mine", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "x"), 3, "now")}})
		settleOutbox(st)
		assert.EqualValues(t, 3, st.outbox[0].objects[0].GetRevision(), "a published state never changes")
	})
}

func TestPass_BringsEachChangeToEveryMachine(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	l.CreateWorkspace("w1")
	m := l.readyMachines(3)
	assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY, m[0].Level(context.Background()).GetStatus(), "the first machine of a user needs no copy")

	m[0].mustWrite(text("workspace/w1", "Payments"), text(noteA, "one"))
	first := m[0].Level(context.Background())
	m[1].mustPass()
	m[1].mustWrite(text(noteA, "two"))
	l.passAll()
	for _, each := range m {
		assert.Equal(t, "Payments", each.value("workspace/w1"))
		assert.Equal(t, "two", each.value(noteA))
		assert.Equal(t, []string{"one"}, each.earlier(noteA))
		level := each.Level(context.Background())
		assert.EqualValues(t, 2, level.GetPosition())
		assert.EqualValues(t, 1, level.GetWorkspacePosition(), "no title changed after the first change")
		assert.EqualValues(t, 2, level.GetMemoryPosition())
		assert.Zero(t, level.GetWaitingChanges())
	}
	assert.EqualValues(t, 1, first.GetWorkspacePosition())
	assert.Zero(t, l.WaitingChanges(), "every machine confirmed the changes")
}

// The Hub answers with something that does not follow the state of this machine. Then the
// machine asks for a full copy, and it applies nothing of the change.
func TestPass_AsksForACopy(t *testing.T) {
	t.Parallel()
	for name, tamper := range map[string]func(l *lab, changes *leapmuxv1.AccountChanges){
		"a gap in the positions": func(_ *lab, changes *leapmuxv1.AccountChanges) {
			changes.Changes = changes.GetChanges()[1:]
		},
		"a revision that does not fit": func(l *lab, changes *leapmuxv1.AccountChanges) {
			first := changes.GetChanges()[0]
			message, err := proto.Marshal(&leapmuxv1.AccountChange{Objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "one"), 2, "")}})
			require.NoError(l.t, err)
			first.Sealed, _, err = (&accountstoretest.Sealer{Hub: l.Hub}).SealChange(l.Owner.String(), first.GetChangeId(), message)
			require.NoError(l.t, err)
		},
		"one object twice": func(l *lab, changes *leapmuxv1.AccountChanges) {
			first := changes.GetChanges()[0]
			message, err := proto.Marshal(&leapmuxv1.AccountChange{Objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "one"), 1, ""), replacing(text(noteA, "one"), 1, "")}})
			require.NoError(l.t, err)
			first.Sealed, _, err = (&accountstoretest.Sealer{Hub: l.Hub}).SealChange(l.Owner.String(), first.GetChangeId(), message)
			require.NoError(l.t, err)
		},
		"no key for this machine": func(_ *lab, changes *leapmuxv1.AccountChanges) {
			changes.GetChanges()[0].WrappedKey = nil
		},
		"the key of another change": func(_ *lab, changes *leapmuxv1.AccountChanges) {
			changes.GetChanges()[0].WrappedKey = changes.GetChanges()[1].GetWrappedKey()
		},
		"the text of another change": func(_ *lab, changes *leapmuxv1.AccountChanges) {
			changes.GetChanges()[0].Sealed = changes.GetChanges()[1].GetSealed()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			m := l.readyMachines(2)
			m[0].mustWrite(text(noteA, "one"))
			m[0].mustWrite(text(noteB, "two"))
			m[1].calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
				if changes := resp.GetChanges(); len(changes.GetChanges()) > 0 {
					tamper(l, changes)
					m[1].calls.TamperSync = nil
				}
			}
			require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
			assert.Equal(t, "(absent)", m[1].value(noteA))
			assert.True(t, m[1].st().needsCopy)
			assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY, m[1].Level(context.Background()).GetStatus())

			m[0].mustPass()
			m[1].mustPass()
			assert.Equal(t, "one", m[1].value(noteA))
			assert.Equal(t, "two", m[1].value(noteB))
			assert.Equal(t, m[0].st().historyPosition, m[1].st().historyPosition)
			assert.EqualValues(t, 2, m[1].st().workspacePosition, "a full copy can change anything")
		})
	}

	t.Run("the changes before it stay", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		m[0].mustWrite(text(noteB, "two"))
		m[1].calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
			if changes := resp.GetChanges().GetChanges(); len(changes) > 1 {
				changes[1].WrappedKey = nil
			}
		}
		require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
		assert.Equal(t, "one", m[1].value(noteA))
		assert.Equal(t, "(absent)", m[1].value(noteB))
		assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY, m[1].Level(context.Background()).GetStatus(), "it shows what it has")
	})
}

func TestPass_AMachineWhoseKeysDiffer(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(3)
	m[0].pins.Keys[m[1].id] = workerkeystest.LabeledKeys("another machine")
	m[0].restart()
	m[0].mustPass()
	m[0].calls.Keep = true
	m[0].mustWrite(text(noteA, "one"))
	commit := m[0].calls.Requests[len(m[0].calls.Requests)-2].(*leapmuxv1.CommitAccountChangeRequest)
	assert.Equal(t, []string{m[1].id}, commit.GetWithheldWorkerIds())
	var receivers []string
	for _, key := range commit.GetKeys() {
		receivers = append(receivers, key.GetWorkerId())
	}
	assert.ElementsMatch(t, []string{m[0].id, m[2].id}, receivers)
	for _, machine := range m[0].Machines() {
		assert.Equal(t, machine.GetWorkerId() == m[1].id, machine.GetKeyChanged(), machine.GetWorkerId())
	}

	require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
	m[0].calls.Requests = nil
	m[0].mustPass()
	for _, req := range m[0].calls.Requests {
		assert.IsType(t, (*leapmuxv1.SyncAccountStoreRequest)(nil), req, "it sends no copy also")
	}
	require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
	assert.Equal(t, "(absent)", m[1].value(noteA))

	// Another machine trusts the keys, so the copy comes from there.
	m[2].mustPass()
	m[1].mustPass()
	assert.Equal(t, "one", m[1].value(noteA))
}

func TestPass_WithoutTheFileOfThePins(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	l.register(l.machineWithoutPins(m[0]))
	_, err := m[0].writeNow("c1", text(noteA, "one"))
	require.ErrorIs(t, err, ErrUnknownResult)
	assert.Len(t, m[0].st().outbox, 1, "the change waits, and it goes out when somebody can compare the keys")
	assert.Zero(t, l.Head().Position)
	m[0].pins.Err = nil
	m[0].mustPass()
	assert.Equal(t, "one", m[0].value(noteA))
}

// machineWithoutPins breaks the pins of m, and returns a new machine that m never met.
func (l *lab) machineWithoutPins(m *labMachine) *labMachine {
	m.pins.Err = errors.New("the disk is full")
	return &labMachine{lab: l, db: newWorkerDB(l.t), pins: accountstoretest.NewPins()}
}

func TestPass_ALostAnswer(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]bool{"of the network": false, "because the process stopped": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			m := l.readyMachines(2)
			m[0].failsAt("commit-answer", 1)
			_, err := m[0].writeNow("c1", text(noteA, "one"))
			require.ErrorIs(t, err, ErrUnknownResult)
			assert.EqualValues(t, 1, l.Head().Position, "the Hub has the change")
			if stop {
				m[0].restart()
			}
			assert.EqualValues(t, 1, m[0].Level(context.Background()).GetWaitingChanges())
			l.passAll()
			assert.Equal(t, "one", m[0].value(noteA))
			assert.Equal(t, "one", m[1].value(noteA))
			assert.EqualValues(t, 1, l.Head().Position, "the change went out once")
			assert.Empty(t, m[0].st().outbox)
		})
	}
}

func TestPass_AStopWhileItApplies(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[0].mustWrite(text(noteA, "one"))
	m[0].mustWrite(text(noteA, "two"))
	m[1].failsAt("before-apply", 2)
	require.ErrorIs(t, m[1].pass(context.Background()), errLost)
	m[1].restart()
	st := m[1].st()
	if st.position == 0 {
		assert.Equal(t, "(absent)", m[1].value(noteA), "the change and its position belong together")
	}
	m[1].mustPass()
	assert.Equal(t, "two", m[1].value(noteA))
	assert.Equal(t, []string{"one"}, m[1].earlier(noteA))
}

func TestPass_ARefusalNeverStopsTheReading(t *testing.T) {
	t.Parallel()

	t.Run("InvalidArgument ends the row", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].offline = true
		_, err := m[0].writeNow("c1", text(noteA, "one"))
		require.NoError(t, err)
		m[0].offline = false
		m[1].mustWrite(text(noteB, "two"))
		m[0].calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				return connect.NewError(connect.CodeInvalidArgument, "no")
			}
			return nil
		})
		m[0].mustPass()
		assert.Equal(t, "two", m[0].value(noteB))
		assert.Empty(t, m[0].st().outbox)
	})

	t.Run("a Hub that fails keeps the row", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].offline = true
		_, err := m[0].writeNow("c1", text(noteA, "one"))
		require.NoError(t, err)
		m[0].offline = false
		m[1].mustWrite(text(noteB, "two"))
		m[0].calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				return connect.NewError(connect.CodeInternal, "no")
			}
			return nil
		})
		require.Error(t, m[0].pass(context.Background()))
		assert.Equal(t, "two", m[0].value(noteB), "the pass reads first")
		assert.Len(t, m[0].st().outbox, 1)
		m[0].calls.SetBefore(nil)
		m[0].mustPass()
		assert.Equal(t, "one", m[0].value(noteA))
	})

	t.Run("a change that nobody confirmed ends when somebody changed its object", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		m[1].mustPass()
		m[0].calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				return connect.NewError(connect.CodeUnavailable, "no answer")
			}
			return nil
		})
		_, err := m[0].writeNow("c1", text(noteA, "mine"), text(noteB, "belongs to it"))
		require.ErrorIs(t, err, ErrUnknownResult)
		m[1].mustWrite(text(noteA, "theirs"))
		m[0].calls.SetBefore(nil)
		m[0].mustPass()
		assert.Equal(t, "theirs", m[0].value(noteA))
		assert.Equal(t, "(absent)", m[0].value(noteB), "a decision and its entry belong together")
		assert.Empty(t, m[0].st().outbox)
	})
}

func TestPass_DeletedWorkspaces(t *testing.T) {
	t.Parallel()

	t.Run("the title goes, and then every entry on its level", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		for _, workspaceID := range []string{"w1", "w2", "w3"} {
			l.CreateWorkspace(workspaceID)
		}
		m := l.readyMachines(2)
		m[0].mustWrite(text("workspace/w1", "one"), text("workspace/w2", "two"), text(noteA, entryOf("w1", "a")), text(noteB, entryOf("w2", "b")), text(noteC, "of the user"))
		m[0].mustWrite(text("memory/untitled", entryOf("w3", "x")))
		l.DeleteWorkspace("w1")
		l.DeleteWorkspace("w3")
		l.passAll()
		for _, each := range m {
			assert.Equal(t, "(deleted)", each.value("workspace/w1"))
			assert.Equal(t, "(deleted)", each.value(noteA))
			assert.Equal(t, "(deleted)", each.value("memory/untitled"), "a workspace without a title counts also")
			assert.Equal(t, "two", each.value("workspace/w2"))
			assert.Equal(t, entryOf("w2", "b"), each.value(noteB))
			assert.Equal(t, "of the user", each.value(noteC))
		}
		position := l.Head().Position
		l.passAll()
		assert.Equal(t, position, l.Head().Position, "nothing repeats")
	})

	t.Run("a stop after a batch, and another machine continues", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		l.CreateWorkspace("w1")
		m := l.readyMachines(2)
		m[0].mustWrite(text("workspace/w1", "one"))
		for batch := range 3 {
			var entries []*leapmuxv1.StoredObject
			for i := range 100 {
				if batch*100+i < 250 {
					entries = append(entries, text(fmt.Sprintf("memory/e%03d", batch*100+i), entryOf("w1", "x")))
				}
			}
			m[0].mustWrite(entries...)
		}
		m[1].mustPass()
		l.DeleteWorkspace("w1")
		m[0].failsAt("commit-answer", 2)
		require.ErrorIs(t, m[0].pass(context.Background()), errLost)
		left := 0
		m[1].mustPass()
		for objectID := range m[1].st().objects {
			if m[1].value(objectID) != "(deleted)" {
				left++
			}
		}
		assert.Zero(t, left)
		m[0].restart()
		m[0].mustPass()
		m[1].mustPass()
		assert.Len(t, m[0].st().objects, 251)
		assert.Empty(t, m[0].st().outbox)
		assert.Equal(t, m[0].st().historyPosition, m[1].st().historyPosition)
	})

	t.Run("a title that waits leaves its row, and the rest goes out", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		l.CreateWorkspace("w1")
		m := l.readyMachines(1)[0]
		m.offline = true
		_, err := m.writeNow("c1", text("workspace/w1", "late"), text(noteA, "stays"))
		require.NoError(t, err)
		l.DeleteWorkspace("w1")
		m.offline = false
		m.mustPass()
		assert.Equal(t, "(absent)", m.value("workspace/w1"))
		assert.Equal(t, "stays", m.value(noteA))
		assert.Empty(t, m.st().outbox)
	})

	t.Run("a workspace that the Hub does not know deletes nothing", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		m.mustWrite(text("workspace/newer-than-the-hub", "one"), text(noteA, entryOf("unknown", "a")))
		m.mustPass()
		assert.Equal(t, "one", m.value("workspace/newer-than-the-hub"))
		assert.Equal(t, entryOf("unknown", "a"), m.value(noteA))
	})
}

func TestPass_ForgetsAfter30DaysByTheClockOfTheHub(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[0].mustWrite(text(noteA, "one"), text(noteB, "one"))
	l.Now = l.Now.Add(time.Hour)
	m[0].mustWrite(text(noteB, "two"))
	m[0].mustWrite(deletion(noteA))
	l.passAll()
	assert.Equal(t, "one", m[1].st().objects[noteA].Object.GetWorkspace().GetTitle(), "the user can restore a deleted object")

	l.Now = l.Now.Add(retention)
	l.clock.Advance(100 * 24 * time.Hour) // The clock of the machine counts for nothing.
	l.passAll()
	assert.Equal(t, []string{"one"}, m[1].earlier(noteB), "30 days are not over")
	l.Now = l.Now.Add(time.Millisecond)
	l.passAll()
	for _, each := range m {
		view, err := each.View(context.Background())
		require.NoError(t, err)
		_, ok := view.Object(noteA)
		assert.False(t, ok, "its content is gone")
		assert.Len(t, view.Objects(""), 1)
		assert.True(t, view.IsKnown(noteA), "the mark stays for good")
		assert.True(t, view.IsDeleted(noteA))
		assert.Empty(t, each.earlier(noteB))
		assert.Empty(t, each.earlier(noteA))
		assert.Equal(t, "two", each.value(noteB))
		each.restart()
		requireSameObjects(t, view.state.objects, each.st().objects)
	}
	// The object comes back with the next revision.
	m[0].mustWrite(text(noteA, "again"))
	m[1].mustPass()
	assert.EqualValues(t, 3, m[1].st().objects[noteA].Object.GetRevision())
}

// Each row of the failure cases that need more than one step (Section 8 of the plan).
func TestPass_FailureCases(t *testing.T) {
	t.Parallel()

	t.Run("a machine returns with an old backup, and the changes still wait", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(3)
		m[0].mustWrite(text(noteA, "one"))
		m[1].mustPass()
		old := m[1].backup()
		m[0].mustWrite(text(noteA, "two"))
		m[1].mustPass() // The third machine is off, so the changes wait.
		m[1].restore(old)
		m[1].mustPass()
		assert.Equal(t, "two", m[1].value(noteA))
		assert.False(t, m[1].st().needsCopy)
	})

	t.Run("a machine returns with an old backup, and the changes are gone", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		l.passAll()
		old := m[1].backup()
		m[0].mustWrite(text(noteA, "two"))
		l.passAll()
		require.Zero(t, l.WaitingChanges())
		m[1].restore(old)
		require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
		assert.Equal(t, "one", m[1].value(noteA), "it shows its old copy")
		m[0].mustPass()
		m[1].mustPass()
		assert.Equal(t, "two", m[1].value(noteA))
	})

	t.Run("the only machine returns with an old backup", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		m.mustWrite(text(noteA, "one"))
		old := m.backup()
		m.mustWrite(text(noteA, "two"))
		m.mustPass() // It confirms the change, so the Hub deletes it.
		m.failsAt("commit-answer", 1)
		_, err := m.writeNow("not-read-back", text(noteB, "the Hub still holds it"))
		require.ErrorIs(t, err, ErrUnknownResult)
		require.Equal(t, 1, l.WaitingChanges())

		m.restore(old)
		m.mustPass()
		assert.Equal(t, "one", m.value(noteA), "a change that every machine had is gone with the database")
		assert.Equal(t, "the Hub still holds it", m.value(noteB))
		assert.EqualValues(t, 4, l.Head().Position, "the order starts again one above the head")
		assert.False(t, m.st().needsCopy)
		m.mustWrite(text(noteA, "three"))
		assert.EqualValues(t, 5, l.Head().Position)
		assert.Equal(t, []string{"one"}, m.earlier(noteA))
	})

	for name, stop := range map[string]func(receiver *labMachine){
		"between two pages": func(receiver *labMachine) {
			receiver.calls.SetBefore(func(_ string, req proto.Message) error {
				if page, ok := req.(*leapmuxv1.GetAccountCopyPageRequest); ok && page.GetPage() == 2 {
					receiver.calls.SetBefore(nil)
					return errLost
				}
				return nil
			})
		},
		"after the last page": func(receiver *labMachine) { receiver.failsAt("before-join", 1) },
	} {
		t.Run("a machine stops while it reads a copy, "+name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			l.copyPageBytes = 1 // Each object has its own page.
			source := l.readyMachines(1)[0]
			source.mustWrite(text(noteA, "one"), text(noteB, "one"))
			receiver := l.machine()
			require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
			source.mustPass()
			stop(receiver)
			require.ErrorIs(t, receiver.pass(context.Background()), errLost)
			receiver.restart()
			assert.Empty(t, receiver.st().objects, "a part of a copy stands in no database")
			assert.Zero(t, receiver.st().position)
			require.Len(t, l.Copies(), 1, "the copy waits until the machine confirms its position")
			receiver.mustPass() // The source does nothing for this.
			requireSameObjects(t, source.st().objects, receiver.st().objects)
			assert.Empty(t, l.Copies())
		})
	}

	t.Run("the clock of the Hub goes back", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"), text(noteB, "one"))
		l.Now = l.Now.Add(-48 * time.Hour)
		m[1].mustPass()
		m[1].mustWrite(text(noteA, "two"))
		m[0].mustPass()
		m[0].mustWrite(deletion(noteB))
		m = append(m, l.machine()) // It gets a full copy.
		l.passAll()
		for _, each := range m {
			each.restart()
			assert.Equal(t, "two", each.value(noteA), "the position decides, and not the time")
			assert.Equal(t, []string{"one"}, each.earlier(noteA))
			assert.Equal(t, "(deleted)", each.value(noteB))
			assert.Equal(t, m[0].st().historyPosition, each.st().historyPosition)
			requireSameObjects(t, m[0].st().objects, each.st().objects)
		}
		versions, err := m[1].Versions(context.Background(), noteA)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		assert.True(t, versions[0].ChangedAt.Before(versions[1].ChangedAt), "the present version has the earlier time")
		assert.Zero(t, l.WaitingChanges())
	})

	t.Run("an old Hub starts once, and then the right one", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		l.CreateWorkspace("w1")
		m := l.readyMachines(2)
		m[0].mustWrite(text("workspace/w1", "one"))
		l.passAll()
		old := l.backupHub()
		m[0].mustWrite(text(noteA, "newer than the old hub"))
		l.passAll()
		right := l.backupHub()
		l.restoreHub(old)
		l.passAll()
		m[1].mustWrite(text(noteB, "during the old hub"))
		l.restoreHub(right)
		l.passAll()
		for _, each := range m {
			assert.Equal(t, "one", each.value("workspace/w1"))
			assert.Equal(t, "newer than the old hub", each.value(noteA))
			assert.Equal(t, "during the old hub", each.value(noteB))
		}
		assert.Equal(t, m[0].st().historyPosition, m[1].st().historyPosition)
	})

	t.Run("a removed machine registers again after 31 days", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"), text(noteB, "one"))
		l.passAll()
		m[1].offline = true
		_, err := m[1].writeNow("c1", text(noteC, "only on this machine"))
		require.NoError(t, err)
		l.remove(m[1])
		m[0].mustWrite(deletion(noteA), text(noteB, "two"))
		l.Now = l.Now.Add(retention + time.Hour)
		m[0].mustPass()
		l.register(m[1])
		m[1].offline = false
		l.passAll()
		for _, each := range m {
			assert.Equal(t, "(deleted)", each.value(noteA), "what the others deleted stays deleted")
			assert.Equal(t, "two", each.value(noteB))
			assert.Equal(t, "only on this machine", each.value(noteC))
		}
	})

	t.Run("the keys of a machine change with a new registration", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		l.passAll()
		l.remove(m[1])
		l.register(m[1])
		m[1].mustPass()
		assert.False(t, m[1].st().needsCopy, "it continues from its database")
		m[0].mustPass()
		m[0].mustWrite(text(noteA, "two"))
		m[1].mustPass()
		assert.Equal(t, "two", m[1].value(noteA))
	})

	t.Run("a change before the registration has no key, so the machine asks for a copy", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(3) // The third one is off, so the change waits.
		l.remove(m[1])
		m[0].mustWrite(text(noteA, "one"))
		l.register(m[1])
		require.ErrorIs(t, m[1].pass(context.Background()), ErrWaitsForCopy)
		m[0].mustPass()
		m[1].mustPass()
		assert.Equal(t, "one", m[1].value(noteA))
	})
}

// The seven tables of the account store at the Hub.
var hubTables = []string{
	"account_store_heads", "account_store_revisions", "account_store_changes", "account_store_change_keys",
	"account_store_workers", "account_store_copies", "account_store_copy_pages",
}

// The Hub gets no text of the user: not in a request, not in a table, and not in the log.
func TestStore_TheHubGetsNoText(t *testing.T) {
	// The log of the process is global, so this test does not run in parallel.
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })

	l := newLab(t, newBench(t))
	l.realSeal = true
	l.CreateWorkspace("w1")
	m := l.readyMachines(2)
	secrets := []string{"SECRETTITLE", "SECRETENTRY", "SECRETINSTRUCTIONS", "github.com/secret/repository", "SECRETROLE"}
	m[0].calls.Keep, m[1].calls.Keep = true, true
	var requests [][]byte
	record := func() {
		for _, each := range m {
			for _, req := range each.calls.Requests {
				data, err := proto.Marshal(req)
				require.NoError(t, err)
				requests = append(requests, data)
			}
			each.calls.Requests = nil
		}
	}
	checkTables := func() {
		t.Helper()
		for _, table := range hubTables {
			for _, secret := range secrets {
				found, err := l.b.hub.TestHelper().TableHoldsText(context.Background(), table, secret)
				require.NoError(t, err)
				assert.False(t, found, "%s in %s", secret, table)
			}
		}
	}

	m[0].mustWrite(text("workspace/w1", secrets[0]), text(noteA, entryOf("w1", secrets[1])), text(noteB, secrets[2]), text(noteC, secrets[3]), text("memory/role", secrets[4]))
	require.Equal(t, 1, l.WaitingChanges(), "the change still waits for the second machine")
	checkTables()

	// A full copy on its way.
	third := l.machine()
	third.calls.Keep = true
	m = append(m, third)
	require.ErrorIs(t, third.pass(context.Background()), ErrWaitsForCopy)
	m[0].mustPass()
	require.Len(t, l.Copies(), 1)
	checkTables()
	l.passAll()

	// A rebuild, and a change that does not open.
	old := l.backupHub()
	m[0].mustWrite(text(noteA, entryOf("w1", secrets[1]+" two")))
	l.passAll()
	l.restoreHub(old)
	m[0].calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		for _, c := range resp.GetChanges().GetChanges() {
			c.WrappedKey = nil
		}
	}
	l.passAll()
	checkTables()
	record()

	require.NotEmpty(t, requests)
	sent := string(bytes.Join(requests, nil))
	require.Contains(t, logged.String(), "starts again", "the log of this test works")
	for _, secret := range secrets {
		assert.NotContains(t, sent, secret)
		assert.NotContains(t, logged.String(), secret)
		for _, each := range m {
			var rows int
			require.NoError(t, each.db.QueryRow("SELECT COUNT(*) FROM account_objects WHERE INSTR(object, ?) > 0", []byte(secret)).Scan(&rows))
			assert.Equal(t, 1, rows, "each machine holds %s as readable text, so the search proves something", secret)
		}
	}
}

func requireSameObjects(t *testing.T, want, got map[string]Version) {
	t.Helper()
	require.Len(t, got, len(want))
	for objectID, w := range want {
		g := got[objectID]
		require.True(t, proto.Equal(w.Object, g.Object), "%v and %v", w.Object, g.Object)
		require.Equal(t, w.ChangeID, g.ChangeID)
		require.True(t, w.ChangedAt.Equal(g.ChangedAt))
	}
}

// A backup of the machine has a complete row, and the Hub committed only a part of it. The change
// then returns through a full copy and not in the order, so nothing in the order ends the row.
func TestPass_ARowThatTheHubCommittedInPart(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	desktop, server, laptop := l.machine(), l.machine(), l.machine()
	l.CreateWorkspace("ws1")
	desktop.mustWrite(text(noteA, "1"))
	server.mustPass()
	laptop.mustPass()
	server.offline = true
	outcome, err := server.writeNow("change-x", text("workspace/ws1", "the title"), text(noteB, "the entry"))
	require.NoError(t, err)
	require.True(t, outcome.Waiting)
	old := server.backup()
	l.DeleteWorkspace("ws1")
	desktop.mustWrite(text(noteA, "2"))
	desktop.mustWrite(text(noteA, "3"))
	laptop.mustPass()
	laptop.mustPass() // The laptop is off from here, so the Hub keeps each later change.
	server.offline = false
	server.mustPass() // The title leaves the row, and the entry goes out as change-x.
	desktop.mustPass()
	require.Equal(t, "the entry", desktop.value(noteB))

	server.restore(old)
	require.ErrorIs(t, server.pass(context.Background()), ErrWaitsForCopy)
	desktop.mustPass()
	commits := 0
	server.calls.SetBefore(func(name string, _ proto.Message) error {
		if name == accountstoretest.Commit {
			if commits++; commits > 10 {
				return errLost
			}
		}
		return nil
	})
	server.mustPass()
	assert.Empty(t, server.st().outbox)
	assert.Equal(t, "the entry", server.value(noteB))
}
