package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestRetirementAndHistorySurviveRestart(t *testing.T) {
	h, a := newTestHost(t)
	target := a.destinationID()
	read := &leapmuxv1.ListSetupResultsRequest{DestinationId: target, Limit: 1}
	empty, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	assert.Empty(t, empty.Results)
	assert.NoDirExists(t, a.stateRoot())
	for range 2 {
		req := &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: uuid.NewString(), RecoveryScopeId: testRecoveryScope(t, h)}
		out, err := h.Retire(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SetupRunState_SETUP_RUN_STATE_RETIRED, out.Receipt.State)
		fresh := New(h.config)
		again, err := fresh.Retire(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, out.Receipt.JournalRevision, again.Receipt.JournalRevision)
		result, err := fresh.Result(t.Context(), &leapmuxv1.GetSetupResultRequest{DestinationId: target, OperationId: req.OperationId})
		require.NoError(t, err)
		assert.Equal(t, out.Receipt.JournalRevision, result.Receipt.JournalRevision)
	}
	page, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.NotEmpty(t, page.NextCursor)
	read.Cursor = page.NextCursor
	next, err := h.ListResults(t.Context(), read)
	require.NoError(t, err)
	require.Len(t, next.Results, 1)
	assert.Empty(t, next.NextCursor)
	assert.NotEqual(t, page.Results[0].OperationId, next.Results[0].OperationId)
}

func TestHistoryRefusesCorruptRecordsAndForeignPrincipals(t *testing.T) {
	h, a := newTestHost(t)
	h.config.WorkerID = "worker"
	one := h.ForPrincipal(Principal{Kind: "worker", UserID: "alice", PolicyOwnerID: "alice", WorkerID: "worker", AuthorityID: "hub"})
	two := h.ForPrincipal(Principal{Kind: "worker", UserID: "bob", PolicyOwnerID: "bob", WorkerID: "worker", AuthorityID: "hub"})
	id := uuid.NewString()
	target := a.destinationID()
	_, err := one.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: id, RecoveryScopeId: testRecoveryScope(t, one)})
	require.NoError(t, err)
	req := &leapmuxv1.GetSetupResultRequest{DestinationId: target, OperationId: id}
	_, err = two.Result(t.Context(), req)
	assert.ErrorIs(t, err, ErrResultUnavailable)
	store, err := one.journalStore(t.Context(), target)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(store.path(id), []byte("broken"), 0o600))
	_, err = one.Result(t.Context(), req)
	assert.Error(t, err)
	assert.FileExists(t, filepath.Join(a.stateRoot(), "account.lock"))
}

func TestResultRetainsOriginalUninstallMode(t *testing.T) {
	host, account := newTestHost(t)
	store, err := host.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	for _, mode := range []leapmuxv1.SetupMode{leapmuxv1.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION, leapmuxv1.SetupMode_SETUP_MODE_UNINSTALL_SKILLS} {
		j := store.newJournal(uuid.NewString(), 1)
		j.Input = &leapmuxv1.SetupJournal_Request{Request: &leapmuxv1.ApplySetupRequest{Intent: &leapmuxv1.SetupIntent{DestinationId: account.destinationID(), Mode: mode}, OperationId: j.Receipt.OperationId}}
		j.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
		require.NoError(t, withAccountLock(t.Context(), account, func() error { return store.save(j, true) }))
		reply, err := host.Result(t.Context(), &leapmuxv1.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: j.Receipt.OperationId})
		require.NoError(t, err)
		require.Equal(t, mode, reply.Receipt.RequestedMode)
	}
}

