package agentintegration_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/launch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubProvider struct {
	groups         []*leapmuxv1.AvailableOptionGroup
	clearContextFn func() (string, error)
}

type preparingSteerProvider struct {
	stubProvider
	prepare func()
}

type steerPolicyProvider struct {
	stubProvider
	policy agent.SteerPolicy
}

func (p *steerPolicyProvider) SteerDisposition() agent.InputDisposition { return p.policy.Disposition }
func (p *steerPolicyProvider) SteerSurvivesTurnEnd() bool               { return p.policy.SurvivesTurnEnd }

func TestManagerSteerPolicyReadsTheProviderDeclarations(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(testRegistry, nil)
	for _, policy := range []agent.SteerPolicy{{}, {Disposition: agent.InputPendingEcho}, {SurvivesTurnEnd: true}, {Disposition: agent.InputPendingEcho, SurvivesTurnEnd: true}} {
		manager.PutAgentForTest("provider", &steerPolicyProvider{policy: policy})
		assert.Equal(t, policy, manager.SteerPolicy("provider"))
	}
	manager.PutAgentForTest("ordinary", &stubProvider{})
	assert.Equal(t, agent.SteerPolicy{}, manager.SteerPolicy("ordinary"))
	assert.Equal(t, agent.SteerPolicy{}, manager.SteerPolicy("missing"))
}

func (p *preparingSteerProvider) PrepareSteer() { p.prepare() }

func TestManagerPrepareSteerCallsAProviderThatPreparesSteers(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(testRegistry, nil)
	calls := 0
	manager.PutAgentForTest("preparer", &preparingSteerProvider{prepare: func() {
		calls++
		// A callback can enter the manager because PrepareSteer releases its lock first.
		manager.PutAgentForTest("during-prepare", &stubProvider{})
	}})
	manager.PrepareSteer("preparer")
	assert.Equal(t, 1, calls)
	assert.True(t, manager.AgentAlive("during-prepare"))
}

func TestManagerPrepareSteerIgnoresOtherProvidersAndUnknownAgents(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(testRegistry, nil)
	manager.PutAgentForTest("ordinary", &stubProvider{})
	assert.NotPanics(t, func() {
		manager.PrepareSteer("ordinary")
		manager.PrepareSteer("missing")
	})
}

// retryStubProvider adds the turn-retry route to the stub.
type retryStubProvider struct {
	stubProvider
	begin func(turnID, model string) (agent.TurnRetry, error)
}

func (s *retryStubProvider) BeginTurnRetry(turnID, model string) (agent.TurnRetry, error) {
	return s.begin(turnID, model)
}

// stubTurnRetry records which phases of one accepted retry ran. A nil hook
// succeeds. Each phase also records whether the lifecycle lock was held.
type stubTurnRetry struct {
	manager *agent.Manager
	agentID string
	replace func() error
	start   func() error

	mu     sync.Mutex
	phases []string
	locked []bool
}

func (r *stubTurnRetry) record(phase string) {
	locked := r.manager.LifecycleLockCallersForTest(r.agentID) > 0
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phases = append(r.phases, phase)
	r.locked = append(r.locked, locked)
}

func (r *stubTurnRetry) Replace() error {
	r.record("replace")
	if r.replace != nil {
		return r.replace()
	}
	return nil
}

func (r *stubTurnRetry) Start() error {
	r.record("start")
	if r.start != nil {
		return r.start()
	}
	return nil
}

func (r *stubTurnRetry) Abandon(error) { r.record("abandon") }

// Phases returns the phases that ran, in order, and whether each one held the
// lifecycle lock.
func (r *stubTurnRetry) Phases() ([]string, []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.phases...), append([]bool(nil), r.locked...)
}

type nonComparableProvider struct {
	agenttest.IdleAgent
	values []string
}

func TestManagerAcceptsANonComparableProvider(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)
	provider := nonComparableProvider{values: []string{"a provider value"}}
	require.NotPanics(t, func() { m.PutAgentForTest("value", provider) })
	assert.True(t, m.AgentAlive("value"))
	assert.NotPanics(t, func() { m.LiveOptionGroups("value", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE) })
}

func (s *stubProvider) AgentID() string { return "stub" }
func (s *stubProvider) SendInput(agent.Input) (agent.InputDelivery, error) {
	return agent.InputDelivery{Disposition: agent.InputStartedTurn}, nil
}
func (s *stubProvider) SendInputForSession(string, agent.Input) (agent.InputDelivery, error) {
	return agent.InputDelivery{}, agent.ErrInputSessionChanged
}

// PublishTurnActive is inert here: a stub holds no turn flag and no sink, and
// Manager.SendInput calls it only after a refusal this stub never returns.
func (s *stubProvider) PublishTurnActive() agent.TurnState {
	return agent.TurnState{}
}
func (s *stubProvider) SendRawInput(agent.RawInput) error { return nil }
func (s *stubProvider) Stop()                             {}
func (s *stubProvider) IsStopped() bool                   { return false }
func (s *stubProvider) DiscardOutput()                    {}
func (s *stubProvider) ClearContext(string) (string, error) {
	if s.clearContextFn != nil {
		return s.clearContextFn()
	}
	return "", agent.ErrContextClearUnsupported
}
func (s *stubProvider) Wait() error                                     { return nil }
func (s *stubProvider) Stderr() string                                  { return "" }
func (s *stubProvider) RootPID() int                                    { return 0 }
func (s *stubProvider) HandleOutput([]byte)                             {}
func (s *stubProvider) OptionGroups() []*leapmuxv1.AvailableOptionGroup { return s.groups }
func (s *stubProvider) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(s.groups))
}
func (s *stubProvider) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	return agent.ConfirmedSettings(options)
}
func (s *stubProvider) Interrupt(stop agent.StopContext) error { return nil }

func TestManager_ClearContextWaitsForLifecycleLock(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	entered := make(chan struct{}, 1)
	m.PutAgentForTest("locked", &stubProvider{clearContextFn: func() (string, error) {
		entered <- struct{}{}
		return "thread-new", nil
	}})

	unlock := m.LockAgent("locked")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := m.ClearContext("locked", "")
		assert.NoError(t, err)
	}()

	premature := false
	select {
	case <-entered:
		premature = true
	case <-time.After(50 * time.Millisecond):
	}
	unlock()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ClearContext did not continue after the lifecycle lock was released")
	}
	assert.False(t, premature, "ClearContext entered the provider while another lifecycle operation held the lock")
}

func TestManager_RetryTurnWithoutAnAgentRefuses(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)

	assert.ErrorIs(t, m.RetryTurn("missing", "turn-1", "gpt-5.5", nil), agent.ErrAgentNotFound)
	assert.Zero(t, m.LifecycleLockCallersForTest("missing"),
		"the failed lookup must release the lifecycle lock")
}

func TestManager_RetryTurnWithoutATurnRetrierRefuses(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("stub", &stubProvider{})

	assert.ErrorIs(t, m.RetryTurn("stub", "turn-1", "gpt-5.5", nil), agent.ErrTurnRetryUnavailable)
	assert.Zero(t, m.LifecycleLockCallersForTest("stub"),
		"the refusal must release the lifecycle lock")
}

func TestManager_RetryTurnPropagatesABeginError(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	m.PutAgentForTest("retrying", &retryStubProvider{begin: func(string, string) (agent.TurnRetry, error) {
		return nil, agent.ErrTurnRetryUnavailable
	}})

	assert.ErrorIs(t, m.RetryTurn("retrying", "turn-1", "gpt-5.5", nil), agent.ErrTurnRetryUnavailable)
	m.WaitTurnRetriesForTest()
	assert.Zero(t, m.LifecycleLockCallersForTest("retrying"),
		"the refusal must release the lifecycle lock")
}

