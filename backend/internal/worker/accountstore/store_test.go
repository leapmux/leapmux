package accountstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore/accountstoretest"
)

const (
	connecting   = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_CONNECTING
	ready        = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_READY
	waitsFirst   = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_FIRST_COPY
	waitsForCopy = leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_WAITS_FOR_COPY
)

func (m *labMachine) status() leapmuxv1.AccountStoreStatus {
	return m.Level(context.Background()).GetStatus()
}

func TestChange_WithoutTheHub(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(1)[0]
	m.mustWrite(text(noteA, "one"), text("workspace/w1", "one"))
	m.offline = true

	outcome, err := m.writeNow("c1", text(noteB, "new"), text("workspace/w2", "first title"))
	require.NoError(t, err)
	assert.True(t, outcome.Waiting)
	assert.Len(t, outcome.Versions, 2)
	for name, object := range map[string]*leapmuxv1.StoredObject{
		"another text":                  text(noteA, "two"),
		"a deletion":                    deletion(noteA),
		"another title":                 text("workspace/w1", "two"),
		"a second title of a workspace": text("workspace/w2", "second title"),
	} {
		_, err := m.writeNow("c2", object)
		require.ErrorIs(t, err, ErrOffline, name)
		_, err = m.writeNow("c2", text(noteC, "a new one beside it"), object)
		require.ErrorIs(t, err, ErrOffline, "%s: a change arrives completely or not at all", name)
	}
	m.restart()
	view, err := m.View(context.Background())
	require.NoError(t, err)
	require.Len(t, view.Waiting(), 1, "a refused change leaves nothing")
	assert.Equal(t, "c1", view.Waiting()[0].ChangeID)
	assert.False(t, view.Waiting()[0].Confirmed)
	assert.EqualValues(t, 1, view.Level().GetWaitingChanges())
	assert.Equal(t, "(absent)", m.value(noteB), "a change that waits is no present object")

	repeated, err := m.writeNow("c1", text(noteB, "other text"))
	require.NoError(t, err)
	assert.True(t, repeated.Waiting)
	assert.Equal(t, "new", repeated.Versions[0].Object.GetWorkspace().GetTitle(), "a repeated ID returns the first result")

	m.offline = false
	m.mustPass()
	assert.Equal(t, "new", m.value(noteB))
	assert.Equal(t, "first title", m.value("workspace/w2"))
	assert.Zero(t, m.Level(context.Background()).GetWaitingChanges())
}

func TestChange_WhileTheMachineWaitsForACopy(t *testing.T) {
	t.Parallel()

	t.Run("for its first one", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		source := l.readyMachines(1)[0]
		source.mustWrite(text(noteA, "one"))
		m := l.machine()
		assert.Equal(t, connecting, m.status())
		require.ErrorIs(t, m.pass(context.Background()), ErrWaitsForCopy)
		assert.Equal(t, waitsFirst, m.status())
		outcome, err := m.writeNow("c1", text(noteB, "new"))
		require.NoError(t, err)
		assert.True(t, outcome.Waiting)
		assert.Equal(t, waitsFirst, m.status(), "an entry of this machine is no copy")
		_, err = m.writeNow("c2", deletion(noteB))
		require.NoError(t, err, "the object is not here, so there is nothing to delete")
		l.passAll()
		assert.Equal(t, ready, m.status())
		assert.Equal(t, "one", m.value(noteA))
		assert.Equal(t, "new", source.value(noteB))
	})

	t.Run("with an old one", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		l.passAll()
		old := m[1].backup()
		m[0].mustWrite(text(noteA, "two"))
		l.passAll()
		m[1].restore(old)
		_, err := m[1].writeNow("c1", text(noteA, "three"))
		require.ErrorIs(t, err, ErrWaitsForCopy)
		assert.Equal(t, waitsForCopy, m[1].status())
		assert.Equal(t, "one", m[1].value(noteA), "it shows what it has")
		outcome, err := m[1].writeNow("c2", text(noteB, "new"))
		require.NoError(t, err)
		assert.True(t, outcome.Waiting)
		assert.Len(t, m[1].st().outbox, 1)
		l.passAll()
		assert.Equal(t, "new", m[0].value(noteB))
	})
}

