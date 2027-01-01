package service

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const testHub = "https://hub.example.test"

// scriptedCommands answers each check and each condition as a test says. Without an answer, a check finds no problem and
// a condition is met.
type scriptedCommands struct {
	mu    sync.Mutex
	check func(ctx context.Context, check *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error)
	ask   func(ctx context.Context) (*leapmuxv1.AutomationCommandOutcome, error)
	// ran has each command with its folder.
	ran []string
}

func (c *scriptedCommands) Run(ctx context.Context, check *leapmuxv1.AutomationCheck, dir string) (*leapmuxv1.AutomationCommandOutcome, error) {
	c.mu.Lock()
	c.ran = append(c.ran, "check "+check.GetCommand()+" in "+dir)
	answer := c.check
	c.mu.Unlock()
	if answer == nil {
		return checkEnds(0, ""), nil
	}
	return answer(ctx, check)
}

func (c *scriptedCommands) Ask(ctx context.Context, condition *leapmuxv1.AutomationCondition, dir string) (*leapmuxv1.AutomationCommandOutcome, error) {
	c.mu.Lock()
	c.ran = append(c.ran, "condition "+condition.GetCommand()+" in "+dir)
	answer := c.ask
	c.mu.Unlock()
	if answer == nil {
		return conditionEnds(0, ""), nil
	}
	return answer(ctx)
}

// checkEnds is the outcome of a check with an exit code, as automation.CheckRunner gives it.
func checkEnds(code int32, output string) *leapmuxv1.AutomationCommandOutcome {
	outcome := &leapmuxv1.AutomationCommandOutcome{ExitCode: &code, Output: output}
	switch {
	case code == 0:
		outcome.Answer = answerNoRun
	case code < 126:
		outcome.Answer = answerRun
	default:
		outcome.Failure = fmt.Sprintf("The check ended with the exit code %d.", code)
	}
	return outcome
}

func conditionEnds(code int32, output string) *leapmuxv1.AutomationCommandOutcome {
	outcome := &leapmuxv1.AutomationCommandOutcome{ExitCode: &code, Output: output}
	switch code {
	case 0:
		outcome.Answer = answerRun
	case 1:
		outcome.Answer = answerNoRun
	default:
		outcome.Failure = fmt.Sprintf("The condition ended with the exit code %d.", code)
	}
	return outcome
}

// eventsFixture is a Worker with the Automation "automation" and a connection to its Hub. The Automation belongs to the
// owner of the Worker, and it has no run.
type eventsFixture struct {
	*engineFixture
	commands *scriptedCommands
	offline  atomic.Bool
	// draws has the random numbers that come next. Without one, each time starts at its planned moment.
	draws []int64
}

// start is the first moment of each fixture, a Monday.
var start = time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)

func newEventsFixture(t *testing.T, spec *leapmuxv1.AutomationSpec, opts ...setupOption) *eventsFixture {
	t.Helper()
	clock := newJumpingClock(t)
	clock.jump(clock.Until(start))
	f := eventsFixtureOf(t, clock, opts...)
	f.create(t, "automation", "user-1", testHub, spec)
	require.NoError(t, f.engine().watchRuns(t.Context()))
	return f
}

func eventsFixtureOf(t *testing.T, clock *jumpingClock, opts ...setupOption) *eventsFixture {
	t.Helper()
	worker := newRunWorker(t, append(slices.Clone(opts), withClock(clock))...)
	f := &eventsFixture{engineFixture: engineFixtureOf(t, worker, clock), commands: &scriptedCommands{}}
	f.svc.DirectHubURL = func(context.Context) string { return testHub }
	f.svc.HubConnected = func() bool { return !f.offline.Load() }
	f.engine().commands = f.commands
	f.engine().random = func(n int64) int64 {
		if len(f.draws) == 0 {
			return 0
		}
		next := f.draws[0]
		f.draws = f.draws[1:]
		assert.Less(t, next, n, "the engine asks for a number below %d", n)
		return next
	}
	t.Cleanup(func() { drainAllInFlight(f.svc) })
	return f
}

