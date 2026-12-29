package service

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func TestRunStops(t *testing.T) {
	t.Parallel()
	var stops runStops
	require.NoError(t, stops.wait(t.Context(), "run"), "no stop runs")
	stops.begin("run")
	stops.begin("run")
	stops.begin("other")
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, stops.wait(gone, "run"), context.Canceled)
	stops.end("run")
	assert.True(t, stops.isRunning("run"), "the second stop runs still")

	waited := make(chan error, 1)
	go func() { waited <- stops.wait(t.Context(), "run") }()
	stops.end("run")
	require.NoError(t, testutil.Receive(t, waited, "the end of the wait"))
	assert.False(t, stops.isRunning("run"))
	assert.True(t, stops.isRunning("other"))
}

// storeEnd stores the end of the run from another goroutine than the one of the test.
func (f *runFixture) storeEnd(t *testing.T) {
	_, err := f.svc.InputQueue.EndAgentWork(context.Background(), "own", nil, nil)
	assert.NoError(t, err)
	_, err = f.svc.DB.ExecContext(context.Background(), `UPDATE automation_runs SET `+runEndedClosed+` WHERE agent_id = 'own'`)
	assert.NoError(t, err)
}

// endInTheMiddle ends the run at the next stop of the program of its agent. So the check before the stop passed,
// and the start afterwards meets the rule.
func (f *runFixture) endInTheMiddle(t *testing.T) {
	f.set(&f.onStop, func() { f.storeEnd(t) })
}

// endDuringTheStart ends the run while its program starts, and it cancels the start, as the engine does. A start that
// replaces a program goes on, and the engine stops the new program afterwards (see stopAsTheEngine).
func (f *runFixture) endDuringTheStart(t *testing.T) {
	f.set(&f.duringStart, func() {
		f.storeEnd(t)
		f.svc.AgentStartup.cancelForRunEnd("own")
	})
}

func (f *runFixture) stopAsTheEngine(t *testing.T) {
	t.Helper()
	require.True(t, f.svc.Agents.HasAgent("own"))
	f.svc.Agents.StopAndWaitAgent("own")
}

func (f *runFixture) continueRun(t *testing.T, text string) {
	t.Helper()
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "continue", text)))
}

func (f *runFixture) open(t *testing.T) {
	t.Helper()
	require.NoError(t, f.svc.ensureAgentRunning("own", resumeStoredSession, interactiveStart))
	require.True(t, f.svc.Agents.HasAgent("own"))
}

// requireKept checks that a refused start is no failed start.
func (f *runFixture) requireKept(t *testing.T) {
	t.Helper()
	row := requireAgentRow(t, f.svc, "own")
	assert.Equal(t, "session-own", row.AgentSessionID, "the saved session stays")
	assert.Empty(t, row.StartupError)
	assert.False(t, f.svc.Agents.HasAgent("own"))
	state, _ := f.svc.AgentStartup.readSnapshot("own")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED, state.status, "nothing is starting, and nothing failed")
	assert.False(t, f.svc.AgentStartup.hasUnfinishedClaim("own"))
	assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
}

func (f *runFixture) requireNoErrorNotice(t *testing.T) {
	t.Helper()
	messages, err := f.svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: "own"})
	require.NoError(t, err)
	for _, message := range messages {
		assert.NotContains(t, decodeMessageContent(t, message.Content, message.ContentCompression), "agent_error")
	}
}

func TestRunEnd_AChangedSettingKeepsTheSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end  func(*testing.T, *runFixture)
		want error
		open bool // A program runs until the engine stops it.
	}{
		"before the stop":                {func(t *testing.T, f *runFixture) { f.end(t, runEndedClosed) }, errRunMayNotStart, true},
		"between the stop and the start": {func(t *testing.T, f *runFixture) { f.endInTheMiddle(t) }, errRunMayNotStart, false},
		"while the program starts":       {func(t *testing.T, f *runFixture) { f.endDuringTheStart(t) }, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.open(t)
			tc.end(t, f)
			_, err := f.svc.restartAgentPreservingSession(requireAgentRow(t, f.svc, "own"), storedRestartOptions, settingsRestartMessages, restartTurnEndPending, nil, nil)
			require.ErrorIs(t, err, tc.want)
			if tc.open {
				f.stopAsTheEngine(t)
			}
			f.requireKept(t)
			f.requireNoErrorNotice(t)
			before := len(f.starts())
			f.continueRun(t, "go on")
			f.awaitTexts(t, "own: go on")
			assert.Equal(t, []string{"own session-own"}, f.starts()[before:], "the program resumes the session of the user")
		})
	}
}

