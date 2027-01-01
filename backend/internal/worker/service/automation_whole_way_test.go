package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/util/pathutil"
)

// The whole way of an Automation in a Service with its own loops: a real command finds a problem, a run starts in a new
// worktree, the agent gets the first input, and it finishes. The check looks again 30 minutes later, and it finds nothing.
// Only the program of the agent and the Hub are fakes.
func TestAutomation_TheWholeWay(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the commands of this test are for a POSIX shell")
	}
	repo := pathutil.Canonicalize(initRepo(t))
	folder := t.TempDir()
	problem, looks := filepath.Join(folder, "problem"), filepath.Join(folder, "looks")
	require.NoError(t, os.WriteFile(problem, []byte("the disk is full\n"), 0o600))
	check := checkEvent("disk", 5*time.Minute)
	check.GetCheck().Shell = "/bin/sh"
	check.GetCheck().Command = fmt.Sprintf(`echo "$PWD" >> '%s'; test ! -e '%s' || { cat '%s'; exit 3; }`, looks, problem, problem)
	spec := worktreeSpec(repo, "", check)
	spec.OnlyIf = &leapmuxv1.AutomationCondition{Shell: "/bin/sh", Command: "test -d .git"}

	f := newEventsFixture(t, spec)
	f.workspacesAtHub()
	f.engine().commands = automation.NewCheckRunner(quartz.NewReal())
	tabs := f.recordsTabs()
	ctx, cancel := context.WithCancel(t.Context())
	loops := []<-chan struct{}{f.svc.StartAutomationLoop(ctx), f.svc.StartAutomationWorkspaceLoop(ctx)}
	t.Cleanup(func() {
		cancel()
		for _, done := range loops {
			<-done
		}
	})
	f.connects(true)
	countLooks := func() int {
		data, _ := os.ReadFile(looks)
		return strings.Count(string(data), repo+"\n")
	}
	// passesUntil lets the time go on by itself, one timer after the other.
	passesUntil := func(reached func() bool, why string) {
		t.Helper()
		testutil.RequireEventually(t, func() bool {
			if reached() {
				return true
			}
			if wait, ahead := f.clock.Peek(); ahead {
				f.clock.Advance(min(wait, time.Minute)).MustWait(testutil.DeadlineContext(t))
			}
			return reached()
		}, why)
	}

	first := f.event(t, "disk").NextDueAt.Time
	passesUntil(func() bool { return len(f.lines(t)) == 1 }, "the check finds the problem, and a run starts")
	testutil.RequireEventuallyWallClock(t, func() bool { return len(f.texts()) == 1 }, "the agent gets the first input")
	run := f.works(t)
	assert.False(t, run.StartedAt.Before(first))
	assert.Equal(t, 1, countLooks(), "the check looked once, in the folder of the Automation")
	assert.Equal(t, int64(3), run.ExitCode.Int64)
	assert.Contains(t, f.texts()[0], `"exit_code":3,"output":"the disk is full"}`)
	assert.Len(t, *tabs.Load(), 1)
	worktree := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
	assert.Equal(t, run.Branch, git(t, worktree, "branch", "--show-current"))
	assert.Contains(t, worktree, filepath.Base(repo)+"-worktrees")

	require.NoError(t, os.Remove(problem))
	f.says(t, run.AgentID, "I deleted the old logs.")
	f.turn(t, run.AgentID, false)
	passesUntil(func() bool { return f.newest(t).Status == runFinished }, "the run finishes")
	run = f.newest(t)
	assert.Equal(t, "I deleted the old logs.", run.LastReply)
	assert.False(t, run.ReleasedAt.Valid, "its program stays open")
	// The clock of this test runs on while the engine works, so the end and the next look can come from two moments.
	next := f.event(t, "disk").NextDueAt.Time
	assert.False(t, next.Before(run.EndedAt.Time.Add(30*time.Minute)) || next.After(f.clock.Now().Add(30*time.Minute)), "the next look is at %s", next)
	assert.Equal(t, 1, countLooks(), "the check never looks while its run works")

	// A step of the clock costs a look of the loop at the database, so the test does not walk through each of these minutes.
	f.clock.jump(28 * time.Minute)
	passesUntil(func() bool { return countLooks() == 2 && f.event(t, "disk").SolvedAfterRun.Int64 == run.Sequence }, "the check looks again")
	assert.False(t, f.clock.Now().Before(run.EndedAt.Time.Add(30*time.Minute)))
	assert.Len(t, f.lines(t), 1, "the problem is gone, so no run starts")
	assert.Nil(t, f.automation(t).PauseReason)
}
