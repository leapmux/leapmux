package storetest

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// accountLab is one user with their machines and a clock of the Hub.
type accountLab struct {
	t     *testing.T
	st    store.TestableStore
	owner userid.UserID
	now   time.Time
	ids   int
}

// accountMachine is what a Worker knows of its position.
type accountMachine struct {
	lab       *accountLab
	id        string
	position  uint64
	hash      seal.HistoryHash
	needsCopy bool
	proposed  *leapmuxv1.AccountStorePosition
	nudge     []string // Of the last call.
}

func (s *Suite) newAccountLab(t *testing.T, name string) *accountLab {
	t.Helper()
	st := s.NewStore(t)
	owner := userid.MustNew(SeedUser(t, st, name).ID)
	return &accountLab{t: t, st: st, owner: owner, now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
}

func (l *accountLab) machine() *accountMachine {
	l.t.Helper()
	return &accountMachine{lab: l, id: SeedWorker(l.t, l.st, l.owner.String()).ID}
}

// sortedMachines returns machines in the order of their IDs.
func (l *accountLab) sortedMachines(count int) []*accountMachine {
	l.t.Helper()
	machines := make([]*accountMachine, count)
	for i := range machines {
		machines[i] = l.machine()
	}
	slices.SortFunc(machines, func(a, b *accountMachine) int { return bytes.Compare([]byte(a.id), []byte(b.id)) })
	return machines
}

func (l *accountLab) nextID() string {
	l.ids++
	return fmt.Sprintf("change-%d", l.ids)
}

func (l *accountLab) activeIDs() []string {
	l.t.Helper()
	snapshot, err := l.st.Workers().InventorySnapshot(ctx, l.owner)
	require.NoError(l.t, err)
	return snapshot.WorkerIDs
}

func (l *accountLab) remove(m *accountMachine) {
	l.t.Helper()
	_, err := l.st.Workers().Deregister(ctx, store.DeregisterWorkerParams{ID: m.id, RegisteredBy: l.owner})
	require.NoError(l.t, err)
}

func (l *accountLab) onlyCopy(m *accountMachine) bool {
	l.t.Helper()
	var only bool
	require.NoError(l.t, l.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		only, err = store.IsOnlyAccountCopy(ctx, tx, l.owner, m.id, l.now)
		return err
	}))
	return only
}

// waiting returns the positions of the changes that the Hub holds.
func (l *accountLab) waiting() []uint64 {
	l.t.Helper()
	sizes, err := l.st.AccountStore().ListChangeSizes(ctx, l.owner, 0, 1<<20)
	require.NoError(l.t, err)
	return store.MapSlice(sizes, func(c store.AccountStoreChangeSize) uint64 { return c.Position })
}

// toClean returns the users of one batch of the cleanup.
func (l *accountLab) toClean(limit int64) []string {
	l.t.Helper()
	users, err := l.st.AccountStore().ListToClean(ctx, store.AccountStoreCleanupParams{
		ChangesBefore: l.now.Add(-store.AccountStoreRetention), CopiesBefore: l.now.Add(-store.AccountStoreRetention), ClaimsBefore: l.now.Add(-store.AccountCopyClaim), Limit: limit,
	})
	require.NoError(l.t, err)
	return store.MapSlice(users, userid.UserID.String)
}

// listedToClean reports whether the cleanup takes the account store of the user into its batch.
func (l *accountLab) listedToClean() bool {
	l.t.Helper()
	return slices.Contains(l.toClean(1000), l.owner.String())
}

// clean runs the hourly cleanup, and returns how many account stores it changed.
func (l *accountLab) clean() int64 {
	l.t.Helper()
	cleaned, err := store.CleanAccountStores(ctx, l.st, l.now)
	require.NoError(l.t, err)
	return cleaned
}

func (l *accountLab) copies() []store.AccountStoreCopy {
	l.t.Helper()
	copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
	require.NoError(l.t, err)
	return copies
}

func (l *accountLab) revisions(objectIDs ...string) map[string]store.AccountObjectRevision {
	l.t.Helper()
	rows, err := l.st.AccountStore().ListRevisions(ctx, l.owner, objectIDs)
	require.NoError(l.t, err)
	out := make(map[string]store.AccountObjectRevision, len(rows))
	for _, row := range rows {
		out[row.ObjectID] = row
	}
	return out
}

func wrappedAccountKey(fill byte) []byte {
	return bytes.Repeat([]byte{fill}, seal.WrappedChangeKeySize)
}

func sealedAccountChange(size int) []byte { return bytes.Repeat([]byte{7}, size) }

func accountObject(objectID string, revision uint64) *leapmuxv1.AccountChangeObject {
	return &leapmuxv1.AccountChangeObject{ObjectId: objectID, Revision: revision}
}

func accountPosition(position uint64, hash seal.HistoryHash) *leapmuxv1.AccountStorePosition {
	return &leapmuxv1.AccountStorePosition{Position: position, HistoryHash: hash[:]}
}

func (m *accountMachine) held() *leapmuxv1.AccountStorePosition {
	return accountPosition(m.position, m.hash)
}

func (m *accountMachine) caller() store.AccountStoreCaller {
	return store.AccountStoreCaller{UserID: m.lab.owner, WorkerID: m.id, Now: m.lab.now}
}

// ask makes one call of SyncAccountStore. edit changes the request.
func (m *accountMachine) ask(edit func(*leapmuxv1.SyncAccountStoreRequest)) *leapmuxv1.SyncAccountStoreResponse {
	m.lab.t.Helper()
	req := &leapmuxv1.SyncAccountStoreRequest{Held: m.held(), NeedsCopy: m.needsCopy, Proposed: m.proposed}
	if edit != nil {
		edit(req)
	}
	var resp *leapmuxv1.SyncAccountStoreResponse
	require.NoError(m.lab.t, m.lab.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		resp, m.nudge, err = store.SyncAccountStore(ctx, tx, m.caller(), req)
		return err
	}))
	assert.True(m.lab.t, resp.GetHubTime().AsTime().Equal(m.lab.now))
	return resp
}

// take moves the machine to the position of the next change.
func (m *accountMachine) take(change *leapmuxv1.SealedAccountChange) {
	m.lab.t.Helper()
	require.Equal(m.lab.t, m.position+1, change.GetPosition(), "no gap")
	m.position++
	m.hash = seal.NextHistoryHash(m.hash, change.GetChangeId(), change.GetCommittedAt().AsTime())
}

// sync takes over each change until the machine stands at the head.
func (m *accountMachine) sync() []string {
	m.lab.t.Helper()
	var taken []string
	for {
		changes := m.ask(nil).GetChanges()
		require.NotNil(m.lab.t, changes, "the Hub knows the history of this machine")
		for _, change := range changes.GetChanges() {
			m.take(change)
			taken = append(taken, change.GetChangeId())
		}
		if !changes.GetHasMore() && len(changes.GetChanges()) == 0 {
			return taken
		}
	}
}

func (m *accountMachine) request(objects ...*leapmuxv1.AccountChangeObject) *leapmuxv1.CommitAccountChangeRequest {
	req := &leapmuxv1.CommitAccountChangeRequest{ChangeId: m.lab.nextID(), Held: m.held(), Objects: objects, Sealed: sealedAccountChange(1 << 10)}
	for _, workerID := range m.lab.activeIDs() {
		req.Keys = append(req.Keys, &leapmuxv1.WrappedAccountKey{WorkerId: workerID, WrappedKey: wrappedAccountKey(1)})
	}
	return req
}

// writeWithout commits a new object without a key for another machine, and takes the change over.
func (m *accountMachine) writeWithout(withheld *accountMachine) {
	m.lab.t.Helper()
	req := m.request(accountObject("memory/"+id.Generate(), 1))
	req.Keys = slices.DeleteFunc(req.Keys, func(k *leapmuxv1.WrappedAccountKey) bool { return k.GetWorkerId() == withheld.id })
	req.WithheldWorkerIds = []string{withheld.id}
	require.NotNil(m.lab.t, m.send(req).GetCommitted())
	m.sync()
}

func (m *accountMachine) send(req *leapmuxv1.CommitAccountChangeRequest) *leapmuxv1.CommitAccountChangeResponse {
	m.lab.t.Helper()
	resp, err := m.trySend(req)
	require.NoError(m.lab.t, err)
	return resp
}

func (m *accountMachine) trySend(req *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error) {
	var resp *leapmuxv1.CommitAccountChangeResponse
	err := m.lab.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		resp, m.nudge, err = store.CommitAccountChange(ctx, tx, m.caller(), req)
		return err
	})
	return resp, err
}

