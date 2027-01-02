package computer

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/db"
	genDB "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// writeLocalPolicy writes the row as `leapmux daemon worker computer` does.
func writeLocalPolicy(t *testing.T, m *Manager, mode leapmuxv1.ComputerPolicyMode) {
	t.Helper()
	_, err := m.cfg.Queries.UpsertComputerLocalOptIn(t.Context(), genDB.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: mode, PolicyMode: mode, UpdatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
}

// setLocalPolicy changes the policy as `leapmux daemon worker computer enable` and
// `disable` do. A Manager without a database gets the change directly.
func setLocalPolicy(t *testing.T, m *Manager, mode leapmuxv1.ComputerPolicyMode) error {
	t.Helper()
	if m.cfg.Queries != nil {
		writeLocalPolicy(t, m, mode)
		_, _, err := m.ReloadPolicy(t.Context())
		return err
	}
	next := m.currentPolicy().withModes(mode, mode)
	update := m.newLocalPolicyUpdate(mode)
	m.publishReduction(next, update)
	m.lockPolicyFor(next)
	defer m.policyMu.Unlock()
	return m.applyLocalPolicy(t.Context(), next, update)
}

// storePolicy writes every field of the row that a user can change.
func storePolicy(t *testing.T, m *Manager, policy policySnapshot) {
	t.Helper()
	err := m.cfg.Queries.UpsertComputerRemotePolicy(t.Context(), genDB.UpsertComputerRemotePolicyParams{
		PolicyMode: policy.remoteMode, PanicHotkey: policy.panicHotkey,
		AllowOpenh264Download: policy.allowOpenH264Download, UpdatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
}

// closedTestQueries fails each read.
func closedTestQueries(t *testing.T) *genDB.Queries {
	t.Helper()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	return genDB.New(sqlDB)
}

func TestDisableTakesEffectWhileACompanionCallRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mode   leapmuxv1.ComputerPolicyMode
		reduce func(*Manager) error
	}{
		{"local disable", policyOff, func(m *Manager) error { _, _, err := m.ReloadPolicy(t.Context()); return err }},
		{"local reduction to OBSERVE", policyObserve, func(m *Manager) error { _, _, err := m.ReloadPolicy(t.Context()); return err }},
		{"remote disable", policyOff, func(m *Manager) error {
			_, err := m.SetRemotePolicy(t.Context(), "user-1", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyOff})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			grantControl(t, m, "tab", controllerAgent, "")
			arrived, release := c.hold(t, isStart)
			opened := inBackground(func() error {
				_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "other", Mode: modeVirtual, BoundAgentID: "agent"})
				return err
			})
			await(t, arrived)
			if tc.name != "remote disable" {
				writeLocalPolicy(t, m, tc.mode)
			}
			reduced := inBackground(func() error { return tc.reduce(m) })
			require.Eventually(t, func() bool { return m.EffectivePolicy() == tc.mode }, time.Second, time.Millisecond)
			require.Eventually(t, func() bool { return m.SessionState("tab").GetController() == controllerLocal }, time.Second, time.Millisecond)
			_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
				TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
			})
			requireReason(t, err, reasonPolicyDisabled)

			release()
			require.NoError(t, await(t, reduced))
			openErr := await(t, opened)
			if tc.mode == policyOff {
				require.Error(t, openErr)
				_, exists := c.sessionGeneration("other")
				assert.False(t, exists, "the session that was starting must stop")
				_, exists = c.sessionGeneration("tab")
				assert.False(t, exists)
			}
		})
	}
}

func TestDisableAndShutdownEndACompanionCallThatDoesNotReturn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		stop func(*testing.T, *Manager)
	}{
		{"disable", func(t *testing.T, m *Manager) {
			writeLocalPolicy(t, m, policyOff)
			_, _, _ = m.ReloadPolicy(t.Context())
		}},
		{"shutdown", func(_ *testing.T, m *Manager) { shutDown(m) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t), CompanionShutdownTimeout: 100 * time.Millisecond})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			arrived, _ := c.hold(t, isStart)
			opened := inBackground(func() error {
				_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "other", Mode: modeVirtual, BoundAgentID: "agent"})
				return err
			})
			await(t, arrived)
			stopped := inBackground(func() struct{} { tc.stop(t, m); return struct{}{} })
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("the stop waited for the companion call")
			}
			require.Error(t, await(t, opened))
		})
	}
}

