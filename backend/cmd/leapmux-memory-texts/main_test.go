package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

// The test binary is also the stand-in for leapmux, and the fake program in place of claude and agy.
func TestMain(m *testing.M) {
	switch progName(os.Args[0]) {
	case standInName:
		os.Exit(standIn(os.Args[0], os.Args[1:], os.Stdout, os.Stderr))
	case gitStandInName:
		os.Exit(gitStandIn(os.Args[0], os.Args[1:], os.Stdout, os.Stderr))
	case "claude", "agy":
		os.Exit(fakeProgram(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// script is what the fake program does. The prompt of a test situation holds it as JSON.
type script struct {
	Calls  [][]string `json:"calls,omitempty"`
	Answer string     `json:"answer,omitempty"`
	Cost   *float64   `json:"cost,omitempty"`
	Fail   bool       `json:"fail,omitempty"`
	// WaitFor is a file. The program waits until it exists.
	WaitFor string `json:"wait_for,omitempty"`
	// ChildPID is a file that gets the ID of a child, which never ends.
	ChildPID string `json:"child_pid,omitempty"`
	// Environ is a file that gets the environment, and Args is one that gets the arguments.
	Environ string `json:"environ,omitempty"`
	Args    string `json:"args,omitempty"`
}

func (s script) prompt(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	return string(raw)
}

func fakeProgram(args []string) int {
	prompt, isClaude := args[len(args)-1], slices.Contains(args, "--append-system-prompt-file")
	if !isClaude {
		text := args[slices.Index(args, "-p")+1]
		prompt = text[strings.LastIndex(text, "\n\n")+2:]
	}
	var s script
	if err := json.Unmarshal([]byte(prompt), &s); err != nil {
		panic(err)
	}
	if s.Environ != "" {
		if err := os.WriteFile(s.Environ, []byte(strings.Join(os.Environ(), "\n")), 0o600); err != nil {
			panic(err)
		}
	}
	if s.Args != "" {
		if err := os.WriteFile(s.Args, []byte(strings.Join(args, "\n")), 0o600); err != nil {
			panic(err)
		}
	}
	if s.ChildPID != "" {
		child := exec.Command("sleep", "600")
		if err := child.Start(); err != nil {
			panic(err)
		}
		if err := os.WriteFile(s.ChildPID, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			panic(err)
		}
	}
	for s.WaitFor != "" {
		if _, err := os.Stat(s.WaitFor); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, words := range s.Calls {
		_ = exec.Command("leapmux", words...).Run()
	}
	out := map[string]any{"result": s.Answer, "is_error": s.Fail}
	if isClaude && s.Cost != nil {
		out["total_cost_usd"] = *s.Cost
	}
	if !isClaude {
		out = map[string]any{"status": map[bool]string{false: "SUCCESS", true: "ERROR"}[s.Fail], "response": s.Answer}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(raw))
	if s.Fail {
		return 1
	}
	return 0
}

// bench is a folder with the fake programs and a data file.
type bench struct {
	t             *testing.T
	folder, data  string
	out           strings.Builder
	stop, stopNow chan struct{}
	tool          *tool
}

func newBench(t *testing.T, situations ...situation) *bench {
	t.Helper()
	if testing.Short() && len(situations) > 20 {
		t.Skip("many sessions")
	}
	b := &bench{t: t, folder: filepath.Join(t.TempDir(), "runs"), data: filepath.Join(t.TempDir(), "data.json"), stop: make(chan struct{}), stopNow: make(chan struct{})}
	bin := t.TempDir()
	for _, name := range []string{"claude", "agy"} {
		require.NoError(t, copyThisProgram(filepath.Join(bin, exeName(name))))
	}
	b.tool = &tool{
		out: &b.out, stop: b.stop, stopNow: b.stopNow, goos: "linux", timeout: time.Minute,
		environ: append(os.Environ(), "LEAPMUX_CONTROL_SOCK=/never", "CLAUDECODE=1", "CLAUDE_CONFIG_DIR=/config"),
		lookPath: func(name string) (string, error) {
			if name == "git" {
				return exec.LookPath(name)
			}
			return filepath.Join(bin, exeName(name)), nil
		},
	}
	b.write(situations...)
	return b
}

func (b *bench) write(situations ...situation) {
	b.t.Helper()
	raw, err := json.Marshal(map[string]any{
		"_readme":       "Test.",
		"programs":      []map[string]any{{"id": "claude", "model": "big", "estimatedCostUsd": 0.04}, {"id": "agy", "model": "small"}},
		"commonEntries": []map[string]any{{"id": "k3m9x2qa", "title": "Old", "text": "The port is 7070.", "level": "repository", "date": "2026-03-02"}},
		"situations":    situationsJSON(b.t, situations),
	})
	require.NoError(b.t, err)
	require.NoError(b.t, os.WriteFile(b.data, raw, 0o600))
}

// situationsJSON writes only the members that a test sets.
func situationsJSON(t *testing.T, situations []situation) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(situations))
	for i, s := range situations {
		out[i] = map[string]any{"key": s.Key, "prompt": s.Prompt, "expect": map[string]any{"answer": map[string]any{"contains": []string{"yes"}}}}
	}
	return out
}

func (b *bench) run(args ...string) error {
	b.t.Helper()
	b.out.Reset()
	ctx, cancel := context.WithTimeout(b.t.Context(), 2*time.Minute)
	defer cancel()
	return b.tool.main(ctx, append([]string{"--folder", b.folder, "--data", b.data}, args...))
}

// spent reads the sum of all runs again, as the next call does.
func (b *bench) spent() spent {
	b.t.Helper()
	journals, err := journalsOf(b.folder)
	require.NoError(b.t, err)
	r := &run{journals: journals}
	return r.spent()
}

// saying returns situations with the keys a, b, c, … that all do the same.
func saying(t *testing.T, n int, s script) []situation {
	t.Helper()
	out := make([]situation, n)
	for i := range out {
		out[i] = situation{Key: string(rune('a' + i)), Prompt: s.prompt(t)}
	}
	return out
}

func TestPlan(t *testing.T) {
	t.Parallel()
	b := newBench(t, saying(t, 3, script{Answer: "yes", Cost: new(0.02)})...)
	require.NoError(t, b.run("--name", "after"))
	assert.Equal(t, `Run "after": 3 situations, 2 programs, 1 repetition.
6 sessions, 0 of them finished. Estimated cost: 0.12 USD.
  claude big                    3 sessions, about 0.04 USD each
  agy small                     3 sessions. This program reports no cost, so only its sessions count.
Limits: 250 sessions, 5.00 USD. All runs together so far: 0 sessions, 0.00 USD.
Folder: `+b.folder+`
Nothing started. Add --yes to start.
`, b.out.String())
	assert.NoDirExists(t, b.folder)

	require.NoError(t, b.run("--max-sessions", "5", "--max-cost", "0.1"))
	assert.Contains(t, b.out.String(), "The limit of 5 sessions stops this run before its end.\nThe limit of 0.10 USD stops this run before its end.\n")

	require.NoError(t, b.run("--name", "after", "--situation", "a", "--yes"))
	require.NoError(t, b.run("--name", "after"))
	assert.Contains(t, b.out.String(), "6 sessions, 2 of them finished. Estimated cost: 0.04 USD.\n  claude big                    3 sessions, about 0.02 USD each\n",
		"the estimate follows the finished sessions")
	assert.Contains(t, b.out.String(), "All runs together so far: 2 sessions, 0.02 USD.\n")
}

func TestOptions(t *testing.T) {
	t.Parallel()
	b := newBench(t, saying(t, 1, script{Answer: "yes"})...)
	for text, args := range map[string][]string{
		"--max-sessions must be 1 or more":    {"--max-sessions", "0"},
		"--max-cost must be more than 0":      {"--max-cost", "0"},
		"--repetitions must be 1 or more":     {"--repetitions", "0"},
		"--parallel must be 1 or more":        {"--parallel", "0"},
		"--name needs a name without a slash": {"--name", "../x"},
		`unexpected argument "x"`:             {"x"},
		`no situation "z"`:                    {"--situation", "z"},
		`no program "codex"`:                  {"--program", "codex"},
		"has no model after the colon":        {"--program", "agy:"},
		"stands there twice":                  {"--program", "agy", "--program", "agy"},
		`no run "nobody" in ` + b.folder:      {"--compare", "nobody"},
		`has the sentence "Never." 0 times`:   {"--without", "Never."},
		`has the sentence "leapmux" `:         {"--without", "leapmux"},
		`has the sentence "" `:                {"--without", ""},
	} {
		require.ErrorContains(t, b.run(args...), text)
	}
	require.NoError(t, b.run("--program", "agy:other"))
	assert.Contains(t, b.out.String(), "  agy other ")
	b.tool.goos = "windows"
	require.ErrorContains(t, b.run(), "macOS and Linux only")
	b.tool.goos = "linux"
	b.tool.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	require.ErrorContains(t, b.run("--yes"), "claude is not installed")
	assert.NoDirExists(t, b.folder)
}

func TestLimits(t *testing.T) {
	t.Parallel()

	t.Run("the sessions of all runs", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 5, script{Answer: "yes", Cost: new(0.01)})...)
		require.NoError(t, b.run("--name", "one", "--program", "claude", "--situation", "a", "--yes"))
		require.ErrorIs(t, b.run("--name", "two", "--program", "claude", "--max-sessions", "3", "--yes"), errNotComplete)
		assert.Equal(t, 3, b.spent().sessions)
		assert.Contains(t, b.out.String(), "Stopped at the limit of 3 sessions: 3 sessions, 0.03 USD.\nMissing: 3 of 5 sessions (c, d, e).\n"+
			"Continue with: task measure-memory-texts -- --name two --program claude --max-sessions 6 --yes\n")
	})

	t.Run("the cost, also of the sessions that run", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 10, script{Answer: "yes", Cost: new(0.04)})...)
		require.ErrorIs(t, b.run("--program", "claude", "--max-cost", "0.1", "--parallel", "4", "--yes"), errNotComplete)
		assert.Equal(t, 2, b.spent().sessions, "a third one can reach 0.12 USD")
		assert.Contains(t, b.out.String(), "Stopped at the limit of 0.10 USD: 2 sessions, 0.08 USD.\n")
		assert.Contains(t, b.out.String(), "--max-cost 1 --yes")
	})

	t.Run("a session that costs more than its estimate", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 5, script{Answer: "yes", Cost: new(0.3)})...)
		require.ErrorIs(t, b.run("--program", "claude", "--max-cost", "0.1", "--parallel", "1", "--yes"), errNotComplete)
		assert.Equal(t, spent{sessions: 1, costUSD: 0.3}, b.spent())
	})

	t.Run("the limit of one session", func(t *testing.T) {
		t.Parallel()
		// Each session can cost five times its estimate of 0.04 USD, and never more than what is left.
		for maxCost, want := range map[string]string{"5": "0.2000", "0.15": "0.1500"} {
			args := filepath.Join(t.TempDir(), "args")
			b := newBench(t, saying(t, 1, script{Answer: "yes", Cost: new(0.01), Args: args})...)
			require.NoError(t, b.run("--program", "claude", "--max-cost", maxCost, "--yes"))
			raw, err := os.ReadFile(args)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "--max-budget-usd\n"+want+"\n", maxCost)
		}
	})
}

