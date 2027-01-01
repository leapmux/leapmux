package db_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// automationStore returns a store with one Automation and without a run.
func automationStore(t *testing.T) *sql.DB {
	t.Helper()
	store, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, store.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), store))
	require.NoError(t, queries.New(store).InsertAutomation(t.Context(), queries.InsertAutomationParams{
		ID: "automation", OwnerUserID: "user", HubUrl: "https://hub.example", WorkspaceID: "workspace",
		WorkspaceState: leapmuxv1.AutomationWorkspaceState_AUTOMATION_WORKSPACE_STATE_CREATING,
		Spec:           []byte{},
	}))
	return store
}

func insertAutomationRun(t *testing.T, store *sql.DB, id, eventID string) {
	t.Helper()
	require.NoError(t, queries.New(store).InsertAutomationRun(t.Context(), queries.InsertAutomationRunParams{
		ID: id, AutomationID: "automation", EventID: eventID,
		Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING,
		Title:  "run", AgentID: id + "-agent", InputID: id + "-input",
	}))
}

// Each row changes one run from its start, and it says which CHECK refuses the change. An empty check
// means that the change is allowed.
func TestAutomationRunChecks(t *testing.T) {
	t.Parallel()
	const (
		ended      = "ended_at = '2026-01-01T01:00:00.000Z'"
		released   = "released_at = '2026-01-01T02:00:00.000Z'"
		userInput  = "user_input_at = '2026-01-01T01:30:00.000Z'"
		cleaned    = "cleaned_at = '2026-01-01T04:00:00.000Z'"
		noAgent    = "agent_id = '', input_id = ''"
		endCheck   = "(ended_at IS NULL) = (status IN (1, 2))"
		openCheck  = "released_at IS NULL OR ended_at IS NOT NULL"
		cleanCheck = "cleaned_at IS NULL OR released_at IS NOT NULL"
		agentCheck = "(status >= 7) = (agent_id = '')"
		inputCheck = "(agent_id = '') = (input_id = '')"
		lineCheck  = "status < 7 OR cleaned_at IS NOT NULL"
	)
	status := func(s leapmuxv1.AutomationRunStatus) string { return fmt.Sprintf("status = %d", s) }
	starting := status(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING)
	working := status(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING)
	finished := status(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FINISHED)
	failed := status(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_FAILED)
	skipped := status(leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_SKIPPED)

	for _, c := range []struct {
		name  string
		set   []string
		check string
	}{
		{"it works", []string{working}, ""},
		{"it finishes, and its program stays open", []string{finished, ended}, ""},
		{"it failed, and the user does not know it yet", []string{failed, ended, released, "alert = 2"}, ""},
		{"a finished run without an end", []string{finished}, endCheck},
		{"a failed run without an end", []string{failed}, endCheck},
		{"a run that starts, with an end", []string{starting, ended}, endCheck},
		{"a run that works, with an end", []string{working, ended}, endCheck},

		{"it ended, and its programs are closed", []string{finished, ended, released}, ""},
		{"closed programs of a run that works", []string{working, released}, openCheck},
		{"an input of the user", []string{finished, ended, released, userInput}, ""},

		{"the cleanup is finished", []string{finished, ended, released, cleaned}, ""},
		{"a cleanup of a run with an open program", []string{finished, ended, cleaned}, cleanCheck},

		{"a line without a run", []string{skipped, ended, released, cleaned, noAgent}, ""},
		{"a line that has an agent", []string{skipped, ended, released, cleaned}, agentCheck},
		{"a run without an agent", []string{working, noAgent}, agentCheck},
		{"a run without a first input", []string{working, "input_id = ''"}, inputCheck},
		{"a line that the cleanup could take", []string{skipped, ended, released, noAgent}, lineCheck},

		{"its folders", []string{`folders = '[{"scratch":"s1"}]'`}, ""},
		{"folders that are no list", []string{`folders = '{}'`}, "json_valid(folders) AND json_type(folders) = 'array'"},
		{"folders that are no JSON", []string{`folders = 'x'`}, "json_valid(folders) AND json_type(folders) = 'array'"},
		{"causes that are no list", []string{`caused_by = '"a"'`}, "json_valid(caused_by) AND json_type(caused_by) = 'array'"},
		{"a run by hand has no event", []string{"event_id = ''"}, ""},
		{"no title", []string{"title = ''"}, "title <> ''"},
		{"a value that is no truth value", []string{"notify_when_done = 2"}, "notify_when_done IN (0, 1)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			store := automationStore(t)
			insertAutomationRun(t, store, "run", "event")
			_, err := store.ExecContext(t.Context(), "UPDATE automation_runs SET "+strings.Join(c.set, ", "))
			if c.check == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, "CHECK constraint failed: "+c.check)
		})
	}
}