func TestRunEnd_AClearFailsNoAgent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end   func(*testing.T, *runFixture)
		waits bool // The clear goes back to the queue. Otherwise it happened.
	}{
		"between the stop and the start": {func(t *testing.T, f *runFixture) { f.endInTheMiddle(t) }, true},
		"while the program starts":       {func(t *testing.T, f *runFixture) { f.endDuringTheStart(t) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.open(t)
			tc.end(t, f)
			clear := messageTo("own", "clear", "/clear")
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), clear))
			f.settle(t)
			queue := f.queue(t, "own")
			if tc.waits {
				require.Len(t, queue.Items, 1)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, queue.Items[0].State, "the clear waits, and it did not fail")
				assert.Empty(t, queue.Items[0].Error)
			} else {
				assert.Empty(t, queue.Items)
				f.stopAsTheEngine(t)
			}
			assert.Equal(t, pausedByRunEnd, queue.PauseReason)
			row := requireAgentRow(t, f.svc, "own")
			assert.Empty(t, row.StartupError)
			assert.False(t, f.svc.agentStartupFailed(&row))
			assert.False(t, f.svc.Agents.HasAgent("own"))
			f.requireNoErrorNotice(t)

			before := len(f.starts())
			f.continueRun(t, "go on")
			f.awaitTexts(t, "own: go on")
			assert.Equal(t, "own ", f.starts()[before], "the clear starts a fresh session")
		})
	}
	t.Run("before the stop", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.open(t)
		f.end(t, runEndedClosed)
		_, err := f.svc.prepareClearContext("own")
		require.ErrorIs(t, err, errRunMayNotStart)
		assert.True(t, f.svc.Agents.HasAgent("own"))
		assert.Equal(t, "session-own", requireAgentRow(t, f.svc, "own").AgentSessionID)
	})
}

func TestRunEnd_AnApprovedPlanKeepsTheAgent(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.open(t)
	f.endInTheMiddle(t)
	_, err := f.svc.restartPlanContextLocked("own", "acceptEdits")
	require.ErrorIs(t, err, errRunMayNotStart)
	f.requireKept(t)
	f.requireNoErrorNotice(t)
}

// A message that was on its way when the run ended goes back to the queue. It did not fail, and it leaves no other
// pause behind.
func TestRunEnd_AnInputOnItsWayWaits(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *runFixture){
		"before the program starts": func(t *testing.T, f *runFixture) {
			resolve := f.svc.ResolveTabPublication
			var once atomic.Bool
			f.svc.ResolveTabPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
				if once.CompareAndSwap(false, true) {
					f.storeEnd(t)
				}
				return resolve(ctx, publication)
			}
		},
		"while the program starts": func(t *testing.T, f *runFixture) { f.endDuringTheStart(t) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			end(t, f)
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "look at this")))
			f.settle(t)
			queue := f.queue(t, "own")
			require.Len(t, queue.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, queue.Items[0].State)
			assert.Empty(t, queue.Items[0].Error)
			f.requireKept(t)
			assert.Empty(t, f.texts())
		})
	}
}

// Every start of an agent passes the common function, whatever its caller checked before.
func TestStartAgent_RefusesAnAgentOfAnEndedRun(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	for name, start := range map[string]func() (map[string]string, error){
		"in the foreground": func() (map[string]string, error) {
			return f.svc.startAgent(t.Context(), agent.Options{AgentID: "own"}, nil)
		},
		"in the background": func() (map[string]string, error) {
			return f.svc.startAgentWithTurnReset(t.Context(), agent.Options{AgentID: "helper"}, nil, f.svc.backgroundAgentLauncher())
		},
	} {
		_, err := start()
		require.ErrorIs(t, err, errRunMayNotStart, name)
	}
	require.ErrorIs(t, f.svc.ensureAgentRunning("own", resumeStoredSession, backgroundStart), errRunMayNotStart)
	assert.Empty(t, f.starts())
	assert.NotContains(t, f.statuses(), leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, "the tab never showed a start")

	seedTerminalOpenedBy(t, f.svc, "terminal", "own")
	f.svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		t.Error("a shell started")
		return nil
	}
	require.ErrorIs(t, f.svc.prepareTerminalLaunch(t.Context(), &terminal.Options{ID: "terminal"}, &startupEntry{}), errRunMayNotStart)

	_, err := f.svc.DB.ExecContext(t.Context(), `ALTER TABLE automation_runs RENAME COLUMN released_at TO gone`)
	require.NoError(t, err)
	_, err = f.svc.startAgent(t.Context(), agent.Options{AgentID: "ordinary", WorkingDir: requireAgentRow(t, f.svc, "ordinary").WorkingDir}, nil)
	require.ErrorIs(t, err, errAgentProcessStartBlocked, "a fault of the database starts nothing, and it proves no broken session")
	require.NotErrorIs(t, err, errRunMayNotStart)
	assert.Empty(t, f.starts())
}

