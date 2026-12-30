// Command leapmux-memory-texts measures the texts of the shared memory with real agent programs.
//
// It gives each invented situation of testdata/memory_text_situations.json to a program, together with the
// start text of the shared memory and a stand-in for `leapmux`. It then checks what the program did, and it
// prints how many results are right. It costs money and quota, so no other task and no CI job runs it.
//
// The stand-in is this program itself, under the name `leapmux` (see standin.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/coder/quartz"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/util/procutil"
)

func main() {
	switch progName(os.Args[0]) {
	case standInName:
		os.Exit(standIn(os.Args[0], os.Args[1:], os.Stdout, os.Stderr))
	case gitStandInName:
		os.Exit(gitStandIn(os.Args[0], os.Args[1:], os.Stdout, os.Stderr))
	}
	// The first signal lets the sessions that run come to their end, and the second one ends them.
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, procutil.ShutdownSignals()...)
	stop, stopNow := make(chan struct{}), make(chan struct{})
	go func() {
		<-signals
		close(stop)
		<-signals
		close(stopNow)
	}()
	t := &tool{out: os.Stdout, stop: stop, stopNow: stopNow, lookPath: exec.LookPath, environ: os.Environ(), goos: runtime.GOOS, timeout: 5 * time.Minute, clock: quartz.NewReal()}
	if err := t.main(context.Background(), os.Args[1:]); err != nil {
		if !errors.Is(err, pflag.ErrHelp) {
			_, _ = fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	}
}

// tool holds what a test replaces.
type tool struct {
	out io.Writer
	// stop starts no more sessions. stopNow ends the ones that run.
	stop, stopNow <-chan struct{}
	lookPath      func(program string) (string, error)
	environ       []string
	goos          string
	// timeout ends a program that waits for something, such as a sign-in.
	timeout time.Duration
	// clock drives timeout; nil falls back to quartz.NewReal().
	clock quartz.Clock
}

// options are the flags of one call.
type options struct {
	yes           bool
	maxSessions   int
	maxCost       float64
	name, compare string
	programs      []string
	situations    []string
	repetitions   int
	parallel      int
	without       []string
	// folder and data are absent from the help. A test sets them.
	folder, data string
}

const taskCommand = "task measure-memory-texts --"

func readOptions(args []string, out io.Writer) (options, error) {
	var o options
	flags := pflag.NewFlagSet("measure-memory-texts", pflag.ContinueOnError)
	flags.SetOutput(out)
	flags.SortFlags = false
	flags.BoolVar(&o.yes, "yes", false, "start the sessions; without it, the tool only shows the plan")
	flags.IntVar(&o.maxSessions, "max-sessions", 250, "the highest number of sessions, over all runs in the folder")
	flags.Float64Var(&o.maxCost, "max-cost", 5, "the highest cost in USD, over all runs in the folder")
	flags.StringVar(&o.name, "name", "run", "the name of the run; the same name continues it")
	flags.StringVar(&o.compare, "compare", "", "show the results of this run beside the ones of --name")
	flags.StringArrayVar(&o.programs, "program", nil, "use only this program, as <program>[:<model>]; repeat it for several")
	flags.StringArrayVar(&o.situations, "situation", nil, "use only this situation; repeat it for several")
	flags.IntVar(&o.repetitions, "repetitions", 1, "the sessions for each situation and program")
	flags.IntVar(&o.parallel, "parallel", 4, "the sessions at the same time")
	flags.StringArrayVar(&o.without, "without", nil, "leave this sentence out of the start text; repeat it for several")
	flags.StringVar(&o.folder, "folder", "", "the folder of the runs")
	flags.StringVar(&o.data, "data", "", "the file with the situations")
	for _, hidden := range []string{"folder", "data"} {
		if err := flags.MarkHidden(hidden); err != nil {
			return o, err
		}
	}
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	switch {
	case flags.NArg() > 0:
		return o, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case o.maxSessions < 1:
		return o, errors.New("--max-sessions must be 1 or more")
	case !(o.maxCost > 0): // Also NaN.
		return o, errors.New("--max-cost must be more than 0")
	case o.repetitions < 1:
		return o, errors.New("--repetitions must be 1 or more")
	case o.parallel < 1:
		return o, errors.New("--parallel must be 1 or more")
	}
	for flag, name := range map[string]string{"--name": o.name, "--compare": o.compare} {
		if name == "" && flag == "--compare" {
			continue
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			return o, fmt.Errorf("%s needs a name without a slash", flag)
		}
	}
	return o, nil
}

// main runs one call of the tool.
func (t *tool) main(ctx context.Context, args []string) error {
	if t.goos == "windows" {
		return errors.New("the scripts of the situations need sh, so this tool runs on macOS and Linux only")
	}
	o, err := readOptions(args, t.out)
	if err != nil {
		return err
	}
	if o.data == "" {
		if o.data, err = findUp(filepath.Join("testdata", "memory_text_situations.json")); err != nil {
			return err
		}
	}
	data, err := readData(o.data)
	if err != nil {
		return err
	}
	if o.folder == "" {
		o.folder = defaultFolder(t.environ, filepath.Dir(filepath.Dir(o.data)))
	}
	if o.folder, err = filepath.Abs(o.folder); err != nil {
		return err
	}
	guide, err := guideText()
	if err != nil {
		return err
	}
	r, err := newRun(o, data, guide)
	if err != nil {
		return err
	}
	if err := r.printPlan(t.out); err != nil {
		return err
	}
	if !o.yes {
		_, err := fmt.Fprintln(t.out, "Nothing started. Add --yes to start.")
		return err
	}
	return t.measure(ctx, r)
}

// findUp returns the path of a file in this folder or in the nearest folder above it. The task starts the
// tool in backend/, and a developer can start a built one from any folder of the repository.
func findUp(name string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s in this folder or above it", filepath.ToSlash(name))
		}
		dir = parent
	}
}

// defaultFolder is the scratch folder of the project. Git ignores both places.
func defaultFolder(environ []string, repository string) string {
	base := filepath.Join(repository, ".tmp")
	if dir := variable(environ, "LEAPMUX_DIR"); dir != "" {
		base = filepath.Join(dir, "tmp")
	}
	return filepath.Join(base, "memory-texts")
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func progName(arg0 string) string {
	name := filepath.Base(arg0)
	if runtime.GOOS == "windows" {
		name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	}
	return name
}

func envNameEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func variable(environ []string, name string) string {
	for _, v := range environ {
		if k, val, ok := strings.Cut(v, "="); ok && envNameEqual(k, name) {
			return val
		}
	}
	return ""
}