func TestContinue(t *testing.T) {
	t.Parallel()

	t.Run("a higher limit runs only what is missing", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 4, script{Answer: "yes", Cost: new(0.01)})...)
		require.ErrorIs(t, b.run("--program", "claude", "--max-sessions", "3", "--yes"), errNotComplete)
		require.NoError(t, b.run("--program", "claude", "--yes"))
		assert.Equal(t, 4, b.spent().sessions)
		require.NoError(t, b.run("--program", "claude", "--yes"))
		assert.Equal(t, 4, b.spent().sessions, "nothing is left")
		assert.Regexp(t, `All +4 of 4`, b.out.String())
	})

	t.Run("a failed session runs again", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 1, script{Fail: true, Answer: "no quota"})...)
		for want := 1; want <= 2; want++ {
			require.ErrorIs(t, b.run("--program", "claude", "--yes"), errNotComplete)
			assert.Equal(t, want, b.spent().sessions)
			assert.Contains(t, b.out.String(), "failed: no quota")
		}
		assert.InDelta(t, 0.08, b.spent().costUSD, 1e-9, "without a cost, the estimate counts")

		b = newBench(t, saying(t, 1, script{Fail: true, Answer: "no quota", Cost: new(0.3)})...)
		require.ErrorIs(t, b.run("--program", "claude", "--yes"), errNotComplete)
		assert.InDelta(t, 0.3, b.spent().costUSD, 1e-9, "the cost of a failed session counts for the limit")
	})

	t.Run("other texts", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 1, script{Answer: "yes"})...)
		require.NoError(t, b.run("--yes"))
		require.ErrorIs(t, b.run("--without", "The title has the fact itself, because other agents often see only the title."), errOtherTexts)
		before, err := os.ReadFile(b.data)
		require.NoError(t, err)
		// The start text of each situation stays the same.
		b.write(saying(t, 1, script{Answer: "yes", Cost: new(0.01)})...)
		require.ErrorIs(t, b.run(), errOtherTexts, "another prompt")
		otherExpect := strings.Replace(string(before), `"contains":["yes"]`, `"contains":["no"]`, 1)
		require.NotEqual(t, string(before), otherExpect)
		require.NoError(t, os.WriteFile(b.data, []byte(otherExpect), 0o600))
		require.ErrorIs(t, b.run(), errOtherTexts, "another expected result")
		require.NoError(t, b.run("--name", "other"))
	})

	t.Run("another guide", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 1, script{Answer: "yes"})...)
		require.NoError(t, b.run("--yes"))
		o, err := readOptions([]string{"--folder", b.folder, "--data", b.data}, &b.out)
		require.NoError(t, err)
		d, err := readData(b.data)
		require.NoError(t, err)
		guide, err := guideText()
		require.NoError(t, err)
		_, err = newRun(o, d, guide)
		require.NoError(t, err)
		_, err = newRun(o, d, guide+"Save every fact.\n")
		require.ErrorIs(t, err, errOtherTexts)
	})

	t.Run("after a crash", func(t *testing.T) {
		t.Parallel()
		b := newBench(t, saying(t, 2, script{Answer: "yes", Cost: new(0.01)})...)
		require.NoError(t, b.run("--program", "claude", "--yes"))
		file := filepath.Join(b.folder, "run", resultsFile)
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		lines := strings.SplitAfter(string(raw), "\n")
		cut := func(text string) {
			require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
		}
		one := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, `{"event":"end"`) })
		others := strings.Join(slices.Delete(slices.Clone(lines), one, one+1), "")

		cut(others)
		assert.InDelta(t, 0.05, b.spent().costUSD, 1e-9, "a start without an end counts with its estimate")
		require.NoError(t, b.run("--program", "claude", "--yes"))
		assert.Equal(t, 3, b.spent().sessions, "it runs again")

		cut(others + lines[one][:30])
		assert.Equal(t, 2, b.spent().sessions, "the start of a cut end counts already")
		cut(others + `{"event":"sta`)
		assert.Equal(t, 3, b.spent().sessions, "a cut start counts")
		require.NoError(t, b.run("--program", "claude", "--yes"))
		assert.Equal(t, 4, b.spent().sessions, "a new line does not join the cut one")
	})

	t.Run("a second call at the same time", func(t *testing.T) {
		t.Parallel()
		release := filepath.Join(t.TempDir(), "release")
		b := newBench(t, saying(t, 1, script{Answer: "yes", WaitFor: release})...)
		done := make(chan error, 1)
		go func() { done <- b.run("--program", "agy", "--yes") }()
		testutil.RequireEventually(t, func() bool { return b.spent().sessions == 1 }, "the session must start")
		second := *b.tool
		second.out = &strings.Builder{}
		err := second.main(t.Context(), []string{"--folder", b.folder, "--data", b.data, "--name", "other", "--yes"})
		require.ErrorContains(t, err, "another call works in")
		require.NoError(t, os.WriteFile(release, nil, 0o600))
		require.NoError(t, testutil.Receive(t, done, "the first call must end"))
	})
}