func TestReceiptReadersReturnDurableProgressDuringAFileWrite(t *testing.T) {
	h, account := fileTestHost(t)
	destination := account.destinationID()
	req, _ := reviewedRequest(t, h, &leapmuxv1.SetupIntent{
		DestinationId: destination, Mode: leapmuxv1.SetupMode_SETUP_MODE_CONFIGURE, Tools: []leapmuxv1.SetupTool{leapmuxv1.SetupTool_SETUP_TOOL_COMMANDS},
	})
	paused, release := make(chan struct{}), make(chan struct{})
	writes := 0
	h.beforePublication = func(string) {
		writes++
		if writes == 2 {
			close(paused)
			<-release
		}
	}
	type result struct {
		receipt *leapmuxv1.SetupReceipt
		err     error
	}
	done := make(chan result, 1)
	go func() {
		applied, err := h.Apply(t.Context(), req)
		done <- result{applied.GetReceipt(), err}
	}()
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
			<-done
		}
	})
	select {
	case <-paused:
	case finished := <-done:
		released = true
		close(release)
		t.Fatalf("Apply returned before the second publication: %v", finished.err)
	}
	reader := New(h.config)
	store, err := reader.journalStore(t.Context(), destination)
	require.NoError(t, err)
	journal, err := store.load(req.OperationId)
	require.NoError(t, err)
	durable := receiptForDisplay(journal)
	require.Len(t, durable.Items, 2)
	require.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, durable.Items[0].Outcome)
	require.Equal(t, leapmuxv1.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, durable.Items[1].Outcome)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	lookup := &leapmuxv1.GetSetupResultRequest{DestinationId: destination, OperationId: req.OperationId}
	got, err := reader.Result(ctx, lookup)
	assert.NoError(t, err)
	assert.True(t, proto.Equal(durable, got.GetReceipt()))
	replay, err := reader.Apply(ctx, req)
	assert.NoError(t, err)
	assert.True(t, proto.Equal(durable, replay.GetReceipt()))
	listed, err := reader.ListResults(ctx, &leapmuxv1.ListSetupResultsRequest{DestinationId: destination})
	assert.NoError(t, err)
	assert.Equal(t, []*leapmuxv1.SetupResultSummary{receiptSummary(durable)}, listed.GetResults())
	close(release)
	released = true
	finished := <-done
	require.NoError(t, finished.err)
	require.Equal(t, leapmuxv1.SetupRunState_SETUP_RUN_STATE_COMPLETE, finished.receipt.State)
	assert.Equal(t, 2, writes)
}

func TestHistoryReportsMissingOperationLock(t *testing.T) {
	host, account := newTestHost(t)
	target := account.destinationID()
	store, err := host.journalStore(t.Context(), target)
	require.NoError(t, err)
	old := uuid.NewString()
	_, err = host.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{DestinationId: target, OperationId: old, RecoveryScopeId: store.recoveryScope()})
	require.NoError(t, err)
	active := store.newJournal(uuid.NewString(), 1<<50)
	req := &leapmuxv1.ListSetupResultsRequest{DestinationId: target}
	require.NoError(t, withAccountLock(t.Context(), account, func() error {
		lock, held, err := store.operationLock(active.Receipt.OperationId)
		require.NoError(t, err)
		require.True(t, held)
		defer releaseOperation(lock)
		return store.save(active, true)
	}))
	result, err := host.ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, result.GetResults(), 2)
	require.Equal(t, old, result.Results[1].OperationId)
	require.NoError(t, os.Remove(store.path(active.Receipt.OperationId)+".lock"))
	result, err = host.ListResults(t.Context(), req)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Nil(t, result)
}

