package accountstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
)

func TestRebuild_TheHubReturnsFromABackup(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[0].mustWrite(text(noteA, "one"))
	l.passAll()
	old := l.backupHub()
	m[0].mustWrite(text(noteA, "two"), text(noteB, "new"))
	l.passAll()
	l.restoreHub(old)
	m[0].mustPass()
	assert.EqualValues(t, 3, l.Head().Position, "one above the head and the own position")
	assert.EqualValues(t, 3, m[0].st().memoryPosition)
	l.passAll()
	for _, each := range m {
		assert.Equal(t, "two", each.value(noteA))
		assert.Equal(t, "new", each.value(noteB))
		assert.Equal(t, []string{"one"}, each.earlier(noteA))
	}
	m[1].mustWrite(text(noteA, "three"))
	m[0].mustPass()
	assert.Equal(t, "three", m[0].value(noteA))
}

// The proposal of a rebuild stands in the database before the call, so the machine
// recognizes its own rebuild after a lost answer.
func TestRebuild_ALostAnswer(t *testing.T) {
	t.Parallel()
	for name, restart := range map[string]bool{"of the network": false, "because the process stopped": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			m := l.readyMachines(2)
			m[0].mustWrite(text(noteA, "one"))
			l.passAll()
			old := l.backupHub()
			m[0].mustWrite(text(noteA, "two"))
			l.restoreHub(old)

			m[0].hook = func(step string) error {
				if step == "before-rebuild" {
					rows := dumpRows(t, m[0].db, "account_store", "owner_user_id = ? AND proposed_position = 3 AND needs_copy = 1", l.Owner.String())
					assert.Len(t, rows.rows, 1, "the proposal stands in the database before the call")
				}
				if step == "rebuild-answer" {
					return errLost
				}
				return nil
			}
			require.ErrorIs(t, m[0].pass(context.Background()), errLost)
			m[0].hook = nil
			if restart {
				m[0].restart()
			}
			head := l.Head()
			assert.EqualValues(t, 3, head.Position)
			m[1].mustPass0() // It needs a copy now, because its history is unknown.
			m[0].mustPass()
			assert.Equal(t, head, l.Head(), "the order starts again only once")
			assert.Nil(t, m[0].st().proposed)
			l.passAll()
			assert.Equal(t, "two", m[1].value(noteA))
		})
	}
}

// mustPass0 is a pass of a machine that can wait for a copy.
func (m *labMachine) mustPass0() {
	m.lab.t.Helper()
	if err := m.pass(context.Background()); err != nil {
		require.ErrorIs(m.lab.t, err, ErrWaitsForCopy)
	}
}

func TestRebuild_TakesOverTheChangesOfAWriterThatIsGone(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[0].mustWrite(text(noteA, "from the writer"), text(noteB, "x"))
	m[0].mustWrite(deletion(noteB))
	l.remove(m[0])
	// This machine cannot continue from its position, and nobody else is there.
	m[1].calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		resp.GetChanges().Changes = resp.GetChanges().GetChanges()[1:]
		m[1].calls.TamperSync = nil
	}
	m[1].mustPass()
	assert.Equal(t, "from the writer", m[1].value(noteA))
	assert.Equal(t, "(deleted)", m[1].value(noteB))
	assert.EqualValues(t, 3, l.Head().Position)
	assert.Zero(t, l.WaitingChanges())
}

func TestRebuild_WithMoreChangesThanOneAnswerHolds(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	const changes = 7 // Of 2 MiB each. One answer holds 8 MiB.
	for i := range changes {
		m[0].mustWrite(text(fmt.Sprintf("memory/large-%d", i), strings.Repeat("x", seal.MaxChangeMessageSize-1<<15)))
	}
	l.remove(m[0])
	m[1].calls.Keep = true
	m[1].calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
		resp.GetChanges().GetChanges()[0].WrappedKey = nil
		m[1].calls.TamperSync = nil
	}
	m[1].failsAt("sync-answer", 4) // Between the two answers with the changes.
	require.ErrorIs(t, m[1].pass(context.Background()), errLost)
	m[1].restart()
	m[1].mustPass()
	require.Len(t, m[1].st().objects, changes)
	asked := map[uint64]bool{}
	for _, req := range m[1].calls.Requests {
		if sync, ok := req.(*leapmuxv1.SyncAccountStoreRequest); ok {
			asked[sync.GetLeftAfter()] = true
		}
	}
	assert.Greater(t, len(asked), 1, "the changes came in several answers")
}

