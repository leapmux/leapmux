package computer

import (
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	genDB "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// storedDetails returns what the log holds now, the oldest first.
func storedDetails(t *testing.T, m *Manager, tabID *string) []string {
	t.Helper()
	entries, err := m.ListAuditLog(t.Context(), 500, 0, tabID)
	require.NoError(t, err)
	details := make([]string, len(entries))
	for i, entry := range entries {
		details[len(entries)-1-i] = entry.GetDetail()
	}
	return details
}

// A user reads the log in the activity list, so no entry holds a name of the code.
func TestTheLogStatesWhoHasControlInWords(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	before := len(storedDetails(t, m, nil))
	grantControl(t, m, "tab", controllerViewer, "viewer")
	enterPrivateEntry(t, m, "tab", "viewer")
	grantControl(t, m, "tab", controllerAgent, "")
	grantControl(t, m, "tab", leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL, "")
	assert.Equal(t, []string{"A user has control", "Private Entry started", "Private Entry ended", "The local user has control"}, storedDetails(t, m, nil)[before:])

	pauseByStopShortcut(t, m, c, "tab")
	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)
	details := strings.Join(storedDetails(t, m, nil), "\n")
	assert.Contains(t, details, "The agent has control, after a pause")
	assert.NotRegexp(t, `COMPUTER_|_entry|handback=`, details)
}

func TestAPeriodOfControlOfAViewerGivesOneEntry(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	before := storedDetails(t, m, nil)
	discardEvents(watch)
	for range 100 {
		require.NoError(t, sendInput(t, m, generation, testMove(), testMove()))
	}
	assert.Equal(t, before, storedDetails(t, m, nil), "the input waits for no write to the database")
	assert.Empty(t, watch.events)
	// The view asks again after it connects again. The control does not change.
	grantControl(t, m, "tab", controllerViewer, "viewer")
	for range 100 {
		require.NoError(t, sendInput(t, m, generation, testMove()))
	}
	grantControl(t, m, "tab", controllerAgent, "")
	_, err := act(t, m, actorAgent, "agent", generation, testClick())
	require.NoError(t, err)

	details := storedDetails(t, m, nil)[len(before)+1:]
	require.Len(t, details, 3)
	assert.Equal(t, "viewer input (300 events)", details[0], "the entry comes before the change of the controller")
	assert.Equal(t, "The agent has control", details[1])
	assert.Equal(t, "click (1,2)", details[2])
}

func TestEachEndOfTheControlOfAViewerWritesItsInput(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, m *Manager, c *testCompanion){
		"another viewer": func(t *testing.T, m *Manager, _ *testCompanion) {
			openTestWatch(t, m, "tab", "other", nil)
			grantControl(t, m, "tab", controllerViewer, "other")
		},
		"Private Entry":     func(t *testing.T, m *Manager, _ *testCompanion) { enterPrivateEntry(t, m, "tab", "viewer") },
		"the stop shortcut": func(t *testing.T, m *Manager, c *testCompanion) { pauseByStopShortcut(t, m, c, "tab") },
		"the close of the tab": func(t *testing.T, m *Manager, _ *testCompanion) {
			require.NoError(t, m.CloseSession(t.Context(), "tab", Actor{}))
		},
		"the end of the Worker": func(_ *testing.T, m *Manager, _ *testCompanion) { shutDown(m) },
		"the disable": func(t *testing.T, m *Manager, _ *testCompanion) {
			require.NoError(t, setLocalPolicy(t, m, policyOff))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerViewer, "viewer")
			require.NoError(t, sendInput(t, m, generation, testMove(), testMove()))
			end(t, m, c)
			require.Eventually(t, func() bool {
				return strings.Count(strings.Join(storedDetails(t, m, nil), "\n"), "viewer input (2 events)") == 1
			}, testWait, time.Millisecond)
		})
	}
}

// The viewer can lose control while the companion performs its last event. The entry of its
// control exists then already.
func TestInputThatRanWhileTheViewerLostControlGetsItsEntryFromTheNextTick(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	watch := openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	arrived, release := c.hold(t, isAction)
	sent := inBackground(func() error { return sendInput(t, m, generation, testMove()) })
	await(t, arrived)
	m.mu.Lock()
	m.dropLeaseLocked(m.sessions["tab"])
	m.mu.Unlock()
	release()
	require.NoError(t, await(t, sent))
	discardEvents(watch)
	require.Eventually(t, func() bool {
		details := storedDetails(t, m, nil)
		return details[len(details)-1] == "viewer input (1 event)"
	}, testWait, 10*time.Millisecond)
	newest := m.SessionState("tab").GetAuditSeq()
	require.Eventually(t, func() bool {
		announced := false
		for len(watch.events) != 0 {
			announced = (<-watch.events).GetState().GetAuditSeq() == newest || announced
		}
		return announced
	}, testWait, 10*time.Millisecond, "the viewers learn of it")
}