// The RPC answers when the provider accepts the retry. The phases that wait for
// provider requests run after the answer, so a slow stop or history change can never
// reach the caller's deadline.
func TestManager_RetryTurnAnswersBeforeThePhasesRun(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	replacing := make(chan struct{})
	releaseReplace := make(chan struct{})
	retry := &stubTurnRetry{manager: m, agentID: "retrying", replace: func() error {
		close(replacing)
		<-releaseReplace
		return nil
	}}
	var beginLocked bool
	m.PutAgentForTest("retrying", &retryStubProvider{begin: func(turnID, model string) (agent.TurnRetry, error) {
		beginLocked = m.LifecycleLockCallersForTest("retrying") > 0
		assert.Equal(t, "turn-1", turnID)
		assert.Equal(t, "gpt-5.5", model)
		return retry, nil
	}})

	require.NoError(t, m.RetryTurn("retrying", "turn-1", "gpt-5.5", nil),
		"the RPC answers while Replace still waits")
	assert.True(t, beginLocked, "BeginTurnRetry runs under the lifecycle lock")
	<-replacing
	close(releaseReplace)
	m.WaitTurnRetriesForTest()

	phases, locked := retry.Phases()
	assert.Equal(t, []string{"replace", "start"}, phases)
	assert.Equal(t, []bool{true, false}, locked,
		"Replace runs under the lifecycle lock, and Start runs after the lock releases")
	assert.Zero(t, m.LifecycleLockCallersForTest("retrying"))
}

// A Replace that fails states its own failure. Start must not run on a thread
// that was never installed.
func TestManager_RetryTurnSkipsTheStartAfterAFailedReplace(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	retry := &stubTurnRetry{manager: m, agentID: "retrying", replace: func() error { return assert.AnError }}
	m.PutAgentForTest("retrying", &retryStubProvider{begin: func(string, string) (agent.TurnRetry, error) {
		return retry, nil
	}})

	require.NoError(t, m.RetryTurn("retrying", "turn-1", "gpt-5.5", nil))
	m.WaitTurnRetriesForTest()

	phases, _ := retry.Phases()
	assert.Equal(t, []string{"replace"}, phases)
	assert.Zero(t, m.LifecycleLockCallersForTest("retrying"),
		"the failed Replace must release the lifecycle lock")
}

// A Start failure reaches the transcript through the provider. The manager has
// no caller left to answer, so it only completes the goroutine.
func TestManager_RetryTurnCompletesAfterAFailedStart(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	retry := &stubTurnRetry{manager: m, agentID: "retrying", start: func() error { return assert.AnError }}
	m.PutAgentForTest("retrying", &retryStubProvider{begin: func(string, string) (agent.TurnRetry, error) {
		return retry, nil
	}})

	require.NoError(t, m.RetryTurn("retrying", "turn-1", "gpt-5.5", nil))
	m.WaitTurnRetriesForTest()

	phases, _ := retry.Phases()
	assert.Equal(t, []string{"replace", "start"}, phases)
	assert.Zero(t, m.LifecycleLockCallersForTest("retrying"))
}

// A restart between the acceptance and the phases replaces the provider that
// accepted the retry. The retry must not run its requests against the new
// provider, so it ends without a notice.
func TestManager_RetryTurnAbandonsARetryWhoseProviderChanged(t *testing.T) {
	t.Parallel()

	m := agent.NewManager(testRegistry, nil)
	retry := &stubTurnRetry{manager: m, agentID: "retrying"}
	m.PutAgentForTest("retrying", &retryStubProvider{begin: func(string, string) (agent.TurnRetry, error) {
		// A restart registers a new provider while the acceptance still holds
		// the lifecycle lock, so the retry goroutine finds it first.
		m.PutAgentForTest("retrying", &stubProvider{})
		return retry, nil
	}})

	require.NoError(t, m.RetryTurn("retrying", "turn-1", "gpt-5.5", nil))
	m.WaitTurnRetriesForTest()

	phases, locked := retry.Phases()
	assert.Equal(t, []string{"abandon"}, phases, "no request runs against the new provider")
	assert.Equal(t, []bool{false}, locked, "Abandon runs after the lifecycle lock releases")
}

func TestManager_SendInputUnknownAgent(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)

	_, err := m.SendInput("nonexistent", agent.Input{Text: "hello"})
	assert.Error(t, err, "expected error for unknown agent")

	// The error path must release the lifecycle lock. It is taken before the
	// lookup, so a return that skipped the unlock would leave the agent id locked
	// forever -- every later send, restart, or auto-start for it would park on a
	// mutex nobody holds a reason for, and the agent would simply stop responding
	// with no error anywhere. A second send proves the lock came back.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := m.SendInput("nonexistent", agent.Input{Text: "hello again"})
		assert.Error(t, err, "expected error for unknown agent")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second send blocked: the failed send did not release the lifecycle lock")
	}
}

func TestManager_StopAndWaitAgent_NotRunning(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	assert.False(t, m.StopAndWaitAgent("nonexistent"), "expected false for non-running agent")
}

// blockingStub is a stubProvider whose Wait blocks until waitCh is closed, so a test can
// control exactly when the exit goroutine runs its cleanup.
type blockingStub struct {
	stubProvider
	waitCh chan struct{}
}

func (b *blockingStub) Wait() error { <-b.waitCh; return nil }

// rootPIDStub is a blockingStub whose process runs as pid.
type rootPIDStub struct {
	blockingStub
	pid int
}

func (s *rootPIDStub) RootPID() int { return s.pid }

func TestManagerRootPIDs(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)
	assert.Empty(t, m.RootPIDs(), "no agent runs")

	m.PutAgentForTest("running", &rootPIDStub{pid: 4242})
	m.PutAgentForTest("no-process", &rootPIDStub{})
	assert.Equal(t, map[string]int32{"running": 4242}, m.RootPIDs(), "an agent that runs no process is absent")
}

func TestManagerRootPIDsOmitAnAgentWhoseProcessExited(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)
	duringExit := make(chan map[string]int32, 1)
	m.SetOnExit(func(agent.ProcessExit) { duringExit <- m.RootPIDs() })
	provider := &rootPIDStub{waitCh: make(chan struct{}), pid: 4242}
	_, err := m.StartAgentWith(context.Background(), agent.Options{
		AgentID: "exiting", WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		return provider, nil
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]int32{"exiting": 4242}, m.RootPIDs())

	close(provider.waitCh)
	select {
	case pids := <-duringExit:
		// The slot stays registered through the exit callback, but the OS can
		// give the exited process's PID to another process.
		assert.Empty(t, pids, "an exited process's PID is absent while its slot stays registered")
	case <-time.After(30 * time.Second):
		t.Fatal("the exit callback did not run")
	}
}

// blockingRootPIDStub is a stubProvider whose RootPID blocks until release
// closes, after it closes entered.
type blockingRootPIDStub struct {
	stubProvider
	entered chan struct{}
	release chan struct{}
}

func (s *blockingRootPIDStub) RootPID() int {
	close(s.entered)
	<-s.release
	return 4242
}

// RootPIDs asks each provider outside the manager's lock: a provider whose
// RootPID waits on a lock of its own must not hold the manager's lock while
// it waits, or a manager write behind it would block every reader.
func TestManagerRootPIDsAskEachProviderOutsideTheManagersLock(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	m := agent.NewManager(testRegistry, nil)
	provider := &blockingRootPIDStub{entered: make(chan struct{}), release: make(chan struct{})}
	m.PutAgentForTest("slow", provider)

	result := make(chan map[string]int32, 1)
	go func() { result <- m.RootPIDs() }()
	select {
	case <-provider.entered:
	case <-ctx.Done():
		t.Fatal("RootPIDs did not ask the provider")
	}

	// A write of the manager's state proceeds while RootPID runs.
	written := make(chan struct{})
	go func() {
		m.PutAgentForTest("other", &rootPIDStub{pid: 7})
		close(written)
	}()
	select {
	case <-written:
	case <-ctx.Done():
		close(provider.release)
		t.Fatal("RootPIDs held the manager's lock while a provider's RootPID ran")
	}

	close(provider.release)
	select {
	case pids := <-result:
		assert.Equal(t, map[string]int32{"slow": 4242}, pids, "the agent added during the call is not part of its snapshot")
	case <-ctx.Done():
		t.Fatal("RootPIDs did not return")
	}
}

