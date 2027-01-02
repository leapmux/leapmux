package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// tabLockUsers counts the holder of a tab's lock and the calls that wait for it.
func tabLockUsers(lifetime *tabLifetime, tabID string) int {
	lifetime.mu.Lock()
	defer lifetime.mu.Unlock()
	if held := lifetime.locks[tabID]; held != nil {
		return held.refs
	}
	return 0
}

func tabLockCount(lifetime *tabLifetime) int {
	lifetime.mu.Lock()
	defer lifetime.mu.Unlock()
	return len(lifetime.locks)
}

func TestTabLifetimeEndsACallThatBeginsAfterTheStop(t *testing.T) {
	t.Parallel()
	reason := errors.New("the Worker stops")
	lifetime := newTabLifetime(reason)
	owner := userid.MustNew("owner")
	running, releaseRunning := lifetime.beginUse(t.Context(), "tab", tabUse{owner: owner})
	defer releaseRunning()
	lifetime.rememberInput("tab", tabInputMeta{owner: owner})

	lifetime.stopUses()
	assert.ErrorIs(t, context.Cause(running), reason)
	late, releaseLate := lifetime.beginUse(t.Context(), "tab", tabUse{owner: owner})
	defer releaseLate()
	assert.ErrorIs(t, context.Cause(late), reason)
	_, _, _, admitted := lifetime.beginFastInputUse(t.Context(), owner, "tab")
	assert.False(t, admitted)
	lifetime.rememberInput("tab", tabInputMeta{owner: owner})
	_, _, _, admitted = lifetime.beginFastInputUse(t.Context(), owner, "tab")
	assert.False(t, admitted, "an entry after the stop must not admit input")
}

func TestTabLifetimeKeepsATabClosingUntilEachCloseEnded(t *testing.T) {
	t.Parallel()
	lifetime := newTabLifetime(errors.New("stop"))
	endFirst, endSecond := lifetime.beginClosing("tab"), lifetime.beginClosing("tab")
	endFirst()
	endFirst()
	assert.True(t, lifetime.isClosing("tab"), "the second close still runs")
	endSecond()
	assert.False(t, lifetime.isClosing("tab"))
}

func TestTabLifetimeKeepsNoLockWithoutAUser(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	registerTestComputerTab(t, svc, "comp-present", "")
	for _, tabID := range []string{"comp-absent", "not/a tab", "comp-present"} {
		callComputer(td, computerDirectCaller(), inspectComputer, computerQuery(tabID, "windows"))
		callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID})
	}
	assert.Zero(t, tabLockCount(&svc.computerTabs.tabLifetime))
}

func TestComputerCallAfterTheStopOfTheWorkerIsRefused(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	registerTestComputerTab(t, svc, "comp-stop", "")
	svc.computerTabs.stopUses()
	w := callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-stop", "windows"))
	refusal := requireComputerRefusal(t, w, codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE)
	assert.Contains(t, refusal.message, "shutting down")
}

// An archive locks a tab of an unknown kind, so it takes both kinds of lock. A failover
// takes the locks of each BROWSER and COMPUTER tab. When one of them starts with the
// COMPUTER lock of a tab, each waits for a lock of the other for ever.
func TestArchiveAndFailoverTakeTheTabLocksInOneOrder(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(dir, "worker.db"))
	svc, _ := newRecoveryService(t, useFailoverHub(hub.config(database, dir), hub))
	seedFailoverSource(t, hub, svc, dir, nil)
	seedFailoverComputer(t, svc, "a-computer", "", "")
	seedFailoverComputer(t, svc, "aa-pad", "", "")
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: hub.owner.String(), TabID: "b-browser", Payload: browserTabPayload("http://localhost:1/", "", ""),
	}))
	browsers, computers := &svc.browserTabs.tabLifetime, &svc.computerTabs.tabLifetime

	releasePad := computers.lock("aa-pad")
	archived, moved := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, hub.owner, []*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "a-computer"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "aa-pad"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-browser"},
		})
		archived <- err
	}()
	eventuallyTrue(t, "the archive to wait for the lock of the pad", func() bool { return tabLockUsers(computers, "aa-pad") == 2 })
	require.Equal(t, 1, tabLockUsers(computers, "a-computer"))
	go func() {
		// The journal of the failover has no row, so the transfer ends with an error after it
		// took each lock.
		moved <- svc.transferFailoverState(t.Context(), db.AgentFailover{
			OwnerUserID: hub.owner.String(), OldAgentID: failoverFixtureSource, NewAgentID: "successor",
		}, &leapmuxv1.FailoverAgentResponse{})
	}()
	eventuallyTrue(t, "the failover to wait for the BROWSER lock that the archive holds", func() bool { return tabLockUsers(browsers, "b-browser") == 2 })
	releasePad()

	select {
	case err := <-archived:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the archive and the failover wait for each other")
	}
	require.Error(t, testutil.Receive(t, moved, "the failover to end"))
	assert.Zero(t, tabLockCount(browsers))
	assert.Zero(t, tabLockCount(computers))
}

func TestLockTabLifetimesAcceptsRepeatedAndUnsortedIDs(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	unlock := svc.lockTabLifetimes([]string{"b", "a", "b"}, []string{"d", "c", "d"})
	assert.Equal(t, 2, tabLockCount(&svc.browserTabs.tabLifetime))
	assert.Equal(t, 2, tabLockCount(&svc.computerTabs.tabLifetime))
	unlock()
	svc.lockTabLifetimes(nil, nil)()
	assert.Zero(t, tabLockCount(&svc.browserTabs.tabLifetime))
	assert.Zero(t, tabLockCount(&svc.computerTabs.tabLifetime))
}

// The Hub can refuse the cancellation that closes a tab. A tab that the failover skipped
// would then stay bound to the closed agent.
func TestFailoverMovesAComputerTabWhoseCloseStillRuns(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupComputerServiceTest(t, true)
	owner := userid.MustNew("user-1")
	registerTestComputerTab(t, svc, "comp-closing", "agent-old")
	endClosing := svc.computerTabs.beginClosing("comp-closing")
	defer endClosing()
	changes, err := svc.prepareComputerFailover(t.Context(), owner, db.AgentFailover{OwnerUserID: "user-1", OldAgentID: "agent-old", NewAgentID: "agent-new"}, []string{"comp-closing"})
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, "agent-new", changes[0].payload.GetComputer().GetBoundAgentId())

	_, err = svc.prepareComputerFailover(t.Context(), userid.UserID{}, db.AgentFailover{OldAgentID: "agent-old", NewAgentID: "agent-new"}, []string{"comp-closing"})
	require.ErrorIs(t, err, errFailoverOwnerChanged, "a zero owner lists no tab")
}
