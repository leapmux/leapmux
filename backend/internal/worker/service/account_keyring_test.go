package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

var accountKeyringTestKeypair = sync.OnceValue(func() *noise.CompositeKeypair {
	key, err := noise.GenerateCompositeKeypair()
	if err != nil {
		panic(err)
	}
	return key
})

func accountTestKey(t *testing.T, epoch uint32) *leapmuxv1.AccountMetadataKey {
	t.Helper()
	key, err := seal.NewMetadataKey(epoch)
	require.NoError(t, err)
	return key
}

func sealedKeyringFor(t *testing.T, workerID string, keys ...*leapmuxv1.AccountMetadataKey) []byte {
	t.Helper()
	public, err := workerkeys.Of(accountKeyringTestKeypair())
	require.NoError(t, err)
	plaintext, err := proto.Marshal(&leapmuxv1.AccountMetadataKeyring{Keys: keys})
	require.NoError(t, err)
	envelope, err := seal.SealHybrid(public, workerID, seal.PurposeAccountKeyring, plaintext)
	require.NoError(t, err)
	return envelope
}

func fixedEnvelopes(envelopes ...[]byte) func(context.Context) ([][]byte, error) {
	return func(context.Context) ([][]byte, error) { return envelopes, nil }
}

func storedKeyFingerprints(t *testing.T, svc *Service) []string {
	t.Helper()
	keys, err := svc.accountMetadataKeys(t.Context(), svc.RegisteredBy())
	require.NoError(t, err)
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = seal.KeyFingerprint(key)
	}
	return out
}

func TestAccountKeyringOnlyGrows(t *testing.T) {
	t.Parallel()
	one, two, otherTwo := accountTestKey(t, 1), accountTestKey(t, 2), accountTestKey(t, 2)
	type keys = []*leapmuxv1.AccountMetadataKey
	for name, tc := range map[string]struct {
		before, after keys
		want          keys
	}{
		"a longer keyring":                {keys{one}, keys{one, two}, keys{one, two}},
		"a keyring without the old epoch": {keys{one}, keys{two}, keys{one, two}},
		"another key of the same epoch":   {keys{one, two}, keys{one, otherTwo}, keys{one, two, otherTwo}},
		"an empty answer":                 {keys{one, two}, nil, keys{one, two}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), fixedEnvelopes(sealedKeyringFor(t, svc.WorkerID, tc.before...))))
			next := fixedEnvelopes()
			if tc.after != nil {
				next = fixedEnvelopes(sealedKeyringFor(t, svc.WorkerID, tc.after...))
			}
			require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), next))
			want := make([]string, len(tc.want))
			for i, key := range tc.want {
				want[i] = seal.KeyFingerprint(key)
			}
			assert.ElementsMatch(t, want, storedKeyFingerprints(t, svc))
		})
	}
}

func TestAccountKeyringSkipsAnEnvelopeThatDoesNotOpen(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	good := accountTestKey(t, 3)
	public, err := workerkeys.Of(accountKeyringTestKeypair())
	require.NoError(t, err)
	noKeyring, err := seal.SealHybrid(public, svc.WorkerID, seal.PurposeAccountKeyring, []byte{0xff, 0xff})
	require.NoError(t, err)
	otherPurpose, err := seal.SealHybrid(public, svc.WorkerID, "other", nil)
	require.NoError(t, err)
	require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), fixedEnvelopes(
		[]byte("garbage"),
		sealedKeyringFor(t, "another-worker", accountTestKey(t, 1)),
		noKeyring,
		otherPurpose,
		sealedKeyringFor(t, svc.WorkerID, &leapmuxv1.AccountMetadataKey{Epoch: 2, KeyMaterial: []byte("short")}),
		sealedKeyringFor(t, svc.WorkerID, good),
	)))
	assert.Equal(t, []string{seal.KeyFingerprint(good)}, storedKeyFingerprints(t, svc))
}