// create stores an Automation as a save does.
func (f *eventsFixture) create(t *testing.T, automationID, ownerID, hubURL string, spec *leapmuxv1.AutomationSpec) {
	t.Helper()
	encoded, err := proto.Marshal(spec)
	require.NoError(t, err)
	q := f.svc.Queries
	require.NoError(t, q.InsertAutomation(t.Context(), db.InsertAutomationParams{
		ID: automationID, OwnerUserID: ownerID, HubUrl: hubURL, WorkspaceID: "workspace-of-" + automationID, WorkspaceState: workspaceReady,
		Spec: encoded, CreatedAt: sqltime.NewSQLiteTime(f.clock.Now()),
	}))
	require.NoError(t, f.engine().applySpec(t.Context(), q, automationID, nil, spec))
}

// save stores a new version of the Automation.
func (f *eventsFixture) save(t *testing.T, change func(*leapmuxv1.AutomationSpec)) {
	t.Helper()
	before := f.spec(t)
	after := proto.CloneOf(before)
	change(after)
	encoded, err := proto.Marshal(after)
	require.NoError(t, err)
	f.exec(t, `UPDATE automations SET spec = ?, revision = revision + 1 WHERE id = 'automation'`, encoded)
	require.NoError(t, f.engine().applySpec(t.Context(), f.svc.Queries, "automation", before, after))
	f.engine().automationChanged("automation")
}

func (f *eventsFixture) automation(t *testing.T) db.Automation {
	t.Helper()
	row, err := f.svc.Queries.GetAutomation(t.Context(), "automation")
	require.NoError(t, err)
	return row
}

func (f *eventsFixture) spec(t *testing.T) *leapmuxv1.AutomationSpec {
	t.Helper()
	spec, err := decodeAutomationSpec(f.automation(t))
	require.NoError(t, err)
	return spec
}

func (f *eventsFixture) pauseByUser(t *testing.T) {
	t.Helper()
	require.NoError(t, f.engine().pause(t.Context(), "automation", leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER))
}

func (f *eventsFixture) resume(t *testing.T) {
	t.Helper()
	resumed, err := f.engine().resumeAutomation(t.Context(), f.svc.Queries, "automation")
	require.NoError(t, err)
	require.True(t, resumed)
	f.engine().automationChanged("automation")
}

func pausesByUser(t *testing.T, f *eventsFixture) { f.pauseByUser(t) }
func resumes(t *testing.T, f *eventsFixture)      { f.resume(t) }

// connects sets the connection to the Hub, as the Hub client reports it.
func (f *eventsFixture) connects(connected bool) {
	f.offline.Store(!connected)
	f.svc.NoteHubConnection(connected)
}

// tick does what the loop does at a sign, and waits until every round and every opening is over. It returns when the loop
// must look again.
func (f *eventsFixture) tick(t *testing.T) time.Time {
	t.Helper()
	f.quiet(t)
	f.engine().handleDue()
	next := f.engine().startDueRounds()
	f.quiet(t)
	return next
}

// passes moves the clock and then ticks.
func (f *eventsFixture) passes(t *testing.T, d time.Duration) {
	t.Helper()
	f.quiet(t)
	f.clock.jump(d)
	f.tick(t)
}

// at moves the clock to a moment of the first day, such as "09:00:30", and then ticks.
func (f *eventsFixture) at(t *testing.T, clock string) {
	t.Helper()
	f.passes(t, f.clock.Until(moment(t, clock)))
}

// moment is a time of the first day of a fixture, or a day and a time, such as "30 09:00:00".
func moment(t *testing.T, clock string) time.Time {
	t.Helper()
	if !strings.Contains(clock, " ") {
		clock = "28 " + clock
	}
	at, err := time.Parse("2006-01-02 15:04:05", "2026-12-"+clock)
	require.NoError(t, err)
	return at
}

// lines returns the list of the Automation, the oldest line first.
func (f *eventsFixture) lines(t *testing.T) []db.AutomationRun {
	t.Helper()
	rows, err := f.svc.DB.QueryContext(t.Context(), `SELECT id FROM automation_runs ORDER BY sequence`)
	require.NoError(t, err)
	ids := []string{}
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Close())
	require.NoError(t, rows.Err())
	lines := make([]db.AutomationRun, len(ids))
	for i, id := range ids {
		lines[i], err = f.svc.Queries.GetAutomationRun(t.Context(), id)
		require.NoError(t, err)
	}
	return lines
}