// A change can go out without one of its objects, because somebody else created this object
// first. A backup of the database can still have the complete row. The object that the
// change left out then goes out with a new change ID.
func TestARowThatComesBackWithoutAnObject(t *testing.T) {
	t.Parallel()
	row := func(confirmed bool) outboxRow {
		r := outboxRow{changeID: "both", objects: []*leapmuxv1.StoredObject{replacing(text(noteA, "one"), 1, ""), replacing(text(noteB, "one"), 1, "")}}
		if confirmed {
			r.committedAt = at(1)
		}
		return r
	}
	for name, confirmed := range map[string]bool{"nobody confirmed it": false, "the Hub confirmed it": true} {
		for step, apply := range map[string]func(tx *txn, change openedChange) error{
			"in the order": func(tx *txn, change openedChange) error { return tx.apply(change) },
			"in a rebuild": func(tx *txn, change openedChange) error { return tx.take(change) },
		} {
			t.Run(name+", "+step, func(t *testing.T) {
				t.Parallel()
				m := newTestLab(t).machine()
				m.store(func(tx *txn) error {
					require.NoError(t, tx.appendOutbox("both", row(false).objects))
					require.NoError(t, tx.appendOutbox("later", []*leapmuxv1.StoredObject{replacing(text(noteC, "one"), 1, "")}))
					r := row(confirmed)
					r.sequence = tx.outbox[0].sequence
					return tx.updateOutbox(r)
				})
				m.store(func(tx *txn) error {
					return apply(tx, openedChange{position: 1, changeID: "both", committedAt: at(2), objects: row(false).objects[1:]})
				})
				m.restart()
				st := m.st()
				require.Len(t, st.outbox, 2)
				left := st.outbox[0]
				assert.NotEqual(t, "both", left.changeID, "the Hub knows this ID already")
				require.Len(t, left.objects, 1)
				assert.Equal(t, noteA, left.objects[0].GetObjectId())
				if confirmed {
					assert.Equal(t, "both", left.objects[0].GetFirstChangeId())
					assert.True(t, at(1).Equal(left.objects[0].GetFirstCommittedAt().AsTime()))
				} else {
					assert.Empty(t, left.objects[0].GetFirstChangeId())
				}
				m.mustPass()
				assert.Equal(t, "one", m.value(noteA))
			})
		}
	}
}

func TestTake(t *testing.T) {
	t.Parallel()
	change := func(o *leapmuxv1.StoredObject, minutes int) openedChange {
		return openedChange{changeID: "left", committedAt: at(minutes), objects: []*leapmuxv1.StoredObject{o}}
	}
	for name, tc := range map[string]struct {
		mine         []Version
		change       openedChange
		want         string
		wantRevision uint64
		wantEarlier  []string
	}{
		"a new object": {
			change: change(replacing(text(noteA, "left"), 1, ""), 10), want: "left", wantRevision: 1,
		},
		"a later version": {
			mine: []Version{made("mine", "m", 5, "")}, change: change(replacing(text(noteA, "left"), 2, ""), 10),
			want: "left", wantRevision: 4, wantEarlier: []string{"mine"},
		},
		"an earlier version": {
			mine: []Version{made("mine", "m", 20, "")}, change: change(replacing(text(noteA, "left"), 9, ""), 10),
			want: "mine", wantRevision: 3, wantEarlier: []string{"left"},
		},
		"an earlier version of an object whose content is gone": {
			mine: []Version{mark("m", 20)}, change: change(replacing(text(noteA, "left"), 9, ""), 10), want: "(deleted)", wantRevision: 3,
		},
		"the present version": {
			mine: []Version{made("mine", "left", 10, "")}, change: change(replacing(text(noteA, "left"), 3, ""), 10), want: "mine", wantRevision: 3,
		},
		"a version that goes out again counts by its first commit": {
			mine: []Version{made("mine", "m", 20, "")}, change: change(again(replacing(text(noteA, "left"), 9, "x"), "x", "first", at(5)), 30),
			want: "mine", wantRevision: 3, wantEarlier: []string{"left"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestLab(t).machine()
			for range 2 { // A repetition changes nothing.
				m.store(func(tx *txn) error {
					if len(tx.objects) == 0 && len(tc.mine) > 0 {
						require.NoError(t, tx.setPresent(tc.mine[0]))
					}
					return tx.take(tc.change)
				})
				assert.Equal(t, tc.want, m.value(noteA))
				assert.Equal(t, tc.wantRevision, m.st().objects[noteA].Object.GetRevision())
				assert.ElementsMatch(t, tc.wantEarlier, m.earlier(noteA))
				assert.Empty(t, m.st().objects[noteA].Object.GetFirstChangeId())
			}
		})
	}
}