func TestChange_AConflict(t *testing.T) {
	t.Parallel()

	appendTo := func(value string) Build {
		return func(view View) ([]*leapmuxv1.StoredObject, error) {
			v, _ := view.Object(noteA)
			return []*leapmuxv1.StoredObject{text(noteA, v.Object.GetWorkspace().GetTitle()+value)}, nil
		}
	}
	// other writes before each of the first commits of a machine.
	other := func(m, by *labMachine, times int) {
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit && times > 0 {
				times--
				by.mustPass()
				by.mustWrite(text(noteA, by.value(noteA)+"+other"))
			}
			return nil
		})
	}

	t.Run("that the rules solve", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		other(m[0], m[1], maxAttempts-1)
		outcome, err := m[0].build("c1", appendTo("+mine"))
		require.NoError(t, err)
		want := "one" + strings.Repeat("+other", maxAttempts-1) + "+mine"
		assert.Equal(t, want, outcome.Versions[0].Object.GetWorkspace().GetTitle())
		m[1].mustPass()
		assert.Equal(t, want, m[1].value(noteA))
	})

	t.Run("that stays", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		m[0].mustWrite(text(noteA, "one"))
		other(m[0], m[1], maxAttempts)
		_, err := m[0].build("c1", appendTo("+mine"))
		require.ErrorIs(t, err, ErrConflict)
		assert.Empty(t, m[0].st().outbox)
		assert.NotContains(t, m[0].value(noteA), "mine")
	})

	t.Run("that the rules refuse", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(2)
		changeID := m[0].mustWrite(text(noteA, "one"))
		other(m[0], m[1], 1)
		refused := errors.New("the caller saw another version")
		_, err := m[0].build("c1", func(view View) ([]*leapmuxv1.StoredObject, error) {
			if v, _ := view.Object(noteA); v.ChangeID != changeID {
				return nil, refused
			}
			return []*leapmuxv1.StoredObject{text(noteA, "mine")}, nil
		})
		require.ErrorIs(t, err, refused)
		assert.Equal(t, "one+other", m[0].value(noteA))
		assert.Empty(t, m[0].st().outbox)
	})

	t.Run("a new machine in the meantime needs a key also", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		var late *labMachine
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit && late == nil {
				late = l.machine()
			}
			return nil
		})
		m.mustWrite(text(noteA, "one"))
		late.mustPass()
		assert.Equal(t, "one", late.value(noteA), "the change has a key for it, so it needs no copy")
	})
}

func TestChange_ARepeatedIDReturnsTheFirstResult(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	first, err := m[0].writeNow("c1", text(noteA, "one"), text(noteB, "one"))
	require.NoError(t, err)
	assert.True(t, first.Versions[0].ChangedAt.Equal(l.Now))
	m[1].mustPass()
	m[1].mustWrite(text(noteA, "two"))
	m[0].mustPass()
	never := func(View) ([]*leapmuxv1.StoredObject, error) {
		t.Error("a repeated ID does not ask the rules")
		return nil, nil
	}
	for _, each := range m { // Also on another machine.
		for range 2 {
			repeated, err := each.build("c1", never)
			require.NoError(t, err)
			require.Len(t, repeated.Versions, 2)
			assert.Equal(t, "one", repeated.Versions[0].Object.GetWorkspace().GetTitle(), "also when it is an earlier version now")
			assert.False(t, repeated.Versions[0].SupersededAt.IsZero())
			assert.True(t, repeated.Versions[1].SupersededAt.IsZero())
			assert.False(t, repeated.Waiting)
			each.restart()
		}
	}

	t.Run("after a lost answer", func(t *testing.T) {
		m[0].mustPass()
		m[0].failsAt("commit-answer", 1)
		_, err := m[0].writeNow("c2", text(noteC, "one"))
		require.ErrorIs(t, err, ErrUnknownResult)
		repeated, err := m[0].build("c2", never)
		require.NoError(t, err)
		assert.False(t, repeated.Waiting)
		assert.Equal(t, "one", m[0].value(noteC))
	})

	t.Run("while nobody knows the result", func(t *testing.T) {
		m[0].calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				return connect.NewError(connect.CodeUnavailable, "no answer")
			}
			return nil
		})
		for range 2 {
			_, err := m[0].writeNow("c3", text(noteC, "two"))
			require.ErrorIs(t, err, ErrUnknownResult)
			assert.Len(t, m[0].st().outbox, 1)
		}
		m[0].calls.SetBefore(nil)
		repeated, err := m[0].build("c3", never)
		require.NoError(t, err)
		assert.Len(t, repeated.Versions, 1)
	})
}