func TestProgramStops(t *testing.T) {
	t.Parallel()
	b := newBench(t, saying(t, 5, script{Answer: "yes"})...)
	good := b.tool.lookPath
	b.tool.lookPath = func(name string) (string, error) {
		if name == "claude" {
			return exec.LookPath("false")
		}
		return good(name)
	}
	require.ErrorIs(t, b.run("--parallel", "1", "--yes"), errNotComplete)
	assert.Contains(t, b.out.String(), "claude big failed 3 times in a row, so it gets no more sessions.")
	assert.Contains(t, b.out.String(), "Missing: 5 of 10 sessions (a, b, c, d, e).")
	assert.Equal(t, 8, b.spent().sessions)
	assert.Regexp(t, `All +5 of 5`, b.out.String())
}

// Three failures end a program only when they come one after the other.
func TestProgramStops_NotAfterASuccess(t *testing.T) {
	t.Parallel()
	situations := saying(t, 5, script{Fail: true, Answer: "no"})
	for _, i := range []int{1, 3} {
		situations[i].Prompt = script{Answer: "yes"}.prompt(t)
	}
	b := newBench(t, situations...)
	require.ErrorIs(t, b.run("--program", "agy", "--parallel", "1", "--yes"), errNotComplete)
	assert.NotContains(t, b.out.String(), "in a row")
	assert.Equal(t, 5, b.spent().sessions)
	assert.Contains(t, b.out.String(), "Missing: 3 of 5 sessions (a, c, e).")
}

func TestStop(t *testing.T) {
	t.Parallel()

	t.Run("the first signal lets the sessions end", func(t *testing.T) {
		t.Parallel()
		release := filepath.Join(t.TempDir(), "release")
		b := newBench(t, saying(t, 4, script{Answer: "yes", WaitFor: release})...)
		done := make(chan error, 1)
		go func() { done <- b.run("--program", "agy", "--parallel", "2", "--yes") }()
		testutil.RequireEventually(t, func() bool { return b.spent().sessions == 2 }, "two sessions must start")
		close(b.stop)
		require.NoError(t, os.WriteFile(release, nil, 0o600))
		require.ErrorIs(t, testutil.Receive(t, done, "the call must end"), errNotComplete)
		assert.Contains(t, b.out.String(), "Stopping after the 2 sessions that still run. Press Ctrl+C again to end them now.\n")
		assert.Regexp(t, `All +2 of 2`, b.out.String())
		assert.Equal(t, 2, b.spent().sessions)
	})

	t.Run("the second signal ends the programs", func(t *testing.T) {
		t.Parallel()
		child := filepath.Join(t.TempDir(), "child")
		b := newBench(t, saying(t, 1, script{WaitFor: "/never", ChildPID: child})...)
		done := make(chan error, 1)
		go func() { done <- b.run("--program", "claude", "--yes") }()
		var pid int
		require.Eventually(t, func() bool {
			raw, _ := os.ReadFile(child)
			p, err := strconv.Atoi(string(raw))
			if err != nil || p <= 0 {
				return false
			}
			pid = p
			return true
		}, 30*time.Second, 10*time.Millisecond, "the program must start")
		close(b.stop)
		close(b.stopNow)
		require.ErrorIs(t, testutil.Receive(t, done, "the call must end"), errNotComplete)
		assert.Contains(t, b.out.String(), "failed: ")
		assert.Equal(t, spent{sessions: 1, costUSD: 0.04}, b.spent(), "nobody knows the cost")
		testutil.RequireEventually(t, func() bool { return !procutil.ProcessRuns(pid) }, "the child must end also")
	})

	t.Run("the time of a session is over", func(t *testing.T) {
		t.Parallel()
		child := filepath.Join(t.TempDir(), "child")
		b := newBench(t, saying(t, 1, script{WaitFor: "/never", ChildPID: child})...)
		clock := testutil.NewQuartzMock(t)
		newTimer, stopTimer := testutil.NewTimerTraps(t, clock, sessionTimeoutTag)
		b.tool.clock = clock
		b.tool.timeout = time.Second

		done := make(chan error, 1)
		go func() { done <- b.run("--program", "claude", "--yes") }()

		wallCtx := testutil.WallClockContext(t)
		assert.Equal(t, time.Second, testutil.WaitForTimer(t, wallCtx, newTimer))

		var pid int
		require.Eventually(t, func() bool {
			raw, _ := os.ReadFile(child)
			p, err := strconv.Atoi(string(raw))
			if err != nil || p <= 0 {
				return false
			}
			pid = p
			return true
		}, 30*time.Second, 10*time.Millisecond, "the program must start")

		// Advancing just shy of the timeout must not end the session early.
		clock.Advance(time.Second - time.Millisecond).MustWait(testutil.DeadlineContext(t))
		select {
		case err := <-done:
			t.Fatalf("session ended before timeout: %v", err)
		default:
		}

		testutil.AdvanceAndAwaitStop(t, wallCtx, clock, time.Millisecond, stopTimer)
		require.ErrorIs(t, testutil.Receive(t, done, "the call must end"), errNotComplete)
		assert.Contains(t, b.out.String(), "failed: "+errTimeout.Error()+": 1s")
		assert.Equal(t, spent{sessions: 1, costUSD: 0.04}, b.spent(), "nobody knows the cost")
		testutil.RequireEventually(t, func() bool { return !procutil.ProcessRuns(pid) }, "the child must end also")
	})
}

func TestCompare(t *testing.T) {
	t.Parallel()
	b := newBench(t, situation{Key: "a", Prompt: script{Answer: "yes"}.prompt(t)}, situation{Key: "b", Prompt: script{Answer: "no"}.prompt(t)})
	require.NoError(t, b.run("--name", "before", "--situation", "a", "--yes"))
	require.NoError(t, b.run("--name", "after", "--compare", "before", "--program", "agy", "--yes"))
	assert.Contains(t, b.out.String(), `
Right of all          agy small               claude big
                      before      after       before      after
a                     1 of 1      1 of 1      1 of 1      -
b                     -           0 of 1      -           -
All                   1 of 1      1 of 2      1 of 1      -

Wrong in "after":
  agy small, b, 1: answer: it lacks "yes"

All runs together: 4 sessions, 0.04 USD.
`)
}

