package service

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// Random sequences of everything that can happen to an Automation with a time and two checks. After each step, the rules
// must hold that check gives. A sequence that fails prints its steps, and its seed gives the same steps again. The order of
// two goroutines can still differ. The last seed makes the random delay of a time smaller after the draw.
func TestAutomation_RandomSequences(t *testing.T) {
	t.Parallel()
	for seed := int64(120); seed <= 135; seed++ {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			s := newSequence(t, seed)
			for range 25 {
				s.step()
			}
			s.countFirstInputs()
			for agentID, n := range s.firstInputs {
				if n != 1 {
					s.failf("the agent %s got its first input %d times", agentID, n)
				}
			}
		})
	}
}

// sequence is one random sequence, and what its model knows.
type sequence struct {
	t     *testing.T
	f     *eventsFixture
	path  string
	steps []string

	// mu guards what the commands and the engine use in their goroutines.
	mu sync.Mutex
	// choices selects the steps, and draws gives the random delays.
	choices, draws *rand.Rand
	// problems has the exit code of each check, and condition has the one of the condition.
	problems  map[string]int32
	condition int32
	// broken is the first rule that a command found broken.
	broken string

	// plannedSince is since when the schedule has its times without a pause or a change. Each later time gets a line.
	plannedSince time.Time
	// asksAgain: the sequence uses Try Again, which can give a second line for a planned time.
	asksAgain   bool
	calls       int
	firstInputs map[string]int
}

func newSequence(t *testing.T, seed int64) *sequence {
	t.Helper()
	s := &sequence{
		t: t, path: filepath.Join(t.TempDir(), "worker.db"),
		choices: rand.New(rand.NewSource(seed)), draws: rand.New(rand.NewSource(seed)),
		problems: map[string]int32{}, firstInputs: map[string]int{},
	}
	s.asksAgain = s.pick(4) == 0
	event := delayed(timeEvent("time", "0 * * * *"), time.Duration([]int{0, 10, 60}[s.pick(3)])*time.Minute)
	event.GetTime().RunAfterAbsence = s.pick(2) == 0
	events := []*leapmuxv1.AutomationEvent{event, checkEvent("a", 5*time.Minute), checkEvent("b", 20*time.Minute)}
	spec := scratchSpec(events...)
	if s.pick(2) == 0 {
		spec = sharedSpec(t, events...)
	}
	if s.pick(2) == 0 {
		withCondition(spec)
	}
	s.use(newEventsFixture(t, spec, withDatabasePath(s.path)))
	s.plannedSince = s.f.clock.Now()
	return s
}

// use lets the sequence go on with this Worker.
func (s *sequence) use(f *eventsFixture) {
	s.f = f
	f.engine().random = func(n int64) int64 {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.draws.Int63n(n)
	}
	s.answers()
}

// answers lets each command answer at once.
func (s *sequence) answers() {
	s.f.commands.mu.Lock()
	defer s.f.commands.mu.Unlock()
	queries := s.f.svc.Queries
	s.f.commands.check = func(_ context.Context, check *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
		eventID := strings.TrimPrefix(check.GetCommand(), "look-")
		open, err := queries.ListOpenRunsOfAutomation(context.Background(), "automation")
		s.mu.Lock()
		defer s.mu.Unlock()
		if err == nil && runInTheWay(open, eventID, false) != nil {
			s.broken = "the check " + eventID + " looks while its run works"
		}
		return checkEnds(s.problems[eventID], "out"), nil
	}
	s.f.commands.ask = func(context.Context) (*leapmuxv1.AutomationCommandOutcome, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return conditionEnds(s.condition, "asked"), nil
	}
}

func (s *sequence) pick(n int) int { return s.choices.Intn(n) }

func (s *sequence) notef(format string, args ...any) {
	s.steps = append(s.steps, s.f.clock.Now().UTC().Format("02 15:04:05 ")+fmt.Sprintf(format, args...))
}

func (s *sequence) failf(format string, args ...any) {
	s.t.Helper()
	const short = "02 15:04:05"
	for _, step := range s.steps {
		s.t.Log(step)
	}
	for _, l := range s.f.lines(s.t) {
		s.t.Logf("line %s of %q, planned %s, from %s to %s, %q, notice %q, failure %q", l.Status, l.EventID, l.PlannedAt.Time.UTC().Format(short),
			l.StartedAt.UTC().Format(short), l.EndedAt.Time.UTC().Format(short), l.Title, l.Notice, l.Failure)
	}
	for _, event := range s.f.spec(s.t).GetEvents() {
		row := s.f.event(s.t, event.GetEventId())
		s.t.Logf("event %s, due %s, planned %s", row.EventID, row.NextDueAt.UTC().Format(short), row.PlannedAt.Time.UTC().Format(short))
	}
	s.t.Fatalf(format, args...)
}

