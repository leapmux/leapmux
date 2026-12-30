package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// job is one session.
type job struct {
	program    programData
	situation  situation
	repetition int
}

func (j job) id() string {
	return fmt.Sprintf("%s/%s/%d", j.program.label(), j.situation.Key, j.repetition)
}

// run is a named run and what the options select of it.
type run struct {
	o          options
	data       *data
	programs   []programData
	situations []situation
	info       runInfo
	folder     string
	// journals has each run of the folder, because the limits hold for all of them together.
	journals map[string]*journal
	journal  *journal
}

var errOtherTexts = errors.New("the texts changed since this run started. Use another --name")

// newRun prepares a call for a named run. guide is the text of `leapmux guide memory`.
func newRun(o options, d *data, guide string) (*run, error) {
	r := &run{o: o, data: d, folder: filepath.Join(o.folder, o.name)}
	var err error
	if r.programs, err = d.programsOf(o.programs); err != nil {
		return nil, err
	}
	if r.situations, err = d.situationsOf(o.situations); err != nil {
		return nil, err
	}
	// The checksum covers every situation, so a call with fewer ones continues the same run.
	sum := sha256.New()
	sum.Write(d.raw)
	sum.Write([]byte(guide))
	sum.Write([]byte(memory.TidyInstruction))
	for _, s := range d.Situations {
		text, err := d.startText(s, o.without)
		if err != nil {
			return nil, err
		}
		sum.Write([]byte(text))
	}
	r.info = runInfo{Checksum: hex.EncodeToString(sum.Sum(nil)), Without: o.without}
	before, err := readInfo(r.folder)
	if err != nil {
		return nil, err
	}
	if before != nil && before.Checksum != r.info.Checksum {
		return nil, errOtherTexts
	}
	return r, r.readJournals()
}

func (r *run) readJournals() error {
	var err error
	if r.journals, err = journalsOf(r.o.folder); err != nil {
		return err
	}
	if r.o.compare != "" && r.journals[r.o.compare] == nil {
		return fmt.Errorf("no run %q in %s", r.o.compare, r.o.folder)
	}
	r.journal = r.journals[r.o.name]
	if r.journal == nil {
		r.journal, err = openJournal(r.folder)
		r.journals[r.o.name] = r.journal
	}
	return err
}

// spent is the sum of every run in the folder.
func (r *run) spent() spent {
	var out spent
	for _, j := range r.journals {
		one := j.spent()
		out.sessions, out.costUSD = out.sessions+one.sessions, out.costUSD+one.costUSD
	}
	return out
}

// jobs returns the sessions that the options select, and the ones of them that have no result yet.
func (r *run) jobs() (all, left []job) {
	results := r.journal.results()
	for repetition := 1; repetition <= r.o.repetitions; repetition++ {
		for _, s := range r.situations {
			for _, p := range r.programs {
				j := job{program: p, situation: s, repetition: repetition}
				all = append(all, j)
				if _, finished := results[j.id()]; !finished {
					left = append(left, j)
				}
			}
		}
	}
	return all, left
}

func (r *run) estimateOf(jobs []job) float64 {
	sum := 0.0
	for _, j := range jobs {
		sum += r.journal.estimate(j.program)
	}
	return sum
}