func (f *eventsFixture) statuses(t *testing.T) []leapmuxv1.AutomationRunStatus {
	t.Helper()
	statuses := []leapmuxv1.AutomationRunStatus{}
	for _, line := range f.lines(t) {
		statuses = append(statuses, line.Status)
	}
	return statuses
}

// newest returns the newest line of the list.
func (f *eventsFixture) newest(t *testing.T) db.AutomationRun {
	t.Helper()
	lines := f.lines(t)
	require.NotEmpty(t, lines)
	return lines[len(lines)-1]
}

func (f *eventsFixture) event(t *testing.T, eventID string) db.AutomationEvent {
	t.Helper()
	row, err := f.svc.Queries.GetAutomationEvent(t.Context(), db.GetAutomationEventParams{AutomationID: "automation", EventID: eventID})
	require.NoError(t, err)
	return row
}

func (f *eventsFixture) requireDue(t *testing.T, eventID, clock, why string) {
	t.Helper()
	require.Equal(t, moment(t, clock), f.event(t, eventID).NextDueAt.UTC(), why)
}

// works waits until the agent of the newest run took its first input, and returns the run. The start of a run can create a
// worktree, and its Git commands take their time on a slow machine.
func (f *eventsFixture) works(t *testing.T) db.AutomationRun {
	t.Helper()
	testutil.RequireEventuallyWallClock(t, func() bool {
		f.quiet(t)
		run := f.newest(t)
		if run.Status != runWorking {
			return false
		}
		// Wait until startup finishes so its completion note cannot land after a
		// caller ends the turn and reset the settle window.
		startup, _ := f.svc.AgentStartup.readSnapshot(run.AgentID)
		return startup.status != leapmuxv1.AgentStatus_AGENT_STATUS_STARTING
	}, "the newest run works")
	return f.newest(t)
}

// finishes ends the turn of the newest run, and lets the run settle.
func (f *eventsFixture) finishes(t *testing.T) db.AutomationRun {
	t.Helper()
	run := f.works(t)
	f.turn(t, run.AgentID, false)
	// Wait until the engine observes the ended turn and arms the settle window
	// before jumping the fake clock; otherwise a delayed input-queue or startup
	// note can push the settle deadline past the 11-second jump.
	testutil.RequireEventually(t, func() bool {
		f.quiet(t)
		e := f.engine()
		e.mu.Lock()
		defer e.mu.Unlock()
		w := e.watches[run.ID]
		return w != nil && w.state.kind == runIsOver && w.state.status == runFinished
	}, "the engine saw the ended turn of run %s", run.ID)
	f.pass(t, 11*time.Second)
	run = f.newest(t)
	require.Equal(t, runFinished, run.Status)
	return run
}

func (f *eventsFixture) ran() []string {
	f.commands.mu.Lock()
	defer f.commands.mu.Unlock()
	return slices.Clone(f.commands.ran)
}

func (f *eventsFixture) checkGives(code int32, output string) {
	f.commands.mu.Lock()
	defer f.commands.mu.Unlock()
	f.commands.check = func(context.Context, *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
		return checkEnds(code, output), nil
	}
}

func (f *eventsFixture) conditionGives(code int32, output string) {
	f.commands.mu.Lock()
	defer f.commands.mu.Unlock()
	f.commands.ask = func(context.Context) (*leapmuxv1.AutomationCommandOutcome, error) {
		return conditionEnds(code, output), nil
	}
}