func TestOpenWorkspaceMetaTriesEachKeyOfTheEpoch(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	two, otherTwo := accountTestKey(t, 2), accountTestKey(t, 2)
	require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), fixedEnvelopes(sealedKeyringFor(t, svc.WorkerID, two, otherTwo))))
	sealed := func(key *leapmuxv1.AccountMetadataKey, workspaceID, title string) *leapmuxv1.SealedWorkspaceMeta {
		envelope, err := seal.SealWorkspaceMeta(key, owner, workspaceID, &leapmuxv1.WorkspacePrivateMeta{Title: title})
		require.NoError(t, err)
		return &leapmuxv1.SealedWorkspaceMeta{WorkspaceId: workspaceID, SealedMeta: envelope}
	}
	swapped := sealed(two, "workspace-1", "x")
	swapped.WorkspaceId = "workspace-9"
	w := newTestWriter()
	// A process in an agent tab reads titles, although it cannot read the key.
	caller := channel.LocalIPCCaller(svc.RegisteredBy())
	caller.Agents = []channel.CallingAgent{{ID: "agent-1"}}
	dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure, &leapmuxv1.OpenWorkspaceMetaRequest{Workspaces: []*leapmuxv1.SealedWorkspaceMeta{
		sealed(two, "workspace-1", "First"),
		sealed(otherTwo, "workspace-2", "Second"),
		sealed(accountTestKey(t, 2), "workspace-3", "unknown key"),
		sealed(accountTestKey(t, 7), "workspace-4", "unknown epoch"),
		{WorkspaceId: "workspace-5", SealedMeta: []byte("garbage")},
		swapped,
	}}, w)
	requireNoRejection(t, w)
	var reply leapmuxv1.OpenWorkspaceMetaResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	require.Len(t, reply.GetWorkspaces(), 6)
	assert.Equal(t, "First", reply.GetWorkspaces()[0].GetMeta().GetTitle())
	assert.Equal(t, "Second", reply.GetWorkspaces()[1].GetMeta().GetTitle())
	for _, locked := range reply.GetWorkspaces()[2:] {
		assert.Nil(t, locked.GetMeta(), locked.GetWorkspaceId())
	}
}

// The token of site/content/docs/guides/run-in-ci.md selects a workspace by its title, but it can
// change nothing of the account, so it gets no key.
func TestAWorkerOpensTitlesForATokenThatCannotReadTheKeyring(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	key := accountTestKey(t, 1)
	require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), fixedEnvelopes(sealedKeyringFor(t, svc.WorkerID, key))))
	grant, err := authscope.Parse("workspace:write agent:write worker:exec git:read")
	require.NoError(t, err)
	caller := channel.NewCaller(svc.RegisteredBy(), grant.Close())

	refused := newTestWriter()
	dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure, &leapmuxv1.GetAccountKeyringRequest{}, refused)
	assert.Equal(t, []testError{{code: codePermissionDenied, message: authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_ACCOUNT_WRITE)}}, refused.rejections())

	envelope, err := seal.SealWorkspaceMeta(key, svc.RegisteredBy().String(), "workspace-1", &leapmuxv1.WorkspacePrivateMeta{Title: "CI"})
	require.NoError(t, err)
	opened := newTestWriter()
	dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerPrivateServiceOpenWorkspaceMetaProcedure, &leapmuxv1.OpenWorkspaceMetaRequest{
		Workspaces: []*leapmuxv1.SealedWorkspaceMeta{{WorkspaceId: "workspace-1", SealedMeta: envelope}},
	}, opened)
	requireNoRejection(t, opened)
	var reply leapmuxv1.OpenWorkspaceMetaResponse
	require.NoError(t, proto.Unmarshal(opened.responsesSnapshot()[0].GetPayload(), &reply))
	assert.Equal(t, "CI", reply.GetWorkspaces()[0].GetMeta().GetTitle())
}

// ownerClient is a client of the owner outside a tab, such as the browser.
func ownerClient(svc *Service) channel.Caller {
	return channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
}

func readAccountKeyring(t *testing.T, svc *Service) *leapmuxv1.GetAccountKeyringResponse {
	t.Helper()
	w := newTestWriter()
	svc.handleGetAccountKeyring(t.Context(), ownerClient(svc), &leapmuxv1.GetAccountKeyringRequest{}, w)
	requireNoRejection(t, w)
	reply := &leapmuxv1.GetAccountKeyringResponse{}
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), reply))
	return reply
}

func TestAccountKeyringLoopRepeatsAFailedPass(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	svc, _, _ := setupTestService(t, withClock(clock))
	trap := clock.Trap().NewTimer(accountKeyringTimerTag)
	t.Cleanup(trap.Close)
	assert.False(t, readAccountKeyring(t, svc).GetSyncing(), "no connection asked for a pass")
	assert.Nil(t, readAccountKeyring(t, svc).GetKeyring())

	key := accountTestKey(t, 1)
	envelope := sealedKeyringFor(t, svc.WorkerID, key)
	calls := make(chan int, 8)
	count := 0
	trigger, done := svc.StartAccountKeyringLoop(t.Context(), accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
		count++
		calls <- count
		if count < 3 {
			return nil, errors.New("the hub does not answer")
		}
		return [][]byte{envelope}, nil
	})
	trigger()
	for attempt := range 2 {
		call := trap.MustWait(ctx)
		require.Equal(t, attempt+1, <-calls)
		assert.True(t, readAccountKeyring(t, svc).GetSyncing(), "a pass that waits for its retry can still bring a key")
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)
	}
	require.Equal(t, 3, <-calls)
	testutil.AssertEventually(t, func() bool { return !readAccountKeyring(t, svc).GetSyncing() })
	reply := readAccountKeyring(t, svc)
	require.Len(t, reply.GetKeyring().GetKeys(), 1)
	assert.True(t, proto.Equal(key, reply.GetKeyring().GetKeys()[0]))
	select {
	case <-done:
		t.Fatal("the loop must keep running")
	default:
	}
}