// exitedStub is a stubProvider whose process already exited. Its Wait answers
// err at once.
type exitedStub struct {
	stubProvider
	err error
}

func (s *exitedStub) Wait() error { return s.err }

// managerExitHelperEnv makes TestManagerExitHelper exit with the code that the
// variable holds.
const managerExitHelperEnv = "LEAPMUX_MANAGER_EXIT_HELPER"

// TestManagerExitHelper is the process that exitStatusError runs. It does
// nothing in the test process itself.
func TestManagerExitHelper(t *testing.T) {
	code := os.Getenv(managerExitHelperEnv)
	if code == "" {
		return
	}
	status, err := strconv.Atoi(code)
	if err != nil {
		os.Exit(2)
	}
	os.Exit(status)
}

// exitStatusError returns the error of the Wait of a process that exits with
// code. Only a process that ran gives an *exec.ExitError.
func exitStatusError(t *testing.T, code int) error {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(executable, "-test.run=^TestManagerExitHelper$")
	cmd.Env = append(os.Environ(), managerExitHelperEnv+"="+strconv.Itoa(code))
	err = cmd.Run()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, code, exitErr.ExitCode())
	return err
}

// The exit handler receives the error of the provider's Wait unchanged. A
// provider's Wait joins the process's *exec.ExitError with other errors, as
// providerkit.Process.Wait does, so the handler reads the exit status with
// errors.As.
func TestManagerExitHandlerReceivesTheExitStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		waitErr error
		// wantCode is the exit status inside the error, or 0 for a clean exit.
		wantCode int
	}{
		{name: "a clean exit", waitErr: nil},
		{name: "a joined exit status", waitErr: errors.Join(exitStatusError(t, 3), nil), wantCode: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exits := make(chan error, 1)
			m := agent.NewManager(testRegistry, func(processExit agent.ProcessExit) {
				err := processExit.Err
				exits <- err
			})
			_, err := m.StartAgentWith(t.Context(), agent.Options{AgentID: "exited", WorkingDir: t.TempDir()}, agenttest.Nop(),
				func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return &exitedStub{err: tc.waitErr}, nil
				})
			require.NoError(t, err)
			var got error
			select {
			case got = <-exits:
			case <-time.After(30 * time.Second):
				t.Fatal("the exit handler did not run")
			}
			assert.Equal(t, tc.waitErr, got)
			if tc.wantCode == 0 {
				assert.NoError(t, got)
				return
			}
			var exitErr *exec.ExitError
			require.ErrorAs(t, got, &exitErr)
			assert.Equal(t, tc.wantCode, exitErr.ExitCode())
		})
	}
}

type noisyExitStub struct {
	exitedStub
	stderr string
}

func (s *noisyExitStub) Stderr() string { return s.stderr }

// A user sends the log file of LeapMux Desktop to other people, and the standard
// error of an agent can quote the conversation.
//
// It cannot run in parallel, because it replaces the process logger.
func TestManagerKeepsTheStderrOfAnAgentOutOfTheLogFile(t *testing.T) {
	previous := slog.Default()
	var file testutil.LogBuffer
	logging.SetMirror(&file)
	logging.Setup()
	t.Cleanup(func() {
		logging.SetMirror(nil)
		slog.SetDefault(previous)
	})
	exited := make(chan struct{})
	m := agent.NewManager(testRegistry, func(agent.ProcessExit) { close(exited) })
	_, err := m.StartAgentWith(t.Context(), agent.Options{AgentID: "noisy", WorkingDir: t.TempDir()}, agenttest.Nop(),
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return &noisyExitStub{err: exitStatusError(t, 3), stderr: "the user asked about payroll"}, nil
		})
	require.NoError(t, err)

	testutil.Receive(t, exited, "the exit of the agent")

	assert.Contains(t, file.String(), `"agent_id":"noisy"`)
	assert.Contains(t, file.String(), "exit status 3")
	assert.Contains(t, file.String(), "omitted (28 bytes)")
	assert.NotContains(t, file.String(), "payroll")
}

func TestManager_ExitCallbackRunsBeforeSlotRelease(t *testing.T) {
	t.Parallel()

	type exitView struct{ hasAgent, alive bool }
	m := agent.NewManager(testRegistry, nil)
	viewDuringExit := make(chan exitView, 1)
	m.SetOnExit(func(processExit agent.ProcessExit) {
		agentID := processExit.AgentID

		viewDuringExit <- exitView{hasAgent: m.HasAgent(agentID), alive: m.AgentAlive(agentID)}
	})
	provider := &blockingStub{waitCh: make(chan struct{})}
	_, err := m.StartAgentWith(context.Background(), agent.Options{
		AgentID: "exiting", WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		return provider, nil
	})
	require.NoError(t, err)

	close(provider.waitCh)
	select {
	case view := <-viewDuringExit:
		assert.True(t, view.hasAgent, "the exit callback must pause the queue before the slot permits a restart")
		// The slot outliving the process is exactly why HasAgent cannot answer
		// "may I write to this provider". A caller that is about to write asks
		// AgentAlive, or it writes to a closed pipe and fails the user's input.
		assert.False(t, view.alive, "a provider that already exited must not read as alive")
	case <-time.After(2 * time.Second):
		t.Fatal("exit callback did not run")
	}
	require.Eventually(t, func() bool { return !m.HasAgent("exiting") }, time.Second, 10*time.Millisecond)
}

// TestManager_ExitGoroutineHonorsIdentityGuard verifies the stop-restart race fix: the old
// provider's background Wait goroutine, when it unblocks AFTER a new provider has taken the
// agent's slot (the restart case), must NOT delete the new provider's map entry or its
// cache. Without the identity check, the stale goroutine would orphan the just-restarted
// agent (SendInput -> ErrAgentNotFound) and wipe its cache.
func TestManager_ExitGoroutineHonorsIdentityGuard(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	exited := make(chan struct{})
	m.SetOnExit(func(processExit agent.ProcessExit) { close(exited) })

	// Provider A blocks in Wait until released; it is registered with a cache entry.
	old := &blockingStub{
		groups: []*leapmuxv1.AvailableOptionGroup{{Id: agent.OptionIDModel, CurrentValue: "a"}},
		waitCh: make(chan struct{}),
	}
	_, err := m.StartAgentWith(context.Background(), agent.Options{
		AgentID:    "r",
		Options:    map[string]string{agent.OptionIDModel: "a"},
		WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return old, nil })
	require.NoError(t, err)
	require.True(t, m.HasAgent("r"))

	// Simulate a restart that already replaced A with a new provider B (and its cache)
	// while A's Wait goroutine is still blocked.
	newProvider := &blockingStub{
		groups: []*leapmuxv1.AvailableOptionGroup{{Id: agent.OptionIDModel, CurrentValue: "b"}},
		waitCh: make(chan struct{}),
	}
	m.PutAgentForTest("r", newProvider)
	m.SeedCachedCatalogForTest("r", newProvider.groups, "b")

	// Release A; its goroutine fires onExit, then runs the identity-guarded delete.
	close(old.waitCh)
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("exit goroutine did not run")
	}

	got, ok := m.AgentForTest("r")
	_, cachedModel, cacheOk := m.CachedCatalogForTest("r")
	assert.True(t, ok, "restarted provider B must survive the old provider's exit")
	assert.True(t, got == agent.Agent(newProvider), "the slot must still hold B, not be deleted by A's stale goroutine")
	assert.True(t, cacheOk, "B's cache entry must survive A's exit")
	assert.Equal(t, "b", cachedModel, "B's cache must not be clobbered by A's goroutine")

	close(newProvider.waitCh)
}

// stopSignalStub is a blockingStub that signals when Stop() is called. stopAndWait reads the
// manager maps (capturing the exit-done channel) BEFORE it calls Stop(), so a test can wait on
// `stopped` to know stopAndWait has captured the channel before releasing Wait -- making the
// stop/exit ordering deterministic instead of racing the exit goroutine's slot delete.
type stopSignalStub struct {
	blockingStub
	stopped chan struct{}
}

func (s *stopSignalStub) Stop() { close(s.stopped) }