func TestRawMessage_ToAnEndedRun(t *testing.T) {
	t.Parallel()
	const turn = `{"type":"control_request","request_id":"r","request":{"subtype":"initialize"}}`
	raw := func(t *testing.T, f *runFixture, caller channel.Caller, content string) []testError {
		return callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: "own", Content: content})
	}
	for name, tc := range map[string]struct {
		caller channel.Caller
		want   string
	}{
		"by the user": {userCaller(), "This run has ended. Send a message to continue it."},
		"by an agent": {agentTabCaller("ordinary"), "This run has ended. Only the user can continue it."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.end(t, runEndedClosed)
			before := f.run(t)
			errs := raw(t, f, tc.caller, turn)
			require.Len(t, errs, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
			assert.Equal(t, tc.want, errs[0].message)
			assert.Equal(t, before, f.run(t))
			assert.Empty(t, f.starts())
			assert.Empty(t, raw(t, f, userCaller(), `{"type":"control_request","request_id":"r","request":{"subtype":"interrupt"}}`), "an interrupt starts nothing")
		})
	}
	t.Run("with an open program", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.open(t)
		setAutomationRun(t, f.svc, "own", runEndedOpen)
		require.Empty(t, raw(t, f, userCaller(), turn))
	})
}

func TestRestartTerminal_OfAnEndedRun(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	seedAgentOpenedBy(t, svc, "own")
	seedAutomationRun(t, svc, "own", runEndedClosed)
	seedTerminalOpenedBy(t, svc, "terminal", "own")
	restart := func(caller channel.Caller) []testError {
		return callAs(t, d, caller, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{TerminalId: "terminal"})
	}
	for want, caller := range map[string]channel.Caller{
		"This run has ended. Send a message to continue it.": userCaller(),
		"This run has ended. Only the user can continue it.": agentTabCaller("ordinary"),
	} {
		errs := restart(caller)
		require.Len(t, errs, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
		assert.Equal(t, want, errs[0].message)
	}
	assert.False(t, svc.TerminalStartup.hasUnfinishedClaim("terminal"))
	assert.False(t, svc.Terminals.HasTerminal("terminal"))
}

// The run ends while the shell of a restarted terminal starts. The shell stops, and the terminal shows no failure.
func TestRestartTerminal_TheRunEndsInTheMiddle(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgentOpenedBy(t, svc, "own")
	seedAutomationRun(t, svc, "own", runEndedClosed)
	seedTerminalOpenedBy(t, svc, "terminal", "own")
	var exits atomic.Int32
	ctx, handle := svc.beginTerminalStartup("terminal", "/bin/sh")
	require.NotNil(t, handle)
	svc.runTerminalRestart(ctx, terminal.Options{ID: "terminal", Shell: "/bin/sh", WorkingDir: t.TempDir()}, TerminalSpawnInfo{UserID: svc.RegisteredBy(), WorkerID: svc.WorkerID, TabID: "terminal"}, 0,
		func(terminal.Output) {}, func(string, int) { exits.Add(1) }, handle)
	row, err := svc.Queries.GetTerminal(t.Context(), "terminal")
	require.NoError(t, err)
	assert.Empty(t, row.StartupError)
	assert.True(t, svc.TerminalStartup.runEnded(handle))
	assert.False(t, svc.TerminalStartup.hasUnfinishedClaim("terminal"))
	assert.False(t, svc.Terminals.IsRunning("terminal"))
	assert.Zero(t, exits.Load(), "no shell ran for a moment either")
}

// startsOfTabs counts the programs that start, and it holds each one until the test releases it.
type startsOfTabs struct {
	count   atomic.Int32
	entered chan string
	release chan struct{}
}

func holdStarts(svc *Service) *startsOfTabs {
	s := &startsOfTabs{entered: make(chan string, 8), release: make(chan struct{}, 8)}
	start := func(ctx context.Context, id string) error {
		s.count.Add(1)
		s.entered <- id
		select {
		case <-s.release:
			return errors.New("the test starts no program")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		return nil, start(ctx, opts.AgentID)
	}
	svc.startTerminalFn = func(ctx context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
		return start(ctx, opts.ID)
	}
	return s
}

func creationState(t *testing.T, svc *Service, tabID string) int64 {
	t.Helper()
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID})
	require.NoError(t, err)
	return row.State
}