// A number would tell the length of a password.
func TestTheEndOfPrivateEntryDuringItsInputGivesNoNumber(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	openTestWatch(t, m, "tab", "viewer", nil)
	generation := enterPrivateEntry(t, m, "tab", "viewer").GetSessionGeneration()
	arrived, release := c.hold(t, isAction)
	sent := inBackground(func() error {
		return sendInput(t, m, generation, computeraction.Press("h"), computeraction.Press("u"), computeraction.Press("n"))
	})
	await(t, arrived)
	c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
	require.Eventually(t, func() bool { return !m.SessionState("tab").GetPrivateEntry() }, testWait, time.Millisecond)
	release()
	require.Error(t, await(t, sent))
	m.storeAudit(t.Context())
	assert.NotContains(t, strings.Join(storedDetails(t, m, nil), "\n"), "events")
}

func TestTheLogOfATabHoldsItsEntriesAndTheChangesOfThePolicy(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	connectTestCompanion(t, m)
	for _, tab := range []string{"first", "second"} {
		_, err := m.OpenSession(t.Context(), SessionOptions{TabID: tab, Mode: modeVirtual, BoundAgentID: "agent of " + tab})
		require.NoError(t, err)
	}
	_, err := m.SetRemotePolicy(t.Context(), "user-1", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyObserve})
	require.NoError(t, err)
	const policy = "Set to observe"
	everything := strings.Join(storedDetails(t, m, nil), "\n")
	for tab, other := range map[string]string{"first": "second", "second": "first"} {
		details := strings.Join(storedDetails(t, m, &tab), "\n")
		assert.Equal(t, 1, strings.Count(details, "Opened a virtual desktop for agent of "+tab))
		assert.NotContains(t, details, "agent of "+other)
		assert.Contains(t, details, policy)
		assert.Contains(t, everything, "Opened a virtual desktop for agent of "+tab)
	}
	assert.Contains(t, everything, policy)
	entries, err := m.ListAuditLog(t.Context(), 1, 0, nil)
	require.NoError(t, err)
	assert.Empty(t, entries[0].GetTabId(), "a policy concerns no tab")
	first := "first"
	entries, err = m.ListAuditLog(t.Context(), 2, 0, &first)
	require.NoError(t, err)
	assert.Equal(t, "first", entries[1].GetTabId())
}

func TestTheLogBlamesThePersonAtTheMachineOnlyForTheStopShortcut(t *testing.T) {
	t.Parallel()
	lose := func(reason leapmuxv1.ComputerBlockedReason) func(*Manager, *testCompanion, uint64) {
		return func(_ *Manager, c *testCompanion, generation uint64) {
			c.sendAuthority("tab", generation, false, reason)
		}
	}
	const pause = leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PAUSE
	for name, tc := range map[string]struct {
		event func(m *Manager, c *testCompanion, generation uint64)
		actor leapmuxv1.ComputerAuditActorKind
		kind  leapmuxv1.ComputerAuditEventKind
	}{
		"the stop shortcut":        {lose(leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH), actorLocal, pause},
		"the loss of the desktop":  {lose(leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_SESSION_AUTHORITY_LOST), actorSystem, pause},
		"the end of the companion": {func(m *Manager, _ *testCompanion, _ uint64) { m.detachCompanion(presentCompanion(m)) }, actorSystem, pause},
		"an interruption": {func(_ *Manager, c *testCompanion, generation uint64) { c.sendInterruption(generation, displaySleeps) },
			actorSystem, leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_INTERRUPTION},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
			c := connectTestCompanion(t, m)
			tc.event(m, c, openTestSession(t, m, "tab", "agent").GetSessionGeneration())
			var newest *leapmuxv1.ComputerAuditEntry
			require.Eventually(t, func() bool {
				entries, err := m.ListAuditLog(t.Context(), 1, 0, nil)
				require.NoError(t, err)
				newest = entries[0]
				return newest.GetEventKind() == tc.kind
			}, testWait, time.Millisecond)
			assert.Equal(t, tc.actor, newest.GetActorKind())
			assert.NotContains(t, newest.GetDetail(), "COMPUTER_", "a constant of the protocol")
		})
	}
}