// commit sends a change that must succeed. The machine does not take it over yet.
func (m *accountMachine) commit(objects ...*leapmuxv1.AccountChangeObject) *leapmuxv1.CommittedAccountChange {
	m.lab.t.Helper()
	resp := m.send(m.request(objects...))
	require.NotNil(m.lab.t, resp.GetCommitted(), "%v", resp)
	return resp.GetCommitted()
}

// write commits a new object and takes the change over.
func (m *accountMachine) write() {
	m.lab.t.Helper()
	m.commit(accountObject("memory/"+id.Generate(), 1))
	m.sync()
}

func (m *accountMachine) row() *leapmuxv1.AccountStoreWorker {
	m.lab.t.Helper()
	return m.rowIn(m.ask(nil))
}

func (m *accountMachine) rowIn(resp *leapmuxv1.SyncAccountStoreResponse) *leapmuxv1.AccountStoreWorker {
	m.lab.t.Helper()
	i := slices.IndexFunc(resp.GetWorkers(), func(w *leapmuxv1.AccountStoreWorker) bool { return w.GetWorkerId() == m.id })
	require.GreaterOrEqual(m.lab.t, i, 0, "each registered machine stands in the list")
	return resp.GetWorkers()[i]
}

// putPage sends one page of a copy of what m holds.
func (m *accountMachine) putPage(target *accountMachine, copyID string, page, pages uint32) *leapmuxv1.PutAccountCopyPageResponse {
	m.lab.t.Helper()
	req := &leapmuxv1.PutAccountCopyPageRequest{ForWorkerId: target.id, CopyId: copyID, Held: m.held(), Page: page, Pages: pages, Sealed: bytes.Repeat([]byte{byte(page)}, 1<<10)}
	if page == 1 {
		req.WrappedKey = wrappedAccountKey(9)
	}
	var resp *leapmuxv1.PutAccountCopyPageResponse
	require.NoError(m.lab.t, m.lab.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		resp, m.nudge, err = store.PutAccountCopyPage(ctx, tx, m.caller(), req)
		return err
	}))
	return resp
}

// takeCopy reads the copy that the Hub offers, and stands at its position.
func (m *accountMachine) takeCopy() *leapmuxv1.AccountCopyOffer {
	m.lab.t.Helper()
	offer := m.ask(nil).GetCopy()
	require.NotNil(m.lab.t, offer)
	for page := uint32(1); page <= offer.GetPages(); page++ {
		sealed, err := m.getPage(offer.GetCopyId(), page)
		require.NoError(m.lab.t, err)
		assert.Equal(m.lab.t, bytes.Repeat([]byte{byte(page)}, 1<<10), sealed)
	}
	m.position, m.hash, m.needsCopy = offer.GetHeld().GetPosition(), seal.HistoryHash(offer.GetHeld().GetHistoryHash()), false
	return offer
}

func (m *accountMachine) getPage(copyID string, page uint32) ([]byte, error) {
	var sealed []byte
	err := m.lab.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		sealed, err = store.GetAccountCopyPage(ctx, tx, m.caller(), copyID, page)
		return err
	})
	return sealed, err
}

func (m *accountMachine) rebuild(seenHead uint64, proposed *leapmuxv1.AccountStorePosition, objects ...*leapmuxv1.AccountChangeObject) bool {
	m.lab.t.Helper()
	var rebuilt bool
	require.NoError(m.lab.t, m.lab.st.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		rebuilt, m.nudge, err = store.RebuildAccountStore(ctx, tx, m.caller(), &leapmuxv1.RebuildAccountStoreRequest{
			Held: m.held(), Proposed: proposed, SeenHeadPosition: seenHead, Objects: objects,
		})
		return err
	}))
	return rebuilt
}

// SeedAccountChange gives the account store of ownerID one change with a new object, at
// the time at. The Worker workerID wrote it, and it holds nothing before the change.
func SeedAccountChange(t *testing.T, st store.Store, ownerID, workerID, objectID string, at time.Time) {
	t.Helper()
	owner := userid.MustNew(ownerID)
	snapshot, err := st.Workers().InventorySnapshot(ctx, owner)
	require.NoError(t, err)
	req := &leapmuxv1.CommitAccountChangeRequest{
		ChangeId: "seed-" + id.Generate(), Held: accountPosition(0, seal.HistoryHash{}), Sealed: sealedAccountChange(1 << 10),
		Objects: []*leapmuxv1.AccountChangeObject{accountObject(objectID, 1)},
		Keys: store.MapSlice(snapshot.WorkerIDs, func(id string) *leapmuxv1.WrappedAccountKey {
			return &leapmuxv1.WrappedAccountKey{WorkerId: id, WrappedKey: wrappedAccountKey(1)}
		}),
	}
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		resp, _, err := store.CommitAccountChange(ctx, tx, store.AccountStoreCaller{UserID: owner, WorkerID: workerID, Now: at}, req)
		if err == nil && resp.GetCommitted() == nil {
			return fmt.Errorf("the Hub refused the seed: %v", resp)
		}
		return err
	}))
}

// ConfirmAccountChanges lets a Worker state that it has every change.
func ConfirmAccountChanges(t *testing.T, st store.Store, ownerID, workerID string) {
	t.Helper()
	owner := userid.MustNew(ownerID)
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		head, err := tx.AccountStore().GetHead(ctx, owner)
		if err != nil {
			return err
		}
		_, _, err = store.SyncAccountStore(ctx, tx, store.AccountStoreCaller{UserID: owner, WorkerID: workerID, Now: time.Now()},
			&leapmuxv1.SyncAccountStoreRequest{Held: accountPosition(head.Position, head.Hash)})
		return err
	}))
}

func (s *Suite) testAccountStore(t *testing.T) {
	t.Run("the order", s.testAccountStoreOrder)
	t.Run("the deletion of changes", s.testAccountStoreDeletion)
	t.Run("where a Worker stands", s.testAccountStorePositions)
	t.Run("a full copy", s.testAccountStoreCopies)
	t.Run("a rebuild", s.testAccountStoreRebuild)
	t.Run("the only copy", s.testAccountStoreOnlyCopy)
}