// TestManager_StopAndWaitWaitsForOnExit is the regression guard for the onExit restart race:
// stopAndWait must not return until the exiting process's background goroutine -- including its
// onExit cleanup (ClearPendingControlRequests, which deletes by agent id alone) -- has fully
// finished. Otherwise a new provider registered right after a restart's stopAndWait could have
// its freshly-persisted control requests wiped by the old process's late onExit. Waiting makes
// the old process's teardown happen-before any new provider is registered.
func TestManager_StopAndWaitWaitsForOnExit(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	onExitStarted := make(chan struct{})
	releaseOnExit := make(chan struct{})
	m.SetOnExit(func(processExit agent.ProcessExit) {
		close(onExitStarted)
		<-releaseOnExit // hold onExit open so the test can observe stopAndWait still blocked
	})

	old := &stopSignalStub{
		waitCh:  make(chan struct{}),
		stopped: make(chan struct{}),
	}
	_, err := m.StartAgentWith(context.Background(), agent.Options{
		AgentID:    "w",
		Options:    map[string]string{agent.OptionIDModel: "a"},
		WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return old, nil })
	require.NoError(t, err)

	stopReturned := make(chan struct{})
	go func() {
		m.StopAndWaitAgent("w")
		close(stopReturned)
	}()

	// Wait until stopAndWait has captured the exit-done channel (it calls Stop() right after),
	// THEN release Wait so the exit goroutine can't delete the slot before stopAndWait sees it.
	<-old.stopped
	close(old.waitCh)

	// The exit goroutine reaches onExit and blocks there. stopAndWait MUST still be blocked --
	// it waits on the exit goroutine's done channel, which is closed only after onExit returns.
	<-onExitStarted
	select {
	case <-stopReturned:
		t.Fatal("stopAndWait returned while the exit goroutine's onExit was still running")
	case <-time.After(100 * time.Millisecond):
	}

	// Let onExit finish; stopAndWait then unblocks and returns.
	close(releaseOnExit)
	select {
	case <-stopReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("stopAndWait did not return after onExit completed")
	}
}

// TestManager_OptionGroupsForRow_SurfacesModelFromRow guards S5: a NOT-running dynamic-model ACP
// provider with no persisted catalog but a model on the row (a LEAPMUX_*_DEFAULT_MODEL override
// that never ran, so no model list was ever discovered) still surfaces a read-only model group, so
// the remote CLI's by-id model read reports the stored model instead of "".
func TestManager_OptionGroupsForRow_SurfacesModelFromRow(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	groups := m.OptionGroupsForRow("not-running", dynamicModelProvider, "anthropic/claude-sonnet-4", nil)

	mg := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, mg, "a model group is surfaced from the row's model even with no discovered catalog")
	assert.Equal(t, "anthropic/claude-sonnet-4", mg.GetCurrentValue())
	assert.False(t, mg.GetMutable(), "the synthesized model group is read-only (there is no selectable list)")

	// A no-op when no model is known: nothing to surface.
	none := m.OptionGroupsForRow("not-running-2", dynamicModelProvider, "", nil)
	assert.Nil(t, optionids.GroupByID(none, agent.OptionIDModel), "no model group is invented when the row has no model")
}

// TestManager_OptionGroupsRefreshesCacheFromLive verifies the running cache is refreshed
// from the live catalog, so a model discovered after start (or a live setting change)
// survives a transiently EMPTY live read instead of falling back to the start-time
// (here: never-seeded) catalog.
func TestManager_OptionGroupsRefreshesCacheFromLive(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	// Provider starts with an EMPTY catalog, so StartAgent seeds no cache entry.
	p := &blockingStub{waitCh: make(chan struct{})}
	_, err := m.StartAgentWith(context.Background(), agent.Options{
		AgentID:    "c",
		Options:    map[string]string{agent.OptionIDModel: "x"},
		WorkingDir: t.TempDir(),
	}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return p, nil })
	require.NoError(t, err)
	_, _, seeded := m.CachedCatalogForTest("c")
	require.False(t, seeded, "an empty start-time catalog seeds no cache entry")

	// The agent now reports a richer catalog (model + a server-driven config option).
	p.groups = []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, CurrentValue: "x", Options: []*leapmuxv1.AvailableOption{{Id: "x"}}},
		{Id: "reasoning_effort", Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "high"}, {Id: "low"}}},
	}
	// A read while running returns the live catalog AND refreshes the cache.
	require.NotNil(t, optionids.GroupByID(m.OptionGroups("c", staticCatalogProvider, "x"), "reasoning_effort"))

	// The live catalog then goes transiently empty; the read must fall back to the
	// refreshed cache (carrying reasoning_effort), not a degenerate static fallback.
	p.groups = nil
	assert.NotNil(t, optionids.GroupByID(m.OptionGroups("c", staticCatalogProvider, "x"), "reasoning_effort"),
		"a transient empty live catalog serves the freshest cached catalog")

	close(p.waitCh)
}

func TestManager_StopUnknownAgent(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	// Should not panic.
	m.StopAgent("nonexistent")
}

func TestManager_CurrentSettings(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)

	assert.Nil(t, m.CurrentSettings("missing-agent").SurfacedOptions)

	// Registered agent → the provider's in-memory confirmed option values, letting
	// callers read back the effort the agent actually confirmed (e.g. an
	// ultracode request downgraded to xhigh) without a DB round-trip.
	m.PutAgentForTest("running-agent", &stubProvider{groups: []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDEffort, CurrentValue: "xhigh"},
	}})

	got := m.CurrentSettings("running-agent")
	require.NotNil(t, got.SurfacedOptions)
	assert.Equal(t, "xhigh", got.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionSettlementConfirmed, got.Settlements[agent.OptionIDEffort].State)
}

func TestManager_PreloadCache(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	groups := []*leapmuxv1.AvailableOptionGroup{
		{Id: "thinkingBudget", Label: "Thinking Budget", Options: []*leapmuxv1.AvailableOption{
			{Id: "low", Name: "Low"},
			{Id: "high", Name: "High"},
		}},
	}

	// Preload cache for a non-running agent.
	m.PreloadCache("preloaded-agent", groups)

	// OptionGroups should return preloaded groups (not static defaults).
	gotGroups := m.OptionGroups("preloaded-agent", staticCatalogProvider, "")
	require.Len(t, gotGroups, 1)
	assert.Equal(t, "thinkingBudget", gotGroups[0].GetId())
	assert.Len(t, gotGroups[0].GetOptions(), 2)
}

// TestManager_OptionGroupsForRowUsesRowSnapshotNotSharedCache guards S4: for a not-running agent
// the row is authoritative (the cache entry was dropped on exit and is only ever re-seeded from
// per-caller row snapshots), so OptionGroupsForRow builds from the CALLER'S snapshot rather than
// the shared cache. A stale catalog a concurrent reader's older snapshot left in the shared cache
// must NOT be served in place of the caller's fresher one.
func TestManager_OptionGroupsForRowUsesRowSnapshotNotSharedCache(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	stale := []*leapmuxv1.AvailableOptionGroup{
		{Id: "thinkingBudget", Label: "Thinking Budget", Options: []*leapmuxv1.AvailableOption{{Id: "low", Name: "Low"}}},
	}
	fresh := []*leapmuxv1.AvailableOptionGroup{
		{Id: "thinkingBudget", Label: "Thinking Budget", Options: []*leapmuxv1.AvailableOption{
			{Id: "low", Name: "Low"}, {Id: "high", Name: "High"},
		}},
	}

	// A concurrent reader's OLDER snapshot lands in the shared cache.
	m.PreloadCache("a", stale)

	// This reader holds the FRESHER row snapshot; OptionGroupsForRow must serve it, not the stale cache.
	got := m.OptionGroupsForRow("a", staticCatalogProvider, "", fresh)
	budget := optionids.GroupByID(got, "thinkingBudget")
	require.NotNil(t, budget)
	assert.Len(t, budget.GetOptions(), 2, "the caller's fresh snapshot is served, not the stale shared cache")
}