// A change can lose on one machine and go out again from another one. It is the present version
// then, so it must leave the earlier versions.
func TestApply_AnEarlierVersionComesBack(t *testing.T) {
	t.Parallel()
	m := newTestLab(t).machine()
	m.store(func(tx *txn) error {
		require.NoError(t, tx.setPresent(made("mine", "m", 20, "")))
		return tx.addEarlier(made("left", "x", 10, ""), at(20))
	})
	require.Equal(t, []string{"left"}, m.earlier(noteA))
	revision := m.st().objects[noteA].Object.GetRevision() + 1
	m.store(func(tx *txn) error {
		return tx.apply(openedChange{position: 1, changeID: "second", committedAt: at(30), objects: []*leapmuxv1.StoredObject{
			again(replacing(text(noteA, "left"), revision, "m"), "m", "x", at(10)),
		}})
	})
	for _, moment := range []string{"in memory", "after a restart"} {
		assert.Equal(t, "left", m.value(noteA), moment)
		assert.Equal(t, "x", m.st().objects[noteA].ChangeID, moment)
		assert.Equal(t, []string{"mine"}, m.earlier(noteA), "%s: no version occurs twice", moment)
		m.restart()
	}
}

// Each commit has a key for every registered machine, also for one that never asked. A machine
// that registers later has no key for it, so it must not start the order again.
func TestRebuild_WaitsForAMachineThatCanOpenMore(t *testing.T) {
	t.Parallel()
	t.Run("a new machine, and one that never asked", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		desktop, server := l.machine(), l.machine()
		l.CreateWorkspace("ws1")
		desktop.mustPass()
		desktop.mustWrite(text("workspace/ws1", "my title"))
		desktop.mustPass()
		require.False(t, l.IsOnlyCopy(desktop.id), "the Hub holds the title for the server")
		l.remove(desktop)
		laptop := l.machineBefore(server)
		require.ErrorIs(t, laptop.pass(context.Background()), ErrWaitsForCopy)
		assert.True(t, l.IsOnlyCopy(server.id), "only the server can open the title")
		l.passAll()
		assert.Equal(t, "my title", server.value("workspace/ws1"))
		assert.Equal(t, "my title", laptop.value("workspace/ws1"))
	})
	t.Run("a machine that returns with a higher position", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		desktop, laptop, server := l.machine(), l.machine(), l.machine()
		for _, m := range l.machines {
			m.mustPass()
		}
		desktop.mustWrite(text(noteA, "one"))
		laptop.mustPass()
		laptop.mustPass()
		l.remove(laptop) // The server is off from here.
		desktop.mustWrite(text(noteB, "important"))
		desktop.mustPass()
		require.False(t, l.IsOnlyCopy(desktop.id))
		l.remove(desktop)
		assert.True(t, l.IsOnlyCopy(server.id))

		l.Now = l.Now.Add(retention + time.Hour)
		l.clean()
		l.register(laptop)
		require.ErrorIs(t, laptop.pass(context.Background()), ErrWaitsForCopy)
		assert.True(t, l.IsOnlyCopy(server.id), "only the server can open the second change")
		assert.True(t, l.IsOnlyCopy(laptop.id), "only the laptop has the first one")
		l.passAll()
		for _, m := range []*labMachine{laptop, server} {
			assert.Equal(t, "one", m.value(noteA))
			assert.Equal(t, "important", m.value(noteB))
		}
		assert.False(t, l.IsOnlyCopy(server.id))
	})
	for name, viaCopy := range map[string]bool{"the Hub returns from a backup": false, "the Hub returns from a backup, and a copy waits": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newTestLab(t)
			desktop, server, late := l.machine(), l.machine(), l.machine()
			desktop.mustWrite(text(noteA, "one"))
			server.mustPass()
			late.mustPass()
			desktop.mustPass()
			l.remove(late)
			old := l.backupHub()
			l.register(late)
			late.mustPass()
			for i := range 3 {
				late.mustWrite(text(fmt.Sprintf("memory/late%d", i), "late"))
			}
			// The Hub returns from the backup, so it does not know the registration.
			l.machines = l.machines[:2]
			l.restoreHub(old)
			_, err := l.b.hubDB.Exec("DELETE FROM workers WHERE id = ?", late.id)
			require.NoError(t, err)
			if viaCopy {
				server.store(func(txn *txn) error { txn.needsCopy = true; return nil })
				require.ErrorIs(t, server.pass(context.Background()), ErrWaitsForCopy)
			}
			desktop.mustWrite(text(noteB, "important"))
			desktop.mustPass()
			require.False(t, l.IsOnlyCopy(desktop.id))
			l.remove(desktop)

			l.register(late)
			require.ErrorIs(t, late.pass(context.Background()), ErrWaitsForCopy)
			l.passAll()
			for _, m := range []*labMachine{server, late} {
				assert.Equal(t, "important", m.value(noteB))
				assert.Equal(t, "late", m.value("memory/late0"))
			}
		})
	}
}