func (s *Suite) testAccountStoreOrder(t *testing.T) {
	t.Run("a change gets the next position, and the hash covers it", func(t *testing.T) {
		l := s.newAccountLab(t, "store-order")
		a, b := l.machine(), l.machine()
		l.now = time.UnixMilli(1766700000123)
		first := a.send(func() *leapmuxv1.CommitAccountChangeRequest {
			req := a.request(accountObject("workspace/w1", 1))
			req.ChangeId = "change-1"
			return req
		}())
		assert.EqualValues(t, 1, first.GetCommitted().GetPosition())
		assert.True(t, first.GetCommitted().GetCommittedAt().AsTime().Equal(l.now))
		assert.ElementsMatch(t, []string{a.id, b.id}, a.nudge, "each machine reads the change, also the writer")
		head, err := l.st.AccountStore().GetHead(ctx, l.owner)
		require.NoError(t, err)
		// The vector of seal.NextHistoryHash, so each dialect and the Workers agree.
		assert.Equal(t, "1485fba7f0648ec97dc36ce08c14caaeda8c18482cbceda229360103690bee3b", hex.EncodeToString(head.Hash[:]))

		assert.Equal(t, []string{"change-1"}, b.sync())
		assert.Equal(t, head.Hash, b.hash)
		assert.EqualValues(t, 2, b.commit(accountObject("workspace/w1", 2)).GetPosition())
	})

	t.Run("a repeated change ID returns the first result", func(t *testing.T) {
		l := s.newAccountLab(t, "store-repeat")
		a := l.machine()
		l.machine()
		req := a.request(accountObject("memory/a", 1))
		first := a.send(req)
		l.now = l.now.Add(time.Hour)
		again := a.send(req)
		assert.Equal(t, first.GetCommitted().GetPosition(), again.GetCommitted().GetPosition())
		assert.True(t, first.GetCommitted().GetCommittedAt().AsTime().Equal(again.GetCommitted().GetCommittedAt().AsTime()))
		assert.Empty(t, a.nudge, "nothing changed")
		assert.Equal(t, []uint64{1}, l.waiting())
	})

	t.Run("a writer whose history the Hub does not know must synchronize", func(t *testing.T) {
		l := s.newAccountLab(t, "store-unknown")
		a := l.machine()
		l.machine()
		a.write()
		for name, held := range map[string]*leapmuxv1.AccountStorePosition{
			"above the head":                accountPosition(2, a.hash),
			"another hash at the head":      accountPosition(1, seal.HistoryHash{1}),
			"another hash at the beginning": accountPosition(0, seal.HistoryHash{1}),
		} {
			req := a.request(accountObject("memory/fits", 1))
			req.Held = held
			assert.NotNil(t, a.send(req).GetUnknownPosition(), name)
		}
		assert.Empty(t, l.revisions("memory/fits"))
	})

	t.Run("a change must have a key for exactly the active Workers", func(t *testing.T) {
		l := s.newAccountLab(t, "store-keys")
		a, b := l.machine(), l.machine()
		removed := l.machine()
		l.remove(removed)
		foreign := SeedWorker(t, l.st, SeedUser(t, l.st, "store-keys-other").ID)
		key := func(workerID string) *leapmuxv1.WrappedAccountKey {
			return &leapmuxv1.WrappedAccountKey{WorkerId: workerID, WrappedKey: wrappedAccountKey(1)}
		}
		for name, tc := range map[string]struct {
			keys     []*leapmuxv1.WrappedAccountKey
			withheld []string
			accepted bool
		}{
			"one Worker is missing":         {[]*leapmuxv1.WrappedAccountKey{key(a.id)}, nil, false},
			"a removed Worker":              {[]*leapmuxv1.WrappedAccountKey{key(a.id), key(b.id), key(removed.id)}, nil, false},
			"a Worker of another user":      {[]*leapmuxv1.WrappedAccountKey{key(a.id), key(b.id), key(foreign.ID)}, nil, false},
			"one Worker twice":              {[]*leapmuxv1.WrappedAccountKey{key(a.id), key(b.id), key(b.id)}, nil, false},
			"a key and a withheld key":      {[]*leapmuxv1.WrappedAccountKey{key(a.id), key(b.id)}, []string{b.id}, false},
			"a key that is withheld":        {[]*leapmuxv1.WrappedAccountKey{key(a.id)}, []string{b.id}, true},
			"each Worker, in another order": {[]*leapmuxv1.WrappedAccountKey{key(b.id), key(a.id)}, nil, true},
		} {
			req := a.request(accountObject("memory/"+id.Generate(), 1))
			req.Keys, req.WithheldWorkerIds = tc.keys, tc.withheld
			resp := a.send(req)
			assert.Equal(t, tc.accepted, resp.GetCommitted() != nil, name)
			assert.Equal(t, !tc.accepted, resp.GetWorkersChanged() != nil, name)
			a.sync()
		}
	})

	t.Run("an object needs the next revision", func(t *testing.T) {
		l := s.newAccountLab(t, "store-conflict")
		a := l.machine()
		l.machine()
		assert.Equal(t, []string{"memory/new"}, a.send(a.request(accountObject("memory/new", 2))).GetConflict().GetObjectIds(), "an object without a row has the revision 0")
		a.commit(accountObject("memory/a", 1), accountObject("memory/b", 1))
		a.sync()
		for _, revision := range []uint64{0, 1, 3} {
			conflict := a.send(a.request(accountObject("memory/a", 2), accountObject("memory/b", revision))).GetConflict()
			assert.Equal(t, []string{"memory/b"}, conflict.GetObjectIds(), "revision %d", revision)
		}
		assert.EqualValues(t, 1, l.revisions("memory/a")["memory/a"].Revision, "a refused change changes nothing")
		deletion := accountObject("memory/b", 2)
		deletion.Deleted = true
		a.commit(deletion)
		assert.Equal(t, store.AccountObjectRevision{ObjectID: "memory/b", Revision: 2, Deleted: true}, l.revisions("memory/b")["memory/b"])
		a.sync()
		a.commit(accountObject("memory/b", 3))
		assert.False(t, l.revisions("memory/b")["memory/b"].Deleted, "a deleted object can return")
	})

	t.Run("a deleted workspace gets no title", func(t *testing.T) {
		l := s.newAccountLab(t, "store-workspaces")
		a := l.machine()
		l.machine()
		deleted := SeedWorkspace(t, l.st, l.owner.String())
		other := SeedUser(t, l.st, "store-workspaces-other")
		foreign := SeedWorkspace(t, l.st, other.ID)
		a.commit(accountObject("workspace/"+deleted, 1))
		a.sync()
		_, err := l.st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: deleted, OwnerUserID: l.owner})
		require.NoError(t, err)

		missing := a.send(a.request(accountObject("workspace/"+deleted, 2), accountObject("workspace/"+foreign, 1), accountObject("memory/a", 1))).GetMissingWorkspaces()
		assert.ElementsMatch(t, []string{deleted, foreign}, missing.GetWorkspaceIds())
		assert.Empty(t, l.revisions("memory/a"))
		deletion := accountObject("workspace/"+deleted, 2)
		deletion.Deleted = true
		a.commit(deletion)
		a.sync()
		a.commit(accountObject("workspace/unknown-to-this-hub", 1))
	})

	t.Run("a removed Worker and a Worker of another user are no callers", func(t *testing.T) {
		l := s.newAccountLab(t, "store-callers")
		a, removed := l.machine(), l.machine()
		req := removed.request(accountObject("memory/a", 1))
		l.remove(removed)
		_, err := removed.trySend(req)
		require.ErrorIs(t, err, store.ErrAccountStoreCaller)
		foreign := &accountMachine{lab: l, id: SeedWorker(t, l.st, SeedUser(t, l.st, "store-callers-other").ID).ID}
		_, err = foreign.trySend(req)
		require.ErrorIs(t, err, store.ErrAccountStoreCaller)
		a.write()
	})

	t.Run("a deleted user has no account store", func(t *testing.T) {
		l := s.newAccountLab(t, "store-deleted-user")
		a, b := l.machine(), l.machine()
		a.write()
		b.needsCopy = true
		b.ask(nil)
		a.putPage(b, "copy-1", 1, 2)
		require.NoError(t, l.st.Workers().MarkAllDeletedByUser(ctx, l.owner))
		head, err := l.st.AccountStore().GetHead(ctx, l.owner)
		require.NoError(t, err)
		assert.Zero(t, head)
		assert.Empty(t, l.waiting())
		present, err := l.st.AccountStore().HasPresentObject(ctx, l.owner)
		require.NoError(t, err)
		assert.False(t, present)
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies)
		_, err = a.trySend(a.request(accountObject("memory/b", 1)))
		require.ErrorIs(t, err, store.ErrAccountStoreCaller)
	})

	t.Run("two commits at the same moment", func(t *testing.T) {
		for name, tc := range map[string]struct {
			second    string
			committed int
		}{
			"on one object":  {"memory/a", 1},
			"on two objects": {"memory/b", 2},
		} {
			t.Run(name, func(t *testing.T) {
				l := s.newAccountLab(t, "store-race")
				a, b := l.machine(), l.machine()
				requests := []*leapmuxv1.CommitAccountChangeRequest{a.request(accountObject("memory/a", 1)), b.request(accountObject(tc.second, 1))}
				responses, errs := make([]*leapmuxv1.CommitAccountChangeResponse, 2), make([]error, 2)
				var group sync.WaitGroup
				for i, m := range []*accountMachine{a, b} {
					group.Go(func() { responses[i], errs[i] = m.trySend(requests[i]) })
				}
				group.Wait()
				positions := map[uint64]bool{}
				conflicts := 0
				for i := range responses {
					require.NoError(t, errs[i])
					// The second writer holds the position 0, which the Hub still knows.
					if committed := responses[i].GetCommitted(); committed != nil {
						positions[committed.GetPosition()] = true
					} else {
						require.NotNil(t, responses[i].GetConflict())
						conflicts++
					}
				}
				assert.Len(t, positions, tc.committed)
				assert.Equal(t, 2-tc.committed, conflicts)
				assert.Len(t, a.sync(), tc.committed)
				b.sync()
				assert.Equal(t, a.hash, b.hash)
			})
		}
	})
}