func TestChange_RefusesWhatTheStoreCannotHold(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(1)[0]
	many := make([]*leapmuxv1.StoredObject, contracts.MemoryLimitsObjectsPerChange+1)
	for i := range many {
		many[i] = text(fmt.Sprintf("memory/n%d", i), "x")
	}
	_, err := m.writeNow("c1", many...)
	require.ErrorIs(t, err, ErrTooLarge)
	_, err = m.writeNow("c1", text(noteA, strings.Repeat("x", seal.MaxChangeMessageSize)))
	require.ErrorIs(t, err, ErrTooLarge)
	_, err = m.writeNow("c1", text(noteA, "one"), text(noteA, "two"))
	require.ErrorContains(t, err, "twice")
	_, err = m.writeNow("c1", text("other/a", "one"))
	require.Error(t, err)
	_, err = m.Change(context.Background(), "a/b", nil)
	require.Error(t, err, "the ID of a change has no slash")
	assert.Empty(t, m.st().outbox)

	outcome, err := m.writeNow("c1")
	require.NoError(t, err)
	assert.Empty(t, outcome.Versions, "nothing to do is no error")
	outcome, err = m.writeNow("c1", deletion(noteA))
	require.NoError(t, err)
	assert.Empty(t, outcome.Versions)
	assert.Zero(t, l.Head().Position)

	l.CreateWorkspace("w1")
	l.DeleteWorkspace("w1")
	_, err = m.writeNow("c1", text("workspace/w1", "late"))
	require.ErrorIs(t, err, ErrWorkspaceGone)
	assert.Empty(t, m.st().outbox)
}

// The largest change must still fit into its envelope when it goes out again, because each
// object then has the ID and the time of its first commit also.
func TestChange_TheLargestOneCanGoOutAgain(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(1)[0]
	objects := make([]*leapmuxv1.StoredObject, contracts.MemoryLimitsObjectsPerChange)
	for i := range objects {
		objects[i] = text(fmt.Sprintf("memory/%064d", i), "")
	}
	total := 0
	for _, o := range objects {
		total += objectBytes(&state{}, o)
	}
	objects[0] = text(objects[0].GetObjectId(), strings.Repeat("x", maxChangeBytes-total-16))
	changeID := strings.Repeat("c", 64)
	_, err := m.writeNow(changeID, objects...)
	require.NoError(t, err)
	st := m.st()
	versions := make([]Version, 0, len(objects))
	for _, v := range st.objects {
		v.Object = proto.CloneOf(v.Object)
		v.Object.Revision, v.Object.ReplacesChangeId = 1<<40, strings.Repeat("r", 64)
		versions = append(versions, v)
	}
	rows := m.sendAgain(versions)
	require.Len(t, rows, 1)
	message, err := encodeChange(rows[0].changeID, rows[0].objects)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(message), seal.MaxChangeMessageSize)
}

// running starts the goroutine of the store, and ends it with the test.
func (m *labMachine) running(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := m.done
	go m.Run(ctx)
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done // The context of the test is over in a cleanup, so no helper can wait here.
		}
	}
	t.Cleanup(stop)
	return stop
}