func TestListResultsKeepsOneSnapshotForTheTraversal(t *testing.T) {
	host, account := newTestHost(t)
	destination := account.destinationID()
	var scans int
	host.loadHistoryJournals = func(ctx context.Context, account Account) ([]*leapmuxv1.SetupJournal, error) {
		scans++
		return allAccountJournals(ctx, account)
	}
	store, err := host.journalStore(t.Context(), destination)
	require.NoError(t, err)
	const resource = "completion-resource"
	const revision = "verified-revision"
	parent := store.newJournal(uuid.NewString(), 1)
	parent.Input = &leapmuxv1.SetupJournal_Request{Request: &leapmuxv1.ApplySetupRequest{OperationId: parent.Receipt.OperationId}}
	parent.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_COMPLETE
	parent.Receipt.Items = []*leapmuxv1.SetupResultItem{{
		ResourceId: resource, ExpectedRevision: revision,
		Outcome: leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED, NextAction: leapmuxv1.SetupRecovery_SETUP_RECOVERY_VERIFY,
	}}
	verification := store.newJournal(uuid.NewString(), 103)
	verification.Input = &leapmuxv1.SetupJournal_Verification{Verification: &leapmuxv1.VerifySetupRequest{
		ParentOperationId: parent.Receipt.OperationId, ResourceId: resource, ResourceRevision: revision,
	}}
	verification.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_COMPLETE
	verification.Receipt.Items = []*leapmuxv1.SetupResultItem{{
		ResourceId: resource, VerifiedRevision: revision, Outcome: leapmuxv1.SetupOutcome_SETUP_OUTCOME_APPLIED,
	}}
	ordered := []*leapmuxv1.SetupJournal{verification}
	for millis := int64(102); millis > 1; millis-- {
		retired := store.newJournal(uuid.NewString(), millis)
		retired.Input = &leapmuxv1.SetupJournal_Retirement{Retirement: &leapmuxv1.RetireSetupRequest{OperationId: retired.Receipt.OperationId}}
		retired.Receipt.State = leapmuxv1.SetupRunState_SETUP_RUN_STATE_RETIRED
		ordered = append(ordered, retired)
	}
	ordered = append(ordered, parent)
	require.NoError(t, withAccountLock(t.Context(), account, func() error {
		for _, journal := range ordered {
			if err := store.save(journal, true); err != nil {
				return err
			}
		}
		return nil
	}))

	req := &leapmuxv1.ListSetupResultsRequest{DestinationId: destination, Limit: 50}
	page, err := host.ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, page.Results, 50)
	require.NotEmpty(t, page.NextCursor)
	require.Equal(t, verification.Receipt.OperationId, page.Results[0].OperationId)
	// A new traversal must read the journals again. This one already has
	// the stable summary of the oldest receipt and its linked verification.
	require.NoError(t, os.WriteFile(store.path(parent.Receipt.OperationId), []byte("invalid journal"), 0o600))

	var results []*leapmuxv1.SetupResultSummary
	results = append(results, page.Results...)
	for _, count := range []int{50, 3} {
		req.Cursor = page.NextCursor
		page, err = host.ListResults(t.Context(), req)
		require.NoError(t, err)
		require.Len(t, page.Results, count)
		results = append(results, page.Results...)
	}
	require.Empty(t, page.NextCursor)
	require.Len(t, results, len(ordered))
	for i, journal := range ordered {
		assert.Equal(t, journal.Receipt.OperationId, results[i].OperationId)
	}
	assert.Zero(t, results[len(results)-1].OutstandingItems)
	assert.Equal(t, 1, scans)
	_, err = host.ListResults(t.Context(), &leapmuxv1.ListSetupResultsRequest{DestinationId: destination})
	assert.Error(t, err)
	assert.Equal(t, 2, scans)
}