func TestManager_PreloadCacheSkipsEmpty(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	// Preload with nil slice — should not populate cache.
	m.PreloadCache("empty-agent", nil)

	// Should fall back to the static defaults, whose first model is "auto".
	groups := m.OptionGroups("empty-agent", staticCatalogProvider, "")
	require.NotEmpty(t, groups)
	modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	assert.Equal(t, "auto", modelGroup.GetOptions()[0].GetId(), "should fall back to the static defaults")
}

// TestManager_PreloadCacheSkipsRunningAgent is the regression guard for [A11]: a running
// (or concurrently-starting) agent owns its cache -- seeded model-correct by StartAgent and
// refreshed in OptionGroups -- so PreloadCache must NOT overwrite it with the persisted-row
// snapshot. optionGroupsView gates on HasAgent first, but that check and the write aren't
// atomic, so a StartAgent landing in between would otherwise be reverted to the stale stamp.
func TestManager_PreloadCacheSkipsRunningAgent(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	// Seed a fresh, model-correct cache as StartAgent would, then register the running agent.
	live := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "new-model", Options: []*leapmuxv1.AvailableOption{{Id: "new-model"}}},
	}
	m.SeedCachedCatalogForTest("live", live, "new-model")
	m.PutAgentForTest("live", &stubProvider{groups: live})

	// A racing PreloadCache with the stale persisted snapshot must be a no-op.
	persisted := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "old-model", Options: []*leapmuxv1.AvailableOption{{Id: "old-model"}}},
	}
	m.PreloadCache("live", persisted)

	_, cachedModel, _ := m.CachedCatalogForTest("live")
	assert.Equal(t, "new-model", cachedModel,
		"PreloadCache must not clobber a running agent's cache with the stale persisted stamp")
}

func TestManager_AvailableOptionGroupsCachedFallback(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)

	cachedGroups := []*leapmuxv1.AvailableOptionGroup{{
		Id:    "thinkingBudget",
		Label: "Thinking Budget",
		Options: []*leapmuxv1.AvailableOption{
			{Id: "low", Name: "Low"},
		},
	}}

	m.SeedCachedCatalogForTest("cached-agent", cachedGroups, "")

	// Agent is not running — should return cached groups, not static defaults.
	got := m.OptionGroups("cached-agent", dynamicModelProvider, "")
	require.Len(t, got, 1)
	assert.Equal(t, "thinkingBudget", got[0].GetId())
}

// TestManager_CachedCatalogServedByModelStamp verifies how the cache is served relative to the
// requested model for a model-dependent provider, as Claude is: a matching or unknown model serves
// the cache verbatim, while a since-changed model (an offline edit that rewrote options.model
// but not the persisted catalog) REBUILDS the per-model groups for the new model yet PRESERVES
// any model-INDEPENDENT discovered group (e.g. Output Style) instead of dropping it to the bare
// static fallback.
func TestManager_CachedCatalogServedByModelStamp(t *testing.T) {
	m := agent.NewManager(catalogRegistry(), nil)
	// The model group's current value ("sonnet") stamps the cache; outputStyle is a model-
	// INDEPENDENT cache-only group the static fallback never reproduces, as Claude's Output
	// Style is: it is surfaced only at runtime.
	groups := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", CurrentValue: "sonnet", Options: []*leapmuxv1.AvailableOption{{Id: "sonnet"}, {Id: "haiku"}}},
		{Id: "outputStyle", Label: "Output Style", Options: []*leapmuxv1.AvailableOption{{Id: "default"}}},
	}
	m.PreloadCache("a1", groups)

	// Requested model matches the stamp -> cache served verbatim (cached model group + outputStyle).
	matched := m.OptionGroups("a1", modelDependentProvider, "sonnet")
	assert.Equal(t, "sonnet", optionids.GroupByID(matched, agent.OptionIDModel).GetCurrentValue(),
		"a matching model serves the cached model group verbatim")
	assert.NotNil(t, optionids.GroupByID(matched, "outputStyle"), "a matching model serves the cached catalog")
	// Unknown requested model -> trust the cache as-is.
	assert.NotNil(t, optionids.GroupByID(m.OptionGroups("a1", modelDependentProvider, ""), "outputStyle"),
		"an unknown model trusts the cache")
	// Requested model differs from the stamp -> the per-model groups are rebuilt for the new
	// model (the model group loses its stale cached current), but the model-independent discovered
	// group survives instead of being dropped.
	changed := m.OptionGroups("a1", modelDependentProvider, "haiku")
	assert.Equal(t, "", optionids.GroupByID(changed, agent.OptionIDModel).GetCurrentValue(),
		"a since-changed model rebuilds the model group (no stale cached current)")
	assert.NotNil(t, optionids.GroupByID(changed, "outputStyle"),
		"a model-independent discovered group survives a model edit instead of being dropped")
}

// TestManager_UnstampedCacheRebuiltForModelDependentProvider verifies the S1 fix: an
// UNSTAMPED cache (model current == "") for a model-dependent provider is treated as stale-by-
// model when the requested model is known -- the per-model groups are rebuilt for that model
// rather than served from the cache (whose dependent groups were built for some other / default
// model) -- while a model-INDEPENDENT discovered group (Output Style) is preserved. An unknown
// requested model still trusts the cache. (A non-model-dependent ACP provider keeps serving its
// cache wholesale; see the test above.)
func TestManager_UnstampedCacheRebuiltForModelDependentProvider(t *testing.T) {
	r := catalogRegistry()
	m := agent.NewManager(r, nil)
	require.True(t, r.ProviderHasModelDependentGroupsForTest(modelDependentProvider), "precondition: the provider is model-dependent")

	// An unstamped cache: the model group carries NO current value (model == "" stamp), plus a
	// model-independent cache-only group the static fallback never reproduces.
	groups := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, Label: "Model", Options: []*leapmuxv1.AvailableOption{{Id: "sonnet"}, {Id: "haiku"}}},
		{Id: "outputStyle", Label: "Output Style", Options: []*leapmuxv1.AvailableOption{{Id: "default"}}},
	}
	m.PreloadCache("a1", groups)
	_, cachedModel, _ := m.CachedCatalogForTest("a1")
	require.Equal(t, "", cachedModel, "precondition: the cache is unstamped")

	// A known requested model rebuilds the per-model groups but PRESERVES the discovered group.
	rebuilt := m.OptionGroups("a1", modelDependentProvider, "haiku")
	assert.NotNil(t, optionids.GroupByID(rebuilt, "outputStyle"),
		"a model-independent discovered group survives even when the per-model groups are rebuilt")
	// The model group is rebuilt from the static catalog, not served from the 2-option
	// cached stub -- proving the stale per-model groups were not served.
	assert.Greater(t, len(optionids.GroupByID(rebuilt, agent.OptionIDModel).GetOptions()), 2,
		"the per-model groups are rebuilt from the static catalog, not served from the stale cache")
	// An unknown requested model still trusts the cache (can't tell it's stale).
	assert.NotNil(t, optionids.GroupByID(m.OptionGroups("a1", modelDependentProvider, ""), "outputStyle"),
		"an unknown requested model trusts the unstamped cache")
}