func missingOf(count int) Build {
	return func(view View) ([]*leapmuxv1.StoredObject, error) {
		var objects []*leapmuxv1.StoredObject
		for i := range count {
			if objectID := fmt.Sprintf("memory/i%03d", i); !view.IsKnown(objectID) {
				objects = append(objects, text(objectID, "imported"))
			}
		}
		return objects, nil
	}
}

func TestChangeAll(t *testing.T) {
	t.Parallel()
	const most = contracts.MemoryLimitsObjectsPerChange
	const three = 2*most + 50

	t.Run("many objects make three changes", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		m.running(t)
		outcomes, err := m.ChangeAll(context.Background(), "import", missingOf(three))
		require.NoError(t, err)
		require.Len(t, outcomes, 3)
		assert.Equal(t, "import.1", outcomes[0].ChangeID)
		assert.Len(t, outcomes[0].Versions, most)
		assert.Len(t, outcomes[2].Versions, 50)
		again, err := m.ChangeAll(context.Background(), "import", missingOf(three))
		require.NoError(t, err)
		assert.Len(t, again, 3)
		assert.EqualValues(t, 3, m.Level(context.Background()).GetPosition(), "a repeated call writes nothing")
	})

	t.Run("a repeated call continues where the first one stopped", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		commits := 0
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				if commits++; commits > 1 {
					return connect.NewError(connect.CodeUnavailable, "no answer")
				}
			}
			return nil
		})
		stop := m.running(t)
		outcomes, err := m.ChangeAll(context.Background(), "import", missingOf(three))
		require.ErrorIs(t, err, ErrUnknownResult)
		assert.Len(t, outcomes, 1)
		stop()
		m.calls.SetBefore(nil)
		m.restart()
		m.running(t)
		outcomes, err = m.ChangeAll(context.Background(), "import", missingOf(three))
		require.NoError(t, err)
		assert.Len(t, outcomes, 3)
		assert.EqualValues(t, 3, m.Level(context.Background()).GetPosition())
		assert.Len(t, m.st().objects, three)
	})

	t.Run("without the Hub, all of them wait", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		m.offline = true
		stop := m.running(t)
		for range 2 {
			outcomes, err := m.ChangeAll(context.Background(), "import", missingOf(three))
			require.NoError(t, err)
			require.Len(t, outcomes, 3)
			assert.True(t, outcomes[2].Waiting)
		}
		stop()
		m.offline = false
		m.mustPass()
		assert.Len(t, m.st().objects, three)
	})

	t.Run("deletions count with the size of what they keep", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		for i := range 3 {
			m.mustWrite(large(fmt.Sprintf("memory/large-%d", i)))
		}
		m.running(t)
		outcomes, err := m.ChangeAll(context.Background(), "delete", func(view View) ([]*leapmuxv1.StoredObject, error) {
			var objects []*leapmuxv1.StoredObject
			for _, v := range view.Objects("memory/large") {
				if !v.Object.GetDeleted() {
					objects = append(objects, deletion(v.Object.GetObjectId()))
				}
			}
			return objects, nil
		})
		require.NoError(t, err)
		assert.Len(t, outcomes, 3, "each deleted object keeps its content for 30 days")
	})

	t.Run("ChangeAllBatches passes preceding committed outcomes including replayed retries", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		commits := 0
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				if commits++; commits == 2 {
					return connect.NewError(connect.CodeUnavailable, "no answer")
				}
			}
			return nil
		})
		stop := m.running(t)
		var firstPassCommitted []int
		outcomes, err := m.ChangeAllBatches(context.Background(), "batched", func(view View, committed []Outcome) ([]*leapmuxv1.StoredObject, error) {
			firstPassCommitted = append(firstPassCommitted, len(committed))
			return missingOf(most + 5)(view)
		})
		require.ErrorIs(t, err, ErrUnknownResult)
		require.Len(t, outcomes, 1)
		assert.Equal(t, []int{0, 1}, firstPassCommitted)
		stop()

		m.calls.SetBefore(nil)
		m.restart()
		m.running(t)
		var retryCommitted [][]string
		outcomes, err = m.ChangeAllBatches(context.Background(), "batched", func(view View, committed []Outcome) ([]*leapmuxv1.StoredObject, error) {
			ids := make([]string, len(committed))
			for i, o := range committed {
				ids[i] = o.ChangeID
			}
			retryCommitted = append(retryCommitted, ids)
			return missingOf(most + 5)(view)
		})
		require.NoError(t, err)
		require.Len(t, outcomes, 2)
		assert.Equal(t, [][]string{{"batched.1", "batched.2"}}, retryCommitted, "replayed batches skip build and pass their outcomes into the next batch")
	})
}