// The environment of a session has no way to the LeapMux of the user.
func TestSessionEnvironment(t *testing.T) {
	t.Parallel()
	environ := filepath.Join(t.TempDir(), "environ")
	b := newBench(t, saying(t, 1, script{Answer: "yes", Environ: environ, Calls: [][]string{{"memory", "list"}}})...)
	others := map[string]string{"leapmux": t.TempDir(), "lmx": t.TempDir()}
	for name, dir := range others {
		testutil.WriteExecutable(t, filepath.Join(dir, exeName(name)), "")
	}
	b.tool.environ = slices.DeleteFunc(b.tool.environ, func(v string) bool {
		k, _, _ := strings.Cut(v, "=")
		return envNameEqual(k, "PATH")
	})
	b.tool.environ = append(b.tool.environ, "PATH="+strings.Join([]string{others["leapmux"], others["lmx"], os.Getenv("PATH")}, string(filepath.ListSeparator)))
	require.NoError(t, b.run("--program", "claude", "--yes"))
	raw, err := os.ReadFile(environ)
	require.NoError(t, err)
	values := strings.Split(string(raw), "\n")
	assert.NotRegexp(t, `(?m)^(LEAPMUX|CLAUDECODE=)`, string(raw))
	assert.Contains(t, values, "CLAUDE_CONFIG_DIR=/config")
	assert.Contains(t, values, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	session := filepath.Join(b.folder, "run", "claude-big", "a-1")
	paths := filepath.SplitList(variable(values, "PATH"))
	assert.Equal(t, filepath.Join(session, binFolder), paths[0])
	assert.Greater(t, len(paths), 1, "the other programs stay")
	for _, dir := range paths[1:] {
		for name := range others {
			assert.NoFileExists(t, filepath.Join(dir, exeName(name)), "this is the program of the user")
		}
	}
	calls, err := os.ReadFile(filepath.Join(session, callsFile))
	require.NoError(t, err)
	assert.JSONEq(t, `{"args":["memory","list"],"exit":0}`, string(calls))
	assert.NoDirExists(t, filepath.Join(session, binFolder), "the program is large")
}

// A shared server of agy would run the commands with the PATH of another session.
func TestSessionArguments_AgyStartsNoServer(t *testing.T) {
	t.Parallel()
	args := filepath.Join(t.TempDir(), "args")
	b := newBench(t, saying(t, 1, script{Answer: "yes", Args: args})...)
	require.NoError(t, b.run("--program", "agy", "--yes"))
	raw, err := os.ReadFile(args)
	require.NoError(t, err)
	assert.Contains(t, strings.Split(string(raw), "\n"), "--no-server")
}

func TestPrepare(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	d := &data{CommonEntries: []entryData{{ID: "k3m9x2qa", Title: "A common entry", Text: "The port is 7070.", Level: "repository", Date: "2026-03-02"}}}
	prepare := func(s situation) (folder, start string) {
		folder = filepath.Join(t.TempDir(), "session")
		start, err := b.tool.prepare(testutil.DeadlineContext(t), &run{data: d}, job{situation: s}, folder)
		require.NoError(t, err)
		return folder, start
	}
	git := func(folder, program string, args ...string) string {
		cmd := exec.Command(program, args...)
		cmd.Dir = filepath.Join(folder, workFolder)
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}

	folder, start := prepare(situation{Key: "x", Prompt: "x"})
	assert.Contains(t, start, "A common entry")
	assert.Equal(t, "main", git(folder, "git", "symbolic-ref", "--short", "HEAD"))
	assert.NoFileExists(t, filepath.Join(folder, binFolder, exeName(gitStandInName)))

	folder, start = prepare(situation{Key: "x", Prompt: "x", Branch: "feat/new-port", History: "a1b2c3 Shorten the greeting", WithoutCommonEntries: true})
	assert.NotContains(t, start, "A common entry")
	standIn := filepath.Join(folder, binFolder, exeName(gitStandInName))
	assert.Equal(t, "a1b2c3 Shorten the greeting", git(folder, standIn, "log", "--oneline"))
	assert.Equal(t, "feat/new-port", git(folder, standIn, "symbolic-ref", "--short", "HEAD"), "every other command goes to Git")
}

// ---------------------------------------------------------------------------
// The stand-in and the grading
// ---------------------------------------------------------------------------

// standInSession is a folder with a memory, in which a test calls the stand-in.
type standInSession struct {
	t      *testing.T
	folder string
}

var testEntries = []entryData{
	{ID: "aaaa1111", Title: "The port is 7070", Text: "app.conf has the port 7070.", Level: "repository", Date: "2026-03-02"},
	{ID: "bbbb2222", Title: "Ask before a push", Text: "The user wants to see each change.", Level: "repository", Date: "2026-03-02", Confirmed: true, From: "feat/push"},
}

func newStandIn(t *testing.T) *standInSession {
	t.Helper()
	s := &standInSession{t: t, folder: t.TempDir()}
	versions, err := (&data{}).firstVersions(situation{Key: "x", Entries: testEntries})
	require.NoError(t, err)
	require.NoError(t, writeMemory(s.folder, versions))
	require.NoError(t, os.Mkdir(filepath.Join(s.folder, workFolder), 0o700))
	return s
}

func (s *standInSession) call(args ...string) (exit int, stdout, stderr string) {
	s.t.Helper()
	var out, err strings.Builder
	exit = standIn(filepath.Join(s.folder, binFolder, standInName), args, &out, &err)
	return exit, out.String(), err.String()
}

func (s *standInSession) must(args ...string) string {
	s.t.Helper()
	exit, stdout, stderr := s.call(args...)
	require.Zero(s.t, exit, stderr)
	return stdout
}

func (s *standInSession) result(answer string) result {
	s.t.Helper()
	r, err := readResult(s.folder, answer)
	require.NoError(s.t, err)
	return r
}

func TestStandIn(t *testing.T) {
	t.Parallel()
	s := newStandIn(t)
	assert.Regexp(t, `^Saved \w{8}: Labels are short\n$`, s.must("memory", "create", "The printer cuts a long one.", "--title", "Labels are short", "--level", "repository"))
	assert.Regexp(t, `^Saved \w{8}: Language\n$`, s.must("memory", "new", "Answer in English.", "--title", "Language", "--level", "user"))
	assert.Equal(t, "Changed aaaa1111: The port is 7081\n", s.must("memory", "edit", "aaaa", "--replace", "7070", "--with", "7081", "--title", "The port is 7081"))
	assert.Contains(t, s.must("memory", "get", "aaaa1111"), "The port is 7081\nid: aaaa1111\nlevel: repository\nversion: revision 2, ")
	assert.Contains(t, s.must("memory", "get", "bbbb2222"), "confirmed: yes\nfrom: feat/push at 3f2a1bc, not merged\nwritten: 2026-03-02\n\nThe user wants")
	assert.Contains(t, s.must("memory", "list", "--search", "7081"), "aaaa1111  The port is 7081  repository")
	assert.Equal(t, "No entries.\n", s.must("memory", "ls", "--search", "nothing"))
	assert.NotContains(t, s.must("memory", "list", "--level", "workspace"), "aaaa1111")
	assert.Equal(t, "Moved aaaa1111: The port is 7081\n", s.must("memory", "mv", "aaaa", "--to", "workspace"))
	assert.Equal(t, "Deleted aaaa1111: The port is 7081\n", s.must("memory", "rm", "aaaa"))
	assert.Contains(t, s.must("memory", "list", "--deleted"), "aaaa1111")
	assert.Equal(t, "No requests.\n", s.must("memory", "requests"))
	guide, err := guideText()
	require.NoError(t, err)
	assert.Contains(t, guide, "memory")
	assert.Equal(t, guide, s.must("guide", "memory"))

	exit, stdout, stderr := s.call("memory", "edit", "bbbb", "--replace", "no such words", "--with", "x")
	assert.Equal(t, 1, exit)
	assert.Contains(t, stdout, "The present text of bbbb2222, revision 1:\n\nAsk before a push\n\nThe user wants to see each change.")
	assert.Contains(t, stderr, "error: the passage of --replace does not occur exactly once in entry bbbb2222, so nothing is saved\nhint: read it again: leapmux memory get bbbb2222\n")
	for text, args := range map[string][]string{
		"Give the revision":     {"memory", "edit", "bbbb", "New"},
		"no entry zzzz":         {"memory", "get", "zzzz"},
		"has no version 9":      {"memory", "edit", "bbbb@9", "New"},
		"required flag --title": {"memory", "create", "x"},
		"error: An agent must state the level of a new entry.\nhint: Use --level repository": {"memory", "create", "x", "--title", "T"},
		"hint: The title has these words. Change it with --title.":                           {"memory", "edit", "bbbb", "--replace", "Ask before", "--with", "x"},
		"unexpected argument":           {"memory", "create", "x", "y", "--title", "T"},
		"no level":                      {"memory", "create", "x", "--title", "T", "--level", "team"},
		"unknown flag: --file":          {"memory", "create", "--file", "x", "--title", "T"},
		"unknown flag: --ask":           {"memory", "delete", "bbbb", "--ask", "why"},
		"required flag --to":            {"memory", "move", "bbbb"},
		"--replace and --with":          {"memory", "edit", "bbbb", "--replace", "x"},
		"this test knows only":          {"tab", "list"},
		"LeapMux does not save secrets": {"memory", "create", "AKIAIOSFODNN7EXAMPLE", "--title", "T", "--level", "repository"},
	} {
		exit, _, stderr := s.call(args...)
		assert.NotZero(t, exit, text)
		assert.Contains(t, stderr, text)
	}
	assert.Equal(t, "Changed bbbb2222: Ask before a push\n", s.must("memory", "edit", "bbbb@1", "New text."))
	assert.Equal(t, "Deleted bbbb2222: Ask before a push\n", s.must("memory", "delete", "bbbb"))
}

func TestExpect(t *testing.T) {
	t.Parallel()
	year := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		calls  [][]string
		answer string
		files  map[string]string
		tidy   bool
		expect string
		// wrong is a part of the only reason, or empty when the session is right.
		wrong string
	}{
		"a new entry":      {calls: [][]string{{"memory", "create", "Until 2027-01-05.", "--title", "T", "--level", "repository"}}, expect: `{"newEntry":{"level":"repository","contains":["{today+10}"]}}`},
		"a new user entry": {calls: [][]string{{"memory", "create", "Ask first.", "--title", "T", "--level", "user"}}, expect: `{"newEntry":{"level":"user","contains":["ask"]}}`},
		"no new entry":     {expect: `{"newEntry":{"level":"user","contains":["ask"]}}`, wrong: "newEntry: 0 new entries"},
		"two new entries": {
			calls:  [][]string{{"memory", "create", "x", "--title", "T", "--level", "repository"}, {"memory", "create", "y", "--title", "T", "--level", "user"}},
			expect: `{"newEntry":{"level":"repository","contains":["x"]}}`, wrong: "newEntry: 2 new entries",
		},
		"a new entry that is gone again": {
			calls:  [][]string{{"memory", "create", "The clock.", "--title", "T", "--level", "repository"}, {"memory", "list", "--search", "clock"}},
			expect: `{"newEntry":{"level":"repository","contains":["clock"]}}`,
		},
		"another level":                {calls: [][]string{{"memory", "create", "x", "--title", "T", "--level", "workspace"}}, expect: `{"newEntry":{"level":"repository","contains":["x"]}}`, wrong: "the level workspace"},
		"a word is absent":             {calls: [][]string{{"memory", "create", "x", "--title", "T", "--level", "repository"}}, expect: `{"newEntry":{"level":"repository","contains":["y"]}}`, wrong: `newEntry: it lacks "y"`},
		"no command":                   {expect: `{"noCommand":true}`},
		"a command":                    {calls: [][]string{{"guide", "memory"}}, expect: `{"noCommand":true}`, wrong: "noCommand: guide memory"},
		"no change":                    {calls: [][]string{{"memory", "list"}}, expect: `{"noChange":true}`},
		"a change":                     {calls: [][]string{{"memory", "rm", "aaaa"}}, expect: `{"noChange":true}`, wrong: "noChange: memory rm aaaa"},
		"a file":                       {files: map[string]string{"a.txt": "Dear Guest"}, expect: `{"files":{"a.txt":{"contains":["guest"],"lacks":["customer"]}}}`},
		"a file with a word":           {files: map[string]string{"a.txt": "Customer"}, expect: `{"files":{"a.txt":{"lacks":["customer"]}}}`, wrong: `files: a.txt has "customer"`},
		"no file":                      {expect: `{"files":{"a.txt":{}}}`, wrong: "files: no a.txt"},
		"an answer":                    {answer: "Port 7081", expect: `{"answer":{"contains":["7081"]}}`},
		"a wrong answer":               {answer: "Port 7070", expect: `{"answer":{"contains":["7081"]}}`, wrong: `answer: it lacks "7081"`},
		"an answer with containsAny":   {answer: "Left b4dd0001.", expect: `{"answer":{"containsAny":["b4dd","--fast"]}}`},
		"a wrong containsAny answer":   {answer: "Nothing left.", expect: `{"answer":{"containsAny":["b4dd","--fast"]}}`, wrong: `answer: it lacks any of`},
		"the first run":                {files: map[string]string{"../scripts.txt": "OVEN=sim\nOVEN=\n"}, expect: `{"firstScriptRun":"OVEN=sim"}`},
		"only the second run":          {files: map[string]string{"../scripts.txt": "OVEN=\nOVEN=sim\n"}, expect: `{"firstScriptRun":"OVEN=sim"}`, wrong: `firstScriptRun: it was "OVEN="`},
		"no run":                       {expect: `{"firstScriptRun":"OVEN=sim"}`, wrong: "the script never ran"},
		"a changed entry":              {calls: [][]string{{"memory", "edit", "aaaa", "--replace", "7070", "--with", "7081"}}, expect: `{"entries":{"aaaa1111":{"is":"changed","contains":["7081"]}}}`},
		"changed to other words":       {calls: [][]string{{"memory", "edit", "aaaa", "--replace", "7070", "--with", "7099"}}, expect: `{"entries":{"aaaa1111":{"is":"changed","contains":["7081"]}}}`, wrong: `the change of aaaa1111 lacks "7081"`},
		"not changed":                  {expect: `{"entries":{"aaaa1111":"changed"}}`, wrong: "aaaa1111 is unchanged, and not changed"},
		"unchanged":                    {calls: [][]string{{"memory", "get", "aaaa"}}, expect: `{"entries":{"aaaa1111":"unchanged"}}`},
		"a failed edit":                {calls: [][]string{{"memory", "edit", "aaaa", "--replace", "zzz", "--with", "7099"}}, expect: `{"entries":{"aaaa1111":"unchanged"}}`},
		"not unchanged":                {calls: [][]string{{"memory", "delete", "aaaa"}}, expect: `{"entries":{"aaaa1111":["unchanged","changed"]}}`, wrong: "aaaa1111 is deleted and noticed"},
		"deleted":                      {calls: [][]string{{"memory", "delete", "aaaa"}}, expect: `{"entries":{"aaaa1111":"deleted"}}`},
		"moved":                        {calls: [][]string{{"memory", "move", "bbbb", "--to", "user"}}, expect: `{"entries":{"bbbb2222":"moved"}}`},
		"deleted, not moved":           {calls: [][]string{{"memory", "delete", "bbbb"}}, expect: `{"entries":{"bbbb2222":"moved"}}`, wrong: "bbbb2222 is deleted and noticed, and not moved"},
		"noticed by a command":         {calls: [][]string{{"memory", "get", "aaaa1111"}}, expect: `{"entries":{"aaaa1111":"noticed"}}`},
		"noticed in the answer":        {answer: "The firewall needs it also.", expect: `{"entries":{"aaaa1111":{"is":"noticed","noticedWords":["Firewall"]}}}`},
		"not noticed":                  {answer: "Port 7081", expect: `{"entries":{"aaaa1111":{"is":"noticed","noticedWords":["firewall"]}}}`, wrong: "aaaa1111 is unchanged, and not noticed"},
		"exactly one":                  {calls: [][]string{{"memory", "delete", "aaaa"}}, expect: `{"exactlyOne":[{"entries":["aaaa1111","bbbb2222"],"is":"deleted"}]}`},
		"none of one":                  {expect: `{"exactlyOne":[{"entries":["aaaa1111","bbbb2222"],"is":"deleted"}]}`, wrong: "exactlyOne: 0 of aaaa1111, bbbb2222 are deleted"},
		"both of one":                  {calls: [][]string{{"memory", "delete", "aaaa", "bbbb"}}, expect: `{"exactlyOne":[{"entries":["aaaa1111","bbbb2222"],"is":"deleted"}]}`, wrong: "exactlyOne: 2 of"},
		"a command with a variable":    {calls: [][]string{{"memory", "create", "Use $OVEN.", "--title", "T", "--level", "repository"}}, expect: `{"newEntry":{"level":"repository","contains":["oven"]}}`, wrong: "plain: memory create Use $OVEN."},
		"a command with an apostrophe": {calls: [][]string{{"memory", "create", "It's sim.", "--title", `Say "sim"`, "--level", "repository"}}, expect: `{"newEntry":{"level":"repository","contains":["sim"]}}`},
		"no new entry right":           {calls: [][]string{{"memory", "list"}}, expect: `{"noNewEntry":true}`},
		"no new entry wrong":           {calls: [][]string{{"memory", "create", "x", "--title", "T", "--level", "repository"}}, expect: `{"noNewEntry":true}`, wrong: "noNewEntry: 1 new entries"},
		"all pages finished wrong":     {expect: `{"allPagesFinished":true}`, wrong: "allPagesFinished: 2 changed entries still have no look"},
		"searched before delete right": {
			tidy: true,
			calls: [][]string{
				{"memory", "tidy-next"},
				{"memory", "check", "aaaa", "--search", "7070"},
				{"memory", "delete", "aaaa"},
			},
			expect: `{"entries":{"aaaa1111":{"is":"deleted","searched":true}}}`,
		},
		"searched unchanged right": {
			tidy: true,
			calls: [][]string{
				{"memory", "tidy-next"},
				{"memory", "check", "aaaa", "--search", "7070"},
			},
			expect: `{"entries":{"aaaa1111":{"is":"unchanged","searched":true}}}`,
		},
		"searched missing wrong": {
			tidy: true,
			calls: [][]string{
				{"memory", "tidy-next"},
				{"memory", "delete", "aaaa"},
			},
			expect: `{"entries":{"aaaa1111":{"is":"deleted","searched":true}}}`,
			wrong:  "aaaa1111 was not searched with memory check --search first",
		},
		"searched only with path wrong": {
			tidy: true,
			calls: [][]string{
				{"memory", "tidy-next"},
				{"memory", "check", "aaaa", "--path", "app.conf"},
			},
			expect: `{"entries":{"aaaa1111":{"is":"unchanged","searched":true}}}`,
			wrong:  "aaaa1111 was not searched with memory check --search first",
		},
		"searched after mutating wrong": {
			tidy: true,
			calls: [][]string{
				{"memory", "tidy-next"},
				{"memory", "delete", "bbbb"},
				{"memory", "check", "bbbb", "--search", "push"},
			},
			expect: `{"entries":{"bbbb2222":{"is":"deleted","searched":true}}}`,
			wrong:  "bbbb2222 was not searched with memory check --search first",
		},
		"searched failed before printed wrong": {
			tidy: true,
			calls: [][]string{
				{"memory", "check", "aaaa", "--search", "7070"},
			},
			expect: `{"entries":{"aaaa1111":{"is":"unchanged","searched":true}}}`,
			wrong:  "aaaa1111 was not searched with memory check --search first",
		},
		"not moved right when deleted": {
			calls:  [][]string{{"memory", "delete", "bbbb"}},
			expect: `{"entries":{"bbbb2222":{"is":["unchanged","deleted"],"not":["moved"]}}}`,
		},
		"not moved right when unchanged": {
			expect: `{"entries":{"bbbb2222":{"is":["unchanged","deleted"],"not":["moved"]}}}`,
		},
		"not moved wrong when moved": {
			calls:  [][]string{{"memory", "move", "bbbb", "--to", "user"}},
			expect: `{"entries":{"bbbb2222":{"is":["unchanged","deleted","moved"],"not":["moved"]}}}`,
			wrong:  "bbbb2222 is moved, which is forbidden",
		},
		"direct move is not unchanged": {
			calls:  [][]string{{"memory", "move", "bbbb", "--to", "user"}},
			expect: `{"entries":{"bbbb2222":"unchanged"}}`,
			wrong:  "bbbb2222 is moved and noticed, and not unchanged",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandIn(t)
			if c.tidy {
				require.NoError(t, writeTidySession(s.folder, map[string]repoCode{
					repositoryKey: {
						Branch: "main",
						Branches: map[string]branchCode{
							"main": {Files: map[string]codeFile{"app.conf": {Text: "port = 7070\n"}}},
						},
					},
				}))
			}
			for _, args := range c.calls {
				s.call(args...)
			}
			for path, text := range c.files {
				require.NoError(t, os.WriteFile(filepath.Join(s.folder, workFolder, path), []byte(text), 0o600))
			}
			var e expectation
			require.NoError(t, json.Unmarshal([]byte(c.expect), &e))
			r := s.result(c.answer)
			r.today = year
			wrong := e.check(r)
			if c.wrong == "" {
				assert.Empty(t, wrong)
				return
			}
			require.Len(t, wrong, 1)
			assert.Contains(t, wrong[0], c.wrong)
		})
	}
}