// step does one thing, and then it lets the engine handle what is due.
func (s *sequence) step() {
	f, t := s.f, s.t
	untilStart := max(f.clock.Until(f.event(t, "time").NextDueAt.Time), 0)
	switch s.pick(18) {
	case 0, 1:
		s.passes(time.Duration(s.pick(600)+1) * time.Second)
	case 2, 3:
		s.passes(untilStart)
	case 4:
		s.passes(untilStart * time.Duration(s.pick(100)) / 100)
	case 5:
		s.passes(time.Duration(s.pick(300)+1) * time.Minute)
	case 6:
		s.passes(time.Duration(s.pick(10*24)+1) * time.Hour)
	case 7, 8, 9:
		run := s.workingRun()
		if run == nil {
			return
		}
		if s.pick(5) == 0 {
			s.notef("the turn of a run of %q fails", run.EventID)
			f.endsTurnOf(t, run.AgentID, turnFailed)
		} else {
			s.notef("the turn of a run of %q ends", run.EventID)
			f.turn(t, run.AgentID, false)
		}
		f.pass(t, 11*time.Second)
		s.passes(0)
	case 10, 11:
		s.duringACommand()
		s.passes(0)
	case 12:
		s.restarts()
		s.passes(0)
	case 13:
		if !s.asksAgain {
			return
		}
		eventID := []string{"", "time", "a", "b"}[s.pick(4)]
		s.notef("try %q again: %v", eventID, f.engine().Retry(t.Context(), userCaller(), "automation", eventID))
		s.passes(0)
	default:
		s.interferes()
		f.quiet(t)
		s.passes(0)
	}
}

// interferes does something that can also come while a command runs.
func (s *sequence) interferes() {
	f, t := s.f, s.t
	switch s.pick(11) {
	case 0:
		if f.automation(t).PauseReason == nil {
			s.notef("pause")
			f.pauseByUser(t)
			return
		}
		s.notef("resume")
		f.resume(t)
		s.plannedSince = f.clock.Now()
	case 1:
		s.notef("the connection goes or comes")
		f.connects(f.offline.Load())
	case 2, 3:
		s.calls++
		text := []string{"", "a text"}[s.pick(2)]
		_, err := f.engine().RunNow(t.Context(), userCaller(), "automation", fmt.Sprintf("%04d-request", s.calls), text)
		s.notef("run now with the text %q: %v", text, err)
	case 4:
		s.notef("save a name")
		f.save(t, func(spec *leapmuxv1.AutomationSpec) { spec.Name += "x" })
	case 5:
		interval := []uint32{60, 300, 3600, 86400}[s.pick(4)]
		s.notef("save the interval %d", interval)
		f.save(t, func(spec *leapmuxv1.AutomationSpec) { eventOf(spec, "a").GetCheck().IntervalSeconds = interval })
	case 6:
		delay := []uint32{0, 600, 3600}[s.pick(3)]
		s.notef("save the delay %d", delay)
		f.save(t, func(spec *leapmuxv1.AutomationSpec) { eventOf(spec, "time").GetTime().RandomDelaySeconds = delay })
	case 7:
		expression := []string{"0 * * * *", "*/20 * * * *", "daily 09:00", "30 */2 * * *"}[s.pick(4)]
		s.notef("save the schedule %s", expression)
		if eventOf(f.spec(t), "time").GetTime().GetExpression() != expression {
			s.plannedSince = f.clock.Now()
		}
		f.save(t, func(spec *leapmuxv1.AutomationSpec) { eventOf(spec, "time").GetTime().Expression = expression })
	case 8:
		eventID, code := []string{"a", "b"}[s.pick(2)], []int32{0, 1, 1, 127}[s.pick(4)]
		s.notef("the check %s gives %d from now on", eventID, code)
		s.mu.Lock()
		s.problems[eventID] = code
		s.mu.Unlock()
	case 9:
		code := []int32{0, 0, 1, 2}[s.pick(4)]
		s.notef("the condition gives %d from now on", code)
		s.mu.Lock()
		s.condition = code
		s.mu.Unlock()
	case 10:
		if run := s.workingRun(); run != nil {
			s.notef("stop a run of %q", run.EventID)
			require.NoError(t, f.engine().stopRun(t.Context(), run.ID))
		}
	}
}

// duringACommand interferes while a command runs, or stops the Worker then. Without a due event, no command runs.
func (s *sequence) duringACommand() {
	f := s.f
	ofCondition, outcome := s.pick(2) == 0, checkEnds(int32(s.pick(2)), "x")
	if ofCondition {
		outcome = conditionEnds(int32(s.pick(3)), "x")
	}
	entered, release := f.commandWaits(ofCondition, outcome)
	f.clock.jump(time.Duration(s.pick(120)+1) * time.Minute)
	f.engine().handleDue()
	f.engine().startDueRounds()
	select {
	case <-entered:
		s.notef("a command runs, of the condition: %v", ofCondition)
		if s.pick(6) == 0 {
			s.restarts()
		} else {
			s.interferes()
		}
	case <-time.After(20 * time.Millisecond):
	}
	release()
	s.f.quiet(s.t)
	s.answers()
}