// The values of an Automation and of its events that belong together. An empty check means that the value is
// allowed.
func TestAutomationChecks_ValuesThatBelongTogether(t *testing.T) {
	t.Parallel()
	const (
		due          = "'2026-01-01T09:07:00.000Z'"
		kindCheck    = "(planned_at IS NULL) = (solved_after_run IS NOT NULL)"
		plannedCheck = "planned_at IS NULL OR next_due_at >= planned_at"
		failureCheck = "(failing_since IS NULL) = (failures = 0)"
		failingCheck = "(condition_failing_since IS NULL) = (condition_failure = '')"
	)
	event := func(planned, solvedAfter, failures, failingSince string) string {
		return "INSERT INTO automation_events (automation_id, event_id, next_due_at, planned_at, solved_after_run, failures, failing_since) VALUES ('automation', 'event', " +
			strings.Join([]string{due, planned, solvedAfter, failures, failingSince}, ", ") + ")"
	}
	for name, c := range map[string]struct{ statement, check string }{
		"a time that starts at its planned moment":     {event(due, "NULL", "0", "NULL"), ""},
		"a time that starts after its random delay":    {event("'2026-01-01T09:00:00.000Z'", "NULL", "0", "NULL"), ""},
		"a time that starts before":                    {event("'2026-01-01T09:08:00.000Z'", "NULL", "0", "NULL"), plannedCheck},
		"a time that a run can solve":                  {event(due, "0", "0", "NULL"), kindCheck},
		"a check":                                      {event("NULL", "0", "0", "NULL"), ""},
		"a check that does not know its last solution": {event("NULL", "NULL", "0", "NULL"), kindCheck},
		"a check that fails":                           {event("NULL", "0", "2", due), ""},
		"a check that fails since an unknown time":     {event("NULL", "0", "2", "NULL"), failureCheck},
		"a condition that fails":                       {"UPDATE automations SET condition_failure = 'no such file', condition_failing_since = " + due, ""},
		"a failure of the condition without its time":  {"UPDATE automations SET condition_failure = 'no such file'", failingCheck},
		"a time without a failure of the condition":    {"UPDATE automations SET condition_failing_since = " + due, failingCheck},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := automationStore(t).ExecContext(t.Context(), c.statement)
			if c.check == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, "CHECK constraint failed: "+c.check)
		})
	}
}

// The user can continue an old run beside a new one of the same event. The sequence is the order of the starts,
// although every time is the same.
func TestAutomationRuns_TwoRunsOfOneEventCanWork(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	insertAutomationRun(t, store, "old", "disk")
	insertAutomationRun(t, store, "new", "disk")
	insertAutomationRun(t, store, "other", "network")
	var order string
	require.NoError(t, store.QueryRowContext(t.Context(), "SELECT group_concat(id, ' ' ORDER BY sequence) FROM automation_runs").Scan(&order))
	assert.Equal(t, "old new other", order)
}

// Two runs never share an agent, because the agent decides which run a tab belongs to.
func TestAutomationRunsHaveTheirOwnAgent(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	insertAutomationRun(t, store, "first", "event")
	insertAutomationRun(t, store, "second", "event")
	_, err := store.ExecContext(t.Context(), "UPDATE automation_runs SET agent_id = 'first-agent' WHERE id = 'second'")
	assert.ErrorContains(t, err, "UNIQUE constraint failed: automation_runs.agent_id")
}