func TestRun_AWriteDuringACopyDoesNotWait(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	source := withLargeObjects(t, l, 5)
	receiver := l.machine()
	require.ErrorIs(t, receiver.pass(context.Background()), ErrWaitsForCopy)

	// The caller comes after the second page. Three chances to serve it follow before the end.
	pages, pagesAtTheAnswer := 0, 0
	answered, copied := make(chan error, 1), make(chan struct{})
	waits := l.clock.Trap().NewTimer(answerTimerTag)
	defer waits.Close()
	source.hook = func(step string) error {
		if step != "copy-page" {
			return nil
		}
		if pages++; pages == 2 {
			go func() {
				_, err := source.Change(context.Background(), "c1", func(View) ([]*leapmuxv1.StoredObject, error) {
					pagesAtTheAnswer = pages
					return []*leapmuxv1.StoredObject{text(noteA, "during the copy")}, nil
				})
				answered <- err
			}()
			waits.MustWait(context.Background()).MustRelease(context.Background())
		}
		if pages == 5 {
			close(copied)
		}
		return nil
	}
	source.running(t)
	source.Trigger()
	require.NoError(t, testutil.Receive(t, answered, "the caller must get its answer"))
	assert.Less(t, pagesAtTheAnswer, 5, "the answer came before the end of the copy")
	testutil.Receive(t, copied, "the copy must end")
	receiver.mustPass()
	assert.Equal(t, "during the copy", receiver.value(noteA))
}

func TestRun_Refresh(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[1].mustWrite(text(noteA, "one"))
	m[0].running(t)
	assert.Equal(t, "(absent)", m[0].value(noteA))
	m[0].Refresh(context.Background())
	assert.Equal(t, "one", m[0].value(noteA))

	t.Run("without the Hub, it returns at once", func(t *testing.T) {
		m[0].offline = true
		m[0].Refresh(context.Background())
		m[0].offline = false
	})

	t.Run("it does not wait for a Hub that hangs", func(t *testing.T) {
		called, release := make(chan struct{}), make(chan struct{})
		m[0].calls.SetBefore(func(string, proto.Message) error {
			close(called)
			<-release
			m[0].calls.SetBefore(nil)
			return nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			m[0].Refresh(ctx)
		}()
		testutil.Receive(t, called, "the call to the Hub")
		cancel()
		testutil.Receive(t, returned, "the end of the refresh")
		close(release)
	})
}

func TestRun_ACallerWaitsAtMostTenSeconds(t *testing.T) {
	t.Parallel()

	t.Run("for the answer to its change", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		called, release := make(chan struct{}), make(chan struct{})
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Commit {
				close(called)
				<-release
			}
			return nil
		})
		m.running(t)
		result := make(chan error, 1)
		go func() {
			_, err := m.Change(context.Background(), "c1", func(View) ([]*leapmuxv1.StoredObject, error) {
				return []*leapmuxv1.StoredObject{text(noteA, "one")}, nil
			})
			result <- err
		}()
		testutil.Receive(t, called, "the Hub must get the change")
		l.clock.Advance(answerTimeout).MustWait(context.Background())
		require.ErrorIs(t, testutil.Receive(t, result, "the caller must get an answer"), ErrUnknownResult)
		close(release)
		testutil.RequireEventually(t, func() bool { return m.Level(context.Background()).GetPosition() == 1 }, "the change must arrive")
		assert.Equal(t, "one", m.value(noteA), "the change went on without its caller")
	})

	t.Run("while the store cannot take it", func(t *testing.T) {
		t.Parallel()
		l := newTestLab(t)
		m := l.readyMachines(1)[0]
		called, release := make(chan struct{}), make(chan struct{})
		m.calls.SetBefore(func(call string, _ proto.Message) error {
			if call == accountstoretest.Sync {
				close(called)
				<-release
				m.calls.SetBefore(nil)
			}
			return nil
		})
		stop := m.running(t)
		m.Trigger()
		testutil.Receive(t, called, "the pass must start")
		trap := l.clock.Trap().NewTimer(answerTimerTag)
		defer trap.Close()
		result := make(chan error, 1)
		go func() {
			_, err := m.Change(context.Background(), "c1", func(View) ([]*leapmuxv1.StoredObject, error) {
				t.Error("the caller has its answer already")
				return nil, nil
			})
			result <- err
		}()
		trap.MustWait(context.Background()).MustRelease(context.Background())
		l.clock.Advance(answerTimeout).MustWait(context.Background())
		require.ErrorIs(t, testutil.Receive(t, result, "the caller must get an answer"), ErrOffline)
		close(release)
		stop()
		assert.Empty(t, m.st().outbox)
	})
}

