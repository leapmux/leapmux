package service

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The states of a run that decide about the start of a program. The numbers are AutomationRunStatus: 1 starts, 2
// works, 3 is finished, 4 is stopped, and 5 failed.
const (
	runStarts         = `status = 1`
	runWorks          = `status = 2`
	runEndedOpen      = `status = 3, ended_at = '2026-01-01T01:00:00.000Z'`
	runEndedClosed    = runEndedOpen + `, released_at = '2026-01-01T02:00:00.000Z'`
	runFailedAndEnded = `status = 5, ended_at = '2026-01-01T01:00:00.000Z', released_at = '2026-01-01T01:00:00.000Z'`
)

// seedAutomationRun stores a run whose own agent is agentID, in the state that set gives.
func seedAutomationRun(t *testing.T, svc *Service, agentID, set string) {
	t.Helper()
	_, err := svc.DB.ExecContext(t.Context(), `INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at)
		VALUES ('automation', 'user', 'https://hub.example.test', 'workspace', 2, X'', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z') ON CONFLICT DO NOTHING`)
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertAutomationRun(t.Context(), db.InsertAutomationRunParams{
		ID: "run-" + agentID, AutomationID: "automation", EventID: "event-" + agentID,
		Status: leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_STARTING, Title: "run",
		AgentID: agentID, InputID: "input-" + agentID, StartedAt: sqltime.NewSQLiteTime(time.Unix(0, 0)),
	}))
	setAutomationRun(t, svc, agentID, set)
}

func setAutomationRun(t *testing.T, svc *Service, agentID, set string) {
	t.Helper()
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE automation_runs SET ended_at = NULL, released_at = NULL,
		user_input_at = NULL, alert = NULL, failure = '', `+set+` WHERE agent_id = ?`, agentID)
	require.NoError(t, err)
}

// seedAgentOpenedBy stores an agent that ran before, so that only its run can keep it from a new start.
func seedAgentOpenedBy(t *testing.T, svc *Service, agentID string, openers ...string) {
	t.Helper()
	seedOpenAgent(t, svc, agentID, true)
	value, err := callingAgents(openers).Value()
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE agents SET opened_by_agents = ? WHERE id = ?`, value, agentID)
	require.NoError(t, err)
}

func callingAgents(ids []string) channel.CallingAgents {
	agents := make(channel.CallingAgents, 0, len(ids))
	for _, id := range ids {
		agents = append(agents, claudeAgent(id))
	}
	return agents
}

func seedTerminalOpenedBy(t *testing.T, svc *Service, terminalID string, openers ...string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateTerminal(t.Context(), db.CreateTerminalParams{
		ID: terminalID, WorkingDir: t.TempDir(), Shell: "/bin/sh", Screen: []byte{}, OpenedByAgents: callingAgents(openers),
	}))
}

// The rule and the list of the boot sweep give the same answer for each agent. The run owns its own agent
// and everything that this agent opened, over any number of steps.
func TestMayStartProgram(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgentOpenedBy(t, svc, "own")
	seedAgentOpenedBy(t, svc, "opened", "own")
	seedAgentOpenedBy(t, svc, "opened-later", "opened", "own")
	seedAgentOpenedBy(t, svc, "between-machines", "agent-of-another-worker", "own")
	seedAgentOpenedBy(t, svc, "nobody")
	seedAgentOpenedBy(t, svc, "stranger", "nobody")
	seedAgentOpenedBy(t, svc, "own-of-other-run")
	seedTerminalOpenedBy(t, svc, "terminal", "own")
	seedTerminalOpenedBy(t, svc, "terminal-later", "opened", "own")
	seedTerminalOpenedBy(t, svc, "terminal-of-user")
	seedAutomationRun(t, svc, "own", runWorks)
	seedAutomationRun(t, svc, "own-of-other-run", runWorks)

	ofRun := []string{"own", "opened", "opened-later", "between-machines", "terminal", "terminal-later"}
	others := []string{"nobody", "stranger", "own-of-other-run", "terminal-of-user", "a-tab-that-does-not-exist"}
	for _, state := range []struct {
		name, set string
		may       bool
	}{
		{"it starts", runStarts, true},
		{"it works", runWorks, true},
		{"it ended, and its program is open", runEndedOpen, true},
		{"it ended, and its programs are closed", runEndedClosed, false},
		{"it failed, and its programs are closed", runFailedAndEnded, false},
		{"the user continued it", runWorks, true},
	} {
		setAutomationRun(t, svc, "own", state.set)
		listed, err := svc.Queries.ListRootAgentIDsForResume(t.Context())
		require.NoError(t, err)
		check := func(tabID string, want bool) {
			may, err := svc.mayStartProgram(t.Context(), tabID)
			require.NoError(t, err)
			assert.Equalf(t, want, may, "%s: %s", state.name, tabID)
			if _, err := svc.getAgentByID(t.Context(), tabID); err == nil {
				assert.Equalf(t, want, slices.Contains(listed, tabID), "%s: the list of the sweep has %s", state.name, tabID)
			}
		}
		for _, tabID := range ofRun {
			check(tabID, state.may)
		}
		for _, tabID := range others {
			check(tabID, true)
		}
	}

	_, err := svc.DB.ExecContext(t.Context(), `DELETE FROM automations`)
	require.NoError(t, err)
	may, err := svc.mayStartProgram(t.Context(), "own")
	require.NoError(t, err)
	assert.True(t, may, "after the deletion of the Automation, the tab of a run is an ordinary tab")
}