// Every line without a run has an empty agent, and an opener without an ID must not find one of them.
func TestGetRunOfTab_ALineWithoutARunOwnsNoTab(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	for _, id := range []string{"first", "second"} {
		insertAutomationRun(t, store, id, "event")
	}
	_, err := store.ExecContext(t.Context(), "UPDATE automation_runs SET status = 7, agent_id = '', input_id = '', ended_at = '', released_at = '', cleaned_at = ''")
	require.NoError(t, err)
	_, err = queries.New(store).GetRunOfTab(t.Context(), "")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// A reopened agent replaces a closed one wherever it stands in a list of openers. Every other list stays as it is, also one
// with an element that has no ID.
func TestReplaceOpener(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	lists := map[string][2]string{
		"first":     {`[{"id":"closed","provider":1}]`, `[{"id":"reopened","provider":1}]`},
		"last":      {`[{"id":"helper","provider":2},{"id":"closed","provider":1}]`, `[{"id":"helper","provider":2},{"id":"reopened","provider":1}]`},
		"another":   {`[{"id":"closed-too","provider":1}]`, `[{"id":"closed-too","provider":1}]`},
		"none":      {`[]`, `[]`},
		"malformed": {`["closed",{"id":"closed","provider":1}]`, `["closed",{"id":"reopened","provider":1}]`},
	}
	for id, list := range lists {
		_, err := store.ExecContext(t.Context(), `INSERT INTO agents (id, working_dir, agent_provider, opened_by_agents) VALUES (?, '/work', 1, ?)`, id, list[0])
		require.NoError(t, err)
		_, err = store.ExecContext(t.Context(), `INSERT INTO terminals (id, working_dir, opened_by_agents) VALUES (?, '/work', ?)`, id, list[0])
		require.NoError(t, err)
	}
	q := queries.New(store)
	require.NoError(t, q.ReplaceOpenerOfAgents(t.Context(), queries.ReplaceOpenerOfAgentsParams{ClosedAgentID: "closed", AgentID: "reopened"}))
	require.NoError(t, q.ReplaceOpenerOfTerminals(t.Context(), queries.ReplaceOpenerOfTerminalsParams{ClosedAgentID: "closed", AgentID: "reopened"}))
	for id, list := range lists {
		for _, table := range []string{"agents", "terminals"} {
			var got string
			require.NoError(t, store.QueryRowContext(t.Context(), `SELECT opened_by_agents FROM `+table+` WHERE id = ?`, id).Scan(&got))
			assert.Equal(t, list[1], got, "%s in %s", id, table)
		}
	}
}

// Everything of an Automation goes with its row, and nothing of another one.
func TestAutomationTablesFollowTheirAutomation(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	insertAutomationRun(t, store, "run", "event")
	q := queries.New(store)
	require.NoError(t, q.UpsertAutomationEvent(t.Context(), queries.UpsertAutomationEventParams{
		AutomationID: "automation", EventID: "event", SolvedAfterRun: sql.NullInt64{Valid: true},
	}))
	require.NoError(t, q.SnoozeAutomationEntry(t.Context(), queries.SnoozeAutomationEntryParams{AutomationID: "automation", Entry: "paused"}))
	require.NoError(t, q.KeepReplacedAutomationSpec(t.Context(), queries.KeepReplacedAutomationSpecParams{AutomationID: "automation", Spec: []byte{}, NextSpec: []byte{}, ReplacedBy: []byte{}}))
	require.NoError(t, q.SetAutomationKeepRuns(t.Context(), queries.SetAutomationKeepRunsParams{KeepRuns: 0}))

	_, err := store.ExecContext(t.Context(), "DELETE FROM automations")
	require.NoError(t, err)
	for _, table := range []string{"automation_runs", "automation_events", "automation_snoozes", "automation_replaced_specs"} {
		var rows int
		require.NoError(t, store.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&rows))
		assert.Zero(t, rows, table)
	}
	keep, err := q.GetAutomationKeepRuns(t.Context())
	require.NoError(t, err, "the setting belongs to the Worker")
	assert.Zero(t, keep)
}

func TestUpsertAutomationEvent_KeepsTheLastState(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	q := queries.New(store)
	event := queries.UpsertAutomationEventParams{
		AutomationID: "automation", EventID: "event", SolvedAfterRun: sql.NullInt64{Int64: 4, Valid: true}, Failures: 3, Failure: "no answer",
	}
	require.NoError(t, event.FailingSince.Scan("2026-01-01T00:00:00.000Z"))
	require.NoError(t, q.UpsertAutomationEvent(t.Context(), event))
	require.NoError(t, q.UpsertAutomationEvent(t.Context(), queries.UpsertAutomationEventParams{
		AutomationID: "automation", EventID: "event", SolvedAfterRun: sql.NullInt64{Int64: 5, Valid: true},
	}))
	var failures, solvedAfterRun int
	var failure string
	var since sqltime.SQLiteNullTime
	require.NoError(t, store.QueryRowContext(t.Context(), "SELECT failures, failure, failing_since, solved_after_run FROM automation_events").Scan(&failures, &failure, &since, &solvedAfterRun))
	assert.Zero(t, failures)
	assert.Empty(t, failure)
	assert.False(t, since.Valid)
	assert.Equal(t, 5, solvedAfterRun)
}

// The schema spells the limits of contracts/automations.json. 0 keeps every run.
func TestAutomationKeepRunsMatchesTheContract(t *testing.T) {
	t.Parallel()
	store := automationStore(t)
	q := queries.New(store)
	for _, keep := range []int64{0, contracts.AutomationKeepRunsMin, contracts.AutomationKeepRunsMax} {
		require.NoError(t, q.SetAutomationKeepRuns(t.Context(), queries.SetAutomationKeepRunsParams{KeepRuns: keep}))
		stored, err := q.GetAutomationKeepRuns(t.Context())
		require.NoError(t, err)
		assert.Equal(t, keep, stored)
	}
	for _, keep := range []int64{-1, contracts.AutomationKeepRunsMax + 1} {
		assert.ErrorContains(t, q.SetAutomationKeepRuns(t.Context(), queries.SetAutomationKeepRunsParams{KeepRuns: keep}), "CHECK constraint failed")
	}
	_, err := store.ExecContext(t.Context(), "INSERT INTO automation_settings (singleton, updated_at) VALUES (2, '')")
	require.ErrorContains(t, err, "CHECK constraint failed: singleton = 1")
	_, err = store.ExecContext(t.Context(), "DELETE FROM automation_settings")
	require.NoError(t, err)
	_, err = store.ExecContext(t.Context(), "INSERT INTO automation_settings (singleton, updated_at) VALUES (1, '')")
	require.NoError(t, err)
	stored, err := q.GetAutomationKeepRuns(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, contracts.AutomationKeepRunsDefault, stored)
}