func startupErrorOf(t *testing.T, svc *Service, kind leapmuxv1.TabType, tabID string) string {
	t.Helper()
	if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
		return requireAgentRow(t, svc, tabID).StartupError
	}
	row, err := svc.Queries.GetTerminal(t.Context(), tabID)
	require.NoError(t, err)
	return row.StartupError
}

// openedByRun opens a tab as an agent of the run, for a terminal with a first command.
func openedByRun(kind leapmuxv1.TabType, tabID, dir string) (string, proto.Message) {
	method, request := testProcessCreation(kind, tabID, dir)
	if terminalRequest, ok := request.(*leapmuxv1.OpenTerminalRequest); ok {
		shell := testutil.TestShell()
		if runtime.GOOS == "windows" {
			shell = "pwsh"
		}
		terminalRequest.Shell, terminalRequest.InitialCommand = shell, "make test"
	}
	return method, request
}

// The run ends while a tab of it starts. The start stops without a failure, and the creation keeps its state. No
// recovery and no new connection starts it, and the other creations continue. When the user continues the run, the
// creation starts.
func TestRunEnd_AStartThatStoppedInTheMiddle(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			svc := f.svc
			defer drainAllInFlight(svc)
			starts := holdStarts(svc)
			caller := agentTabCaller("own")
			method, request := openedByRun(kind, "opened", t.TempDir())
			require.Empty(t, callAs(t, f.d, caller, method, request))
			require.Equal(t, "opened", testutil.Receive(t, starts.entered, "the first start"))

			f.end(t, runEndedClosed)
			registry := &svc.AgentStartup.startupCore
			if kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
				registry = &svc.TerminalStartup.startupCore
			}
			registry.waitForFinished(registry.cancelForRunEnd("opened"))
			assert.Equal(t, creationPublished, creationState(t, svc, "opened"))
			assert.Empty(t, startupErrorOf(t, svc, kind, "opened"))
			assert.False(t, registry.hasUnfinishedClaim("opened"))

			// Another creation that waits belongs to no run.
			svc.PublishTab = failFirstPublication(svc.PublishTab)
			otherMethod, other := openedByRun(leapmuxv1.TabType_TAB_TYPE_AGENT, "z-of-the-user", t.TempDir())
			require.Empty(t, callAs(t, f.d, userCaller(), otherMethod, other))
			require.Equal(t, "z-of-the-user", testutil.Receive(t, starts.entered, "the start of the other tab"))
			starts.release <- struct{}{}
			require.NoError(t, svc.PrepareTabInventory(t.Context()))
			svc.TriggerTabCreationRecovery()
			awaitCreationRecovery(t, svc)
			assert.Equal(t, int32(2), starts.count.Load(), "nothing starts the tab of the run")
			assert.Equal(t, creationPublished, creationState(t, svc, "opened"))

			// A repeated request gets its tab, and it starts nothing either.
			require.Empty(t, callAs(t, f.d, caller, method, request))
			testutil.RequireEventually(t, func() bool { return !registry.hasUnfinishedClaim("opened") }, "the refused start ends")
			assert.Equal(t, int32(2), starts.count.Load())
			assert.Equal(t, creationPublished, creationState(t, svc, "opened"))
			assert.Empty(t, startupErrorOf(t, svc, kind, "opened"))
			require.ErrorIs(t, svc.awaitCreationStartup(testutil.DeadlineContext(t), kind, "opened"), errRunMayNotStart, "nobody waits for this start")
			if kind == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
				errs := callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{TerminalId: "opened"})
				require.Len(t, errs, 1)
				assert.Equal(t, "This run has ended. Send a message to continue it.", errs[0].message)
			}

			require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
			seen := []string{testutil.Receive(t, starts.entered, "a start"), testutil.Receive(t, starts.entered, "a start")}
			assert.ElementsMatch(t, []string{"own", "opened"}, seen)
			starts.release <- struct{}{}
			starts.release <- struct{}{}
			testutil.RequireEventually(t, func() bool { return creationState(t, svc, "opened") == creationCommitted }, "the creation ends")
		})
	}
}