// Two answers belong together. A machine that has only the first one does not know what it lacks,
// also when the Hub knows its position again.
func TestRebuild_StopsBetweenTwoAnswers(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	a, b, c := l.machine(), l.machine(), l.machine()
	a.mustWrite(text(noteA, "1"))
	b.mustPass()
	c.mustPass() // C is off from here.
	oldHub := l.backupHub()
	for i := range 12 {
		a.mustWrite(text(fmt.Sprintf("memory/right%d", i), "x"))
	}
	l.machines = l.machines[:2]
	l.passAll()
	l.machines = append(l.machines, c)
	rightHub := l.backupHub()

	// An administrator starts the Hub with an old database, and a machine writes there.
	l.restoreHub(oldHub)
	for i := range 6 {
		c.mustWrite(text(fmt.Sprintf("memory/big%d", i), strings.Repeat("x", 1900<<10)))
	}
	c.mustWrite(text(noteA, "written on the old Hub"))
	syncs := 0
	a.calls.Before = func(name string, _ proto.Message) error {
		if name == accountstoretest.Sync {
			if syncs++; syncs == 2 {
				return errLost
			}
		}
		return nil
	}
	require.ErrorIs(t, a.pass(context.Background()), errLost)
	a.calls.Before = nil
	assert.True(t, a.st().needsCopy)
	l.restoreHub(rightHub)
	l.passAll()
	assert.Equal(t, a.st().hash, b.st().hash)
	assert.Equal(t, a.value(noteA), b.value(noteA))
	assert.Len(t, b.st().objects, len(a.st().objects))
}

// A machine that cannot continue cannot finish the copy that it began, so its claim does not
// hold back the rebuild.
func TestRebuild_AnUnfinishedCopyOfTheSameMachineIsNoSource(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source, receiver := l.machine(), l.machine()
	source.mustWrite(text(noteA, strings.Repeat("x", seal.MaxChangeMessageSize*2/3)), text(noteB, "b"))
	source.mustWrite(text(noteC, strings.Repeat("x", seal.MaxChangeMessageSize*2/3)))
	receiver.store(func(txn *txn) error { txn.needsCopy = true; return nil })
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)
	source.failsAt("copy-page", 1)
	require.Error(t, source.pass(context.Background()))
	require.Len(t, l.Copies(), 1)
	source.store(func(txn *txn) error { txn.needsCopy = true; return nil })
	source.mustPass()
	l.passAll()
	assert.Equal(t, "b", receiver.value(noteB))
}