func TestUnreadablePolicyStopsTheSessionsAndIsReported(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	grantControl(t, m, "tab", controllerAgent, "")
	m.cfg.Queries = closedTestQueries(t)
	mode, stopped, err := m.ReloadPolicy(t.Context())
	require.Error(t, err)
	assert.Equal(t, policyOff, mode)
	assert.EqualValues(t, 1, stopped)
	assert.Equal(t, policyOff, m.EffectivePolicy())
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	_, exists := c.sessionGeneration("tab")
	assert.False(t, exists)
}

func TestReloadGivesTheChangedStopShortcutToTheCompanionAndRecordsTheChange(t *testing.T) {
	t.Parallel()
	m, err := startManager(ManagerConfig{DeferListener: true, Queries: openTestQueries(t)})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(m) })
	c := connectTestCompanion(t, m)
	err = m.cfg.Queries.UpsertComputerRemotePolicy(t.Context(), genDB.UpsertComputerRemotePolicyParams{
		PolicyMode: policyControl, PanicHotkey: "Ctrl+Shift+Escape", UpdatedAt: sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	writeLocalPolicy(t, m, policyControl)
	_, _, err = m.ReloadPolicy(t.Context())
	require.NoError(t, err)
	updates := c.requestsWhere(isPolicyUpdate)
	require.Len(t, updates, 1)
	assert.Equal(t, "Ctrl+Shift+Escape", updates[0].GetUpdatePolicy().GetPanicHotkey())

	details := auditDetails(t, m)
	assert.Contains(t, details, "Changed from off to control on the machine")

	_, _, err = m.ReloadPolicy(t.Context())
	require.NoError(t, err)
	assert.Len(t, c.requestsWhere(isPolicyUpdate), 1, "an unchanged policy needs no message")
	assert.Equal(t, details, auditDetails(t, m))
}

func TestReductionToObserveEndsPrivateEntry(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	private := enterPrivateEntry(t, m, "tab", "viewer")
	writeLocalPolicy(t, m, policyObserve)
	_, revoked, err := m.ReloadPolicy(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, revoked)
	state := m.SessionState("tab")
	assert.False(t, state.GetPrivateEntry())
	assert.Equal(t, controllerLocal, state.GetController())
	assert.Equal(t, statusActive, state.GetStatus())
	assert.Greater(t, state.GetSessionGeneration(), private.GetSessionGeneration(), "the public view needs a new capture")
	generation, _ := c.sessionGeneration("tab")
	assert.Equal(t, state.GetSessionGeneration(), generation)
}

func TestReductionThatCannotBeSavedStillStopsTheSessionsAndIsReported(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	m.cfg.Queries = closedTestQueries(t)
	_, err := m.SetRemotePolicy(t.Context(), "user-1", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyOff})
	require.Error(t, err)
	assert.Equal(t, policyOff, m.EffectivePolicy())
	assert.Equal(t, statusAwaitingHandback, m.SessionState("tab").GetStatus())
	_, exists := c.sessionGeneration("tab")
	assert.False(t, exists)
}

func TestDisableReportsACompanionThatDoesNotConfirmTheStop(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	c.refuse(isStop)
	writeLocalPolicy(t, m, policyOff)
	mode, stopped, err := m.ReloadPolicy(t.Context())
	require.ErrorContains(t, err, "did not confirm")
	assert.Equal(t, policyOff, mode)
	assert.EqualValues(t, 1, stopped)
	assert.False(t, m.Availability(t.Context()).GetCompanionConnected())
}

func TestEndOfTheManagedCompanionPausesASessionThatStartedMeanwhile(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	m.mu.Lock()
	m.managedProc = newFakeSupervisedProc()
	m.mu.Unlock()
	m.stopManagedCompanionGracefully(false, time.Second)
	state := m.SessionState("tab")
	assert.Equal(t, statusAwaitingHandback, state.GetStatus())
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED, state.GetBlockedReason())
}

func TestAPolicyRequestChangesTheConsentOnlyWhenItStatesOne(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	set := func(request *leapmuxv1.SetComputerPolicyRequest) bool {
		t.Helper()
		available, err := m.SetRemotePolicy(t.Context(), "user-1", request)
		require.NoError(t, err)
		stored, err := m.readPolicy(t.Context())
		require.NoError(t, err)
		assert.Equal(t, available.GetOpenh264DownloadAllowed(), stored.allowOpenH264Download)
		return available.GetOpenh264DownloadAllowed()
	}
	for _, consent := range []bool{true, false} {
		assert.Equal(t, consent, set(&leapmuxv1.SetComputerPolicyRequest{AllowOpenh264Download: &consent}))
		assert.Equal(t, consent, set(&leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyObserve}))
		assert.Equal(t, consent, set(&leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyControl, PanicHotkey: "Ctrl+Shift+Escape"}))
	}
}