// TestManager_StaleStampServesTheLiveModelListAndTheTiersOfTheNewModel pins the catalog that a
// not-running agent serves after a model edit. The cached catalog is the live catalog of the last
// run. It lists the models that the CLI reported, and each model carries its own effort tiers.
// The static seed of the provider lists other models, so a rebuild from the seed drops the live
// model list and cannot describe the new model at all. The model-dependent groups must come from
// the cached model group when it lists the new model.
func TestManager_StaleStampServesTheLiveModelListAndTheTiersOfTheNewModel(t *testing.T) {
	tiers := func(ids ...string) []*agent.EffortInfo {
		out := make([]*agent.EffortInfo, 0, len(ids))
		for _, id := range ids {
			out = append(out, &agent.EffortInfo{Id: id, Name: id})
		}
		return out
	}
	live := []*agent.ModelInfo{
		{Id: "live-a", DefaultEffort: "high", SupportedEfforts: tiers("high", "low")},
		{Id: "live-b", DefaultEffort: "high", SupportedEfforts: tiers("max", "high", "low")},
		{Id: "live-plain"},
	}
	// The cache holds the catalog of a run on live-a, plus a group that only the live run discovers.
	cached := func() []*leapmuxv1.AvailableOptionGroup {
		return []*leapmuxv1.AvailableOptionGroup{
			agent.ModelOptionGroup(live, "live-a", agent.EffortSubGroups),
			agent.EffortGroupForModel(live[0], "low", agent.EffortGroupLabel),
			{Id: "outputStyle", Label: "Output Style", Options: []*leapmuxv1.AvailableOption{{Id: "default"}}},
		}
	}
	optionIDs := func(groups []*leapmuxv1.AvailableOptionGroup, id string) []string {
		var ids []string
		for _, o := range optionids.GroupByID(groups, id).GetOptions() {
			ids = append(ids, o.GetId())
		}
		return ids
	}

	t.Run("the new model offers more tiers", func(t *testing.T) {
		m := agent.NewManager(catalogRegistry(), nil)
		m.PreloadCache("a1", cached())

		got := m.OptionGroups("a1", modelDependentProvider, "live-b")

		assert.Equal(t, []string{"live-a", "live-b", "live-plain"}, optionIDs(got, agent.OptionIDModel),
			"the live model list survives the model edit")
		assert.Equal(t, []string{"max", "high", "low"}, optionIDs(got, agent.OptionIDEffort),
			"the effort group describes the new model")
		assert.Equal(t, "high", optionids.GroupByID(got, agent.OptionIDEffort).GetDefaultValue())
		assert.NotNil(t, optionids.GroupByID(got, "outputStyle"), "a discovered group survives the model edit")
	})

	t.Run("the new model offers no effort", func(t *testing.T) {
		m := agent.NewManager(catalogRegistry(), nil)
		m.PreloadCache("a1", cached())

		got := m.OptionGroups("a1", modelDependentProvider, "live-plain")

		assert.Equal(t, []string{"live-a", "live-b", "live-plain"}, optionIDs(got, agent.OptionIDModel))
		assert.Nil(t, optionids.GroupByID(got, agent.OptionIDEffort), "the effort group of the old model must not stay")
	})

	t.Run("the cached catalog does not list the new model", func(t *testing.T) {
		m := agent.NewManager(catalogRegistry(), nil)
		m.PreloadCache("a1", cached())

		got := m.OptionGroups("a1", modelDependentProvider, "haiku")

		// The static seed lists haiku, and the seed gives haiku no effort tiers. So the rebuild
		// from the seed still applies, and the effort group of live-a must not stay.
		assert.Contains(t, optionIDs(got, agent.OptionIDModel), "haiku")
		assert.Nil(t, optionids.GroupByID(got, agent.OptionIDEffort), "the effort group of the old model must not stay")
		assert.NotNil(t, optionids.GroupByID(got, "outputStyle"))
	})
}

func TestManager_AvailableOptionGroupsPrefersRuntimeGroups(t *testing.T) {
	// A provider whose static groups hold only a primary-agent axis, as OpenCode's do.
	reg := testRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE)
	reg.OptionGroups = []*leapmuxv1.AvailableOptionGroup{{
		Id:      agent.OptionIDPrimaryAgent,
		Options: []*leapmuxv1.AvailableOption{{Id: "build"}, {Id: "plan"}},
	}}
	m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
	runtimeGroups := []*leapmuxv1.AvailableOptionGroup{{
		Id:    agent.OptionIDPrimaryAgent,
		Label: "Primary Agent",
		Options: []*leapmuxv1.AvailableOption{
			{Id: "build", Name: "build"},
			{Id: "architect", Name: "architect"},
		},
	}}

	m.PutAgentForTest("runtime-agent", &stubProvider{groups: runtimeGroups})

	assert.Equal(t, runtimeGroups, m.OptionGroups("runtime-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, ""))

	staticGroups := m.OptionGroups("missing-agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, "")
	require.Len(t, staticGroups, 1)
	assert.Equal(t, agent.OptionIDPrimaryAgent, staticGroups[0].GetId())
	assert.Equal(t, "build", staticGroups[0].Options[0].Id)
}

// The manager serves a provider's option groups by three facts of its
// registration: whether the effort tiers depend on the model, what its static
// catalog holds, and whether it has a catalog at all. These synthetic
// registrations state each fact, so the catalog tests depend on no provider.
const (
	// modelDependentProvider manages its effort tiers per model, as Claude does,
	// so a model change rebuilds its per-model groups.
	modelDependentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	// staticCatalogProvider has a static catalog whose first model is "auto", and
	// no model-dependent groups, so its cache is served as-is.
	staticCatalogProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	// dynamicModelProvider has no static catalog: its models are discovered at
	// runtime, as an ACP daemon reports them.
	dynamicModelProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
)

func catalogRegistry() *agent.Registry {
	modelDependent := testRegistration(modelDependentProvider)
	modelDependent.ManagesEffort = true
	modelDependent.DefaultModels = []*agent.ModelInfo{
		{Id: "opus", SupportedEfforts: []*agent.EffortInfo{{Id: agent.EffortHigh, Name: "High"}}},
		{Id: "sonnet", SupportedEfforts: []*agent.EffortInfo{{Id: agent.EffortHigh, Name: "High"}}},
		{Id: "haiku"},
	}
	staticCatalog := testRegistration(staticCatalogProvider)
	staticCatalog.DefaultModels = []*agent.ModelInfo{{Id: "auto"}, {Id: "gpt-5"}}
	return agenttest.MustNewRegistry(modelDependent, staticCatalog, testRegistration(dynamicModelProvider))
}

// exitOutputProbe exercises physical output capture through the real Manager and decorators.
type exitOutputProbe struct {
	agenttest.Sink
	captures atomic.Int64
	runs     atomic.Int64
}

func (probe *exitOutputProbe) CaptureBackgroundTaskExit(bool) func() error {
	probe.captures.Add(1)
	return func() error { probe.runs.Add(1); return nil }
}

func TestManagerExitRetainsTheOriginalPhysicalOutput(t *testing.T) {
	t.Parallel()
	original, replacement := &exitOutputProbe{}, &exitOutputProbe{}
	output := agent.NewModelProgressResetSink(agent.NewProviderServices(original))
	replacementOutput := agent.NewModelProgressResetSink(agent.NewProviderServices(replacement))
	exits := make(chan agent.ProcessExit, 1)
	var manager *agent.Manager
	manager = agent.NewManager(testRegistry, func(exit agent.ProcessExit) {
		assert.True(t, manager.HasAgent(exit.AgentID), "the exit callback retains the registered slot without holding the manager mutex")
		operation := exit.Output.CaptureBackgroundTaskExit(exit.Stopped)
		require.NotNil(t, operation)
		require.NoError(t, operation())
		exits <- exit
	})
	wait := make(chan struct{})
	release := sync.OnceFunc(func() { close(wait) })
	t.Cleanup(func() { release(); manager.StopAndWaitAgent("physical-output") })
	_, err := manager.StartAgentWith(t.Context(), agent.Options{AgentID: "physical-output", WorkingDir: t.TempDir()}, output,
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return &blockingStub{waitCh: wait}, nil
		})
	require.NoError(t, err)
	assert.NotSame(t, agent.OutputQueueFor(output), agent.OutputQueueFor(replacementOutput))
	release()
	ctx := testutil.DeadlineContext(t)
	select {
	case exit := <-exits:
		assert.Equal(t, "physical-output", exit.AgentID)
		assert.NoError(t, exit.Err)
		assert.Same(t, original.OutputQueue(), exit.Output.OutputQueue())
	case <-ctx.Done():
		t.Fatal("the original process did not publish its captured output owner")
	}
	assert.Equal(t, int64(1), original.captures.Load())
	assert.Equal(t, int64(1), original.runs.Load())
	assert.Zero(t, replacement.captures.Load())
	assert.Zero(t, replacement.runs.Load())
}

type ownedStartFailureProbe struct {
	agenttest.Sink
	cleaned     atomic.Bool
	unavailable atomic.Bool
	captures    atomic.Int64
	runs        atomic.Int64
	premature   atomic.Bool
	manager     *agent.Manager
}

func (probe *ownedStartFailureProbe) CaptureBackgroundTaskStartFailure() func() error {
	probe.captures.Add(1)
	if !probe.cleaned.Load() {
		probe.premature.Store(true)
	}
	return func() error {
		if probe.manager != nil {
			probe.manager.HasAgent("owned-start-failure")
		}
		probe.runs.Add(1)
		if probe.unavailable.Load() {
			return assert.AnError
		}
		return nil
	}
}

func TestManagerOwnedStartFailureRetainsOnlyItsOutput(t *testing.T) {
	t.Parallel()
	probe := &ownedStartFailureProbe{}
	probe.unavailable.Store(true)
	output := agent.NewModelProgressResetSink(agent.NewProviderServices(probe))
	var normalExits atomic.Int64
	manager := agent.NewManager(testRegistry, func(agent.ProcessExit) { normalExits.Add(1) })
	probe.manager = manager
	unlock := manager.LockAgent("owned-start-failure")
	defer unlock()
	queue := agent.OutputQueueFor(output)
	var emitted atomic.Int64
	failure := errors.New("the owned handshake failed after cleanup")
	_, err := manager.StartAgentWith(t.Context(), agent.Options{AgentID: "owned-start-failure", WorkingDir: t.TempDir()}, output,
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			defer probe.cleaned.Store(true)
			queue.Append(agent.OutputWrite{Label: "accepted native registry write", Run: func() error { emitted.Add(1); return nil }})
			return nil, failure
		})
	require.ErrorIs(t, err, failure)
	assert.Zero(t, normalExits.Load(), "an unregistered failed attempt has no ordinary process exit")
	require.Equal(t, int64(1), probe.captures.Load())
	assert.False(t, probe.premature.Load(), "the StartFunc must finish its cleanup before failure capture")
	assert.Equal(t, int64(1), emitted.Load(), "accepted output precedes its owned failure effect")
	require.True(t, queue.HasPending())
	probe.unavailable.Store(false)
	require.NoError(t, queue.Flush())
	assert.False(t, queue.HasPending())
	assert.Equal(t, int64(1), emitted.Load(), "failure retry does not replay the accepted registry write")
	assert.Equal(t, int64(2), probe.runs.Load())
	assert.False(t, manager.HasAgent("owned-start-failure"))
}