func (s *Suite) testAccountStoreDeletion(t *testing.T) {
	t.Run("a change goes after the last confirmation", func(t *testing.T) {
		l := s.newAccountLab(t, "store-confirm")
		a, b := l.machine(), l.machine()
		a.write()
		a.write()
		assert.Equal(t, []uint64{1, 2}, l.waiting(), "the second machine never asked")
		assert.Len(t, b.ask(nil).GetChanges().GetChanges(), 2)
		assert.Equal(t, []uint64{1, 2}, l.waiting(), "an answer is no confirmation")
		b.sync()
		assert.Empty(t, l.waiting())
		head, err := l.st.AccountStore().GetHead(ctx, l.owner)
		require.NoError(t, err)
		assert.EqualValues(t, 2, head.DroppedPosition)
		assert.Equal(t, a.hash, head.DroppedHash)
		a.write()
		assert.Equal(t, []uint64{3}, l.waiting(), "the positions go on")
	})

	t.Run("one Worker alone leaves nothing behind", func(t *testing.T) {
		l := s.newAccountLab(t, "store-alone")
		a := l.machine()
		a.write()
		a.write()
		assert.Empty(t, l.waiting())
	})

	t.Run("without a machine, nobody can read a change any more", func(t *testing.T) {
		l := s.newAccountLab(t, "store-no-machine")
		a, b := l.machine(), l.machine()
		a.write()
		l.remove(a)
		assert.Len(t, l.waiting(), 1)
		l.remove(b)
		assert.Empty(t, l.waiting())
	})

	t.Run("a removed Worker holds nothing back", func(t *testing.T) {
		l := s.newAccountLab(t, "store-removed")
		a, b := l.machine(), l.machine()
		a.write()
		l.remove(b)
		assert.Empty(t, l.waiting())
	})

	t.Run("the oldest changes go after 30 days, and never with a gap", func(t *testing.T) {
		l := s.newAccountLab(t, "store-age")
		a, second, fourth := l.machine(), l.machine(), l.machine()
		start := l.now
		for i, day := range []int{0, 1, 20, 2, 40} { // The clock of the Hub goes back once.
			l.now = start.AddDate(0, 0, day)
			a.write()
			switch i + 1 {
			case 2:
				second.sync()
				fourth.sync()
			case 4:
				fourth.sync()
			}
		}
		for _, tc := range []struct {
			day  int
			want []uint64
		}{
			{40, []uint64{3, 4, 5}},
			// The fourth change has the time of day 2, so it is too old. The one before it is not.
			{49, []uint64{3, 4, 5}},
			// The second machine needs a full copy now, so it holds nothing back.
			{51, []uint64{5}},
			{71, []uint64{}},
		} {
			l.now = start.AddDate(0, 0, tc.day)
			_, err := store.CleanAccountStores(ctx, l.st, l.now)
			require.NoError(t, err)
			assert.Equal(t, tc.want, l.waiting(), "day %d", tc.day)
		}
		cleaned, err := store.CleanAccountStores(ctx, l.st, l.now)
		require.NoError(t, err)
		assert.Zero(t, cleaned, "nothing is left to do")
		assert.NotNil(t, a.ask(nil).GetChanges(), "it stands at the last deleted change")
		assert.NotNil(t, second.ask(nil).GetWaitForCopy())
		assert.NotNil(t, fourth.ask(nil).GetWaitForCopy())
	})

	t.Run("a change that no active machine has stays, also after 30 days", func(t *testing.T) {
		l := s.newAccountLab(t, "store-only-at-the-hub")
		a, b := l.machine(), l.machine()
		a.write()
		b.sync()
		a.write()
		assert.False(t, l.onlyCopy(a), "the Hub holds what the other machine misses")
		l.remove(a)
		l.now = l.now.AddDate(0, 0, 31)
		cleaned, err := store.CleanAccountStores(ctx, l.st, l.now)
		require.NoError(t, err)
		assert.Zero(t, cleaned)
		listed, err := l.st.AccountStore().ListToClean(ctx, store.AccountStoreCleanupParams{ChangesBefore: l.now, CopiesBefore: l.now, ClaimsBefore: l.now, Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, listed, "a user with nothing to clean must not take the place of another one")
		assert.Len(t, b.sync(), 1)
		assert.Empty(t, l.waiting())
	})

	t.Run("a change stays while its only holder cannot open a later one", func(t *testing.T) {
		l := s.newAccountLab(t, "store-incomplete")
		writer, holder, silent := l.machine(), l.machine(), l.machine()
		writer.write()
		holder.sync()
		writer.writeWithout(holder)
		l.remove(writer)
		assert.Equal(t, []uint64{1, 2}, l.waiting())
		l.now = l.now.AddDate(0, 0, 31)
		assert.False(t, l.listedToClean(), "a user with nothing to clean must not take the place of another one")
		assert.Zero(t, l.clean())
		assert.Equal(t, []uint64{1, 2}, l.waiting(), "the holder cannot send the first change to anybody")
		assert.Len(t, silent.sync(), 2)
		assert.Empty(t, l.waiting())
	})

	t.Run("a machine that needs a copy can still take over the changes that only the Hub has", func(t *testing.T) {
		l := s.newAccountLab(t, "store-left-twice")
		a, b := l.machine(), l.machine()
		a.write()
		l.remove(a)
		b.needsCopy = true
		for range 2 { // The first answer gets lost.
			assert.Len(t, b.ask(nil).GetRebuild().GetLeft(), 1)
		}
	})

	t.Run("above 64 MiB, the oldest changes go", func(t *testing.T) {
		l := s.newAccountLab(t, "store-size")
		a, second := l.machine(), l.machine()
		const size = 2 << 20
		count := store.MaxAccountStoreWaitingBytes / size
		for i := range count + 2 {
			if i == 2 {
				second.sync()
			}
			req := a.request(accountObject(fmt.Sprintf("memory/o%d", i), 1))
			req.Sealed = sealedAccountChange(size)
			require.NotNil(t, a.send(req).GetCommitted())
			a.sync()
		}
		waiting := l.waiting()
		require.Len(t, waiting, count)
		assert.EqualValues(t, 3, waiting[0])
		// One more change deletes the third one. Then nobody can continue from the second.
		a.write()
		assert.Empty(t, l.waiting())
		assert.NotNil(t, second.ask(nil).GetWaitForCopy())
	})

	t.Run("an answer holds at most 8 MiB", func(t *testing.T) {
		l := s.newAccountLab(t, "store-answer")
		a, b := l.machine(), l.machine()
		for i := range 5 {
			req := a.request(accountObject(fmt.Sprintf("memory/o%d", i), 1))
			req.Sealed = sealedAccountChange(2 << 20)
			require.NotNil(t, a.send(req).GetCommitted())
		}
		first := b.ask(nil).GetChanges()
		assert.Len(t, first.GetChanges(), store.MaxAccountStoreAnswerBytes/(2<<20))
		assert.True(t, first.GetHasMore())
		assert.Len(t, b.sync(), 5)
	})
}

func (s *Suite) testAccountStorePositions(t *testing.T) {
	t.Run("the Hub knows each position from the last dropped one to the head", func(t *testing.T) {
		l := s.newAccountLab(t, "store-known")
		a := l.machine()
		offline := l.machine()
		var history []accountMachine
		for range 4 {
			history = append(history, *a)
			a.write()
		}
		history = append(history, *a)
		// Everything up to 2 goes.
		*offline = accountMachine{lab: l, id: offline.id, position: 2, hash: history[2].hash}
		offline.ask(nil)
		require.Equal(t, []uint64{3, 4}, l.waiting())
		for position, state := range history {
			probe := state
			probe.id = a.id
			changes := probe.ask(nil).GetChanges()
			if position < 2 {
				assert.Nil(t, changes, "position %d lies below the last dropped one", position)
				continue
			}
			require.NotNil(t, changes, "position %d", position)
			assert.Len(t, changes.GetChanges(), 4-position, "position %d", position)
			probe.hash = seal.HistoryHash{1}
			assert.Nil(t, probe.ask(nil).GetChanges(), "position %d with another history", position)
		}
	})

	t.Run("a Worker that cannot continue needs a copy, and the others hear of it once", func(t *testing.T) {
		l := s.newAccountLab(t, "store-needs")
		a, b := l.machine(), l.machine()
		a.write()
		b.sync()
		b.needsCopy = true
		assert.NotNil(t, b.ask(nil).GetWaitForCopy(), "also with a known position")
		assert.Equal(t, []string{a.id}, b.nudge)
		b.ask(nil)
		assert.Empty(t, b.nudge)
		row := b.rowIn(a.ask(nil))
		assert.True(t, row.GetWantsCopy())
		assert.False(t, row.GetHasCopy())
		assert.False(t, row.GetUpToDate())
		b.needsCopy = false
		require.NotNil(t, b.ask(nil).GetChanges(), "it can continue again")
		assert.False(t, b.rowIn(a.ask(nil)).GetWantsCopy())
	})

	t.Run("the list says how far each Worker is", func(t *testing.T) {
		l := s.newAccountLab(t, "store-list")
		a, b := l.machine(), l.machine()
		a.write()
		l.now = l.now.Add(time.Minute)
		resp := a.ask(nil)
		row, other := a.rowIn(resp), b.rowIn(resp)
		assert.True(t, row.GetHasCopy() && row.GetUpToDate())
		assert.True(t, row.GetLastContactAt().AsTime().Equal(l.now))
		assert.Len(t, row.GetKeys().GetP521(), 133)
		assert.True(t, other.GetHasCopy(), "the Hub still holds what it misses")
		assert.False(t, other.GetUpToDate())
		assert.Nil(t, other.GetLastContactAt(), "it never asked")
	})

	t.Run("a proposed position counts after a lost answer", func(t *testing.T) {
		l := s.newAccountLab(t, "store-proposed")
		a := l.machine()
		l.machine()
		a.write()
		held := a.held()
		a.write()
		proposed := a.held()
		a.position, a.hash = held.GetPosition(), seal.HistoryHash(held.GetHistoryHash())
		a.needsCopy, a.proposed = true, proposed
		resp := a.ask(nil)
		assert.True(t, resp.GetProposalAccepted())
		assert.NotNil(t, resp.GetChanges())
		a.proposed = accountPosition(9, seal.HistoryHash{9})
		resp = a.ask(nil)
		assert.False(t, resp.GetProposalAccepted())
		assert.Nil(t, resp.GetChanges())
	})

	t.Run("the deleted workspaces", func(t *testing.T) {
		l := s.newAccountLab(t, "store-deleted-workspaces")
		a := l.machine()
		l.machine()
		titled, untitled, live := SeedWorkspace(t, l.st, l.owner.String()), SeedWorkspace(t, l.st, l.owner.String()), SeedWorkspace(t, l.st, l.owner.String())
		foreign := SeedWorkspace(t, l.st, SeedUser(t, l.st, "store-deleted-other").ID)
		a.commit(accountObject("workspace/"+titled, 1), accountObject("workspace/"+live, 1))
		a.sync()
		list := func(ids ...string) []string {
			return a.ask(func(req *leapmuxv1.SyncAccountStoreRequest) { req.UntitledWorkspaceIds = ids }).GetChanges().GetDeletedWorkspaceIds()
		}
		assert.Empty(t, list(untitled, live, "no-row"))
		for _, workspaceID := range []string{titled, untitled} {
			_, err := l.st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: workspaceID, OwnerUserID: l.owner})
			require.NoError(t, err)
		}
		require.NoError(t, l.st.TestHelper().SetDeletedAt(ctx, store.EntityWorkspaces, titled, l.now.AddDate(0, 0, -60)))
		require.NoError(t, l.st.TestHelper().SetDeletedAt(ctx, store.EntityWorkspaces, untitled, l.now.AddDate(0, 0, -60)))
		assert.Equal(t, []string{titled}, list())
		assert.ElementsMatch(t, []string{titled, untitled}, list(untitled, titled, live, foreign, "no-row"))

		deleted, err := l.st.Cleanup().HardDeleteWorkspacesBefore(ctx, l.now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, deleted, "the row stays while the title is not deleted")
		assert.Equal(t, []string{titled}, list(untitled), "a workspace without a row is unknown, and not deleted")
		deletion := accountObject("workspace/"+titled, 2)
		deletion.Deleted = true
		a.commit(deletion)
		a.sync()
		assert.Empty(t, list())
		deleted, err = l.st.Cleanup().HardDeleteWorkspacesBefore(ctx, l.now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, deleted)
	})
}