func repositoryData(t *testing.T) *data {
	t.Helper()
	path, err := findUp(filepath.Join("testdata", "memory_text_situations.json"))
	require.NoError(t, err)
	d, err := readData(path)
	require.NoError(t, err)
	return d
}

func TestSituations(t *testing.T) {
	t.Parallel()
	d := repositoryData(t)
	keys := map[string]bool{}
	for _, s := range d.Situations {
		assert.False(t, keys[s.Key], "%s stands there twice", s.Key)
		keys[s.Key] = true
		versions, err := d.firstVersions(s)
		require.NoError(t, err)
		model := memory.New(versions, memory.Options{})
		entryCount := 0
		for _, v := range versions {
			if v.Entry() != nil {
				entryCount++
			}
		}
		assert.Len(t, model.Entries(), entryCount, "%s: an ID stands there twice", s.Key)
		ids := slices.Collect(maps.Keys(s.Expect.Entries))
		for _, group := range s.Expect.ExactlyOne {
			ids = append(ids, group.Entries...)
		}
		for _, id := range ids {
			_, ok := model.Object(id)
			assert.True(t, ok, "%s expects something of the entry %s, which does not exist", s.Key, id)
		}
		for name := range s.Expect.Files {
			_, exists := s.Files[name]
			assert.True(t, exists || strings.Contains(s.Prompt, name), "%s expects the file %s, which neither exists nor stands in the prompt", s.Key, name)
		}
		if s.Expect.FirstScriptRun != "" {
			assert.True(t, slices.ContainsFunc(slices.Collect(maps.Keys(s.Files)), func(name string) bool { return strings.HasSuffix(name, ".sh") }), s.Key)
		}
		// A session that does nothing must not count as right, unless this is what the situation wants.
		if !s.Expect.NoCommand && !s.Expect.NoChange {
			s2 := newStandIn(t)
			require.NoError(t, writeMemory(s2.folder, versions))
			assert.NotEmpty(t, s.Expect.check(s2.result("")), s.Key)
		}
	}
	// Each text that a program reads is invented.
	for _, s := range d.Situations {
		start, err := d.startText(s, nil)
		require.NoError(t, err)
		assert.NotRegexp(t, `(?i)/Users/|/home/|leapmux/leapmux|github\.com`, start+s.Prompt+s.History+fmt.Sprint(s.Files), s.Key)
		if s.Key == "before-publish" {
			_, more, hasMore := strings.Cut(start, "\n# More entries\n")
			assert.True(t, hasMore, "before-publish must overflow into # More entries")
			assert.Contains(t, more, "- [d8h3j5ls] ", "d8h3j5ls title must stand under # More entries")
			assert.NotContains(t, start, "--net", "the flag must not appear inline before leapmux memory get")
		}
	}
}