// commandWaits lets the next command of a kind wait until release is called. entered gets a value when it runs. The
// command ends without an answer when its context ends, as the real one does.
func (f *eventsFixture) commandWaits(ofCondition bool, answer *leapmuxv1.AutomationCommandOutcome) (entered <-chan struct{}, release func()) {
	runs, released := make(chan struct{}, 10), make(chan struct{})
	wait := func(ctx context.Context) (*leapmuxv1.AutomationCommandOutcome, error) {
		runs <- struct{}{}
		select {
		case <-released:
			return answer, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.commands.mu.Lock()
	defer f.commands.mu.Unlock()
	if ofCondition {
		f.commands.ask = wait
	} else {
		f.commands.check = func(ctx context.Context, _ *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
			return wait(ctx)
		}
	}
	return runs, sync.OnceFunc(func() { close(released) })
}

// scratchSpec is an Automation whose runs start in a scratch folder.
func scratchSpec(events ...*leapmuxv1.AutomationEvent) *leapmuxv1.AutomationSpec {
	return &leapmuxv1.AutomationSpec{
		Name: "Watch", Instruction: "Find the cause.", RunLimitMs: uint64(testRunLimit / time.Millisecond), Events: events,
		Launch: &leapmuxv1.AgentLaunch{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Scratch: true},
	}
}

// sharedSpec is an Automation whose runs work in the same folder.
func sharedSpec(t *testing.T, events ...*leapmuxv1.AutomationEvent) *leapmuxv1.AutomationSpec {
	t.Helper()
	spec := scratchSpec(events...)
	spec.Launch.Scratch, spec.Launch.WorkingDir = false, t.TempDir()
	return spec
}

func timeEvent(id, expression string) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{EventId: id, Kind: &leapmuxv1.AutomationEvent_Time{Time: &leapmuxv1.AutomationSchedule{
		Expression: expression, TimeZone: "UTC", RunAfterAbsence: true,
	}}}
}

func checkEvent(id string, interval time.Duration) *leapmuxv1.AutomationEvent {
	return &leapmuxv1.AutomationEvent{EventId: id, Title: "Problem of " + id, Kind: &leapmuxv1.AutomationEvent_Check{Check: &leapmuxv1.AutomationCheck{
		Command: "look-" + id, IntervalSeconds: uint32(interval / time.Second),
	}}}
}

func withCondition(spec *leapmuxv1.AutomationSpec) *leapmuxv1.AutomationSpec {
	spec.OnlyIf = &leapmuxv1.AutomationCondition{Command: "is-monday"}
	return spec
}

// seedRun stores a run of an event in the state that set gives, without an agent row.
func (f *eventsFixture) seedRun(t *testing.T, id, eventID, set string) {
	t.Helper()
	require.NoError(t, f.svc.Queries.InsertAutomationRun(t.Context(), db.InsertAutomationRunParams{
		ID: id, AutomationID: "automation", EventID: eventID, Status: runStarting, Title: "run", AgentID: "agent-" + id, InputID: "input-" + id,
		StartedAt: sqltime.NewSQLiteTime(f.clock.Now()),
	}))
	f.exec(t, `UPDATE automation_runs SET `+set+` WHERE id = ?`, id)
}

// Each reason that keeps an event due starts no round. As soon as the last one ends, a check looks at once.
func TestRound_NoRoundStarts(t *testing.T) {
	t.Parallel()
	exec := func(statement string) func(*testing.T, *eventsFixture) {
		return func(t *testing.T, f *eventsFixture) { f.exec(t, statement) }
	}
	olderEnds := exec(`UPDATE automation_runs SET ` + runEndedClosed + ` WHERE id = 'older'`)
	for name, tc := range map[string]struct {
		begins, ends func(*testing.T, *eventsFixture)
		reason       *rpcStatusError
		// alsoATime: the reason holds back a time also.
		alsoATime bool
	}{
		"the Automation is paused": {
			pausesByUser, resumes, errAutomationPaused, true,
		},
		"the Worker is offline": {
			func(_ *testing.T, f *eventsFixture) { f.connects(false) },
			func(_ *testing.T, f *eventsFixture) { f.connects(true) }, errAutomationsOffline, true,
		},
		"its workspace does not exist yet": {
			exec(`UPDATE automations SET workspace_state = 1`), exec(`UPDATE automations SET workspace_state = 2`), errNoWorkspaceYet, true,
		},
		"the user deletes it": {
			exec(`UPDATE automations SET workspace_state = 3`), exec(`UPDATE automations SET workspace_state = 2`), errNoWorkspaceYet, true,
		},
		"it belongs to another owner": {
			exec(`UPDATE automations SET owner_user_id = 'user-2'`), exec(`UPDATE automations SET owner_user_id = 'user-1'`), nil, true,
		},
		"it belongs to another Hub": {
			exec(`UPDATE automations SET hub_url = 'https://other.example.test'`), exec(`UPDATE automations SET hub_url = '` + testHub + `'`), nil, true,
		},
		"its own run works": {
			func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", "check", runWorks) },
			olderEnds, errRunOfCheckWorks, false,
		},
		"its own run starts": {
			func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", "check", runStarts) },
			olderEnds, errRunOfCheckWorks, false,
		},
		"another run works in the same folder": {
			func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", "another-event", runWorks) },
			olderEnds, errFolderInUse, false,
		},
		"a run by hand works in the same folder": {
			func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", "", runWorks) },
			olderEnds, errFolderInUse, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, sharedSpec(t, checkEvent("check", 5*time.Minute), timeEvent("time", "daily 09:00")))
			row, spec := f.automation(t), f.spec(t)
			reason, err := f.engine().noRound(t.Context(), &row, spec, spec.GetEvents()[0])
			require.NoError(t, err)
			require.Nil(t, reason)

			tc.begins(t, f)
			before := f.event(t, "check")
			f.at(t, "09:00:00")
			assert.Empty(t, f.ran(), "the check waits")
			assert.Equal(t, before, f.event(t, "check"), "and it stays due")
			if tc.reason != nil {
				row = f.automation(t)
				reason, err := f.engine().noRound(t.Context(), &row, spec, spec.GetEvents()[0])
				require.NoError(t, err)
				require.Equal(t, tc.reason, reason)
			}
			if tc.alsoATime {
				f.requireDue(t, "time", "09:00:00", "the time waits also")
			} else {
				require.Equal(t, lineSkipped, f.newest(t).Status, "a time gets its line")
			}

			tc.ends(t, f)
			f.tick(t)
			assert.Len(t, f.ran(), 1, "the check looks at once")
		})
	}
}