func (s *Suite) testAccountStoreCopies(t *testing.T) {
	// waiting gives a machine that needs a copy, beside two sources at the head.
	waiting := func(t *testing.T, name string) (l *accountLab, a, b, w *accountMachine) {
		t.Helper()
		l = s.newAccountLab(t, name)
		a, b, w = l.machine(), l.machine(), l.machine()
		a.write()
		b.sync()
		w.needsCopy = true
		require.NotNil(t, w.ask(nil).GetWaitForCopy())
		return l, a, b, w
	}

	t.Run("a complete copy brings a Worker to its position", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-complete")
		assert.NotNil(t, a.putPage(w, "copy-1", 1, 2).GetStored())
		assert.Empty(t, a.nudge)
		assert.False(t, w.rowIn(b.ask(nil)).GetWantsCopy(), "a copy is on its way")
		assert.False(t, w.rowIn(a.ask(nil)).GetHasCopy())
		assert.NotNil(t, w.ask(nil).GetWaitForCopy(), "an unfinished copy is no copy")
		_, err := w.getPage("copy-1", 1)
		require.ErrorIs(t, err, store.ErrNotFound)

		b.write() // The claim holds the changes after its position.
		a.sync()
		assert.Equal(t, []uint64{2}, l.waiting())
		a.position, a.hash = 1, seal.HistoryHash(w.copyHash(t))
		assert.NotNil(t, a.putPage(w, "copy-1", 2, 2).GetStored(), "a newer change does not matter")
		assert.Equal(t, []string{w.id}, a.nudge)
		assert.True(t, w.rowIn(b.ask(nil)).GetHasCopy())
		_, err = b.getPage("copy-1", 1)
		require.ErrorIs(t, err, store.ErrNotFound, "only the receiver reads the copy")
		_, err = w.getPage("copy-2", 1)
		require.ErrorIs(t, err, store.ErrNotFound)

		offer := w.takeCopy()
		assert.EqualValues(t, 1, offer.GetHeld().GetPosition())
		assert.Equal(t, wrappedAccountKey(9), offer.GetWrappedKey())
		assert.Len(t, w.sync(), 1, "the change after the copy")
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies, "the confirmed copy goes")
	})

	t.Run("a source that stopped sees that its receiver still waits", func(t *testing.T) {
		l := s.newAccountLab(t, "copy-stopped")
		a, b, w := l.machine(), l.machine(), l.machine()
		for _, m := range []*accountMachine{a, b} {
			m.sync()
		}
		w.needsCopy = true
		w.ask(nil)
		require.NotNil(t, a.putPage(w, "copy-1", 1, 2).GetStored())
		assert.True(t, w.rowIn(a.ask(nil)).GetWantsCopy(), "only this source can replace its copy at once")
		assert.False(t, w.rowIn(b.ask(nil)).GetWantsCopy())
		require.NotNil(t, a.putPage(w, "copy-2", 1, 1).GetStored())
		assert.False(t, w.rowIn(a.ask(nil)).GetWantsCopy())
	})

	t.Run("a claim keeps another source away for 10 minutes", func(t *testing.T) {
		_, a, b, w := waiting(t, "copy-claim")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 3).GetStored())
		assert.NotNil(t, b.putPage(w, "copy-2", 1, 3).GetStop())
		assert.NotNil(t, b.putPage(w, "copy-1", 2, 3).GetStop(), "another source cannot continue it")
		assert.NotNil(t, a.putPage(w, "copy-3", 1, 1).GetStored(), "the same source replaces its own one at once")
		assert.NotNil(t, b.putPage(w, "copy-4", 1, 1).GetStop(), "a complete copy waits")

		var l *accountLab
		l, a, b, w = waiting(t, "copy-claim-late")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 3).GetStored())
		l.now = l.now.Add(store.AccountCopyClaim)
		assert.NotNil(t, b.putPage(w, "copy-2", 1, 3).GetStop(), "exactly 10 minutes old")
		l.now = l.now.Add(time.Millisecond)
		assert.True(t, w.rowIn(b.ask(nil)).GetWantsCopy())
		assert.NotNil(t, b.putPage(w, "copy-2", 1, 3).GetStored())
		assert.NotNil(t, a.putPage(w, "copy-1", 2, 3).GetStop(), "the first source lost its claim")
	})

	t.Run("only a Worker that waits gets a page", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-target")
		assert.NotNil(t, a.putPage(b, "copy-1", 1, 1).GetStop())
		assert.NotNil(t, a.putPage(&accountMachine{lab: l, id: "no-such-worker"}, "copy-1", 1, 1).GetStop())
		assert.NotNil(t, a.putPage(w, "copy-1", 2, 2).GetStop(), "the first page is the claim")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 3).GetStored())
		assert.NotNil(t, a.putPage(w, "copy-1", 2, 4).GetStop(), "another number of pages")
	})

	t.Run("a copy of an unknown position starts again", func(t *testing.T) {
		_, a, b, w := waiting(t, "copy-unknown")
		stranger := *a
		stranger.hash = seal.HistoryHash{1}
		assert.NotNil(t, stranger.putPage(w, "copy-1", 1, 2).GetStartAgain())

		require.NotNil(t, b.putPage(w, "copy-2", 1, 2).GetStored())
		// The Hub returned from a backup, and another machine starts the order again.
		a.position += 5
		require.True(t, a.rebuild(1, accountPosition(7, seal.HistoryHash{7})))
		assert.NotNil(t, b.putPage(w, "copy-2", 2, 2).GetStop(), "the rebuild deleted the claim")
		assert.NotNil(t, b.putPage(w, "copy-3", 1, 2).GetStartAgain(), "the new order does not know its position")
	})

	t.Run("a copy that lost its position does not go on", func(t *testing.T) {
		l, a, _, w := waiting(t, "copy-expired")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 2).GetStored())
		started := *a
		a.write()
		a.write()
		l.now = l.now.Add(store.AccountStoreRetention + time.Hour)
		_, err := store.CleanAccountStores(ctx, l.st, l.now)
		require.NoError(t, err)
		assert.NotNil(t, started.putPage(w, "copy-1", 2, 2).GetStop(), "the cleanup deleted the claim")
	})

	t.Run("a refused copy goes, and the others hear of it", func(t *testing.T) {
		_, a, b, w := waiting(t, "copy-refused")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		refuse := func(copyID string) *leapmuxv1.SyncAccountStoreResponse {
			return w.ask(func(req *leapmuxv1.SyncAccountStoreRequest) { req.RefusedCopyId = copyID })
		}
		assert.NotNil(t, refuse("copy-0").GetCopy(), "another ID deletes nothing")
		assert.NotNil(t, refuse("copy-1").GetWaitForCopy())
		assert.ElementsMatch(t, []string{a.id, b.id}, w.nudge)
		assert.NotNil(t, b.putPage(w, "copy-2", 1, 1).GetStored())
	})

	t.Run("a copy with the largest number of pages", func(t *testing.T) {
		_, a, _, w := waiting(t, "copy-pages")
		for page := uint32(1); page <= store.MaxAccountCopyPages; page++ {
			require.NotNil(t, a.putPage(w, "copy-1", page, store.MaxAccountCopyPages).GetStored())
			// A page whose answer did not arrive comes again.
			if page == 5 {
				require.NotNil(t, a.putPage(w, "copy-1", page, store.MaxAccountCopyPages).GetStored())
			}
		}
		assert.EqualValues(t, store.MaxAccountCopyPages, w.takeCopy().GetPages())
	})

	t.Run("the cleanup deletes an old copy", func(t *testing.T) {
		l, a, _, w := waiting(t, "copy-cleanup")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		for _, tc := range []struct {
			after time.Duration
			want  int
		}{{store.AccountCopyClaim + time.Minute, 1}, {store.AccountStoreRetention - time.Minute, 1}, {store.AccountStoreRetention + time.Minute, 0}} {
			_, err := store.CleanAccountStores(ctx, l.st, l.now.Add(tc.after))
			require.NoError(t, err)
			copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
			require.NoError(t, err)
			assert.Len(t, copies, tc.want, "%v", tc.after)
		}
		require.NotNil(t, a.putPage(w, "copy-2", 1, 2).GetStored())
		_, err := store.CleanAccountStores(ctx, l.st, l.now.Add(store.AccountCopyClaim+time.Minute))
		require.NoError(t, err)
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies, "an unfinished one goes after 10 minutes")
	})

	t.Run("the cleanup keeps a copy that no machine confirmed", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-only")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		l.remove(a)
		l.remove(b)
		l.now = l.now.Add(2 * store.AccountStoreRetention)
		users, err := l.st.AccountStore().ListToClean(ctx, store.AccountStoreCleanupParams{ChangesBefore: l.now, CopiesBefore: l.now, ClaimsBefore: l.now, Limit: 1000})
		require.NoError(t, err)
		assert.NotContains(t, users, l.owner, "it takes no place in a batch of the cleanup")
		_, err = store.CleanAccountStores(ctx, l.st, l.now)
		require.NoError(t, err)
		assert.True(t, l.onlyCopy(w), "the removal of its receiver loses it")
		w.takeCopy()
		w.sync()
	})

	t.Run("a batch of the cleanup has each user once", func(t *testing.T) {
		l := s.newAccountLab(t, "copy-batch")
		other := &accountLab{t: t, st: l.st, owner: userid.MustNew(SeedUser(t, l.st, "copy-batch-other").ID), now: l.now}
		for _, lab := range []*accountLab{l, other} {
			source, receiver := lab.machine(), lab.machine()
			lab.machine() // It never asks, so the change waits.
			source.write()
			receiver.needsCopy = true
			receiver.ask(nil)
			require.NotNil(t, source.putPage(receiver, "copy-1", 1, 1).GetStored())
		}
		l.now = l.now.Add(store.AccountStoreRetention + time.Hour)
		assert.ElementsMatch(t, []string{l.owner.String(), other.owner.String()}, l.toClean(2), "each of them has an old change and an old copy")
		assert.Len(t, l.toClean(1), 1)
		assert.EqualValues(t, 2, l.clean())
		assert.Empty(t, l.toClean(2))
	})

	t.Run("the cleanup keeps a copy while the machine that confirmed it cannot open a later change", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-incomplete")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		a.writeWithout(b)
		l.remove(a)
		l.now = l.now.Add(store.AccountStoreRetention + time.Hour)
		assert.False(t, l.listedToClean(), "it takes no place in a batch of the cleanup")
		assert.Zero(t, l.clean())
		require.Len(t, l.copies(), 1, "the other machine can send no copy")
		w.takeCopy()
		assert.Len(t, w.sync(), 1)
	})

	t.Run("the cleanup keeps such a copy also when it cleans something else of the same user", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-incomplete-claim")
		other := l.machine()
		other.needsCopy = true
		other.ask(nil)
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		require.NotNil(t, b.putPage(other, "claim", 1, 2).GetStored())
		a.writeWithout(b)
		l.remove(a)
		l.now = l.now.Add(store.AccountStoreRetention + time.Hour)
		assert.True(t, l.listedToClean(), "the unfinished copy of the other machine is old")
		assert.EqualValues(t, 1, l.clean())
		require.Len(t, l.copies(), 1)
		assert.Equal(t, w.id, l.copies()[0].ForWorkerID, "the machine that confirmed this copy can send no other one")
		w.takeCopy()
		assert.Len(t, w.sync(), 1)
	})

	t.Run("the cleanup deletes a copy that nobody can use, also without a machine that has everything", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-below")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		a.write()
		l.now = l.now.Add(store.AccountStoreRetention + time.Hour)
		a.ask(nil)
		require.Empty(t, l.waiting(), "the change after the copy is gone, so nobody can continue from the copy")
		l.remove(a)
		assert.True(t, l.listedToClean(), "the list and the cleanup agree")
		assert.EqualValues(t, 1, l.clean())
		assert.Empty(t, l.copies())
		assert.False(t, l.listedToClean())
		assert.NotNil(t, b.ask(nil).GetRebuild())
	})

	t.Run("the removal of a source leaves a complete copy", func(t *testing.T) {
		l, a, b, w := waiting(t, "copy-source")
		require.NotNil(t, a.putPage(w, "copy-1", 1, 1).GetStored())
		l.remove(a)
		w.takeCopy()
		w.sync()

		w.needsCopy = true
		w.ask(nil)
		require.NotNil(t, b.putPage(w, "copy-2", 1, 2).GetStored())
		l.remove(b)
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies, "nobody can finish it")
	})
}

