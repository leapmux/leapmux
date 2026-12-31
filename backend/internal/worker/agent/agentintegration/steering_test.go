package agentintegration_test

import (
	"errors"
	"fmt"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// steeringStub is an InputSteerer whose SupportsSteering answer the test
// controls. It embeds agenttest.IdleAgent (agenttest/agent_stubs.go) for the
// rest of the Agent surface, because manager_test.go's stubProvider is
// `//go:build unix` and this case has no platform behaviour.
type steeringStub struct {
	agenttest.IdleAgent
	supports bool
}

func (s *steeringStub) SteerInput(agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputAdmitted}, nil
}
func (s *steeringStub) SupportsSteering() bool { return s.supports }

// The assertion keeps the stub an InputSteerer when the interface changes. A
// stub that stopped being one would make the capability test pass for the
// wrong reason.
var _ agent.InputSteerer = (*steeringStub)(nil)

// Manager.SupportsSteering asks the provider and reports the answer. It never
// assumes true for a provider that implements SteerInput, because the Manager
// publishes this answer to the client, which shows or hides the Steer control.
func TestManagerSupportsSteeringAsksTheProvider(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("refuses", &steeringStub{})
	m.PutAgentForTest("accepts", &steeringStub{supports: true})
	m.PutAgentForTest("plain", agenttest.IdleAgent{})

	assert.False(t, m.SupportsSteering("refuses"),
		"a provider that answers false must not claim the capability")
	assert.True(t, m.SupportsSteering("accepts"))
	assert.False(t, m.SupportsSteering("plain"),
		"a provider that does not implement SteerInput cannot steer")
	assert.False(t, m.SupportsSteering("unknown-agent"))
}

// busyProvider refuses every send the way a provider inside its own turn does,
// and counts the republishes the Manager asks for. It embeds IdleAgent for the
// rest of the Agent surface, for the same reason steeringStub does.
type busyProvider struct {
	agenttest.IdleAgent
	refuse    error
	republish int
	turnState agent.TurnState
	supports  bool
}

func (p *busyProvider) SendInput(agent.Input) (agent.InputDelivery, error) {
	return agent.InputDelivery{}, p.refuse
}
func (p *busyProvider) SteerInput(agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputAdmitted}, nil
}
func (p *busyProvider) SupportsSteering() bool { return p.supports }
func (p *busyProvider) PublishTurnActive() agent.TurnState {
	p.republish++
	return p.turnState
}

func TestManagerSendInputRepublishesTheTurnARefusalDisproves(t *testing.T) {
	t.Parallel()

	// A busy refusal is PROOF that the Worker's view of the turn was wrong: it
	// dispatched into a turn the provider was already running. Both consumers of
	// the flag -- the activity state and the input queue's dispatch guard -- are
	// wrong at that moment, and this is where they are repaired. Doing it here
	// rather than in each provider is what stops a sixth provider from leaving
	// it out.
	for _, tc := range []struct {
		name          string
		refuse        error
		republish     int
		turnState     agent.TurnState
		supports      bool
		wantSteerable bool
	}{
		{
			name: "busy steering provider", refuse: fmt.Errorf("send: %w", agent.ErrAgentBusy), republish: 1,
			turnState: agent.TurnState{Active: true, Steerable: true}, supports: true, wantSteerable: true,
		},
		{
			name: "busy classified compaction", refuse: fmt.Errorf("send: %w", agent.ErrAgentBusy), republish: 1,
			turnState: agent.TurnState{Active: true}, supports: true,
		},
		{
			name: "busy non-steering provider", refuse: fmt.Errorf("send: %w", agent.ErrAgentBusy), republish: 1,
			turnState: agent.TurnState{Active: true},
		},
		{name: "delivered", refuse: nil, republish: 0},
		{name: "other failure", refuse: errors.New("broken pipe"), republish: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			provider := &busyProvider{refuse: tc.refuse, turnState: tc.turnState, supports: tc.supports}
			m := agent.NewManager(testRegistry, nil)
			m.PutAgentForTest("agent-1", provider)

			_, err := m.SendInput("agent-1", agent.Input{Text: "later turn"})
			assert.Equal(t, tc.refuse != nil, err != nil)
			assert.Equal(t, tc.republish, provider.republish,
				"only a busy refusal disproves the Worker's view of the turn")
			if tc.republish > 0 {
				var busyErr *agent.AgentBusyError
				require.ErrorAs(t, err, &busyErr)
				assert.Equal(t, tc.wantSteerable, busyErr.ActiveTurnSteerable)
			}
		})
	}
}

// steerRecorder records each steer that reaches the provider, and the session
// of each session-checked steer.
type steerRecorder struct {
	agenttest.IdleAgent
	sendReceipt   agent.NativeInputReceipt
	steerDelivery agent.InputDelivery
	steerErr      error
	prepareErr    error
	requests      []agent.SteerRequest
	sessions      []string
}