// failFirstPublication makes the Hub unreachable once.
func failFirstPublication(publish func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error)) func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
	var failed atomic.Bool
	return func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		if failed.CompareAndSwap(false, true) {
			return nil, errors.New("the Hub does not answer")
		}
		return publish(ctx, publication)
	}
}

// The run ended before the Hub knew the new tab of its agent. The tab does not appear afterwards.
func TestRunEnd_NoTabAppearsAfterwards(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	starts := holdStarts(svc)
	var published atomic.Int32
	svc.PublishTab = func(ctx context.Context, _ *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		published.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	seedAutomationRun(t, svc, "own", runStarts)
	method, request := testProcessCreation(leapmuxv1.TabType_TAB_TYPE_AGENT, "own", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		payload, err := proto.Marshal(request)
		assert.NoError(t, err)
		dispatchTestRequest(d, ctx, userCaller(), &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, newTestWriter())
	}()
	testutil.RequireEventually(t, func() bool { return published.Load() == 1 }, "the creation reaches the Hub")
	cancel()
	<-done
	svc.creations.stop()
	require.Equal(t, creationPending, creationState(t, svc, "own"))

	setAutomationRun(t, svc, "own", runFailedAndEnded)
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "own"})
	require.NoError(t, err)
	require.NoError(t, svc.resumeTabCreation(t.Context(), row))
	assert.Equal(t, int32(1), published.Load())
	assert.Equal(t, creationPending, creationState(t, svc, "own"))
	assert.Zero(t, starts.count.Load())
}