func TestListResultsCursorRequiresTheOriginalSessionAndGrant(t *testing.T) {
	host, account := newTestHost(t)
	now := time.Date(2026, time.December, 4, 0, 0, 0, 0, time.UTC)
	host.config.Now = func() time.Time { return now }
	owner := Principal{
		Kind: "desktop", UserID: "owner", AuthorityID: "hub", DesktopSession: "session",
		CanReadFiles: true, registrationEpoch: "registration",
	}
	destination := account.destinationID()
	scope := testRecoveryScope(t, host.ForPrincipal(owner))
	for range 2 {
		_, err := host.ForPrincipal(owner).Retire(t.Context(), &leapmuxv1.RetireSetupRequest{
			DestinationId: destination, OperationId: uuid.NewString(), RecoveryScopeId: scope,
		})
		require.NoError(t, err)
	}
	req := &leapmuxv1.ListSetupResultsRequest{DestinationId: destination, Limit: 1, RecoveryScopeId: scope}
	page, err := host.ForPrincipal(owner).ListResults(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, page.NextCursor)
	req.Cursor = page.NextCursor
	for label, change := range map[string]func(*Principal){
		"authority":    func(p *Principal) { p.AuthorityID = "other hub" },
		"owner":        func(p *Principal) { p.UserID = "other owner" },
		"session":      func(p *Principal) { p.DesktopSession = "other session" },
		"file grant":   func(p *Principal) { p.CanReadFiles = false },
		"registration": func(p *Principal) { p.registrationEpoch = "other registration" },
	} {
		t.Run(label, func(t *testing.T) {
			different := owner
			change(&different)
			_, err := host.ForPrincipal(different).ListResults(t.Context(), req)
			require.Error(t, err)
		})
	}
	next, err := host.ForPrincipal(owner).ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, next.Results, 1)
	assert.Less(t, page.Results[0].OperationId, next.Results[0].OperationId, "operation ID breaks timestamp ties")
	assert.Empty(t, next.NextCursor)
	restarted := New(host.config).ForPrincipal(owner)
	_, err = restarted.ListResults(t.Context(), req)
	require.Error(t, err)
	now = now.Add(time.Hour)
	_, err = host.ForPrincipal(owner).ListResults(t.Context(), req)
	require.Error(t, err)
}

func TestListResultsScansFormerDesktopRouteOnce(t *testing.T) {
	host, account := newTestHost(t)
	var scans int
	host.loadHistoryJournals = func(ctx context.Context, account Account) ([]*leapmuxv1.SetupJournal, error) {
		scans++
		return allAccountJournals(ctx, account)
	}
	principal := Principal{
		Kind: "desktop", UserID: "owner", AuthorityID: "hub", DesktopSession: "old session",
		WorkerID: "old worker", PolicyOwnerID: "owner", PolicyStoreID: "old policy",
	}
	former := host.ForPrincipal(principal)
	former.config.WorkerID = principal.WorkerID
	destination := account.destinationID()
	scope := testRecoveryScope(t, former)
	retired := make(map[string]bool)
	for range 2 {
		id := uuid.NewString()
		_, err := former.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{
			DestinationId: destination, OperationId: id, RecoveryScopeId: scope,
		})
		require.NoError(t, err)
		retired[id] = true
	}

	principal.WorkerID, principal.PolicyStoreID, principal.DesktopSession = "new worker", "new policy", "new session"
	current := host.ForPrincipal(principal)
	current.config.WorkerID = principal.WorkerID
	id := uuid.NewString()
	currentScope := testRecoveryScope(t, current)
	_, err := current.Retire(t.Context(), &leapmuxv1.RetireSetupRequest{
		DestinationId: destination, OperationId: id, RecoveryScopeId: currentScope,
	})
	require.NoError(t, err)
	req := &leapmuxv1.ListSetupResultsRequest{DestinationId: destination, Limit: 1, RecoveryScopeId: scope}
	page, err := current.ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.NotEmpty(t, page.NextCursor)
	require.True(t, retired[page.Results[0].OperationId])
	delete(retired, page.Results[0].OperationId)

	req.Cursor = page.NextCursor
	otherScope := proto.CloneOf(req)
	otherScope.RecoveryScopeId = currentScope
	_, err = current.ListResults(t.Context(), otherScope)
	require.ErrorIs(t, err, errInvalidHistoryCursor)
	next, err := current.ListResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, next.Results, 1)
	assert.True(t, retired[next.Results[0].OperationId])
	assert.Empty(t, next.NextCursor)
	assert.Equal(t, 1, scans)
}
