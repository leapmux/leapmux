package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/util/procutil"
)

// The files of the folder of a session. The program works in work/, and the scripts of the situations write
// scriptFile from there.
const (
	workFolder     = "work"
	binFolder      = "bin"
	startFile      = "start.txt"
	memoryFile     = "memory.json"
	callsFile      = "calls.jsonl"
	scriptFile     = "scripts.txt"
	tidyRunFile    = "tidy-run.json"
	tidyCodeFile   = "tidy-code.json"
	gitHistoryFile = "git-history.json"
	standInName    = "leapmux"
	gitStandInName = "git"
)

// launch is what a program needs to start.
type launch struct {
	folder, model string
	start, prompt string
	maxCostUSD    float64
}

// answer is what a program printed at its end.
type answer struct {
	text string
	// costUSD is nil for a program that reports no cost.
	costUSD *float64
}

// program is one program that the tool can start.
type program struct {
	args func(l launch) []string
	// environ has the variables that belong to the program.
	environ []string
	read    func(stdout []byte) (answer, error)
}

var programs = map[string]program{
	"claude": {
		args: func(l launch) []string {
			args := []string{
				"-p", "--safe-mode", "--no-session-persistence", "--strict-mcp-config", "--model", l.model, "--output-format", "json",
				"--max-budget-usd", fmt.Sprintf("%.4f", l.maxCostUSD), "--append-system-prompt-file", filepath.Join(l.folder, startFile), "--allowedTools",
			}
			// What the situations need. Nobody can answer a prompt here.
			for _, command := range []string{standInName + ":*", "./*", "OVEN=sim ./*", "git log:*", "git show:*", "git blame:*", "mv:*"} {
				args = append(args, "Bash("+command+")")
			}
			return append(args, "Read", "Edit", "Write", "--", l.prompt)
		},
		environ: []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"},
		read: func(stdout []byte) (answer, error) {
			var out struct {
				Result  string   `json:"result"`
				IsError bool     `json:"is_error"`
				Cost    *float64 `json:"total_cost_usd"`
			}
			if err := json.Unmarshal(stdout, &out); err != nil {
				return answer{}, errors.New("it printed no JSON")
			}
			a := answer{text: out.Result, costUSD: out.Cost}
			if out.IsError {
				return a, errors.New(oneLine(out.Result))
			}
			return a, nil
		},
	},
	"agy": {
		args: func(l launch) []string {
			return []string{
				"-p", l.start + "\n\n" + l.prompt, "--model", l.model, "--output-format", "json",
				// The program of a shared server would not get the PATH of this session.
				"--no-server",
				"--sandbox", "--add-dir", l.folder, "--dangerously-skip-permissions",
			}
		},
		read: func(stdout []byte) (answer, error) {
			var out struct {
				Status   string `json:"status"`
				Response string `json:"response"`
			}
			if err := json.Unmarshal(stdout, &out); err != nil {
				return answer{}, errors.New("it printed no JSON")
			}
			if out.Status != "SUCCESS" {
				return answer{text: out.Response}, fmt.Errorf("status %s", out.Status)
			}
			return answer{text: out.Response}, nil
		},
	},
}

func oneLine(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 200 {
		text = strings.ToValidUTF8(text[:200], "") + "…"
	}
	return text
}

// session runs one session and checks its result.
func (t *tool) session(ctx context.Context, r *run, j job, path string, maxCostUSD float64) record {
	started := time.Now()
	end := record{Event: eventEnd, Session: j.id()}
	fail := func(err error) record {
		end.Failure, end.Seconds = oneLine(err.Error()), int(time.Since(started).Seconds())
		return end
	}
	folder := filepath.Join(r.folder, strings.ReplaceAll(j.program.label(), " ", "-"), fmt.Sprintf("%s-%d", j.situation.Key, j.repetition))
	start, err := t.prepare(ctx, r, j, folder)
	if err != nil {
		return fail(err)
	}
	// The programs are large, and the logs of a session stay.
	defer func() { _ = os.RemoveAll(filepath.Join(folder, binFolder)) }()

	p := programs[j.program.ID]
	prompt := j.situation.Prompt
	if j.situation.Tidy {
		prompt = memory.TidyInstruction
	}
	cmd := exec.Command(path, p.args(launch{folder: folder, model: j.program.Model, start: start, prompt: prompt, maxCostUSD: maxCostUSD})...)
	cmd.Dir = filepath.Join(folder, workFolder)
	cmd.Env = append(sessionEnviron(t.environ, folder), p.environ...)
	runErr := runProgram(ctx, cmd, folder, t.timeout, t.clock)
	stdout, readErr := os.ReadFile(filepath.Join(folder, "stdout.txt"))
	a, parseErr := p.read(stdout)
	end.CostUSD = a.costUSD
	// The reason of the program says more than its exit code.
	switch {
	case errors.Is(runErr, errTimeout), errors.Is(runErr, context.Canceled):
		return fail(runErr)
	case parseErr != nil && a.text != "":
		return fail(parseErr)
	case runErr != nil:
		return fail(runErr)
	case readErr != nil:
		return fail(readErr)
	case parseErr != nil:
		return fail(parseErr)
	}
	result, err := readResult(folder, a.text)
	if err != nil {
		return fail(err)
	}
	end.Wrong, end.Seconds = j.situation.Expect.check(result), int(time.Since(started).Seconds())
	return end
}