func TestManagerVerifiesDirectoriesAfterWaitingForStartupSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		manager := agent.NewManager(testRegistry, nil)
		manager.SetStartupConcurrency(1)
		holder := newBlockingStart(1)
		wait := spawn(t, manager, holder.fn, 1, "holder")
		holder.waitForEntries(t, 1)

		var changed atomic.Bool
		moved := errors.New("the launch directory moved")
		opts := agent.Options{
			AgentID: "queued", WorkingDir: t.TempDir(), SkipGitExclude: true,
			LaunchVerification: &launch.Verification{VerifyDirectories: func() error {
				if changed.Load() {
					return moved
				}
				return nil
			}},
		}
		done := make(chan error, 1)
		go func() {
			_, err := manager.StartBackgroundAgentWithForTest(t.Context(), opts, agenttest.Nop(),
				func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return nil, errors.New("provider started in a replacement directory")
				})
			done <- err
		}()
		synctest.Wait()
		changed.Store(true)
		close(holder.release)
		require.NoError(t, wait()[0])
		require.ErrorIs(t, <-done, moved)
		require.False(t, manager.HasAgent(opts.AgentID))
	})
}

func TestManagerOwnedStartFailureSkipsUninvokedStarts(t *testing.T) {
	for _, scenario := range []string{"duplicate", "canceled foreground", "canceled startup slot", "canceled during directory verification"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			manager := agent.NewManager(testRegistry, nil)
			probe := &ownedStartFailureProbe{}
			output := agent.NewProviderServices(probe)
			var invoked atomic.Int64
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			start := func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
				invoked.Add(1)
				probe.cleaned.Store(true)
				return nil, ctx.Err()
			}
			opts := agent.Options{AgentID: "rejected-start", WorkingDir: t.TempDir()}
			if scenario == "duplicate" {
				_, err := manager.StartAgentWith(t.Context(), opts, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return newLivingAgent(), nil
				})
				require.NoError(t, err)
				t.Cleanup(func() { manager.StopAndWaitAgent(opts.AgentID) })
			}
			if scenario == "canceled startup slot" {
				manager.SetStartupConcurrency(1)
				entered, release := make(chan struct{}), make(chan struct{})
				releaseOnce := sync.OnceFunc(func() { close(release) })
				completed := make(chan error, 1)
				go func() {
					_, err := manager.StartBackgroundAgentWithForTest(t.Context(), agent.Options{AgentID: "occupied-start", WorkingDir: t.TempDir()}, agenttest.Nop(), func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
						close(entered)
						<-release
						return newLivingAgent(), nil
					})
					completed <- err
				}()
				t.Cleanup(func() {
					releaseOnce()
					assert.NoError(t, <-completed)
					manager.StopAndWaitAgent("occupied-start")
				})
				wait := testutil.DeadlineContext(t)
				select {
				case <-entered:
				case <-wait.Done():
					t.Fatal("the first start did not occupy its slot")
				}
				cancel()
				_, err := manager.StartBackgroundAgentWithForTest(ctx, opts, output, start)
				require.ErrorIs(t, err, context.Canceled)
			} else {
				switch scenario {
				case "canceled foreground":
					cancel()
				case "canceled during directory verification":
					opts.SkipGitExclude = true
					opts.LaunchVerification = &launch.Verification{VerifyDirectories: func() error {
						cancel()
						return nil
					}}
				}
				_, err := manager.StartAgentWith(ctx, opts, output, start)
				if scenario != "duplicate" {
					require.ErrorIs(t, err, context.Canceled)
				} else {
					require.ErrorContains(t, err, "agent already running for agent rejected-start")
				}
			}
			assert.Zero(t, invoked.Load())
			assert.Zero(t, probe.captures.Load(), "preflight refusal owns no failed native attempt")
			assert.False(t, agent.OutputQueueFor(output).HasPending())
		})
	}
}

// --- StopAll: closes admission, stops concurrently, and joins ---

// retrierStub is a stubProvider that implements TurnRetrier, so a test can
// drive RetryTurn against the manager without a real provider.
//
// When release is set, Stop closes it and Wait parks on it, the way a live
// provider's Wait parks until its Stop: without it the exit goroutine marks
// the registration exiting before a retry goroutine can accept, and the retry
// abandons itself instead of running.
type retrierStub struct {
	stubProvider
	begin   func(turnID, model string) (agent.TurnRetry, error)
	release chan struct{}
}

func (r *retrierStub) BeginTurnRetry(turnID, model string) (agent.TurnRetry, error) {
	return r.begin(turnID, model)
}

func (r *retrierStub) Stop() {
	if r.release != nil {
		close(r.release)
	}
}

func (r *retrierStub) Wait() error {
	if r.release != nil {
		<-r.release
	}
	return nil
}

// fakeTurnRetry is a TurnRetry whose phases a test controls.
type fakeTurnRetry struct {
	// entered, when non-nil, closes when Replace is entered, so a test can
	// prove the retry is inside the phase before it races anything.
	entered chan struct{}
	// replacePark, when non-nil, parks Replace until it is closed.
	replacePark chan struct{}
	// abandoned receives the error of every Abandon.
	abandoned chan error
}

func (r *fakeTurnRetry) Replace() error {
	if r.entered != nil {
		close(r.entered)
	}
	if r.replacePark != nil {
		<-r.replacePark
	}
	return nil
}

func (r *fakeTurnRetry) Start() error { return nil }

func (r *fakeTurnRetry) Abandon(err error) {
	if r.abandoned != nil {
		r.abandoned <- err
	}
}