// Another run in its own folder is in nobody's way.
func TestRound_OnlyASharedFolderHoldsBackACheck(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	f.seedRun(t, "older", "another-event", runWorks)
	f.at(t, "09:00:00")
	assert.Len(t, f.ran(), 1)
}

// interruptions are the ways in which a round stops before its decision. again brings the event back.
var interruptions = map[string]struct {
	stops func(*testing.T, *eventsFixture)
	again func(*testing.T, *eventsFixture)
}{
	"a save": {func(t *testing.T, f *eventsFixture) {
		f.save(t, func(s *leapmuxv1.AutomationSpec) { s.Name = "Other" })
	}, nil},
	"a pause": {pausesByUser, nil},
	"a pause and Resume": {func(t *testing.T, f *eventsFixture) {
		f.pauseByUser(t)
		f.exec(t, `UPDATE automations SET pause_reason = NULL, revision = revision + 1`)
	}, nil},
	"a lost connection": {func(_ *testing.T, f *eventsFixture) { f.connects(false) }, func(_ *testing.T, f *eventsFixture) { f.connects(true) }},
	"a deletion": {func(t *testing.T, f *eventsFixture) {
		f.exec(t, `UPDATE automations SET workspace_state = 3`)
		f.engine().automationChanged("automation")
	}, nil},
	"a deletion, without": {func(t *testing.T, f *eventsFixture) {
		f.exec(t, `DELETE FROM automations`)
		f.engine().automationChanged("automation")
	}, nil},
	"the end": {func(_ *testing.T, f *eventsFixture) { f.engine().stop() }, nil},
}