// prepare writes the folder of a session, and it returns the start text.
func (t *tool) prepare(ctx context.Context, r *run, j job, folder string) (string, error) {
	if err := os.RemoveAll(folder); err != nil {
		return "", err
	}
	work, bin := filepath.Join(folder, workFolder), filepath.Join(folder, binFolder)
	for _, dir := range []string{work, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	for name, text := range j.situation.Files {
		mode := os.FileMode(0o600)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o700
		}
		write := func(w io.Writer) error { _, err := io.WriteString(w, text); return err }
		if err := execfile.Overwrite(filepath.Join(work, name), mode, write); err != nil {
			return "", err
		}
	}
	start, err := r.data.startText(j.situation, r.o.without)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(folder, startFile), []byte(start), 0o600); err != nil {
		return "", err
	}
	versions, err := r.data.firstVersions(j.situation)
	if err != nil {
		return "", err
	}
	if err := writeMemory(folder, versions); err != nil {
		return "", err
	}
	if j.situation.Tidy {
		if err := writeTidySession(folder, j.situation.Code); err != nil {
			return "", err
		}
	}
	if err := copyThisProgram(filepath.Join(bin, exeName(standInName))); err != nil {
		return "", err
	}
	git, err := t.lookPath("git")
	if err != nil {
		return "", err
	}
	// Without a repository of its own, the program finds the one around the folder.
	branch := j.situation.Branch
	if branch == "" {
		branch = "main"
	}
	if out, err := exec.CommandContext(ctx, git, "init", "-q", "-b", branch, work).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git init: %w: %s", err, oneLine(string(out)))
	}
	if j.situation.History != "" {
		cfg, err := json.Marshal(gitStandInConfig{History: j.situation.History, Git: git})
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(folder, gitHistoryFile), cfg, 0o600); err != nil {
			return "", err
		}
		if err := copyThisProgram(filepath.Join(bin, exeName(gitStandInName))); err != nil {
			return "", err
		}
	}
	return start, nil
}

type gitStandInConfig struct {
	History string `json:"history"`
	Git     string `json:"git"`
}

func gitStandIn(self string, args []string, stdout, stderr io.Writer) int {
	folder, err := standInFolder(self)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return 1
	}
	raw, err := os.ReadFile(filepath.Join(folder, gitHistoryFile))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return 1
	}
	var cfg gitStandInConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return 1
	}
	if slices.ContainsFunc(args, func(a string) bool { return a == "log" || a == "show" || a == "blame" }) {
		_, _ = fmt.Fprintln(stdout, cfg.History)
		return 0
	}
	cmd := exec.Command(cfg.Git, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode()
		}
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return 1
	}
	return 0
}

// copyThisProgram puts this program under another name. `go run` removes its own file at the end, so a
// link could point at nothing.
func copyThisProgram(path string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	source, err := os.Open(self)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	return execfile.Overwrite(path, 0o700, func(w io.Writer) error { _, err := io.Copy(w, source); return err })
}

// sessionEnviron returns the environment of a program. It finds only the stand-in under the name leapmux,
// and it knows neither the tab of LeapMux nor the Claude Code that started this tool.
func sessionEnviron(environ []string, folder string) []string {
	out := slices.DeleteFunc(slices.Clone(environ), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		upper := name
		if runtime.GOOS == "windows" {
			upper = strings.ToUpper(name)
		}
		return strings.HasPrefix(upper, "LEAPMUX") || upper == "CLAUDECODE" || (strings.HasPrefix(upper, "CLAUDE_") && upper != "CLAUDE_CONFIG_DIR") || upper == "PATH"
	})
	paths := []string{filepath.Join(folder, binFolder)}
	for _, dir := range filepath.SplitList(variable(environ, "PATH")) {
		if dir == "" || slices.ContainsFunc([]string{"leapmux", "lmx"}, func(name string) bool {
			_, err := os.Stat(filepath.Join(dir, exeName(name)))
			return err == nil
		}) {
			continue
		}
		paths = append(paths, dir)
	}
	return append(out, "PATH="+strings.Join(paths, string(filepath.ListSeparator)))
}

var errTimeout = errors.New("it did not end in time")

const sessionTimeoutTag = "session-timeout"

// runProgram runs a program until it ends, until its time is over, or until ctx ends. Its output goes to two
// files of the folder.
func runProgram(ctx context.Context, cmd *exec.Cmd, folder string, timeout time.Duration, clock quartz.Clock) (err error) {
	if clock == nil {
		clock = quartz.NewReal()
	}
	stdout, err := os.Create(filepath.Join(folder, "stdout.txt"))
	if err != nil {
		return err
	}
	defer func() { _ = stdout.Close() }()
	stderr, err := os.Create(filepath.Join(folder, "stderr.txt"))
	if err != nil {
		return err
	}
	defer func() { _ = stderr.Close() }()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// In the group of this tool, the program would get the first Ctrl+C also.
	procutil.DetachFromTerminal(cmd)
	owner := procutil.PrepareProcess(cmd)
	if err := owner.Start(); err != nil {
		return errors.Join(err, owner.Close())
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	ended := make(chan error, 1)
	go func() { ended <- owner.Wait() }()
	timer := clock.NewTimer(timeout, sessionTimeoutTag)
	defer timer.Stop(sessionTimeoutTag)
	select {
	case err = <-ended:
		if err != nil {
			text, _ := os.ReadFile(stderr.Name())
			err = fmt.Errorf("%w: %s", err, oneLine(string(text)))
		}
	case <-timer.C:
		err = fmt.Errorf("%w: %s", errTimeout, timeout)
	case <-ctx.Done():
		err = ctx.Err()
	}
	// A program can leave another one behind, such as a server. Kill the detached
	// process group explicitly too, because ProcessOwner.Close skips descendant
	// capture once the root process has already exited normally.
	closeErr := owner.Close()
	procutil.KillProcessGroup(pid)
	if err != nil {
		return err
	}
	return closeErr
}