// startStubVia starts provider under id through the manager's own start path,
// so the registration carries a live exit goroutine and its done channel.
func startStubVia(t *testing.T, m *agent.Manager, id string, provider agent.Agent) {
	t.Helper()
	_, err := m.StartAgentWith(t.Context(), agent.Options{AgentID: id, WorkingDir: t.TempDir()}, agenttest.Nop(),
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return provider, nil
		})
	require.NoError(t, err)
}

// A StopAll that only stops would return while the exit handler of a stopped
// agent is still parked in its cleanup -- which is the state that wrote
// "sql: database is closed" into the shutdown log. The join makes that state
// impossible: StopAll comes back only after every handler returned.
func TestManager_StopAllJoinsExitHandlers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handlerRelease := make(chan struct{})
		m := agent.NewManager(testRegistry, func(agent.ProcessExit) {
			<-handlerRelease
		})
		startStubVia(t, m, "joined", &stubProvider{})

		stopped := make(chan []string, 1)
		go func() { stopped <- m.StopAll(time.Second) }()

		// Every goroutine in the bubble is durably blocked: the exit handler
		// parks on handlerRelease and StopAll parks on the exit goroutine's
		// done channel.
		synctest.Wait()
		select {
		case ids := <-stopped:
			t.Fatalf("StopAll returned while the exit handler was parked: %v", ids)
		default:
		}

		close(handlerRelease)
		assert.Nil(t, <-stopped, "every exit handler returned, so no id straggles")
	})
}

// Two providers whose Stop waits for the other to enter cannot finish under a
// serial StopAll -- the bubble would deadlock -- so a pass proves the stops
// run concurrently.
func TestManager_StopAllStopsAgentsConcurrently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		aEntered := make(chan struct{})
		bEntered := make(chan struct{})
		m := agent.NewManager(testRegistry, nil)
		startStubVia(t, m, "a", newGateStopStub(aEntered, bEntered))
		startStubVia(t, m, "b", newGateStopStub(bEntered, aEntered))

		stopped := make(chan []string, 1)
		go func() { stopped <- m.StopAll(time.Second) }()

		assert.Nil(t, <-stopped, "each Stop waits for the other, so both must run concurrently")
	})
}

// gateStopStub is a stubProvider whose Stop closes enter and then parks until
// other is closed.
//
// Wait parks until Stop finished, the way a live provider's Wait does. Without
// it the exit goroutine can tear the registration down before StopAll
// snapshots, and the sweep would never see this agent at all.
type gateStopStub struct {
	stubProvider
	enter    chan struct{}
	other    chan struct{}
	released chan struct{}
}

func newGateStopStub(enter, other chan struct{}) *gateStopStub {
	return &gateStopStub{stubProvider: stubProvider{}, enter: enter, other: other, released: make(chan struct{})}
}

func (g *gateStopStub) Stop() {
	close(g.enter)
	<-g.other
	close(g.released)
}

func (g *gateStopStub) Wait() error {
	<-g.released
	return nil
}

// An agent whose Stop never returns must be reported at the deadline, not
// silently dropped: the caller logs the stragglers its deadline abandoned.
func TestManager_StopAllReportsAnAgentThatOutlivesTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := agent.NewManager(testRegistry, nil)
		// Wait parks too, so the exit goroutine cannot delete the entry and
		// the ID is still registered at the deadline.
		release := make(chan struct{})
		startStubVia(t, m, "stuck", &parkedStub{release: release})
		t.Cleanup(func() { close(release) })

		stopped := make(chan []string, 1)
		go func() { stopped <- m.StopAll(time.Second) }()

		assert.Equal(t, []string{"stuck"}, <-stopped)
	})
}

// parkedStub is a stubProvider whose Stop and Wait park until release is
// closed. The test closes release before its bubble returns, because a
// synctest bubble refuses to end while a goroutine is still parked.
type parkedStub struct {
	stubProvider
	release chan struct{}
}

func (p *parkedStub) Stop()       { <-p.release }
func (p *parkedStub) Wait() error { <-p.release; return nil }

func TestManager_StopAllWithNoAgents(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)

	assert.Nil(t, m.StopAll(time.Second), "no agent runs, so StopAll returns at once")
}

func TestManager_StartAgentRefusedAfterStopAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := agent.NewManager(testRegistry, nil)
		require.Nil(t, m.StopAll(time.Second))

		started := false
		_, err := m.StartAgentWith(t.Context(), agent.Options{AgentID: "late", WorkingDir: t.TempDir()}, agenttest.Nop(),
			func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				started = true
				return &stubProvider{}, nil
			})

		require.ErrorIs(t, err, agent.ErrManagerClosed)
		assert.False(t, started, "a closed manager must not invoke start")
	})
}

// A start that was already inside its provider handshake when StopAll closed
// admission must not register its process: nothing would ever stop it. The
// manager stops it and waits for it instead, and refuses the start.
func TestManager_StartRacingStopAllStopsTheLateProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := agent.NewManager(testRegistry, nil)
		releaseStart := make(chan struct{})
		startEntered := make(chan struct{})
		stoppedFlag := &atomic.Bool{}
		startDone := make(chan error, 1)
		go func() {
			_, err := m.StartAgentWith(t.Context(), agent.Options{AgentID: "racer", WorkingDir: t.TempDir()}, agenttest.Nop(),
				func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					close(startEntered)
					<-releaseStart
					return &stopFlagStub{stubProvider{}, stoppedFlag}, nil
				})
			startDone <- err
		}()
		// The start is past the admission check and parked in its handshake
		// before StopAll closes anything, so the race this test states is the
		// one that reaches the registration lock.
		<-startEntered
		stopped := make(chan []string, 1)
		go func() { stopped <- m.StopAll(time.Second) }()
		synctest.Wait()

		close(releaseStart)
		require.ErrorIs(t, <-startDone, agent.ErrManagerClosed)
		<-stopped
		assert.True(t, stoppedFlag.Load(), "the late provider must be stopped")
		assert.False(t, m.HasAgent("racer"))
	})
}

// stopFlagStub is a stubProvider that records its Stop.
type stopFlagStub struct {
	stubProvider
	stopped *atomic.Bool
}

func (s *stopFlagStub) Stop() { s.stopped.Store(true) }

func TestManager_RetryTurnRefusedAfterStopAll(t *testing.T) {
	m := agent.NewManager(testRegistry, nil)
	abandoned := make(chan error, 1)
	// Through PutAgentForTest: a registration StopAll joined is deleted by its
	// own exit goroutine before StopAll returns, and RetryTurn then fails with
	// ErrAgentNotFound before it can reach the closed check.
	m.PutAgentForTest("retrying", &retrierStub{begin: func(string, string) (agent.TurnRetry, error) {
		return &fakeTurnRetry{abandoned: abandoned}, nil
	}})
	require.Nil(t, m.StopAll(time.Second))

	err := m.RetryTurn("retrying", "turn-1", "model", nil)

	require.ErrorIs(t, err, agent.ErrManagerClosed)
	select {
	case got := <-abandoned:
		require.ErrorIs(t, got, agent.ErrManagerClosed)
	default:
		t.Fatal("the refused retry was never abandoned")
	}
}

// A retry parked in Replace is a goroutine whose writes must land before the
// caller closes the database, so StopAll joins it like an exit handler.
func TestManager_StopAllJoinsATurnRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := agent.NewManager(testRegistry, nil)
		release := make(chan struct{})
		entered := make(chan struct{})
		retrier := &retrierStub{release: make(chan struct{}), begin: func(string, string) (agent.TurnRetry, error) {
			return &fakeTurnRetry{entered: entered, replacePark: release}, nil
		}}
		startStubVia(t, m, "retrying", retrier)
		require.NoError(t, m.RetryTurn("retrying", "turn-1", "model", nil))
		// The retry is inside Replace, past the registration re-check, before
		// StopAll can stop the provider under it.
		<-entered

		stopped := make(chan []string, 1)
		go func() { stopped <- m.StopAll(time.Second) }()

		synctest.Wait()
		select {
		case ids := <-stopped:
			t.Fatalf("StopAll returned while a turn retry was parked in Replace: %v", ids)
		default:
		}

		close(release)
		assert.Nil(t, <-stopped)
	})
}
