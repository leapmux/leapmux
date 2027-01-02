package computer

import (
	"slices"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
)

func TestEachRequestGivesTheSameReasonForTheSameState(t *testing.T) {
	t.Parallel()
	type call func(m *Manager, t *testing.T, tabID string, generation uint64) error
	requests := map[string]call{
		"Inspect": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			query := inspectQuery(tabID, "ocr")
			query.ExpectedSessionGeneration = generation
			_, err := m.Inspect(t.Context(), query, "")
			return err
		},
		"HitTest": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			_, err := m.HitTest(t.Context(), &leapmuxv1.HitTestComputerElementRequest{TabId: tabID, ExpectedSessionGeneration: generation})
			return err
		},
		"Act": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
				TabId: tabID, SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
			})
			return err
		},
		"SendViewerInput": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			_, err := m.SendViewerInput(t.Context(), "user-1", &leapmuxv1.SendComputerInputRequest{
				TabId: tabID, ViewerId: "other", SessionGeneration: generation, Events: []*leapmuxv1.ComputerInput{testMove()},
			})
			return err
		},
		"HandOff": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			_, err := m.HandOff(t.Context(), Actor{Kind: actorAgent, ID: "agent"}, &leapmuxv1.HandOffComputerRequest{TabId: tabID, SessionGeneration: generation, Reason: "Sign in"})
			return err
		},
		"SetRecording": func(m *Manager, t *testing.T, tabID string, generation uint64) error {
			_, err := m.SetRecording(t.Context(), Actor{Kind: actorViewer, ID: "user-1"}, &leapmuxv1.SetComputerRecordingRequest{TabId: tabID, SessionGeneration: generation, Active: true})
			return err
		},
		"SetPicker": func(m *Manager, t *testing.T, tabID string, _ uint64) error {
			_, err := m.SetPicker(t.Context(), &leapmuxv1.SetComputerPickerRequest{TabId: tabID, Active: true})
			return err
		},
		"startRecording": func(m *Manager, t *testing.T, tabID string, _ uint64) error {
			_, err := startTestRecording(m, tabID, true, "")
			return err
		},
	}
	for _, state := range []struct {
		name    string
		enter   func(*testing.T, *Manager, *testCompanion)
		reason  leapmuxv1.RpcErrorReason
		exempt  []string
		changes map[string]leapmuxv1.RpcErrorReason
	}{
		{name: "policy off", reason: reasonPolicyDisabled, enter: func(t *testing.T, m *Manager, _ *testCompanion) {
			err := setLocalPolicy(t, m, policyOff)
			require.NoError(t, err)
		}},
		{name: "viewing only", reason: reasonPolicyDisabled, exempt: []string{"Inspect", "HitTest", "SetPicker", "startRecording"},
			enter: func(t *testing.T, m *Manager, _ *testCompanion) {
				err := setLocalPolicy(t, m, policyObserve)
				require.NoError(t, err)
			}},
		{name: "Private Entry", reason: reasonHostPaused, changes: map[string]leapmuxv1.RpcErrorReason{"SendViewerInput": reasonLeaseHeld},
			enter: func(t *testing.T, m *Manager, _ *testCompanion) { enterPrivateEntry(t, m, "tab", "viewer") }},
		{name: "awaiting handback", reason: reasonAwaitingHandback, enter: func(t *testing.T, m *Manager, c *testCompanion) { pauseByStopShortcut(t, m, c, "tab") }},
	} {
		t.Run(state.name, func(t *testing.T) {
			t.Parallel()
			m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
			c := connectTestCompanion(t, m)
			openTestSession(t, m, "tab", "agent")
			openTestWatch(t, m, "tab", "viewer", nil)
			state.enter(t, m, c)
			for name, request := range requests {
				want := state.reason
				if other, ok := state.changes[name]; ok {
					want = other
				}
				if slices.Contains(state.exempt, name) {
					continue
				}
				var refusal *DomainError
				err := request(m, t, "tab", m.SessionState("tab").GetSessionGeneration())
				if assert.ErrorAs(t, err, &refusal, name) {
					assert.Equal(t, want, refusal.Reason, "%s: %s", name, refusal.Message)
				}
			}
		})
	}

	m := newTestManager(t, ManagerConfig{DataDir: t.TempDir()})
	connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	for name, request := range requests {
		var refusal *DomainError
		require.ErrorAs(t, request(m, t, "missing", generation), &refusal, name)
		assert.Equal(t, codes.NotFound, refusal.Code, name)
	}
	for _, name := range []string{"Inspect", "HitTest", "Act", "HandOff", "SetRecording", "SendViewerInput"} {
		requireReason(t, requests[name](m, t, "tab", generation+1), reasonStale)
	}
	for _, name := range []string{"Act", "HandOff", "SetRecording", "SendViewerInput"} {
		requireReason(t, requests[name](m, t, "tab", 0), reasonStale)
	}
	m.mu.Lock()
	m.shutdown = true
	m.mu.Unlock()
	for name, request := range requests {
		assert.ErrorContains(t, request(m, t, "tab", generation), "shutting down", name)
	}
	m.mu.Lock()
	m.shutdown = false
	m.mu.Unlock()
}