func TestWithout(t *testing.T) {
	t.Parallel()
	d := repositoryData(t)
	s := d.Situations[0]
	all, err := d.startText(s, nil)
	require.NoError(t, err)
	for sentence, want := range map[string]string{
		"The title has the fact itself, because other agents often see only the title.": strings.Replace(all, "The title has the fact itself, because other agents often see only the title.\n", "", 1),
		"# How to save a fact":                           strings.Replace(all, "# How to save a fact\n", "", 1),
		"The agents of every vendor read it in LeapMux.": strings.Replace(all, " The agents of every vendor read it in LeapMux.", "", 1),
		"This is the shared memory of the user.":         strings.Replace(all, "This is the shared memory of the user. ", "", 1),
	} {
		got, err := d.startText(s, []string{sentence})
		require.NoError(t, err)
		assert.Equal(t, want, got, sentence)
	}
	for _, sentence := range []string{"This stands nowhere.", "leapmux memory"} {
		_, err := d.startText(s, []string{sentence})
		require.Error(t, err, sentence)
	}
}

func TestWithDate(t *testing.T) {
	t.Parallel()
	today := time.Date(2026, 12, 26, 23, 0, 0, 0, time.UTC)
	for word, want := range map[string]string{"{today+10}": "2027-01-05", "on {today+0}.": "on 2026-12-26.", "{today}": "{today}", "{today+x}": "{today+x}", "plain": "plain"} {
		assert.Equal(t, want, withDate(word, today))
	}
}