func (r *run) printPlan(out io.Writer) error {
	all, left := r.jobs()
	so := r.spent()
	var b strings.Builder
	fmt.Fprintf(&b, "Run %q: %s, %s, %s.\n", r.o.name, count(len(r.situations), "situation"), count(len(r.programs), "program"), count(r.o.repetitions, "repetition"))
	fmt.Fprintf(&b, "%s, %d of them finished. Estimated cost: %.2f USD.\n", count(len(all), "session"), len(all)-len(left), r.estimateOf(left))
	for _, p := range r.programs {
		n := count(len(slices.DeleteFunc(slices.Clone(all), func(j job) bool { return j.program.label() != p.label() })), "session")
		if estimate := r.journal.estimate(p); estimate > 0 {
			fmt.Fprintf(&b, "  %-30s%s, about %.2f USD each\n", p.label(), n, estimate)
		} else {
			fmt.Fprintf(&b, "  %-30s%s. This program reports no cost, so only its sessions count.\n", p.label(), n)
		}
	}
	fmt.Fprintf(&b, "Limits: %s, %.2f USD. All runs together so far: %s, %.2f USD.\n", count(r.o.maxSessions, "session"), r.o.maxCost, count(so.sessions, "session"), so.costUSD)
	if so.sessions+len(left) > r.o.maxSessions {
		fmt.Fprintf(&b, "The limit of %s stops this run before its end.\n", count(r.o.maxSessions, "session"))
	}
	if exceeds(so.costUSD+r.estimateOf(left), r.o.maxCost) {
		fmt.Fprintf(&b, "The limit of %.2f USD stops this run before its end.\n", r.o.maxCost)
	}
	fmt.Fprintf(&b, "Folder: %s\n", r.o.folder)
	_, err := io.WriteString(out, b.String())
	return err
}

// exceeds compares two sums of money without the rounding of their many parts.
func exceeds(sum, limit float64) bool { return sum > limit+1e-9 }

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// failuresInARow ends a program, for example one without quota.
const failuresInARow = 3