// A run stores the ID of its agent before the tab exists, and a tab can go before its run.
func TestMayStartProgram_WithoutTheRowOfTheAgent(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAutomationRun(t, svc, "own", runEndedClosed)
	seedTerminalOpenedBy(t, svc, "terminal", "own")
	for _, tabID := range []string{"own", "terminal"} {
		may, err := svc.mayStartProgram(t.Context(), tabID)
		require.NoError(t, err)
		assert.False(t, may, tabID)
	}
}

// The column takes each JSON list. One wrong element must not stop the restore of every other agent.
func TestMayStartProgram_AMalformedListOfOpeners(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAutomationRun(t, svc, "own", runEndedClosed)
	for tabID, openers := range map[string]string{
		"empty": `[]`, "text": `["own"]`, "number": `[7]`, "null": `[null]`, "nested": `[["own"]]`,
		"no-id": `[{"provider":1}]`, "null-id": `[{"id":null}]`, "empty-id": `[{"id":""}]`,
	} {
		seedAgentOpenedBy(t, svc, tabID)
		_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET opened_by_agents = ? WHERE id = ?`, openers, tabID)
		require.NoError(t, err)
		may, err := svc.mayStartProgram(t.Context(), tabID)
		require.NoError(t, err, tabID)
		assert.True(t, may, "%s gives no opener, so the tab belongs to no run", tabID)
	}
	seedAgentOpenedBy(t, svc, "beside")
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET opened_by_agents = '["x",{"id":"own","provider":1}]' WHERE id = 'beside'`)
	require.NoError(t, err)
	may, err := svc.mayStartProgram(t.Context(), "beside")
	require.NoError(t, err)
	assert.False(t, may, "a right element counts beside a wrong one")

	listed, err := svc.Queries.ListRootAgentIDsForResume(t.Context())
	require.NoError(t, err)
	assert.Len(t, listed, 8, "every agent except the one of the run")
}

// A restart of the Worker leaves the programs of an ended run closed, and it restores every other agent.
func TestAgentResume_SkipsTheAgentsOfAnEndedRun(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	rec := newStartRecorder()
	rec.install(svc)
	seedAgentOpenedBy(t, svc, "own-of-ended-run")
	seedAgentOpenedBy(t, svc, "opened-by-ended-run", "own-of-ended-run")
	seedAgentOpenedBy(t, svc, "own-of-working-run")
	seedAgentOpenedBy(t, svc, "ordinary")
	seedAutomationRun(t, svc, "own-of-ended-run", runEndedClosed)
	seedAutomationRun(t, svc, "own-of-working-run", runWorks)

	runSweep(t, svc)

	assert.ElementsMatch(t, []string{"own-of-working-run", "ordinary"}, rec.ids())
}

// One fault of the database must not leave an ordinary agent without its program until somebody writes to it.
func TestAgentResume_AsksAgainAfterAFaultOfTheRule(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	rec := newStartRecorder()
	rec.install(svc)
	seedAgentOpenedBy(t, svc, "ordinary")
	rename := func(from, to string) {
		_, err := svc.DB.ExecContext(t.Context(), `ALTER TABLE automation_runs RENAME COLUMN `+from+` TO `+to)
		require.NoError(t, err)
	}
	rename("released_at", "gone")
	assert.Equal(t, outcomeRetry, svc.AgentResumer().resumeOne(t.Context(), "ordinary"))
	assert.Empty(t, rec.ids())
	rename("gone", "released_at")

	runSweep(t, svc)
	assert.Equal(t, []string{"ordinary"}, rec.ids())
}

// A workspace that returns from the archive gives its agents to Schedule, which reads no list. The rule
// must hold there also.
func TestAgentResume_UnarchiveSkipsTheAgentsOfAnEndedRun(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	rec := newStartRecorder()
	rec.install(svc)
	seedAgentOpenedBy(t, svc, "own")
	seedAgentOpenedBy(t, svc, "opened", "own")
	seedAgentOpenedBy(t, svc, "ordinary")
	seedAutomationRun(t, svc, "own", runEndedClosed)

	resumer := svc.AgentResumer()
	t.Cleanup(func() { resumer.Stop(nil) })
	for _, agentID := range []string{"own", "opened"} {
		reason, err := resumer.skipReason(t.Context(), requireAgentRow(t, svc, agentID))
		require.NoError(t, err)
		assert.Equal(t, resumeSkipRunEnded, reason)
	}
	resumer.Schedule(t.Context(), []string{"own", "opened", "ordinary"})

	testutil.AssertEventually(t, func() bool { return len(rec.ids()) == 1 }, "the ordinary agent resumes")
	resumer.Stop(nil)
	assert.Equal(t, []string{"ordinary"}, rec.ids())
}