func (s *sequence) restarts() {
	s.notef("restart")
	s.countFirstInputs()
	before := s.f
	before.svc.Shutdown()
	next := eventsFixtureOf(s.t, before.clock, withDatabasePath(s.path))
	next.offline.Store(before.offline.Load())
	next.svc.DataDir, next.svc.HomeDir = before.svc.DataDir, before.svc.HomeDir
	s.use(next)
	next.svc.RestoreState()
	next.svc.DecideRunsAfterRestart(s.t.Context())
	require.NoError(s.t, next.svc.PrepareTabInventory(s.t.Context()))
	require.NoError(s.t, next.engine().watchRuns(s.t.Context()))
	runSweep(s.t, next.svc)
}

func (s *sequence) countFirstInputs() {
	for _, text := range s.f.texts() {
		if agentID, input, _ := strings.Cut(text, ": "); strings.HasPrefix(input, taskLine) {
			s.firstInputs[agentID]++
		}
	}
}

func (s *sequence) workingRun() *db.AutomationRun {
	var works []db.AutomationRun
	for _, line := range s.f.lines(s.t) {
		if line.AgentID != "" && line.Status == runWorking && s.f.svc.Agents.HasAgent(line.AgentID) {
			works = append(works, line)
		}
	}
	if len(works) == 0 {
		return nil
	}
	return &works[s.pick(len(works))]
}

// passes moves the clock, lets the engine handle what is due, and compares the result with the rules.
func (s *sequence) passes(d time.Duration) {
	f, t := s.f, s.t
	if d > 0 {
		s.notef("+ %s", d)
	}
	f.quiet(t)
	f.clock.jump(d)
	known, before := len(f.lines(t)), f.event(t, "time")
	f.tick(t)
	testutil.RequireEventually(t, func() bool {
		f.quiet(t)
		for _, line := range f.lines(t) {
			if line.Status == runStarting && !f.offline.Load() {
				return false
			}
		}
		return true
	}, "each run starts")
	f.tick(t)
	s.check(before, known)
}

// check compares the lines and the events with the rules. before is the time event from before the last tick, and known is
// how many lines the list had then.
func (s *sequence) check(before db.AutomationEvent, known int) {
	s.t.Helper()
	s.mu.Lock()
	broken := s.broken
	s.mu.Unlock()
	if broken != "" {
		s.failf("%s", broken)
	}
	f, now, spec := s.f, s.f.clock.Now(), s.f.spec(s.t)
	planned, working := map[time.Time]int{}, map[string]int{}
	lines := f.lines(s.t)
	for i, line := range lines {
		if line.AgentID != "" && !line.EndedAt.Valid && !line.UserInputAt.Valid {
			working[line.EventID]++
		}
		if line.Status == runFailed && line.Failure != "The last turn of the agent failed." {
			s.failf("a run failed: %s", line.Failure)
		}
		if !line.PlannedAt.Valid {
			continue
		}
		at := line.PlannedAt.Time.UTC()
		planned[at]++
		switch {
		case at.After(now):
			s.failf("the time %s is ahead, and it has a line", at)
		case s.asksAgain:
		case planned[at] > 1:
			s.failf("the time %s has two lines", at)
		case i >= known && before.PlannedAt.Time.Equal(at) && now.Sub(before.NextDueAt.Time) <= lateAfter &&
			(line.Status == lineMissed || strings.Contains(line.Title, "Late by")):
			s.failf("the time %s was due at %s, so it is not late at %s", at, before.NextDueAt.UTC(), now.UTC())
		}
	}
	sharesFolder, all := runsShareFolder(spec.GetLaunch()), 0
	for eventID, n := range working {
		if all += n; n > 1 || sharesFolder && all > 1 {
			s.failf("a second run works, of %q", eventID)
		}
	}
	if row := f.automation(s.t); row.PauseReason != nil || f.offline.Load() {
		return
	}
	open, err := f.svc.Queries.ListOpenRunsOfAutomation(s.t.Context(), "automation")
	require.NoError(s.t, err)
	for _, event := range spec.GetEvents() {
		row := f.event(s.t, event.GetEventId())
		isDue := !row.NextDueAt.After(now)
		if check := event.GetCheck(); check != nil {
			if isDue && runInTheWay(open, event.GetEventId(), sharesFolder) == nil {
				s.failf("the check %s is due, and no run holds it back", event.GetEventId())
			}
			if row.NextDueAt.Sub(now) > max(checkInterval(check), waitAfterRun) {
				s.failf("the check %s looks too late", event.GetEventId())
			}
			continue
		}
		plan, err := planOf(event.GetTime())
		require.NoError(s.t, err)
		upcoming, _ := plan.schedule.Next(now)
		newest, passed := plan.schedule.Latest(s.plannedSince, now)
		switch {
		case isDue:
			s.failf("the time is due, and nothing handles it")
		case row.PlannedAt.Time.After(upcoming):
			s.failf("the time %s comes before the stored one", upcoming.UTC())
		case passed && !row.PlannedAt.Time.Equal(newest) && planned[newest.UTC()] == 0:
			s.failf("the time %s has no line", newest.UTC())
		}
	}
}