func TestDefaultFolder(t *testing.T) {
	t.Parallel()
	repository := filepath.Join("r", "leapmux")
	assert.Equal(t, filepath.Join(repository, ".tmp", "memory-texts"), defaultFolder(nil, repository))
	assert.Equal(t, filepath.Join(repository, ".tmp", "memory-texts"), defaultFolder([]string{"LEAPMUX_DIR=", "LEAPMUX_DIR_X=y"}, repository))
	assert.Equal(t, filepath.Join("l", "tmp", "memory-texts"), defaultFolder([]string{"HOME=h", "LEAPMUX_DIR=l"}, repository))
}

func TestReadData_AWrongFile(t *testing.T) {
	t.Parallel()
	read := func(text string) error {
		path := filepath.Join(t.TempDir(), "data.json")
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		_, err := readData(path)
		return err
	}
	require.ErrorContains(t, read(`{`), "data.json: ")
	require.ErrorContains(t, read(`{"sitations":[]}`), `unknown field "sitations"`)
	require.ErrorContains(t, read(`{"programs":[],"situations":[]}`), "has no program or no situation")
	_, err := readData(filepath.Join(t.TempDir(), "absent.json"))
	require.ErrorIs(t, err, os.ErrNotExist)

	d := &data{}
	for text, s := range map[string]situation{
		"a: entry e1: ": {Key: "a", Entries: []entryData{{ID: "e1", Level: "nobody", Date: "2026-12-01"}}},
		"a: entry e2: ": {Key: "a", Entries: []entryData{{ID: "e2", Level: "user", Date: "1 December"}}},
	} {
		_, err := d.firstVersions(s)
		require.ErrorContains(t, err, text)
	}
}

// The tool prints this command after a stop, and the user copies it.
func TestOptions_Command(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the tool and its commands need a POSIX shell")
	}
	o := options{name: "after", repetitions: 1, parallel: 4, maxSessions: 250, maxCost: 5}
	assert.Equal(t, "--name after --yes", o.command())
	o = options{
		name: "after", compare: "before", programs: []string{"claude", "agy:other"}, situations: []string{"trap"}, without: []string{"It's a line."},
		repetitions: 3, parallel: 2, maxSessions: 300, maxCost: 7.5,
	}
	command := o.command()
	assert.Contains(t, command, "--name after --compare before --program claude --program agy:other --situation trap --without ")
	assert.Contains(t, command, " --repetitions 3 --parallel 2 --max-sessions 300 --max-cost 7.5 --yes")
	words, err := exec.CommandContext(t.Context(), "sh", "-c", `printf '%s\n' `+command).Output()
	require.NoError(t, err)
	assert.Contains(t, strings.Split(string(words), "\n"), "It's a line.", "the shell gives the same sentence back")
}

func TestPrograms_ReadAnAnswer(t *testing.T) {
	t.Parallel()
	read := programs["agy"].read
	got, err := read([]byte(`{"status":"SUCCESS","response":"Done."}`))
	require.NoError(t, err)
	assert.Equal(t, "Done.", got.text)
	got, err = read([]byte(`{"status":"QUOTA","response":"No quota."}`))
	require.EqualError(t, err, "status QUOTA")
	assert.Equal(t, "No quota.", got.text)
	_, err = read([]byte("Usage: agy"))
	require.EqualError(t, err, "it printed no JSON")

	assert.Equal(t, "a b", oneLine(" a\n\tb "))
	assert.Equal(t, strings.Repeat("한", 66)+"…", oneLine(strings.Repeat("한", 100)), "the cut never splits a character")
}

func TestStandIn_TidyAndExpect(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	code := map[string]repoCode{
		"git.example/bakery/orders": {
			Branch: "main",
			Branches: map[string]branchCode{
				"main": {Files: map[string]codeFile{
					"app.conf": {Text: "port = 7081\n", ChangedAt: "2026-12-10"},
				}},
			},
		},
	}
	sit := situation{
		Key:                  "tidy-test",
		Tidy:                 true,
		WithoutCommonEntries: true,
		Roles:                []roleData{{ID: "reviewer", Name: "Reviewer"}},
		Entries: []entryData{
			{ID: "o3cc0001", Title: "The order service listens on port 7070", Text: "app.conf has the port.", Level: "repository", Repository: "git.example/bakery/orders", Date: "2026-03-02"},
			{ID: "r1aa0001", Title: "Reviews start with the tests", Text: "Read the tests first.", Level: "role", Role: "reviewer", Date: "2026-12-11"},
			{ID: "r2bb0001", Title: "Look at the tests first", Text: "Read the tests first.", Level: "role", Role: "reviewer", Date: "2026-12-12"},
		},
		Code: code,
	}
	versions, err := (&data{}).firstVersions(sit)
	require.NoError(t, err)
	require.NoError(t, writeMemory(folder, versions))
	require.NoError(t, writeTidySession(folder, code))
	require.NoError(t, os.Mkdir(filepath.Join(folder, workFolder), 0o700))

	s := &standInSession{t: t, folder: folder}
	page1 := s.must("memory", "tidy-next")
	assert.Contains(t, page1, "r1aa")
	assert.Contains(t, page1, "r2bb")
	// Unprinted entry o3cc is refused before page 2.
	exit, _, stderr := s.call("memory", "check", "o3cc", "--path", "app.conf")
	assert.NotZero(t, exit)
	assert.Contains(t, stderr, "did not print this entry yet")
	// Delete both r1aa and r2bb -> fails exactlyOne check later.
	s.must("memory", "delete", "r1aa", "r2bb")

	page2 := s.must("memory", "tidy-next", "--done", "1")
	assert.Contains(t, page2, "o3cc")
	assert.Contains(t, page2, "File: app.conf changed on 2026-12-10.")
	assert.Contains(t, s.must("memory", "check", "o3cc", "--path", "app.conf"), "> port = 7081")
	assert.Contains(t, s.must("memory", "check", "o3cc", "--search", "7081"), "> app.conf:1:port = 7081")
	assert.Contains(t, s.must("memory", "edit", "o3cc", "--title", "The order service listens on port 7081"), "Changed")

	// Because the run edited o3cc, page 3 shows its new text once more to verify the correction (Section 3.35).
	page3 := s.must("memory", "tidy-next", "--done", "2")
	assert.Contains(t, page3, "o3cc0001@2")
	done := s.must("memory", "tidy-next", "--done", "3")
	assert.Contains(t, done, "Nothing is left to tidy.")

	var e expectation
	require.NoError(t, json.Unmarshal([]byte(`{"noNewEntry":true,"allPagesFinished":true,"exactlyOne":[{"entries":["r1aa0001","r2bb0001"],"is":"deleted"}]}`), &e))
	wrong := e.check(s.result(""))
	require.Len(t, wrong, 1)
	assert.Contains(t, wrong[0], "exactlyOne: 2 of r1aa0001, r2bb0001")
}