// Nothing is stored before the transaction that decides. So the event is still due when the round stops during a command.
func TestRound_StopsDuringACommand(t *testing.T) {
	t.Parallel()
	for _, eventID := range []string{"check", "time"} {
		for _, ofCondition := range []bool{false, true} {
			if eventID == "time" && !ofCondition {
				continue // A time has no look.
			}
			for name, tc := range interruptions {
				t.Run(fmt.Sprintf("%s, condition %v, %s", eventID, ofCondition, name), func(t *testing.T) {
					t.Parallel()
					event := checkEvent("check", 5*time.Minute)
					if eventID == "time" {
						event = timeEvent("time", "daily 09:00")
					}
					f := newEventsFixture(t, withCondition(scratchSpec(event)))
					f.checkGives(1, "a problem")
					entered, release := f.commandWaits(ofCondition, conditionEnds(0, ""))
					f.clock.jump(time.Hour)
					before := f.event(t, eventID)
					f.engine().startDueRounds()
					testutil.Receive(t, entered, "the command runs")
					tc.stops(t, f)
					testutil.RequireEventually(t, func() bool {
						f.engine().mu.Lock()
						defer f.engine().mu.Unlock()
						return len(f.engine().rounds) == 0
					}, "the round ends although its command waits")
					release()
					assert.Empty(t, f.lines(t), "no line, also none of a failed condition")
					if name == "a deletion, without" {
						return
					}
					assert.Equal(t, before, f.event(t, eventID), "the event is still due")
					assert.False(t, f.automation(t).ConditionFailingSince.Valid)
					assert.Empty(t, f.engine().faults, "it is no fault")
					if name != "a save" && name != "a lost connection" && name != "a pause and Resume" {
						return
					}
					if tc.again != nil {
						tc.again(t, f)
					}
					f.commands.mu.Lock()
					f.commands.ask = nil
					f.commands.mu.Unlock()
					f.checkGives(1, "a problem")
					f.tick(t)
					require.Len(t, f.lines(t), 1, "its round starts again from the beginning")
					f.works(t)
				})
			}
		}
	}
}

// The same changes between the answer of a command and the transaction: the decision itself finds them.
func TestRound_AChangeBeforeTheTransaction(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*testing.T, *eventsFixture)
		due    bool
	}{
		"a save":            {func(t *testing.T, f *eventsFixture) { f.exec(t, `UPDATE automations SET revision = revision + 1`) }, true},
		"a pause":           {func(t *testing.T, f *eventsFixture) { f.exec(t, `UPDATE automations SET pause_reason = 1`) }, true},
		"a deletion":        {func(t *testing.T, f *eventsFixture) { f.exec(t, `UPDATE automations SET workspace_state = 3`) }, true},
		"a lost connection": {func(_ *testing.T, f *eventsFixture) { f.offline.Store(true) }, true},
		"its own run ended meanwhile": {func(t *testing.T, f *eventsFixture) {
			f.exec(t, `UPDATE automation_events SET next_due_at = ?`, sqltime.NewSQLiteTime(f.clock.Now().Add(30*time.Minute)))
		}, false},
		"the event is gone":      {func(t *testing.T, f *eventsFixture) { f.exec(t, `DELETE FROM automation_events`) }, false},
		"the Automation is gone": {func(t *testing.T, f *eventsFixture) { f.exec(t, `DELETE FROM automations`) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
			before := f.event(t, "check")
			f.commands.check = func(context.Context, *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
				tc.change(t, f)
				return checkEnds(1, "a problem"), nil
			}
			f.passes(t, time.Hour)
			assert.Empty(t, f.lines(t))
			if tc.due {
				assert.Equal(t, before, f.event(t, "check"))
			}
		})
	}
}