func (r *steerRecorder) SendInput(agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(r.sendReceipt, nil)
}

func (r *steerRecorder) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	r.sessions = append(r.sessions, sessionID)
	return agent.InputStartedTurn.WithReceipt(r.sendReceipt, nil)
}

func (r *steerRecorder) SteerInput(request agent.SteerRequest) (agent.InputDelivery, error) {
	r.requests = append(r.requests, request)
	return r.steerDelivery, r.steerErr
}

func (r *steerRecorder) SteerInputForSession(sessionID string, request agent.SteerRequest) (agent.InputDelivery, error) {
	r.sessions = append(r.sessions, sessionID)
	return r.SteerInput(request)
}

func (*steerRecorder) SupportsSteering() bool { return true }

func (r *steerRecorder) PrepareInputProcess() error { return r.prepareErr }

func (*steerRecorder) InputProcessRecoveryRequired() bool { return false }

var (
	_ agent.SessionInputSteerer  = (*steerRecorder)(nil)
	_ agent.InputProcessPreparer = (*steerRecorder)(nil)
)

// A provider that drops a steer hands back the request it received, so the
// request must reach it whole: the queue item first of all.
func TestManagerSteerInputHandsTheProviderTheWholeRequest(t *testing.T) {
	t.Parallel()

	wantSend := agent.NativeInputReceipt{SessionID: "session-1", InputID: "send-1", TurnID: "turn-1"}
	wantSteer := agent.NativeInputReceipt{SessionID: "session-1", InputID: "steer-1", TurnID: "turn-1"}
	provider := &steerRecorder{sendReceipt: wantSend, steerDelivery: agent.InputDelivery{Receipt: wantSteer}}
	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("agent-1", provider)
	request := agent.SteerRequest{
		InputID: "input-1", Content: "Also check the tests.",
		Attachments: []*leapmuxv1.Attachment{{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("body")}},
	}

	gotSend, err := m.SendInput("agent-1", agent.Input{Text: "Start a turn."})
	require.NoError(t, err)
	assert.Equal(t, wantSend, gotSend.Receipt)

	gotSessionSend, err := agent.SendInputToSession(provider, "session-1", agent.Input{Text: "Follow up."})
	require.NoError(t, err)
	assert.Equal(t, wantSend, gotSessionSend.Receipt)

	delivery, err := m.SteerInput("agent-1", request)
	require.NoError(t, err)
	assert.Equal(t, wantSteer, delivery.Receipt)
	assert.Equal(t, []agent.SteerRequest{request}, provider.requests)

	sessionDelivery, err := agent.SteerInputToSession(provider, "session-1", request)
	require.NoError(t, err)
	assert.Equal(t, wantSteer, sessionDelivery.Receipt)
	assert.Equal(t, []string{"session-1", "session-1"}, provider.sessions)
	assert.Equal(t, []agent.SteerRequest{request, request}, provider.requests)
}

// A steer without its queue item could not come back if the provider dropped
// it, so both steer paths refuse it before a provider reads it.
func TestSteerRefusesARequestWithoutAQueueItem(t *testing.T) {
	t.Parallel()

	provider := &steerRecorder{}
	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("agent-1", provider)
	request := agent.SteerRequest{Content: "Also check the tests."}

	_, err := m.SteerInput("agent-1", request)
	require.ErrorContains(t, err, "states no queue item")
	_, err = agent.SteerInputToSession(provider, "session-1", request)
	require.ErrorContains(t, err, "states no queue item")
	assert.Empty(t, provider.requests)
	assert.Empty(t, provider.sessions)
}

type observedGoalCommand struct {
	delivery agent.GoalCommandDelivery
	text     string
}

type rowAtEchoSteerStub struct {
	steerRecorder
	disposition   agent.InputDisposition
	observedGoals []observedGoalCommand
}

func (s *rowAtEchoSteerStub) SteerDisposition() agent.InputDisposition { return s.disposition }

func (s *rowAtEchoSteerStub) SendChildInput(string, agent.ChildInput) (agent.InputDelivery, error) {
	return agent.InputDelivery{}, nil
}

func (s *rowAtEchoSteerStub) SteerChildInput(_ string, request agent.SteerRequest) (agent.InputDelivery, error) {
	return s.SteerInput(request)
}

func (s *rowAtEchoSteerStub) ChildSteerPolicy() agent.SteerPolicy {
	return agent.SteerPolicy{Disposition: s.disposition}
}

func (*rowAtEchoSteerStub) ActiveChildTurnState(string) agent.TurnState { return agent.TurnState{} }

func (*rowAtEchoSteerStub) SupportedGoalActions() []agent.GoalAction { return nil }