func TestRenewAgentLeaseKeepsControlOnlyForItsHolder(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: 30 * time.Second})
	connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "agent")
	pass := func(renewing string, seconds int) {
		for range seconds {
			clock.Advance(time.Second).MustWait(t.Context())
			m.RenewAgentLease("tab", renewing)
		}
		m.CheckLeaseExpirations(t.Context())
	}
	m.RenewAgentLease("missing", "agent")
	m.RenewAgentLease("tab", "agent")
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController(), "a request gives no control")

	grantControl(t, m, "tab", controllerAgent, "")
	pass("agent", 90)
	assert.Equal(t, controllerAgent, m.SessionState("tab").GetController(), "an agent that waits or reads keeps control")
	pass("another-agent", 31)
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController(), "another agent cannot renew the lease")
	pass("agent", 1)
	assert.Equal(t, controllerLocal, m.SessionState("tab").GetController(), "a lease that ended does not come back")

	assert.Equal(t, 5*time.Minute, DefaultAgentLeaseTTL)
}

func TestExpiredLeaseStopsTheAgentBeforeTheNextCheck(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	m := newTestManager(t, ManagerConfig{Clock: clock, AgentLeaseTTL: 500 * time.Millisecond})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	clock.Advance(600 * time.Millisecond).MustWait(t.Context())
	require.Equal(t, controllerAgent, m.SessionState("tab").GetController(), "the periodic check did not run yet")
	_, err := m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick()},
	})
	requireReason(t, err, reasonLeaseHeld)
	assert.Empty(t, c.requestsWhere(isAction))
}

func TestBatchWithoutStopOnErrorDistinguishesARefusalFromAnUnknownResult(t *testing.T) {
	t.Parallel()
	const (
		none       = leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_NONE
		unverified = leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_UNVERIFIED
		confirmed  = leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED
		mismatch   = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH
	)
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	grantControl(t, m, "tab", controllerAgent, "")
	act := func(answer *computeripcv1.IpcEnvelope) (*leapmuxv1.ActOnComputerResponse, error) {
		c.forgetRequests(t, m)
		c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
			return answer, verbOf(request) == "click"
		})
		return m.Act(t.Context(), actorAgent, "agent", &leapmuxv1.ActOnComputerRequest{
			TabId: "tab", SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{testClick(), computeraction.Input(computeraction.Scroll(nil, 0, 40))},
		})
	}

	reply, err := act(companionRefusal(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "no such element"))
	require.NoError(t, err)
	require.Len(t, reply.GetEffects(), 2)
	assert.Equal(t, none, reply.GetEffects()[0].GetStatus())
	assert.Equal(t, "no such element", reply.GetEffects()[0].GetErrorMessage())
	assert.Equal(t, confirmed, reply.GetEffects()[1].GetStatus())
	assert.True(t, c.requestsWhere(isAction)[0].GetExecuteAction().GetVerifyEffect())

	reply, err = act(companionRefusal(codes.DeadlineExceeded, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "timed out"))
	require.NoError(t, err)
	require.Len(t, reply.GetEffects(), 1, "the next action would act on an unknown state")
	assert.Equal(t, unverified, reply.GetEffects()[0].GetStatus())
	assert.Equal(t, "timed out", reply.GetEffects()[0].GetErrorMessage())

	_, err = act(companionRefusal(codes.FailedPrecondition, mismatch, "another window has the focus"))
	requireReason(t, err, mismatch)
	assert.Len(t, c.requestsWhere(isAction), 1)
}

func TestNewBoundAgentDoesNotInheritTheLeaseOfTheOldOne(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m)
	openTestSession(t, m, "tab", "old")
	grantControl(t, m, "tab", controllerAgent, "")
	m.CommitFailoverBinding("tab", "new")
	_, err := m.Act(t.Context(), actorAgent, "new", &leapmuxv1.ActOnComputerRequest{
		TabId: "tab", SessionGeneration: m.SessionState("tab").GetSessionGeneration(), Actions: []*leapmuxv1.ComputerAction{testClick()},
	})
	requireReason(t, err, reasonLeaseHeld)
	assert.Empty(t, c.requestsWhere(isAction))
}

func TestServiceSeesTheAdmissionOfASession(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{Queries: openTestQueries(t)})
	c := connectTestCompanion(t, m)
	_, err := m.AdmitInspection("tab", 0)
	require.ErrorContains(t, err, "not found")
	generation := openTestSession(t, m, "tab", "agent").GetSessionGeneration()
	openTestWatch(t, m, "tab", "viewer", nil)
	for _, accepted := range []uint64{0, generation} {
		state, err := m.AdmitInspection("tab", accepted)
		require.NoError(t, err)
		assert.Equal(t, generation, state.GetSessionGeneration())
	}
	_, err = m.AdmitInspection("tab", generation+1)
	requireReason(t, err, reasonStale)

	private := enterPrivateEntry(t, m, "tab", "viewer")
	_, err = m.AdmitInspection("tab", 0)
	requireReason(t, err, reasonHostPaused)
	state, err := m.AdmitWait("tab", 0)
	require.NoError(t, err, "a wait that reads no screen")
	assert.True(t, state.GetPrivateEntry())
	_, err = m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: "tab", Controller: controllerLocal, SessionGeneration: private.GetSessionGeneration(),
	})
	require.NoError(t, err)

	pauseByStopShortcut(t, m, c, "tab")
	_, err = m.AdmitInspection("tab", 0)
	requireReason(t, err, reasonAwaitingHandback)
	state, err = m.AdmitWait("tab", 0)
	require.NoError(t, err)
	assert.Equal(t, statusAwaitingHandback, state.GetStatus())
	_, err = m.AdmitWait("tab", state.GetSessionGeneration()+1)
	requireReason(t, err, reasonStale)

	writeLocalPolicy(t, m, policyOff)
	_, _, err = m.ReloadPolicy(t.Context())
	require.NoError(t, err)
	_, err = m.AdmitWait("tab", 0)
	requireReason(t, err, reasonPolicyDisabled)
}