func TestRun_Stops(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[1].mustWrite(text(noteA, "one"))
	called, release := make(chan struct{}), make(chan struct{})
	m[0].hook = func(step string) error {
		if step == "before-apply" {
			close(called)
			<-release
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go m[0].Run(ctx)
	m[0].Trigger()
	testutil.Receive(t, called, "the pass must start")
	cancel()
	close(release)
	testutil.Receive(t, m[0].done, "the store must stop in the middle of a pass")
	_, err := m[0].Change(context.Background(), "c1", nil)
	require.ErrorIs(t, err, ErrOffline)
	m[0].hook = nil
	m[0].restart()
	assert.Equal(t, m[0].st().position == 1, m[0].value(noteA) == "one", "the change and its position belong together")
	m[0].mustPass()
	assert.Equal(t, "one", m[0].value(noteA))
}

func TestRun_RepeatsAPass(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.machine()
	var fails atomic.Bool
	calls := make(chan struct{}, 10)
	m.calls.SetBefore(func(call string, _ proto.Message) error {
		if call != accountstoretest.Sync {
			return nil
		}
		calls <- struct{}{}
		if fails.Load() {
			return connect.NewError(connect.CodeUnavailable, "no answer")
		}
		return nil
	})
	resets := l.clock.Trap().TimerReset(passTimerTag)
	defer resets.Close()
	afterPass := func() time.Duration {
		t.Helper()
		testutil.Receive(t, calls, "the store must ask the Hub")
		reset := resets.MustWait(context.Background())
		reset.MustRelease(context.Background())
		return reset.Duration
	}
	m.running(t)
	m.Trigger()
	assert.Equal(t, passInterval, afterPass(), "a signal of the Hub can get lost, so a pass runs every 10 minutes")
	fails.Store(true)
	l.clock.Advance(passInterval).MustWait(context.Background())
	first := afterPass()
	assert.Less(t, first, 5*time.Second)
	l.clock.Advance(first).MustWait(context.Background())
	assert.Greater(t, afterPass(), first, "each failure waits longer")
	fails.Store(false)
	m.Trigger() // The connection is back.
	assert.Equal(t, passInterval, afterPass())
}

func TestStore_ANewOwner(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	l := newLab(t, b)
	m := l.readyMachines(1)[0]
	m.mustWrite(text(noteA, "of the first owner"))
	m.offline = true
	_, err := m.writeNow("c1", text(noteB, "waits"))
	require.NoError(t, err)
	m.offline = false
	m.calls.Keep = true

	second := accountstoretest.NewHub(t, b.hub, b.hubDB, "second-owner").Owner
	first := l.Owner
	l.Owner = second
	view, err := m.View(context.Background())
	require.NoError(t, err)
	assert.Empty(t, view.Objects(""), "nothing of the first owner shows")
	assert.Empty(t, view.Waiting())
	assert.Equal(t, connecting, view.Level().GetStatus())
	assert.Empty(t, m.Machines())
	versions, err := m.Versions(context.Background(), noteA)
	require.NoError(t, err)
	assert.Empty(t, versions)
	m.upToDate = true // As after a pass for the first owner.
	require.NoError(t, m.begin(context.Background()))
	assert.False(t, m.upToDate, "the last pass was for the first owner")
	require.Error(t, m.pass(context.Background()), "the Hub knows no machine of the second owner here")
	for _, req := range m.calls.Requests {
		assert.IsType(t, (*leapmuxv1.SyncAccountStoreRequest)(nil), req, "no text of the first owner goes out")
		assert.Zero(t, req.(*leapmuxv1.SyncAccountStoreRequest).GetHeld().GetPosition())
	}

	l.Owner = first
	m.mustPass()
	assert.Equal(t, "of the first owner", m.value(noteA))
	assert.Equal(t, "waits", m.value(noteB))

	t.Run("in the middle of a pass", func(t *testing.T) {
		m.calls.Requests = nil
		m.offline = true
		_, err := m.writeNow("c2", text(noteC, "of the first owner"))
		require.NoError(t, err)
		m.offline = false
		m.hook = func(step string) error {
			if step == "sync-answer" {
				l.Owner = second
			}
			return nil
		}
		require.ErrorIs(t, m.pass(context.Background()), errOwnerChanged)
		assert.Len(t, m.calls.Requests, 1, "no change goes out for another owner")
		m.hook, l.Owner = nil, first
	})
}

func TestStore_BeforeItKnowsItsOwner(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.machine()
	m.opts.Owner = func() userid.UserID { return userid.UserID{} }
	require.ErrorIs(t, m.pass(context.Background()), ErrNoOwner)
	assert.Equal(t, connecting, m.status())
	assert.Empty(t, m.Machines())
	_, err := m.View(context.Background())
	require.ErrorIs(t, err, ErrNoOwner)
	_, err = m.writeNow("c1", text(noteA, "one"))
	require.ErrorIs(t, err, ErrNoOwner)
	assert.False(t, sameOwner(userid.UserID{}, userid.UserID{}), "nobody is not the same as nobody")
	assert.Empty(t, View{}.Objects(""), "the zero view is an empty store")
	assert.Equal(t, leapmuxv1.AccountStoreStatus_ACCOUNT_STORE_STATUS_UNSPECIFIED, View{}.Level().GetStatus())
}

func TestStore_KeepsItsPlaceOverARestart(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(1)[0]
	m.mustWrite(text(noteA, "one"))
	m.mustWrite(text("workspace/w1", "one"))
	m.mustWrite(text(noteA, "two"))
	before := m.Level(context.Background())
	assert.EqualValues(t, 2, before.GetWorkspacePosition())
	assert.EqualValues(t, 3, before.GetMemoryPosition())
	m.restart()
	after := m.Level(context.Background())
	assert.Equal(t, connecting, after.GetStatus(), "it shows its copy, and it did not reach the Hub yet")
	after.Status = before.GetStatus()
	assert.True(t, proto.Equal(before, after))
	assert.Equal(t, "two", m.value(noteA))
	assert.Equal(t, []string{"one"}, m.earlier(noteA))
}

// Nobody knows whether the rows changed when the end of a transaction fails, so the store reads
// them again.
func TestStore_ReadsTheRowsAgainAfterAFailedCommit(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(1)[0]
	m.mustWrite(text(noteA, "one"))
	old := m.backup()
	m.mustWrite(text(noteA, "two"))
	require.NoError(t, m.begin(context.Background()))
	// Only the end of a transaction checks a deferred key.
	for _, statement := range []string{
		"CREATE TABLE parents (id INTEGER PRIMARY KEY)",
		"CREATE TABLE orphans (parent_id INTEGER REFERENCES parents(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER add_orphan AFTER UPDATE ON account_store BEGIN INSERT INTO orphans VALUES (1); END",
	} {
		_, err := m.db.Exec(statement)
		require.NoError(t, err)
	}
	require.ErrorContains(t, m.inTx(context.Background(), func(*txn) error { return nil }), "commit the account store")
	_, err := m.db.Exec("DROP TRIGGER add_orphan")
	require.NoError(t, err)
	restoreRows(t, m.db, old)
	assert.Equal(t, "one", m.value(noteA))
}

func TestStore_Subscribe(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.machine()
	var levels []*leapmuxv1.AccountStoreLevel
	unsubscribe := m.Subscribe(func(level *leapmuxv1.AccountStoreLevel) { levels = append(levels, level) })
	m.mustPass()
	require.NotEmpty(t, levels)
	assert.Equal(t, ready, levels[len(levels)-1].GetStatus())
	count := len(levels)
	m.mustPass()
	assert.Len(t, levels, count, "nothing changed")
	m.mustWrite(text(noteA, "one"))
	last := levels[len(levels)-1]
	assert.EqualValues(t, 1, last.GetPosition())
	assert.Zero(t, last.GetWaitingChanges())
	waited := false
	for _, level := range levels[count:] {
		waited = waited || level.GetWaitingChanges() == 1
	}
	assert.True(t, waited, "a change that nobody confirmed counts")
	unsubscribe()
	count = len(levels)
	m.mustWrite(text(noteA, "two"))
	assert.Len(t, levels, count)
}

func TestStore_Machines(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.readyMachines(2)
	m[0].mustWrite(text(noteA, "one"))
	byID := map[string]*leapmuxv1.AccountStoreMachine{}
	for _, machine := range m[0].Machines() {
		byID[machine.GetWorkerId()] = machine
	}
	require.Len(t, byID, 2)
	assert.True(t, byID[m[0].id].GetUpToDate(), "the last answer came before it applied its own change")
	assert.False(t, byID[m[1].id].GetUpToDate())
	assert.True(t, byID[m[1].id].GetHasCopy(), "the Hub still holds what it misses")
	assert.False(t, byID[m[0].id].GetOnlyCopy())
	assert.True(t, byID[m[1].id].GetLastContactAt().AsTime().Equal(l.Now))
	assert.False(t, byID[m[1].id].GetKeyChanged())
}

// Another call holds the goroutine of the store, so nobody looks at the repeated one in time.
func TestChange_ARepeatedCallWhileTheFirstOneWaits(t *testing.T) {
	t.Parallel()
	l := newTestLab(t)
	m := l.machine()
	m.mustPass()
	called, release := make(chan struct{}), make(chan struct{})
	m.calls.SetBefore(func(call string, _ proto.Message) error {
		if call == accountstoretest.Commit {
			close(called)
			<-release
		}
		return nil
	})
	m.running(t)
	change := func(changeID string) chan error {
		result := make(chan error, 1)
		go func() {
			_, err := m.Change(context.Background(), changeID, func(View) ([]*leapmuxv1.StoredObject, error) {
				return []*leapmuxv1.StoredObject{text("memory/"+changeID, "one")}, nil
			})
			result <- err
		}()
		return result
	}
	first := change("c1")
	testutil.Receive(t, called, "the Hub must get the change")
	l.clock.Advance(answerTimeout).MustWait(context.Background())
	require.ErrorIs(t, testutil.Receive(t, first, "an answer"), ErrUnknownResult)
	for changeID, want := range map[string]error{"c1": ErrUnknownResult, "c2": ErrOffline} {
		trap := l.clock.Trap().NewTimer(answerTimerTag)
		repeated := change(changeID)
		trap.MustWait(context.Background()).MustRelease(context.Background())
		trap.Close()
		l.clock.Advance(answerTimeout).MustWait(context.Background())
		assert.ErrorIs(t, testutil.Receive(t, repeated, "an answer"), want, changeID)
	}
	close(release)
	testutil.RequireEventually(t, func() bool { return m.Level(context.Background()).GetPosition() == 1 }, "the change must arrive")
	assert.Equal(t, "one", m.value("memory/c1"))
	assert.Equal(t, "(absent)", m.value("memory/c2"))
}
