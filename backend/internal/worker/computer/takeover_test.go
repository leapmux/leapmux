package computer

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// holdStartOfAnotherTab starts a virtual desktop in the tab "other". That start holds
// policyMu, and the companion serves nothing else, until the caller calls release.
func holdStartOfAnotherTab(t *testing.T, m *Manager, c *testCompanion) (opened <-chan error, release func()) {
	t.Helper()
	arrived, release := c.hold(t, isStart)
	opened = inBackground(func() error {
		_, err := m.OpenSession(context.Background(), SessionOptions{TabID: "other", Mode: modeVirtual, BoundAgentID: "agent"})
		return err
	})
	await(t, arrived)
	return opened, release
}

func (c *testCompanion) releasesOf(tabID string) []*computeripcv1.IpcEnvelope {
	return c.requestsWhere(func(e *computeripcv1.IpcEnvelope) bool { return e.GetReleaseHeldInputs().GetTabId() == tabID })
}

func TestTakeoverEndsTheControlOfTheAgentWhileACompanionCallRuns(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	c.forgetRequests(t, m)

	opened, release := holdStartOfAnotherTab(t, m, c)
	taken := inBackground(func() error {
		// The service opens the session before each request.
		if _, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", Mode: modePhysical, BoundAgentID: "agent"}); err != nil {
			return err
		}
		_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId: "tab", Controller: controllerLocal, SessionGeneration: generation,
		})
		return err
	})
	require.Eventually(t, func() bool { return m.SessionState("tab").GetController() == controllerLocal }, time.Second, time.Millisecond)
	_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
	})
	requireReason(t, err, reasonLeaseHeld)

	release()
	require.NoError(t, await(t, opened))
	require.NoError(t, await(t, taken))
	settle(t, m)
	assert.Len(t, c.releasesOf("tab"), 1, "a key that the agent held must not stay pressed")
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
}

func TestRefusedTakeoverStillReleasesTheInputsOfTheAgent(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", nil)
	grantControl(t, m, "tab", controllerAgent, "")
	c.forgetRequests(t, m)

	opened, release := holdStartOfAnotherTab(t, m, c)
	taken := inBackground(func() error {
		_, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
			TabId: "tab", Controller: controllerViewer, ViewerId: "viewer", SessionGeneration: generation,
		})
		return err
	})
	require.Eventually(t, func() bool { return m.SessionState("tab").GetController() == controllerLocal }, time.Second, time.Millisecond)
	reduced := inBackground(func() error {
		_, err := m.SetRemotePolicy(t.Context(), "user-1", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyObserve})
		return err
	})
	require.Eventually(t, func() bool { return m.EffectivePolicy() == policyObserve }, testWait, time.Millisecond)

	release()
	require.NoError(t, await(t, opened))
	requireReason(t, await(t, taken), reasonPolicyDisabled)
	require.NoError(t, await(t, reduced))
	settle(t, m)
	assert.Len(t, c.releasesOf("tab"), 1)
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
	assert.False(t, c.awaitRequest(t, isOverlay).GetUpdateOverlay().GetActiveControl(), "the indicator shows the local user")
	assert.Contains(t, auditDetails(t, m), "the new controller was refused")
}

func TestRefusedTakeoverKeepsTheConnectionWhenANewNativeSessionRuns(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	companion := presentCompanion(m)
	request := &leapmuxv1.SetComputerControlRequest{TabId: "tab", Controller: controllerLocal, SessionGeneration: generation}
	revoked := m.revokeForTakeover(request)
	require.NotNil(t, revoked)

	// These two operations waited for policyMu before the takeover.
	failOver(t, m)
	_, err := handBack(t, m, "tab", controllerAgent, "")
	require.NoError(t, err)

	m.policyMu.Lock()
	_, err = m.setControl(t.Context(), Actor{Kind: actorViewer, ID: "user-1"}, request, revoked)
	m.policyMu.Unlock()
	requireReason(t, err, reasonStale)
	select {
	case <-companion.closed:
		t.Error("the stop of the old native session released its inputs, so every session must continue")
	default:
	}
	state := m.SessionState("tab")
	assert.Equal(t, statusActive, state.GetStatus())
	assert.Equal(t, controllerAgent, state.GetController(), "the user gave control to the new agent")
}

// The view would otherwise stop to take input until Private Entry runs.
func TestTheViewerInControlKeepsItWhenPrivateEntryBegins(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", nil)
	openTestWatch(t, m, "tab", "other", nil)
	grantControl(t, m, "tab", controllerViewer, "viewer")
	enter := func(viewerID string) *controlRevocation {
		return m.revokeForTakeover(&leapmuxv1.SetComputerControlRequest{TabId: "tab", ViewerId: viewerID, PrivateEntry: true, SessionGeneration: generation})
	}
	assert.Nil(t, enter("viewer"))
	assert.Equal(t, controllerViewer, m.SessionState("tab").GetController())
	assert.NotNil(t, enter("other"))
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController())
}
