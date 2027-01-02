package service

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/timefmt"
)

func terminalSpec(t *testing.T, command string) *leapmuxv1.AutomationSpec {
	t.Helper()
	spec := sharedSpec(t, checkEvent("test", time.Minute))
	spec.Instruction = ""
	spec.Launch.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	spec.Terminal = &leapmuxv1.AutomationTerminal{Shell: testutil.TestShell(), Command: command}
	return spec
}

func TestTerminalRun(t *testing.T) {
	t.Parallel()
	for _, code := range []int32{0, 17} {
		t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
			t.Parallel()
			spec := terminalSpec(t, fmt.Sprintf("exit %d", code))
			f := newEventsFixture(t, spec)
			tabs := f.recordsTabs()
			resize, stop := testutil.NewTimerTraps(t, f.clock.Mock, startupPendingResizeTimerTag)
			ctx := testutil.WallClockContext(t)
			run := f.runNow(t, userCaller(), "manual", "")
			require.NotEmpty(t, run.TerminalID)
			assert.Empty(t, run.AgentID)
			assert.Empty(t, run.InputID)
			testutil.RegisterTerminalCleanup(t, f.svc.Terminals, run.TerminalID)
			f.quiet(t)
			require.Len(t, *tabs.Load(), 1)
			tab := (*tabs.Load())[0]
			assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, tab.GetTabType())
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, tab.GetCreation().GetPlacement().GetInsertion())
			delay := testutil.WaitForTimer(t, ctx, resize)
			testutil.AdvanceAndAwaitStop(t, ctx, f.clock.Mock, delay, stop)
			testutil.RequireEventuallyWallClock(t, func() bool {
				latest, err := f.svc.Queries.GetAutomationRun(ctx, run.ID)
				return err == nil && latest.ReleasedAt.Valid
			}, "the command ended")
			ended := f.newest(t)
			require.True(t, ended.CommandExitCode.Valid, "%+v", ended)
			assert.Equal(t, int64(code), ended.CommandExitCode.Int64)
			row, err := f.svc.Queries.GetTerminal(ctx, run.TerminalID)
			require.NoError(t, err)
			assert.Contains(t, string(row.Screen), "Run Now")
			assert.NotContains(t, string(row.Screen), "Enter to restart")
			assert.False(t, ended.ExitCode.Valid)
			if code == 0 {
				assert.Equal(t, runFinished, ended.Status)
			} else {
				assert.Equal(t, runFailed, ended.Status)
				assert.Contains(t, ended.Failure, "17")
			}
			got, err := f.engine().runsForClient(t.Context(), f.lines(t))
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, run.TerminalID, got[0].GetTerminalId())
			assert.Equal(t, spec.Terminal.Command, got[0].GetTerminal().GetCommand())
			require.NotNil(t, got[0].CommandExitCode)
			assert.Equal(t, code, got[0].GetCommandExitCode())
			assert.Empty(t, f.starts())
			assert.Equal(t, map[string]string{run.TerminalID: timefmt.Format(run.StartedAt.Time)}, f.svc.terminalRunStarts(ctx, []string{"other", run.TerminalID}))
			again := f.runNow(t, userCaller(), "manual", "")
			assert.Equal(t, run.TerminalID, again.TerminalID)
			assert.Len(t, *tabs.Load(), 1)
		})
	}
}

func TestTerminalRunStop(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"stop", "limit"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			command := "read -r answer"
			if runtime.GOOS == "windows" {
				command = "set /p answer="
			}
			f := newEventsFixture(t, terminalSpec(t, command))
			resize, stop := testutil.NewTimerTraps(t, f.clock.Mock, startupPendingResizeTimerTag)
			ctx := testutil.WallClockContext(t)
			run := f.runNow(t, userCaller(), "manual", "")
			testutil.RegisterTerminalCleanup(t, f.svc.Terminals, run.TerminalID)
			f.quiet(t)
			delay := testutil.WaitForTimer(t, ctx, resize)
			testutil.AdvanceAndAwaitStop(t, ctx, f.clock.Mock, delay, stop)
			testutil.RequireEventuallyWallClock(t, func() bool {
				latest, err := f.svc.Queries.GetAutomationRun(ctx, run.ID)
				return err == nil && latest.Status == runWorking
			}, "the shell waits for input")
			working := f.newest(t)
			outcome, ends, err := f.engine().endAfterRestart(ctx, &working, nil)
			require.NoError(t, err)
			require.True(t, ends)
			assert.Equal(t, runInterrupted, outcome.status)
			if reason == "limit" {
				f.passInMinutes(t, testRunLimit)
			} else {
				require.NoError(t, f.engine().stopRun(ctx, run.ID))
			}
			require.NoError(t, f.engine().stops.wait(ctx, run.ID))
			assert.False(t, f.svc.Terminals.IsRunning(run.TerminalID))
			ended := f.newest(t)
			assert.Equal(t, runStopped, ended.Status)
			assert.False(t, ended.CommandExitCode.Valid)
			if reason == "limit" {
				require.NotNil(t, ended.Alert)
				assert.Equal(t, leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT, *ended.Alert)
			} else {
				assert.Nil(t, ended.Alert)
			}
			errs := callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{TerminalId: run.TerminalID})
			require.Len(t, errs, 1)
			assert.Contains(t, errs[0].message, "Run Now")
		})
	}
}

func TestTerminalRunTypeChangedBeforeOpening(t *testing.T) {
	t.Parallel()
	spec := terminalSpec(t, "exit 0")
	f := newEventsFixture(t, spec)
	tabs := f.recordsTabs()
	require.NoError(t, f.engine().insertRun(t.Context(), f.svc.Queries, "automation", "manual", spec, runCause{title: runNowTitle}, f.clock.Now()))
	f.save(t, func(changed *leapmuxv1.AutomationSpec) {
		changed.Terminal = nil
		changed.Instruction = "Inspect the output."
		changed.Launch.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	})
	f.engine().mu.Lock()
	f.engine().startOpening("manual")
	f.engine().mu.Unlock()
	f.quiet(t)
	run := f.newest(t)
	assert.Equal(t, runFailed, run.Status)
	assert.Contains(t, run.Failure, "run type changed")
	assert.Empty(t, *tabs.Load())
}

func TestTerminalRunRefusesText(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, terminalSpec(t, "exit 0"))
	_, err := f.engine().RunNow(t.Context(), userCaller(), "automation", "manual", "extra text")
	require.ErrorContains(t, err, "only for agent runs")
	assert.Empty(t, f.lines(t))
}