// holdDatabase delays each other use of the database until release.
func holdDatabase(t *testing.T, database *sql.DB) (release func()) {
	t.Helper()
	transaction, err := database.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	release = sync.OnceFunc(func() { _ = transaction.Rollback() })
	t.Cleanup(release)
	return release
}

// The companion ends when nobody reads it for some seconds, and each virtual desktop ends with
// it. So the goroutine that reads it must not write to the log itself.
func TestABusyDatabaseDelaysNoReplyOfTheCompanion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		event func(c *testCompanion, generation uint64)
		shown func(state *leapmuxv1.ComputerState) bool
		want  []string
	}{
		"a pause after the input of a viewer": {
			event: func(c *testCompanion, generation uint64) {
				c.sendAuthority("tab", generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
			},
			shown: func(state *leapmuxv1.ComputerState) bool { return state.GetStatus() == statusAwaitingHandback },
			want:  []string{"viewer input (1 event)", "The local user pressed the stop shortcut."},
		},
		"an interruption and its end": {
			event: func(c *testCompanion, generation uint64) {
				c.sendInterruption(generation, displaySleeps)
				c.sendInterruption(generation, "")
				c.sendInterruption(generation, displaySleeps)
			},
			shown: func(state *leapmuxv1.ComputerState) bool { return state.GetInterruption() != "" },
			want:  []string{displaySleeps, "The interruption ended", displaySleeps},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, clock := openTestDatabase(t), quartz.NewMock(t)
			m := newTestManager(t, ManagerConfig{Queries: genDB.New(database), Clock: clock})
			c := connectTestCompanion(t, m)
			generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
			require.NoError(t, await(t, openVirtual(m, "other")))
			openTestWatch(t, m, "tab", "viewer", nil)
			grantControl(t, m, "tab", controllerViewer, "viewer")
			require.NoError(t, sendInput(t, m, generation, testMove()))
			before := storedDetails(t, m, nil)

			release := holdDatabase(t, database)
			// A write of the companion waits until the Worker reads it.
			requireSoon(t, inBackground(func() error {
				tc.event(c, generation)
				_, err := m.Inspect(t.Context(), inspectQuery("other", "snapshot"), "")
				return err
			}), "a read in another tab")
			require.True(t, tc.shown(m.SessionState("tab")))
			happened := clock.Now().UnixMilli()
			clock.Advance(time.Second)
			release()

			require.Eventually(t, func() bool { return len(storedDetails(t, m, nil)) == len(before)+len(tc.want) }, testWait, 10*time.Millisecond)
			assert.Equal(t, tc.want, storedDetails(t, m, nil)[len(before):])
			entries, err := m.ListAuditLog(t.Context(), int32(len(tc.want)), 0, nil)
			require.NoError(t, err)
			for _, entry := range entries {
				assert.Equal(t, happened, entry.GetOccurredUnixMs(), "the time of the event, and not of the write")
			}
		})
	}
}

func TestABusyDatabaseKeepsTheNewestRestoreTokenOfWayland(t *testing.T) {
	t.Parallel()
	database := openTestDatabase(t)
	m := newTestManager(t, ManagerConfig{Queries: genDB.New(database)})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	release := holdDatabase(t, database)
	requireSoon(t, inBackground(func() error {
		for id, token := range []string{"first", "second", "third"} {
			c.send(&computeripcv1.IpcEnvelope{RequestId: uint64(1_000 + id), Body: &computeripcv1.IpcEnvelope_PersistWaylandRestoreToken{
				PersistWaylandRestoreToken: &computeripcv1.PersistWaylandRestoreTokenRequest{RestoreToken: token},
			}})
		}
		_, err := m.Inspect(t.Context(), inspectQuery("tab", "snapshot"), "")
		return err
	}), "a read of the desktop")
	isSaved := func(e *computeripcv1.IpcEnvelope) bool { return e.GetPersistWaylandRestoreTokenResp() != nil }
	assert.Empty(t, c.requestsWhere(isSaved), "the reply tells that the token is on the disk")
	release()
	require.Eventually(t, func() bool { return len(c.requestsWhere(isSaved)) == 3 }, testWait, time.Millisecond)
	for _, reply := range c.requestsWhere(isSaved) {
		assert.True(t, reply.GetPersistWaylandRestoreTokenResp().GetSaved())
	}
	row, err := m.cfg.Queries.GetComputerPolicy(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "third", row.WaylandRestoreToken)
}