func TestAccountKeyringLoopJoinsEventsDuringAPass(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	started, proceed := make(chan struct{}, 8), make(chan struct{})
	trigger, _ := svc.StartAccountKeyringLoop(t.Context(), accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
		started <- struct{}{}
		<-proceed
		return nil, nil
	})
	trigger()
	<-started
	for range 5 {
		trigger()
	}
	assert.True(t, readAccountKeyring(t, svc).GetSyncing())
	close(proceed)
	<-started
	testutil.AssertEventually(t, func() bool { return !readAccountKeyring(t, svc).GetSyncing() })
	// A trigger that the second pass already covered starts no third one.
	assert.Empty(t, started)
}

func TestAccountKeyringLoopEndsWhileItWaits(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	svc, _, _ := setupTestService(t, withClock(clock))
	trap := clock.Trap().NewTimer(accountKeyringTimerTag)
	t.Cleanup(trap.Close)
	loopCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	trigger, done := svc.StartAccountKeyringLoop(loopCtx, accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
		calls++
		return nil, errors.New("offline")
	})
	trigger()
	trap.MustWait(ctx).MustRelease(ctx)
	cancel()
	awaitSignal(t, done, "the loop must end while it waits for its retry")
	trigger()
	assert.Equal(t, 1, calls)
}

func TestAccountKeyringLoopWritesNothingAfterItsEnd(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	envelope := sealedKeyringFor(t, svc.WorkerID, accountTestKey(t, 1))
	loopCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trigger, done := svc.StartAccountKeyringLoop(loopCtx, accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
		cancel() // The Worker stops while the Hub answers.
		return [][]byte{envelope}, nil
	})
	trigger()
	awaitSignal(t, done, "the loop must end with its context")
	assert.Empty(t, storedKeyFingerprints(t, svc))
}

// countStoredKeys counts the keys of every owner. storedKeyFingerprints reads only the keys
// of the present owner, so it cannot see a key that went to another one.
func countStoredKeys(t *testing.T, svc *Service) int {
	t.Helper()
	var count int
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM account_metadata_keys").Scan(&count))
	return count
}

func TestAccountKeyringRefusesAnOwnerChangeDuringTheRead(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Service){
		"another owner": func(svc *Service) { svc.SetRegisteredBy(userid.MustNew("user-2")) },
		"a zero owner":  func(svc *Service) { svc.owner.Store(&workerOwner{}) },
		"no owner":      func(svc *Service) { svc.owner.Store(nil) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			envelope := sealedKeyringFor(t, svc.WorkerID, accountTestKey(t, 1))
			err := svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
				change(svc)
				return [][]byte{envelope}, nil
			})
			require.Error(t, err)
			assert.Zero(t, countStoredKeys(t, svc))
		})
	}
}

// A zero owner matches nobody, also not another zero owner. So the Worker does not even
// read the keys.
func TestAccountKeyringReadsNothingWithoutAnOwner(t *testing.T) {
	t.Parallel()
	for name, owner := range map[string]*workerOwner{"no owner": nil, "a zero owner": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			svc.owner.Store(owner)
			err := svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), func(context.Context) ([][]byte, error) {
				assert.Fail(t, "the worker must not call the Hub")
				return nil, nil
			})
			require.Error(t, err)
			assert.Zero(t, countStoredKeys(t, svc))
		})
	}
}

func TestGetAccountKeyringRefusesAProcessInATab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.syncAccountKeyring(t.Context(), accountKeyringTestKeypair(), fixedEnvelopes(sealedKeyringFor(t, svc.WorkerID, accountTestKey(t, 1)))))
	agentCaller := channel.LocalIPCCaller(svc.RegisteredBy())
	agentCaller.SourceTabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	agentCaller.Agents = []channel.CallingAgent{{ID: "agent-1"}}
	terminalCaller := channel.LocalIPCCaller(svc.RegisteredBy())
	terminalCaller.SourceTabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	relayed := channel.NewCaller(svc.RegisteredBy(), authscope.DelegationCeiling())
	for name, caller := range map[string]channel.Caller{"an agent": agentCaller, "a terminal": terminalCaller, "a tab of a sibling Worker": relayed} {
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure, &leapmuxv1.GetAccountKeyringRequest{}, w)
		require.Len(t, w.rejections(), 1, name)
		assert.Equal(t, codePermissionDenied, w.rejections()[0].code, name)
		assert.Empty(t, w.responsesSnapshot(), name)
	}
	w := newTestWriter()
	dispatchBrowserCaller(d, ownerClient(svc), leapmuxv1connect.WorkerPrivateServiceGetAccountKeyringProcedure, &leapmuxv1.GetAccountKeyringRequest{}, w)
	requireNoRejection(t, w)
}