func (*rowAtEchoSteerStub) PerformGoalAction(agent.GoalAction, string) (agent.GoalOutcome, error) {
	return agent.GoalOutcome{}, nil
}

func (s *rowAtEchoSteerStub) ObserveGoalCommand(delivery agent.GoalCommandDelivery, text string) {
	s.observedGoals = append(s.observedGoals, observedGoalCommand{delivery: delivery, text: text})
}

var (
	_ agent.ChildSteerer      = (*rowAtEchoSteerStub)(nil)
	_ agent.SteerEchoReporter = (*rowAtEchoSteerStub)(nil)
	_ agent.GoalTextCommander = (*rowAtEchoSteerStub)(nil)
)

func TestSteerRejectsSynchronousReceiptWhenRowAtEcho(t *testing.T) {
	t.Parallel()
	for name, delivery := range map[string]agent.InputDelivery{
		"session and input":           {Disposition: agent.InputPendingEcho, Receipt: agent.NativeInputReceipt{SessionID: "s-1", InputID: "i-1"}},
		"session only":                {Disposition: agent.InputPendingEcho, Receipt: agent.NativeInputReceipt{SessionID: "s-1"}},
		"input only":                  {Disposition: agent.InputPendingEcho, Receipt: agent.NativeInputReceipt{InputID: "i-1"}},
		"turn only":                   {Disposition: agent.InputPendingEcho, Receipt: agent.NativeInputReceipt{TurnID: "t-1"}},
		"completed with turn":         {Disposition: agent.InputCompleted, Receipt: agent.NativeInputReceipt{SessionID: "s-1", InputID: "i-1", TurnID: "t-1"}},
		"completed with session only": {Disposition: agent.InputCompleted, Receipt: agent.NativeInputReceipt{SessionID: "s-1"}},
		"completed with input only":   {Disposition: agent.InputCompleted, Receipt: agent.NativeInputReceipt{InputID: "i-1"}},
		"started another turn":        {Disposition: agent.InputStartedTurn},
		"missing expected echo":       {Disposition: agent.InputAdmitted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			provider := &rowAtEchoSteerStub{
				steerDelivery: delivery,
				disposition:   agent.InputPendingEcho,
			}
			m := agent.NewManager(testRegistry, nil)
			m.PutAgentForTest("agent-1", provider)
			req := agent.SteerRequest{InputID: "input-1", Content: "steer"}

			delivery, err := m.SteerInput("agent-1", req)
			require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.Empty(t, delivery.Receipt)

			delivery, err = agent.SteerInputToSession(provider, "s-1", req)
			require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.Empty(t, delivery.Receipt)

			delivery, err = m.SteerChildInput("agent-1", "child-1", req)
			require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			assert.Empty(t, delivery.Receipt)

			assert.Empty(t, provider.observedGoals, "rejected steers must not observe goal commands")
		})
	}
}

func TestSteerReceiptValidationHappyPathsAndGoalObservation(t *testing.T) {
	t.Parallel()

	t.Run("pending echo preserves the empty receipt and observes the goal command", func(t *testing.T) {
		t.Parallel()
		provider := &rowAtEchoSteerStub{disposition: agent.InputPendingEcho, steerDelivery: agent.InputDelivery{Disposition: agent.InputPendingEcho}}
		m := agent.NewManager(testRegistry, nil)
		m.PutAgentForTest("agent-1", provider)
		req := agent.SteerRequest{InputID: "input-1", Content: "/goal ship"}

		delivery, err := m.SteerInput("agent-1", req)
		require.NoError(t, err)
		assert.Equal(t, agent.InputDelivery{Disposition: agent.InputPendingEcho}, delivery)

		delivery, err = agent.SteerInputToSession(provider, "s-1", req)
		require.NoError(t, err)
		assert.Equal(t, agent.InputDelivery{Disposition: agent.InputPendingEcho}, delivery)

		delivery, err = m.SteerChildInput("agent-1", "child-1", req)
		require.NoError(t, err)
		assert.Equal(t, agent.InputDelivery{Disposition: agent.InputPendingEcho}, delivery)

		assert.Equal(t, []observedGoalCommand{
			{delivery: agent.GoalDeliverySteer, text: "/goal ship"},
			{delivery: agent.GoalDeliverySteer, text: "/goal ship"},
		}, provider.observedGoals)
	})

	t.Run("a synchronous command completes before any echo", func(t *testing.T) {
		t.Parallel()
		want := agent.InputDelivery{Disposition: agent.InputCompleted, Receipt: agent.NativeInputReceipt{SessionID: "s-1", InputID: "i-1"}}
		provider := &rowAtEchoSteerStub{steerDelivery: want, disposition: agent.InputPendingEcho}
		m := agent.NewManager(testRegistry, nil)
		m.PutAgentForTest("agent-1", provider)
		req := agent.SteerRequest{InputID: "input-1", Content: "/status"}

		root, err := m.SteerInput("agent-1", req)
		assert.NoError(t, err)
		assert.Equal(t, want, root)
		session, err := agent.SteerInputToSession(provider, "s-1", req)
		assert.NoError(t, err)
		assert.Equal(t, want, session)
		child, err := m.SteerChildInput("agent-1", "child-1", req)
		assert.NoError(t, err)
		assert.Equal(t, want, child)
	})

	t.Run("immediate admission preserves the receipt across all steer paths", func(t *testing.T) {
		t.Parallel()
		want := agent.NativeInputReceipt{SessionID: "s-1", InputID: "i-1", TurnID: "t-1"}
		provider := &rowAtEchoSteerStub{
			steerDelivery: agent.InputDelivery{Receipt: want},
			disposition:   agent.InputAdmitted,
		}
		m := agent.NewManager(testRegistry, nil)
		m.PutAgentForTest("agent-1", provider)
		req := agent.SteerRequest{InputID: "input-1", Content: "/goal keep"}

		delivery, err := m.SteerInput("agent-1", req)
		require.NoError(t, err)
		assert.Equal(t, want, delivery.Receipt)

		delivery, err = agent.SteerInputToSession(provider, "s-1", req)
		require.NoError(t, err)
		assert.Equal(t, want, delivery.Receipt)

		delivery, err = m.SteerChildInput("agent-1", "child-1", req)
		require.NoError(t, err)
		assert.Equal(t, want, delivery.Receipt)

		assert.Equal(t, []observedGoalCommand{
			{delivery: agent.GoalDeliverySteer, text: "/goal keep"},
			{delivery: agent.GoalDeliverySteer, text: "/goal keep"},
		}, provider.observedGoals)
	})
}