// copyHash is the hash of the copy that waits for m.
func (m *accountMachine) copyHash(t *testing.T) []byte {
	t.Helper()
	copies, err := m.lab.st.AccountStore().ListCopies(ctx, m.lab.owner)
	require.NoError(t, err)
	i := slices.IndexFunc(copies, func(c store.AccountStoreCopy) bool { return c.ForWorkerID == m.id })
	require.GreaterOrEqual(t, i, 0)
	return copies[i].Hash[:]
}

func (s *Suite) testAccountStoreRebuild(t *testing.T) {
	t.Run("a Worker above the head starts the order again", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-above")
		a, b := l.machine(), l.machine()
		a.commit(accountObject("memory/old", 1), accountObject("workspace/w1", 1))
		b.sync()
		a.position, a.hash = 4, seal.HistoryHash{4}
		step := a.ask(nil).GetRebuild()
		require.NotNil(t, step)
		assert.EqualValues(t, 1, step.GetHeadPosition())
		require.Len(t, step.GetLeft(), 1, "it takes over what the Hub still holds")
		assert.Equal(t, wrappedAccountKey(1), step.GetLeft()[0].GetWrappedKey())
		assert.Empty(t, a.ask(func(req *leapmuxv1.SyncAccountStoreRequest) { req.LeftAfter = 1 }).GetRebuild().GetLeft())

		proposed := accountPosition(5, seal.HistoryHash{5})
		deleted := accountObject("memory/gone", 3)
		deleted.Deleted = true
		require.True(t, a.rebuild(1, proposed, accountObject("workspace/w1", 2), deleted))
		assert.Equal(t, []string{b.id}, a.nudge)
		assert.Empty(t, l.waiting())
		revisions := l.revisions("memory/old", "workspace/w1", "memory/gone")
		assert.Len(t, revisions, 2)
		assert.EqualValues(t, 2, revisions["workspace/w1"].Revision)
		assert.True(t, revisions["memory/gone"].Deleted)

		a.position, a.hash = 5, seal.HistoryHash{5}
		assert.EqualValues(t, 6, a.commit(accountObject("workspace/w1", 3)).GetPosition(), "the order goes on after the new position")
		assert.NotNil(t, b.ask(nil).GetWaitForCopy(), "the other machine has an unknown history now")
	})

	t.Run("a rebuild that must not happen changes nothing", func(t *testing.T) {
		type labels struct{ a, b, c *accountMachine }
		for name, prepare := range map[string]func(t *testing.T, l *accountLab, m labels) (seen, proposed uint64){
			"the head moved since": func(_ *testing.T, _ *accountLab, m labels) (uint64, uint64) {
				m.a.position, m.a.hash = 9, seal.HistoryHash{9}
				return 0, 10
			},
			"another Worker has everything": func(_ *testing.T, _ *accountLab, m labels) (uint64, uint64) {
				m.a.hash = seal.HistoryHash{9}
				m.a.ask(nil)
				m.c.needsCopy = true
				m.c.ask(nil)
				return 1, 2
			},
			"another Worker states a higher position": func(_ *testing.T, l *accountLab, m labels) (uint64, uint64) {
				for _, x := range []*accountMachine{m.a, m.b, m.c} {
					x.needsCopy = true
				}
				m.a.position, m.a.hash = 0, seal.HistoryHash{9}
				for _, x := range []*accountMachine{m.a, m.b, m.c} {
					x.ask(nil)
				}
				return 1, 2
			},
			"an equal position and a smaller ID on the other side": func(_ *testing.T, _ *accountLab, m labels) (uint64, uint64) {
				m.c.position, m.c.hash = 1, m.b.hash
				for _, x := range []*accountMachine{m.b, m.c, m.a} {
					x.needsCopy = true
					x.ask(nil)
				}
				*m.a = *m.c // The largest ID asks.
				return 1, 2
			},
			"a copy is on its way to another one": func(t *testing.T, l *accountLab, m labels) (uint64, uint64) {
				m.c.needsCopy = true
				m.c.ask(nil)
				require.NotNil(t, m.b.putPage(m.c, "copy-1", 1, 1).GetStored())
				m.b.needsCopy = true
				m.b.ask(nil)
				m.a.needsCopy = true
				m.a.ask(nil)
				return 1, 2
			},
			"a position that is not one above both": func(_ *testing.T, _ *accountLab, m labels) (uint64, uint64) {
				m.a.position, m.a.hash = 5, seal.HistoryHash{5}
				return 1, 7
			},
			"a position that is only one above the head": func(_ *testing.T, _ *accountLab, m labels) (uint64, uint64) {
				m.a.position, m.a.hash = 5, seal.HistoryHash{5}
				return 1, 2
			},
		} {
			t.Run(name, func(t *testing.T) {
				l := s.newAccountLab(t, "rebuild-refused")
				machines := l.sortedMachines(3)
				m := labels{machines[0], machines[1], machines[2]}
				m.a.commit(accountObject("memory/a", 1))
				m.a.sync()
				m.b.sync()
				seen, proposed := prepare(t, l, m)
				before, err := l.st.AccountStore().GetHead(ctx, l.owner)
				require.NoError(t, err)
				require.False(t, m.a.rebuild(seen, accountPosition(proposed, seal.HistoryHash{1}), accountObject("memory/b", 1)))
				after, err := l.st.AccountStore().GetHead(ctx, l.owner)
				require.NoError(t, err)
				assert.Equal(t, before, after)
				assert.Len(t, l.revisions("memory/a", "memory/b"), 1)
				assert.Empty(t, m.a.nudge)
			})
		}
	})

	t.Run("the highest position rebuilds when each Worker needs a copy", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-all-need")
		machines := l.sortedMachines(3)
		a, b := machines[0], machines[1] // The third one never asked.
		a.write()
		b.sync()
		b.write()
		a.needsCopy, b.needsCopy = true, true
		require.NotNil(t, a.ask(nil).GetWaitForCopy(), "the other one still has everything")
		require.NotNil(t, b.ask(nil).GetRebuild())
		require.NotNil(t, a.ask(nil).GetWaitForCopy(), "the other one stated a higher position")
		require.True(t, b.rebuild(2, accountPosition(3, seal.HistoryHash{3}), accountObject("memory/a", 1)))
	})

	t.Run("a Worker that can open more comes first", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-keys")
		writer, silent := l.machine(), l.machine() // The second one never asks before the end.
		writer.write()
		l.remove(writer)
		// The new ones have no key, whatever their IDs are.
		for range 3 {
			late := l.machine()
			assert.Empty(t, late.ask(nil).GetChanges().GetChanges()[0].GetWrappedKey())
			late.needsCopy = true
			assert.NotNil(t, late.ask(nil).GetWaitForCopy())
			assert.False(t, late.rebuild(1, accountPosition(2, seal.HistoryHash{2})))
			late.position, late.hash, late.needsCopy = 9, seal.HistoryHash{9}, false
			assert.NotNil(t, late.ask(nil).GetWaitForCopy(), "also with a position above the head")
		}
		assert.True(t, l.onlyCopy(silent), "only this one can open the change")
		assert.Len(t, silent.sync(), 1)
	})

	t.Run("the highest position does not count before the keys", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-keys-first")
		writer, silent, returned := l.machine(), l.machine(), l.machine()
		writer.write()
		returned.sync()
		l.remove(returned)
		writer.write()
		l.remove(writer)
		back := l.machine()
		back.position, back.hash = returned.position, returned.hash
		require.NotNil(t, back.ask(nil).GetChanges(), "the Hub knows its position, and it has no key for the second change")
		back.needsCopy, silent.needsCopy = true, true
		require.NotNil(t, back.ask(nil).GetWaitForCopy())
		require.NotNil(t, silent.ask(nil).GetRebuild(), "it takes over both changes")
		require.NotNil(t, back.ask(nil).GetWaitForCopy(), "the other one stated a lower position, and only it can open the second change")
		assert.True(t, l.onlyCopy(silent))
		assert.True(t, l.onlyCopy(back))
		require.True(t, silent.rebuild(2, accountPosition(3, seal.HistoryHash{3}), accountObject("memory/first", 1), accountObject("memory/second", 1)))
	})

	t.Run("a change that a Worker holds does not count as one that only it can open", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-held")
		writer, holder := l.machine(), l.machine()
		writer.write()
		late := l.machine() // It has no key for the first change.
		writer.writeWithout(holder)
		l.remove(writer)
		holder.take(holder.ask(nil).GetChanges().GetChanges()[0])
		holder.needsCopy = true
		require.NotNil(t, holder.ask(nil).GetWaitForCopy(), "only the other one can open the second change")
		progress, err := l.st.AccountStore().ListProgress(ctx, l.owner)
		require.NoError(t, err)
		require.Len(t, progress, 1)
		assert.EqualValues(t, 1, progress[0].ConfirmedPosition, "the Hub knows this history, also of a machine that cannot continue")
		assert.True(t, progress[0].NeedsCopy)

		late.needsCopy = true
		require.NotNil(t, late.ask(nil).GetRebuild(), "the other one sends the first change again when it joins the new order")
		require.True(t, late.rebuild(2, accountPosition(3, seal.HistoryHash{3}), accountObject("memory/second", 1)))
	})

	t.Run("a Worker that never asked and can open nothing does not count", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-silent")
		gone := l.machine()
		gone.write()
		machines := l.sortedMachines(2)
		silent, fresh := machines[0], machines[1] // The smaller ID counts between equal positions.
		l.remove(gone)
		require.NotNil(t, fresh.ask(nil).GetRebuild(), "nobody uses the other registration")
		require.True(t, fresh.rebuild(1, accountPosition(2, seal.HistoryHash{2})))
		assert.NotNil(t, silent.ask(nil).GetWaitForCopy(), "it joins the new order when it comes back")
	})

	t.Run("nobody rebuilds when the keys differ in both directions", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-keys-differ")
		writer, a, b := l.machine(), l.machine(), l.machine()
		for _, m := range []*accountMachine{writer, a, b} {
			m.sync()
		}
		writer.writeWithout(a)
		writer.writeWithout(b)
		l.remove(writer)
		a.needsCopy, b.needsCopy = true, true
		for _, m := range []*accountMachine{a, b, a, b} {
			assert.NotNil(t, m.ask(nil).GetWaitForCopy())
		}
		assert.True(t, l.onlyCopy(a), "the removal asks first")
		assert.True(t, l.onlyCopy(b), "the removal asks first")
		l.remove(b)
		assert.NotNil(t, a.ask(nil).GetRebuild())
	})

	t.Run("a copy that only another Worker can get stops a rebuild", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-copy")
		source, receiver := l.machine(), l.machine()
		source.write()
		receiver.needsCopy = true
		receiver.ask(nil)
		require.NotNil(t, source.putPage(receiver, "copy-1", 1, 1).GetStored())
		above := *source
		above.position, above.hash = 9, seal.HistoryHash{9}
		assert.NotNil(t, above.ask(nil).GetRebuild(), "this machine confirmed the position of the copy, so it has the content")
		l.remove(source)
		stranger := l.machine()
		stranger.position, stranger.hash = 9, seal.HistoryHash{9}
		assert.NotNil(t, stranger.ask(nil).GetWaitForCopy())
		receiver.takeCopy()
		receiver.sync()

		stranger.needsCopy = true
		stranger.ask(nil)
		require.NotNil(t, receiver.putPage(stranger, "copy-2", 1, 1).GetStored())
		receiver.position, receiver.hash = 20, seal.HistoryHash{20}
		require.True(t, receiver.rebuild(1, accountPosition(21, seal.HistoryHash{21})))
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies, "a copy of the old order goes")
	})

	t.Run("a Worker that needs a copy finishes none", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-own-claim")
		source, receiver := l.machine(), l.machine()
		source.write()
		receiver.needsCopy = true
		receiver.ask(nil)
		require.NotNil(t, source.putPage(receiver, "copy-1", 1, 2).GetStored())
		source.needsCopy = true
		assert.NotNil(t, source.ask(nil).GetRebuild(), "its own unfinished copy does not hold it back")
		copies, err := l.st.AccountStore().ListCopies(ctx, l.owner)
		require.NoError(t, err)
		assert.Empty(t, copies)
	})

	t.Run("the changes that are left come in several answers", func(t *testing.T) {
		l := s.newAccountLab(t, "rebuild-left")
		a := l.machine()
		b := l.machine()
		for i := range 5 {
			req := b.request(accountObject(fmt.Sprintf("memory/o%d", i), 1))
			req.Sealed = sealedAccountChange(2 << 20)
			require.NotNil(t, b.send(req).GetCommitted())
		}
		a.position, a.hash = 9, seal.HistoryHash{9}
		first := a.ask(nil).GetRebuild()
		assert.Len(t, first.GetLeft(), 4)
		assert.True(t, first.GetHasMore())
		last := first.GetLeft()[3].GetPosition()
		second := a.ask(func(req *leapmuxv1.SyncAccountStoreRequest) { req.LeftAfter = last }).GetRebuild()
		assert.Len(t, second.GetLeft(), 1)
		assert.False(t, second.GetHasMore())
	})
}