// A check that hangs delays no other event, and it never runs twice at the same time.
func TestRound_ASlowCheckDelaysNothing(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", time.Minute), checkEvent("quick", time.Minute), timeEvent("time", "daily 09:00")))
	f.engine().changed = func(string) {}
	release := make(chan struct{})
	f.commands.check = func(ctx context.Context, check *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
		if check.GetCommand() == "look-check" {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return checkEnds(0, ""), nil
	}
	looks := func(command string) int { return strings.Count(strings.Join(f.ran(), "\n"), command) }
	f.clock.jump(f.clock.Until(moment(t, "08:59:30")))
	for range 4 {
		f.clock.jump(time.Minute)
		f.engine().startDueRounds()
		testutil.RequireEventually(t, func() bool {
			f.engine().mu.Lock()
			defer f.engine().mu.Unlock()
			return len(f.engine().rounds) == 1 && len(f.engine().openings) == 0
		}, "only the slow check still looks")
	}
	assert.Equal(t, 4, looks("look-quick"), "the other check looks in its rhythm")
	assert.Equal(t, 1, looks("look-check"), "one round for each event")
	assert.Equal(t, "Daily at 09:00", f.newest(t).Title, "the time starts its run")
	f.engine().automationChanged("another-automation")
	f.engine().mu.Lock()
	for _, r := range f.engine().rounds {
		assert.NoError(t, r.ctx.Err(), "a change of another Automation stops nothing")
	}
	f.engine().mu.Unlock()
	close(release)
	f.works(t)
	f.tick(t)
	f.passes(t, time.Minute)
	assert.Equal(t, 2, looks("look-check"))
}

// A fault of this machine costs a minute, and nothing gets lost.
func TestRound_AFault(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute), timeEvent("time", "daily 09:00")))
	f.checkGives(1, "a problem")
	f.exec(t, `CREATE TRIGGER refuses BEFORE INSERT ON automation_runs BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	stored := func() []db.AutomationEvent { return []db.AutomationEvent{f.event(t, "check"), f.event(t, "time")} }
	before := stored()
	f.at(t, "09:00:00")
	require.Len(t, f.ran(), 1)
	assert.Equal(t, before, stored())
	next := f.tick(t)
	assert.Len(t, f.ran(), 1, "not at once again")
	assert.Equal(t, moment(t, "09:01:00"), next.UTC())
	f.exec(t, `DROP TRIGGER refuses`)
	f.at(t, "09:01:00")
	assert.Len(t, f.lines(t), 2, "both events start their run")
	assert.Empty(t, f.engine().faults)
}

// Without a file, the rows survive nothing. So this test restarts the Worker during a command.
func TestRound_ARestartDuringACommand(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEventsFixture(t, withCondition(scratchSpec(timeEvent("time", "daily 09:00"))), withDatabasePath(path))
	entered, _ := f.commandWaits(true, nil)
	f.clock.jump(time.Hour)
	f.engine().startDueRounds()
	testutil.Receive(t, entered, "the condition runs")
	f.svc.Shutdown()

	next := f.restartWorker(t, path)
	next.tick(t)
	require.Len(t, next.lines(t), 1)
	assert.Equal(t, "Daily at 09:00", next.works(t).Title, "the time starts its run after the restart, and it is on time")
}

// restartWorker starts another Worker with the same database and the same clock, and lets it look at its runs.
func (f *eventsFixture) restartWorker(t *testing.T, path string) *eventsFixture {
	t.Helper()
	next := eventsFixtureOf(t, f.clock, withDatabasePath(path))
	next.svc.RestoreState()
	next.svc.DecideRunsAfterRestart(t.Context())
	require.NoError(t, next.engine().watchRuns(t.Context()))
	return next
}

// The loop itself: it has one timer for the earliest moment, and it reads the wall clock at least every minute.
func TestRunLoop(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 08:02")))
	trap := f.clock.Trap().NewTimer(automationTimerTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationLoop(ctx)
	waits := func(want time.Duration, why string) {
		t.Helper()
		call := trap.MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, want, call.Duration, why)
		call.MustRelease(testutil.DeadlineContext(t))
	}
	waits(time.Minute, "the time is ahead")
	f.clock.jump(90 * time.Second) // The machine slept, and the timer stood still.
	f.clock.Advance(time.Minute).MustWait(testutil.DeadlineContext(t))
	testutil.RequireEventually(t, func() bool { return len(f.lines(t)) == 1 }, "the look at the clock finds the time")
	trap.Close()
	run := f.works(t)
	assert.Equal(t, moment(t, "08:02:00"), run.PlannedAt.Time.UTC())
	f.requireDue(t, "time", "29 08:02:00", "the time of the next day")

	f.connects(false)
	f.clock.jump(24 * time.Hour)
	f.connects(true)
	f.finishesInLoop(t, run.AgentID)
	testutil.RequireEventually(t, func() bool { return len(f.lines(t)) == 2 }, "the connection wakes the loop")
	cancel()
	testutil.Receive(t, done, "the loop ends")
}

// finishesInLoop ends the turn of an agent while the loop runs.
func (f *eventsFixture) finishesInLoop(t *testing.T, agentID string) {
	t.Helper()
	f.turn(t, agentID, false)
	testutil.RequireEventually(t, func() bool {
		f.clock.jump(11 * time.Second)
		signal(f.engine().deadlineMoved)
		return f.lines(t)[0].Status == runFinished
	}, "the run finishes")
}

// Nothing needs a timer while no event is ahead.
func TestStartDueRounds_WhenTheLoopMustLookAgain(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 08:02"), checkEvent("check", 10*time.Minute)))
	assert.Equal(t, moment(t, "08:01:00"), f.tick(t).UTC(), "at least every minute")
	f.exec(t, `UPDATE automation_events SET next_due_at = ? WHERE event_id = 'check'`, sqltime.NewSQLiteTime(moment(t, "08:00:20")))
	assert.Equal(t, moment(t, "08:00:20"), f.tick(t).UTC(), "the earliest moment")
	f.connects(false)
	assert.Zero(t, f.tick(t), "without the Hub, nothing is handled")
	f.connects(true)
	f.exec(t, `UPDATE automations SET pause_reason = 1`)
	assert.Zero(t, f.tick(t))
	f.exec(t, `UPDATE automations SET pause_reason = NULL`)
	f.exec(t, `DELETE FROM automation_events WHERE event_id = 'time'`)
	f.exec(t, `UPDATE automation_events SET next_due_at = ?`, sqltime.NewSQLiteTime(f.clock.Now()))
	f.seedRun(t, "own", "check", runWorks)
	assert.Zero(t, f.tick(t), "the check waits for its run, and the end of the run wakes the loop")
}

// A note about a run can get lost with a fault of the database. The loop looks at each open run once a minute, also when
// the run has no deadline of its own.
func TestRunLoop_LooksAtEachOpenRun(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec())
	assert.False(t, f.engine().lookAtOpenRuns(), "no run is open")
	run := f.olderRun(t, "event")
	f.exec(t, `UPDATE automation_runs SET user_input_at = started_at`)
	f.turn(t, run.AgentID, true)
	f.quiet(t)
	f.engine().look(run.ID, false)
	_, due := f.engine().nextDeadline()
	require.False(t, due, "nothing else would look at the run again")

	trap := f.clock.Trap().NewTimer(automationTimerTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationLoop(ctx)
	call := trap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, time.Minute, call.Duration)
	call.MustRelease(testutil.DeadlineContext(t))
	trap.Close()
	f.engine().notes.mu.Lock()
	f.engine().notes.strangers = map[string]struct{}{run.AgentID: {}} // Each note about the agent gets lost.
	f.engine().notes.mu.Unlock()
	f.turn(t, run.AgentID, false)
	testutil.RequireEventually(t, func() bool {
		if wait, ahead := f.clock.Peek(); ahead {
			f.clock.Advance(wait).MustWait(testutil.DeadlineContext(t))
		}
		return f.newest(t).Status == runFinished
	}, "the run finishes although no note came")
	f.engine().notes.mu.Lock()
	f.engine().notes.isOpen = false
	f.engine().notes.mu.Unlock()
	assert.False(t, f.engine().lookAtOpenRuns(), "before watchRuns, a look could start a queue")
	cancel()
	testutil.Receive(t, done, "the loop ends")
}

// An older run in the way does not end. The round stores nothing, and the next one decides again.
func TestRound_AnOlderRunThatDoesNotEnd(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")))
	older := f.olderRun(t, "time")
	f.pass(t, 11*time.Second)
	require.Equal(t, runFinished, f.newest(t).Status)
	f.exec(t, `CREATE TRIGGER refuses BEFORE UPDATE OF released_at ON automation_runs BEGIN SELECT RAISE(ABORT, 'it works again'); END`)
	f.at(t, "09:00:00")
	assert.Len(t, f.lines(t), 1)
	assert.True(t, f.svc.Agents.HasAgent(older.AgentID))
	f.requireDue(t, "time", "09:00:00", "the time is still due")
	f.exec(t, `DROP TRIGGER refuses`)
	f.turn(t, older.AgentID, true) // The user continued it.
	f.at(t, "09:01:00")
	assert.Equal(t, []leapmuxv1.AutomationRunStatus{runWorking, lineSkipped}, f.statuses(t), "the next round reads the state of then")
}