func TestSteerProviderErrorTakesPrecedenceOverRowAtEchoReceipt(t *testing.T) {
	t.Parallel()
	provider := &rowAtEchoSteerStub{
		steerDelivery: agent.InputDelivery{Receipt: agent.NativeInputReceipt{SessionID: "s-1", InputID: "i-1", TurnID: "t-1"}},
		steerErr:      agent.ErrNoActiveTurn,
		disposition:   agent.InputPendingEcho,
	}
	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("agent-1", provider)
	req := agent.SteerRequest{InputID: "input-1", Content: "steer"}

	_, err := m.SteerInput("agent-1", req)
	require.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)

	_, err = agent.SteerInputToSession(provider, "s-1", req)
	require.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)

	_, err = m.SteerChildInput("agent-1", "child-1", req)
	require.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)

	assert.Empty(t, provider.observedGoals)
}

func TestSteerErrorPaths(t *testing.T) {
	t.Parallel()
	req := agent.SteerRequest{InputID: "input-1", Content: "steer"}

	t.Run("unknown agent", func(t *testing.T) {
		t.Parallel()
		m := agent.NewManager(testRegistry, nil)
		delivery, err := m.SteerInput("missing", req)
		require.ErrorIs(t, err, agent.ErrAgentNotFound)
		assert.Empty(t, delivery.Receipt)

		delivery, err = m.SteerChildInput("missing", "child-1", req)
		require.ErrorIs(t, err, agent.ErrAgentNotFound)
		assert.Empty(t, delivery.Receipt)
	})

	t.Run("unsupported provider interfaces", func(t *testing.T) {
		t.Parallel()
		m := agent.NewManager(testRegistry, nil)
		m.PutAgentForTest("plain", agenttest.IdleAgent{})
		m.PutAgentForTest("root-only", &steeringStub{supports: true})

		delivery, err := m.SteerInput("plain", req)
		require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
		assert.Empty(t, delivery.Receipt)

		delivery, err = agent.SteerInputToSession(&steeringStub{supports: true}, "s-1", req)
		require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
		assert.Empty(t, delivery.Receipt)

		delivery, err = m.SteerChildInput("root-only", "child-1", req)
		require.ErrorIs(t, err, agent.ErrChildOperationUnsupported)
		assert.Empty(t, delivery.Receipt)
	})

	t.Run("PrepareInputProcess error stops steer before provider call", func(t *testing.T) {
		t.Parallel()
		prepareErr := errors.New("process restart required")
		provider := &rowAtEchoSteerStub{
			prepareErr: prepareErr,
		}
		m := agent.NewManager(testRegistry, nil)
		m.PutAgentForTest("agent-1", provider)

		delivery, err := m.SteerInput("agent-1", req)
		require.ErrorIs(t, err, prepareErr)
		assert.Empty(t, delivery.Receipt)
		assert.Empty(t, provider.requests)
		assert.Empty(t, provider.observedGoals)
	})
}