func (s *Suite) testAccountStoreOnlyCopy(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, l *accountLab, a, b *accountMachine)
		only    bool
	}{
		"the other one is current": {func(_ *testing.T, _ *accountLab, _, b *accountMachine) { b.sync() }, false},
		"the other one is off, and the Hub still holds its changes": {func(_ *testing.T, l *accountLab, a, b *accountMachine) {
			b.sync()
			a.write()
			l.now = l.now.AddDate(0, 0, 29)
		}, false},
		"the other one was off for 31 days": {func(t *testing.T, l *accountLab, a, b *accountMachine) {
			b.sync()
			a.write()
			l.now = l.now.AddDate(0, 0, 31)
			_, err := store.CleanAccountStores(ctx, l.st, l.now)
			require.NoError(t, err)
		}, true},
		"the other one waits for a copy": {func(_ *testing.T, _ *accountLab, _, b *accountMachine) {
			b.needsCopy = true
			b.ask(nil)
		}, true},
		"a complete copy waits for the other one": {func(t *testing.T, _ *accountLab, a, b *accountMachine) {
			b.needsCopy = true
			b.ask(nil)
			require.NotNil(t, a.putPage(b, "copy-1", 1, 1).GetStored())
		}, false},
		"an unfinished copy waits for the other one": {func(t *testing.T, _ *accountLab, a, b *accountMachine) {
			b.needsCopy = true
			b.ask(nil)
			require.NotNil(t, a.putPage(b, "copy-1", 1, 2).GetStored())
		}, true},
		"the other one never asked, and each change has a key for it": {func(*testing.T, *accountLab, *accountMachine, *accountMachine) {}, false},
		"the other one has no key for a waiting change": {func(_ *testing.T, _ *accountLab, a, b *accountMachine) {
			b.sync()
			a.writeWithout(b)
		}, true},
		"the other one states a higher position of another history": {func(_ *testing.T, _ *accountLab, a, b *accountMachine) {
			b.position, b.hash = 9, seal.HistoryHash{9}
			b.ask(nil)
			a.sync()
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			l := s.newAccountLab(t, "only-copy")
			a, b := l.machine(), l.machine()
			a.write()
			tc.prepare(t, l, a, b)
			assert.Equal(t, tc.only, l.onlyCopy(a))
			assert.Equal(t, tc.only, a.row().GetOnlyCopy(), "the list and the check agree")
		})
	}

	t.Run("an empty store and a store with only deleted objects ask nothing", func(t *testing.T) {
		l := s.newAccountLab(t, "only-empty")
		a := l.machine()
		assert.False(t, l.onlyCopy(a))
		a.commit(accountObject("memory/a", 1))
		a.sync()
		assert.True(t, l.onlyCopy(a))
		deletion := accountObject("memory/a", 2)
		deletion.Deleted = true
		a.commit(deletion)
		a.sync()
		assert.False(t, l.onlyCopy(a))
	})

	t.Run("a new Worker that waits for its first copy goes without a question", func(t *testing.T) {
		l := s.newAccountLab(t, "only-new")
		a := l.machine()
		a.write()
		old := *a
		a.write()
		b := l.machine()
		require.NotNil(t, b.ask(nil).GetWaitForCopy())
		assert.False(t, l.onlyCopy(b))
		// Also when the only other one was off for a long time.
		c := l.machine()
		c.position, c.hash = old.position, old.hash
		require.Nil(t, c.ask(nil).GetChanges())
		l.remove(a)
		assert.False(t, l.onlyCopy(b), "the other one states a higher position")
		assert.True(t, l.onlyCopy(c), "it states the highest position of all")
	})

	t.Run("two removals at the same moment leave one machine", func(t *testing.T) {
		l := s.newAccountLab(t, "only-race")
		a, b := l.machine(), l.machine()
		a.write()
		b.sync()
		removed := make([]bool, 2)
		errs := make([]error, 2)
		var group sync.WaitGroup
		for i, m := range []*accountMachine{a, b} {
			group.Go(func() {
				errs[i] = l.st.RunInTransaction(ctx, func(tx store.Store) error {
					removed[i] = false
					only, err := store.IsOnlyAccountCopy(ctx, tx, l.owner, m.id, l.now)
					if err != nil || only {
						return err
					}
					_, err = tx.Workers().Deregister(ctx, store.DeregisterWorkerParams{ID: m.id, RegisteredBy: l.owner})
					removed[i] = err == nil
					return err
				})
			})
		}
		group.Wait()
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		assert.NotEqual(t, removed[0], removed[1])
	})

	t.Run("the changes of a removed writer stay", func(t *testing.T) {
		l := s.newAccountLab(t, "only-writer")
		a, b := l.machine(), l.machine()
		a.write()
		l.remove(a)
		assert.Len(t, b.sync(), 1)
		assert.Empty(t, l.waiting())
	})
}