// The run ends between the first question of a new tab and the transaction that stores it. The tab does not come into being,
// and the caller gets the reason.
func TestOpenTab_InTheMomentOfTheEnd(t *testing.T) {
	t.Parallel()
	for kind, table := range map[leapmuxv1.TabType]string{leapmuxv1.TabType_TAB_TYPE_AGENT: "agents", leapmuxv1.TabType_TAB_TYPE_TERMINAL: "terminals"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			defer drainAllInFlight(f.svc)
			_, err := f.svc.DB.ExecContext(t.Context(), `CREATE TRIGGER ends AFTER INSERT ON `+table+` BEGIN UPDATE automation_runs SET `+runEndedClosed+`; END`)
			require.NoError(t, err)
			method, request := openedByRun(kind, "opened", t.TempDir())
			errs := callAs(t, f.d, agentTabCaller("own"), method, request)
			require.Len(t, errs, 1)
			assert.Equal(t, "This run has ended. Only the user can continue it.", errs[0].message)
			assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
			var rows int
			require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM `+table+` WHERE id = 'opened') + (SELECT COUNT(*) FROM tab_creations WHERE tab_id = 'opened')`).Scan(&rows))
			assert.Zero(t, rows)
		})
	}
}

// A tab that would never start is no result. The call is refused before a tab exists.
func TestOpenTab_ByAnAgentOfAnEndedRun(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]channel.Caller{
		"its own agent":                  agentTabCaller("own"),
		"an opened agent":                tabCaller("helper", claudeAgent("helper"), claudeAgent("own")),
		"an agent on another machine":    relayedCaller("agent-on-A", claudeAgent("agent-on-A"), claudeAgent("own")),
		"a terminal that the run opened": tabCaller("terminal", claudeAgent("own")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			defer drainAllInFlight(f.svc)
			starts := holdStarts(f.svc)
			f.end(t, runEndedClosed)
			dir := t.TempDir()
			agentMethod, openAgent := testProcessCreation(leapmuxv1.TabType_TAB_TYPE_AGENT, "new-agent", dir)
			terminalMethod, openTerminal := testProcessCreation(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "new-terminal", dir)
			scratchMethod, scratch := scratchCreationRequest(leapmuxv1.TabType_TAB_TYPE_AGENT, creationIntent("new-scratch"))
			for method, request := range map[string]proto.Message{
				agentMethod + " agent": openAgent, terminalMethod + " terminal": openTerminal, scratchMethod + " scratch": scratch,
				terminalMethod + " quake": &leapmuxv1.OpenTerminalRequest{Target: &leapmuxv1.OpenTerminalRequest_Quake{Quake: &leapmuxv1.QuakeTerminalTarget{}}, WorkingDir: dir},
			} {
				procedure, _, _ := strings.Cut(method, " ")
				errs := callAs(t, f.d, caller, procedure, request)
				if assert.Len(t, errs, 1, method) {
					assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code, method)
					assert.Equal(t, "This run has ended. Only the user can continue it.", errs[0].message, method)
				}
			}
			for _, tabID := range []string{"new-agent", "new-terminal", "new-scratch"} {
				_, err := f.svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: f.svc.WorkerID, TabID: tabID})
				require.Error(t, err, "%s has no tab", tabID)
			}
			assert.Empty(t, scratchFolders(t, f.svc))
			assert.Empty(t, f.svc.QuakeTerminals.ListOpen())
			assert.Zero(t, starts.count.Load())

			// An alarm of a finished run with an open program may open a helper.
			setAutomationRun(t, f.svc, "own", runEndedOpen)
			require.Empty(t, callAs(t, f.d, caller, agentMethod, openAgent))
			assert.Equal(t, "new-agent", testutil.Receive(t, starts.entered, "the helper"))
			starts.release <- struct{}{}
		})
	}
}

// The Worker stopped after it stored the end of the run, and before it paused every queue of the run. The queues of
// the run start nothing, and the queue of every other agent goes on.
func TestRecoveredQueue_OfAnEndedRunStartsNothing(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	store := inputqueue.NewStore(f.svc.DB, f.svc.Clock)
	for _, agentID := range []string{"own", "ordinary", "helper"} {
		_, err := store.Enqueue(t.Context(), inputqueue.NewItem{ID: "in-" + agentID, AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "waits"})
		require.NoError(t, err)
	}
	setAutomationRun(t, f.svc, "own", runEndedClosed)
	f.svc.RestoreState()
	runSweep(t, f.svc)
	f.awaitTexts(t, "ordinary: waits")
	f.settle(t)
	for _, agentID := range []string{"own", "helper"} {
		queue := f.queue(t, agentID)
		require.Len(t, queue.Items, 1, agentID)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, queue.Items[0].State, agentID)
		assert.Empty(t, queue.Items[0].Error, agentID)
	}
	assert.Equal(t, []string{"ordinary session-ordinary"}, f.starts())
}

// A terminal of the run starts while the run ends, and the user continues the run while the old program still stops. The
// terminal starts again only after the old program is gone, so the stop does not end the new shell.
func TestRunEnd_ATerminalStartsAgainAfterTheStop(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	svc := f.svc
	defer drainAllInFlight(svc)
	var starts atomic.Int32
	svc.startTerminalFn = func(ctx context.Context, opts terminal.Options, out terminal.OutputHandler, exit terminal.ExitHandler) error {
		if starts.Add(1) == 1 {
			<-ctx.Done() // The end of the run cancels it.
			return ctx.Err()
		}
		assert.False(t, svc.automations.stops.isRunning("run-own"), "the old program is gone")
		return svc.Terminals.StartTerminal(ctx, terminal.Options{ID: opts.ID, Shell: testutil.TestShell(), WorkingDir: opts.WorkingDir, Cols: 80, Rows: 24}, out, exit)
	}
	// A new terminal waits on the clock until its size is known.
	awaitStart := func(n int32) {
		t.Helper()
		testutil.RequireEventually(t, func() bool {
			if next, ahead := f.clock.Peek(); ahead && next < turnEndLimit/2 {
				f.clock.Advance(next).MustWait(testutil.DeadlineContext(t))
			}
			return starts.Load() == n
		}, "start %d of the terminal", n)
	}
	f.turn(t, "own", true)
	method, request := openedByRun(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "opened", t.TempDir())
	require.Empty(t, callAs(t, f.d, agentTabCaller("own"), method, request))
	awaitStart(1)
	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
	testutil.RequireEventually(t, func() bool {
		return slices.Contains(f.interruptions(), "own") && !svc.TerminalStartup.hasUnfinishedClaim("opened")
	}, "the turn has its minute, and the start is canceled")

	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
	awaitCreationRecovery(t, svc)
	assert.Equal(t, creationPublished, creationState(t, svc, "opened"))
	assert.Equal(t, int32(1), starts.Load())

	f.passTurnEndLimit(t)
	awaitStart(2)
	testutil.RequireEventually(t, func() bool {
		return svc.Terminals.IsRunning("opened") && creationState(t, svc, "opened") == creationCommitted
	}, "its shell runs")
	f.awaitTexts(t, "own: go on")
}