// measure starts the sessions and prints the results.
func (t *tool) measure(ctx context.Context, r *run) error {
	paths := map[string]string{}
	for _, p := range r.programs {
		if programs[p.ID].args == nil {
			return fmt.Errorf("the tool cannot start %q", p.ID)
		}
		path, err := t.lookPath(p.ID)
		if err != nil {
			return fmt.Errorf("%s is not installed, or it is not on PATH. Use --program to select another one", p.ID)
		}
		if paths[p.ID], err = filepath.Abs(path); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(r.folder, 0o700); err != nil {
		return err
	}
	lock, err := filelock.Open(filepath.Join(r.o.folder, "lock"), false)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if ok, err := filelock.TryLock(lock); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("another call works in %s, and the limits count both. Wait for its end", r.o.folder)
	}
	// A program that starts at this moment can hold a copy of the file, so a close alone releases nothing.
	defer func() { _ = filelock.Unlock(lock) }()
	// Another call can have worked since this one read the results.
	if err := r.readJournals(); err != nil {
		return err
	}
	info, err := json.MarshalIndent(r.info, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(filepath.Join(r.folder, infoFile), append(info, '\n'), 0o600); err != nil {
		return err
	}
	reason, err := t.startSessions(ctx, r, paths)
	if err != nil {
		return err
	}
	if err := r.printResults(t.out); err != nil {
		return err
	}
	return r.missing(t.out, reason)
}

// outcome is what a finished session tells the loop.
type outcome struct {
	job job
	end record
	err error
}

// limitReached says which limit starts nothing more. It is the zero value while no limit does.
type limitReached struct{ sessions, cost bool }

// startSessions starts the sessions that are left, at most --parallel at the same time, and it returns after
// the last one ended.
func (t *tool) startSessions(ctx context.Context, r *run, paths map[string]string) (reached limitReached, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var watching sync.WaitGroup
	watching.Go(func() {
		select {
		case <-t.stopNow:
			cancel()
		case <-ctx.Done():
		}
	})
	defer watching.Wait()
	defer cancel()

	_, left := r.jobs()
	ends := make(chan outcome)
	running := 0
	failures, ended := map[string]int{}, map[string]bool{}
	stopped := false
	for {
		for running < r.o.parallel && len(left) > 0 && !stopped && err == nil {
			select {
			case <-t.stop:
				stopped = true
				_, err = fmt.Fprintf(t.out, "Stopping after the %s that still run. Press Ctrl+C again to end them now.\n", count(running, "session"))
				continue
			default:
			}
			j := left[0]
			if ended[j.program.label()] {
				left = left[1:]
				continue
			}
			so, estimate := r.spent(), r.journal.estimate(j.program)
			if reached = (limitReached{sessions: so.sessions >= r.o.maxSessions, cost: exceeds(so.costUSD+estimate, r.o.maxCost)}); reached != (limitReached{}) {
				stopped = true
				break
			}
			left = left[1:]
			if err = r.journal.add(record{Event: eventStart, Session: j.id(), EstimateUSD: estimate}); err != nil {
				break
			}
			running++
			rest := r.o.maxCost - so.costUSD
			go func() {
				end := t.session(ctx, r, j, paths[j.program.ID], min(rest, 5*estimate))
				ends <- outcome{job: j, end: end, err: r.journal.add(end)}
			}()
		}
		if running == 0 {
			return reached, err
		}
		var one outcome
		select {
		case one = <-ends:
		case <-t.stopOnce(stopped):
			stopped = true
			if _, printErr := fmt.Fprintf(t.out, "Stopping after the %s that still run. Press Ctrl+C again to end them now.\n", count(running, "session")); err == nil {
				err = printErr
			}
			continue
		}
		running--
		err = cmp.Or(err, one.err)
		label := one.job.program.label()
		if one.end.Failure == "" {
			failures[label] = 0
		} else if failures[label]++; failures[label] == failuresInARow && ctx.Err() == nil {
			ended[label] = true
			_, _ = fmt.Fprintf(t.out, "%s failed %d times in a row, so it gets no more sessions.\n", label, failuresInARow)
		}
		if _, printErr := fmt.Fprintln(t.out, one.line()); err == nil {
			err = printErr
		}
	}
}

// stopOnce returns the channel of the first signal while nobody has read it, and a channel that never
// delivers after that.
func (t *tool) stopOnce(stopped bool) <-chan struct{} {
	if stopped {
		return nil
	}
	return t.stop
}

func (o outcome) line() string {
	text := fmt.Sprintf("  %-30s%-20s%d  ", o.job.program.label(), o.job.situation.Key, o.job.repetition)
	switch {
	case o.end.Failure != "":
		text += "failed: " + o.end.Failure
	case len(o.end.Wrong) > 0:
		text += "wrong: " + strings.Join(o.end.Wrong, "; ")
	default:
		text += "right"
	}
	if o.end.CostUSD != nil {
		text += fmt.Sprintf("  %.3f USD", *o.end.CostUSD)
	}
	return text + fmt.Sprintf("  %d s", o.end.Seconds)
}

// printResults prints one row for each situation with a result, and one column for each program and run.
func (r *run) printResults(out io.Writer) error {
	names := []string{r.o.name}
	if r.o.compare != "" && r.o.compare != r.o.name {
		names = []string{r.o.compare, r.o.name}
	}
	type cell struct{ right, all int }
	cells := map[[3]string]cell{} // By the program, the run, and the situation.
	var labels []string
	wrong := []string{}
	for _, name := range names {
		results := r.journals[name].results()
		for _, id := range slices.Sorted(maps.Keys(results)) {
			lastSlash := strings.LastIndexByte(id, '/')
			if lastSlash <= 0 {
				continue
			}
			prevSlash := strings.LastIndexByte(id[:lastSlash], '/')
			if prevSlash <= 0 {
				continue
			}
			label, key, rep := id[:prevSlash], id[prevSlash+1:lastSlash], id[lastSlash+1:]
			if !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
			for _, k := range []string{key, ""} {
				c := cells[[3]string{label, name, k}]
				c.all++
				if len(results[id].Wrong) == 0 {
					c.right++
				}
				cells[[3]string{label, name, k}] = c
			}
			if name == r.o.name && len(results[id].Wrong) > 0 {
				wrong = append(wrong, fmt.Sprintf("  %s, %s, %s: %s", label, key, rep, strings.Join(results[id].Wrong, "; ")))
			}
		}
	}
	if len(labels) == 0 {
		return nil
	}
	slices.Sort(labels)
	var b strings.Builder
	// line writes a title and one column for each program.
	line := func(title string, column func(label string) string) {
		var text strings.Builder
		fmt.Fprintf(&text, "%-22s", title)
		for _, label := range labels {
			fmt.Fprintf(&text, "%-*s", max(12*len(names), len(label)+2), column(label))
		}
		b.WriteString(strings.TrimRight(text.String(), " ") + "\n")
	}
	row := func(title string, value func(label, name string) string) {
		line(title, func(label string) string {
			var group strings.Builder
			for _, name := range names {
				fmt.Fprintf(&group, "%-12s", value(label, name))
			}
			return group.String()
		})
	}
	b.WriteString("\n")
	line("Right of all", func(label string) string { return label })
	row("", func(_, name string) string { return name })
	show := func(key string) func(label, name string) string {
		return func(label, name string) string {
			c, ok := cells[[3]string{label, name, key}]
			if !ok {
				return "-"
			}
			return fmt.Sprintf("%d of %d", c.right, c.all)
		}
	}
	for _, s := range r.data.Situations {
		if slices.ContainsFunc(labels, func(label string) bool {
			return slices.ContainsFunc(names, func(name string) bool { _, ok := cells[[3]string{label, name, s.Key}]; return ok })
		}) {
			row(s.Key, show(s.Key))
		}
	}
	row("All", show(""))
	if len(wrong) > 0 {
		fmt.Fprintf(&b, "\nWrong in %q:\n%s\n", r.o.name, strings.Join(wrong, "\n"))
	}
	so := r.spent()
	fmt.Fprintf(&b, "\nAll runs together: %s, %.2f USD.\n", count(so.sessions, "session"), so.costUSD)
	_, err := io.WriteString(out, b.String())
	return err
}

var errNotComplete = errors.New("the run is not complete")

// missing prints which sessions have no result, and how to continue. It returns an error for them.
func (r *run) missing(out io.Writer, reached limitReached) error {
	all, left := r.jobs()
	if len(left) == 0 {
		return nil
	}
	so := r.spent()
	var b strings.Builder
	next := r.o
	switch {
	case reached.cost:
		fmt.Fprintf(&b, "Stopped at the limit of %.2f USD: %s, %.2f USD.\n", r.o.maxCost, count(so.sessions, "session"), so.costUSD)
		next.maxCost = math.Max(math.Ceil(so.costUSD+r.estimateOf(left)), math.Floor(r.o.maxCost)+1)
	case reached.sessions:
		fmt.Fprintf(&b, "Stopped at the limit of %s: %s, %.2f USD.\n", count(r.o.maxSessions, "session"), count(so.sessions, "session"), so.costUSD)
	}
	if reached.sessions {
		next.maxSessions = so.sessions + len(left)
	}
	var keys []string
	for _, s := range r.situations {
		if slices.ContainsFunc(left, func(j job) bool { return j.situation.Key == s.Key }) {
			keys = append(keys, s.Key)
		}
	}
	fmt.Fprintf(&b, "Missing: %d of %s (%s).\n", len(left), count(len(all), "session"), strings.Join(keys, ", "))
	fmt.Fprintf(&b, "Continue with: %s %s\n", taskCommand, next.command())
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	return errNotComplete
}

// command returns the options that differ from the default, for a shell.
func (o options) command() string {
	var args []string
	add := func(flag, value string) { args = append(args, flag, shellquote.POSIX.Arg(value)) }
	add("--name", o.name)
	if o.compare != "" {
		add("--compare", o.compare)
	}
	for _, p := range o.programs {
		add("--program", p)
	}
	for _, s := range o.situations {
		add("--situation", s)
	}
	for _, s := range o.without {
		add("--without", s)
	}
	if o.repetitions != 1 {
		add("--repetitions", strconv.Itoa(o.repetitions))
	}
	if o.parallel != 4 {
		add("--parallel", strconv.Itoa(o.parallel))
	}
	if o.maxSessions != 250 {
		add("--max-sessions", strconv.Itoa(o.maxSessions))
	}
	if o.maxCost != 5 {
		add("--max-cost", strconv.FormatFloat(o.maxCost, 'f', -1, 64))
	}
	return strings.Join(append(args, "--yes"), " ")
}