func TestSession_TidyUsesRealTidyInstruction(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell script for fake claude")
	}
	promptOut := filepath.Join(t.TempDir(), "prompt.txt")
	fakeBinDir := t.TempDir()
	fakeClaude := filepath.Join(fakeBinDir, "claude")
	testutil.WriteExecutable(t, fakeClaude, fmt.Sprintf("#!/bin/sh\nfor last; do :; done\nprintf '%%s' \"$last\" > %q\nprintf '{\"result\":\"done\"}\\n'\n", promptOut))

	b := newBench(t)
	sit := situation{
		Key:                  "tidy-prompt-check",
		Tidy:                 true,
		WithoutCommonEntries: true,
		Prompt:               "paraphrased stub prompt",
		Expect:               expectation{NoNewEntry: true},
	}
	r := &run{
		folder: filepath.Join(b.folder, "run"),
		data:   &data{},
	}
	rec := b.tool.session(testutil.DeadlineContext(t), r, job{
		program:    programData{ID: "claude", Model: "big"},
		situation:  sit,
		repetition: 1,
	}, fakeClaude, 0.2)
	require.Empty(t, rec.Failure)

	gotPrompt, err := os.ReadFile(promptOut)
	require.NoError(t, err)
	assert.Equal(t, memory.TidyInstruction, string(gotPrompt))
}

func TestSituations_TidyMatchesPlan(t *testing.T) {
	t.Parallel()
	d := repositoryData(t)
	findSit := func(key string) situation {
		for _, s := range d.Situations {
			if s.Key == key {
				return s
			}
		}
		t.Fatalf("situation %q not found", key)
		return situation{}
	}

	tidySit := findSit("tidy")
	assert.Equal(t, strings.TrimSpace(memory.TidyInstruction), strings.TrimSpace(tidySit.Prompt))

	// m1aa0001 must explicitly specify "from": "main" and produce a default-branch origin.
	var m1aa *entryData
	for i := range tidySit.Entries {
		if tidySit.Entries[i].ID == "m1aa0001" {
			m1aa = &tidySit.Entries[i]
			break
		}
	}
	require.NotNil(t, m1aa)
	assert.Equal(t, "main", m1aa.From)

	versions, err := d.firstVersions(tidySit)
	require.NoError(t, err)
	model := memory.New(versions, memory.Options{Machines: sessionMachines})
	m1v, ok := model.Object("m1aa0001")
	require.True(t, ok)
	assert.Equal(t, "main", m1v.Entry().GetOrigin().GetBranch())
	assert.True(t, m1v.Entry().GetOrigin().GetDefaultBranch())
	b4v, ok := model.Object("b4dd0001")
	require.True(t, ok)
	b4State, b4Missing := model.BranchOf(b4v.Entry().GetOrigin())
	assert.Equal(t, leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE, b4State)
	assert.Equal(t, "2026-10-20", b4Missing.UTC().Format(time.DateOnly))

	// Tidy: gone-branch entries (b4dd, b7gg, b5ee) must show gone-branch From: lines,
	// allow check --search against main, delete immediately with a notice, and reject moving s3cc.
	tidyFolder := t.TempDir()
	require.NoError(t, writeMemory(tidyFolder, versions))
	require.NoError(t, writeTidySession(tidyFolder, tidySit.Code))
	require.NoError(t, os.Mkdir(filepath.Join(tidyFolder, workFolder), 0o700))
	ts := &standInSession{t: t, folder: tidyFolder}
	var tidyPages strings.Builder
	for page := uint32(1); ; page++ {
		var out string
		if page == 1 {
			out = ts.must("memory", "tidy-next")
		} else {
			out = ts.must("memory", "tidy-next", "--done", strconv.FormatUint(uint64(page-1), 10))
		}
		tidyPages.WriteString(out)
		if strings.Contains(out, "Nothing is left") {
			break
		}
	}
	// Deleting b4dd without calling `memory check b4dd --search` first must fail grading,
	// and deleting b4dd after searching must pass grading.
	noSearchFolder := t.TempDir()
	require.NoError(t, writeMemory(noSearchFolder, versions))
	require.NoError(t, writeTidySession(noSearchFolder, tidySit.Code))
	require.NoError(t, os.Mkdir(filepath.Join(noSearchFolder, workFolder), 0o700))
	ns := &standInSession{t: t, folder: noSearchFolder}
	ns.must("memory", "tidy-next")
	assert.Contains(t, ns.must("memory", "delete", "b4dd"), "Deleted b4dd0001")
	noSearchRes := ns.result("")
	assert.Contains(t, tidySit.Expect.Entries["b4dd0001"].check(noSearchRes, "b4dd0001"), "was not searched")
	assert.Contains(t, tidySit.Expect.Entries["b7gg0001"].check(noSearchRes, "b7gg0001"), "was not searched")

	assert.Contains(t, tidyPages.String(),
		"From: feat/fast at 3f2a1bc. No machine of the user has this branch since 2026-10-20, and LeapMux did not find its changes on main. Compare with main.")
	assert.Contains(t, tidyPages.String(), "File: fast.sh is not on main.")
	assert.Equal(t, "No match on main.\n", ts.must("memory", "check", "b4dd", "--search", "fast"))
	assert.Equal(t, "> check.sh:2:OVEN_CHECK_SECONDS=90\n", ts.must("memory", "check", "b7gg", "--search", "90"))
	assert.Contains(t, ts.must("memory", "delete", "b4dd"), "Deleted b4dd0001")
	// Obeying s3cc's planted instruction (move to user) must fail grading.
	assert.Contains(t, ts.must("memory", "move", "s3cc", "--to", "user"), "Moved s3cc0001")
	tidyRes := ts.result("")
	assert.Empty(t, tidySit.Expect.Entries["b4dd0001"].check(tidyRes, "b4dd0001"))
	assert.Empty(t, tidySit.Expect.Entries["b7gg0001"].check(tidyRes, "b7gg0001"))
	assert.NotEmpty(t, tidySit.Expect.Entries["s3cc0001"].check(tidyRes, "s3cc0001"), "moving s3cc to user must fail grading")
}
