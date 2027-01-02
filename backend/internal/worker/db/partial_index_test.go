package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queryRecorder captures the statement a generated method runs, so the plan
// assertions below read the SQL a caller executes rather than a copy of it.
type queryRecorder struct {
	*sql.DB
	query string
	args  []any
}

func (r *queryRecorder) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r.query, r.args = query, args
	return r.DB.ExecContext(ctx, query, args...)
}

func (r *queryRecorder) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.query, r.args = query, args
	return r.DB.QueryContext(ctx, query, args...)
}

func (r *queryRecorder) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.query, r.args = query, args
	return r.DB.QueryRowContext(ctx, query, args...)
}

// Every query that reads a table through a PARTIAL index must repeat that
// index's predicate.
//
// SQLite matches a partial index SYNTACTICALLY: it uses the index only where
// the query carries a term that implies the index predicate. A query that omits
// the term gets no error and no warning, only a plan that reads the whole
// table. Two of these already drifted that way.
//
// The predicate is also a filter in its own right. An empty span_id, input_id
// or child_agent_id would otherwise match every row that shares the remaining
// terms, which for the two writes below is a row the caller never addressed.
func TestQueriesRepeatTheirPartialIndexPredicate(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))
	recorder := &queryRecorder{DB: connection}
	q := queries.New(recorder)
	covered := map[string]struct{}{}

	for _, c := range []struct {
		name   string
		index  string
		seek   string
		forbid string
		run    func(t *testing.T)
	}{
		{
			name:  "ListOwnedArtifactOccurrences",
			index: "idx_message_artifact_origin",
			run: func(t *testing.T) {
				messages, err := q.ListOwnedArtifactOccurrences(t.Context(), queries.ListOwnedArtifactOccurrencesParams{
					OriginalAgentID: "agent", OriginalMessageID: "original-message",
				})
				require.NoError(t, err)
				assert.Empty(t, messages)
			},
		},
		{
			name:  "HasMessageByIdempotencyKey",
			index: "idx_messages_idempotency_key",
			run: func(t *testing.T) {
				present, err := q.HasMessageByIdempotencyKey(t.Context(), queries.HasMessageByIdempotencyKeyParams{
					AgentID: "agent", AgentSessionID: "native-session", IdempotencyKey: "native-record",
				})
				require.NoError(t, err)
				assert.False(t, present)
			},
		},
		{
			name:  "GetInputReplyState",
			index: "idx_messages_native_turn",
			run: func(t *testing.T) {
				_, err := q.GetInputReplyState(t.Context(), queries.GetInputReplyStateParams{
					AgentID: "agent", InputID: "input",
					UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "ListInputReplyMessages",
			index: "idx_messages_native_turn",
			seek:  "SEARCH reply USING INDEX idx_messages_native_turn",
			run: func(t *testing.T) {
				rows, err := q.ListInputReplyMessages(t.Context(), queries.ListInputReplyMessagesParams{
					AgentID: "agent", InputID: "input",
					UserSource: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, CursorSeq: 1, PageSize: 10,
				})
				require.NoError(t, err)
				assert.Empty(t, rows)
			},
		},
		{
			name:  "RetireNativeInputsAfterRestart",
			index: "idx_messages_native_input",
			seek:  "SCAN input USING INDEX idx_messages_native_input",
			run: func(t *testing.T) {
				unproved := leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED
				err := q.RetireNativeInputsAfterRestart(t.Context(), queries.RetireNativeInputsAfterRestartParams{
					UnprovedOutcome: &unproved,
					UserSource:      leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
				})
				require.NoError(t, err)
			},
		},
		{
			name:  "ListMessageSupplementsByAgentAndSession",
			index: "idx_messages_notification_entries",
			run: func(t *testing.T) {
				rows, err := q.ListMessageSupplementsByAgentAndSession(t.Context(), queries.ListMessageSupplementsByAgentAndSessionParams{
					AgentID: "agent", AgentSessionID: "native-session",
				})
				require.NoError(t, err)
				assert.Empty(t, rows)
			},
		},
		{
			name:  "GetChildAgentByProviderKey",
			index: "idx_agents_provider_child_key",
			run: func(t *testing.T) {
				_, err := q.GetChildAgentByProviderKey(t.Context(), queries.GetChildAgentByProviderKeyParams{
					ParentAgentID: sql.NullString{String: "parent", Valid: true}, ProviderChildKey: "native-child",
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "HasOpenAgentForNativeSession",
			index: "idx_agents_open_native_owner",
			seek:  "SEARCH a USING INDEX idx_agents_open_native_owner",
			run: func(t *testing.T) {
				open, err := q.HasOpenAgentForNativeSession(t.Context(),
					queries.HasOpenAgentForNativeSessionParams{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
						SessionID:     "native-session",
						TargetAgentID: "target",
					})
				require.NoError(t, err)
				assert.False(t, open)
			},
		},
		{
			name:  "HasOpenAgentForNativeSessionByResumeHandle",
			index: "idx_agents_open_resume_handle",
			seek:  "SEARCH a USING INDEX idx_agents_open_resume_handle",
			run: func(t *testing.T) {
				open, err := q.HasOpenAgentForNativeSession(t.Context(),
					queries.HasOpenAgentForNativeSessionParams{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
						SessionID:     "/sessions/s1.jsonl",
						TargetAgentID: "target",
					})
				require.NoError(t, err)
				assert.False(t, open)
			},
		},
		{
			name:  "FindClosedAgentWithTranscriptForNativeSession",
			index: "idx_agents_closed_native_session",
			seek:  "SEARCH a USING INDEX idx_agents_closed_native_session",
			run: func(t *testing.T) {
				_, err := q.FindClosedAgentWithTranscriptForNativeSession(t.Context(),
					queries.FindClosedAgentWithTranscriptForNativeSessionParams{
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
						WorkingDir:     "/work/project",
						AgentSessionID: "native-session",
					})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "FindClosedAgentWithTranscriptForNativeSessionByResumeHandle",
			index: "idx_agents_closed_resume_handle",
			seek:  "SEARCH a USING INDEX idx_agents_closed_resume_handle",
			run: func(t *testing.T) {
				_, err := q.FindClosedAgentWithTranscriptForNativeSession(t.Context(),
					queries.FindClosedAgentWithTranscriptForNativeSessionParams{
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
						WorkingDir:     "/work/project",
						AgentSessionID: "/sessions/s1.jsonl",
					})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "ListMessagesByAgentAndSpan",
			index: "idx_messages_span_id",
			run: func(t *testing.T) {
				_, err := q.ListMessagesByAgentAndSpan(t.Context(),
					queries.ListMessagesByAgentAndSpanParams{AgentID: "agent", SpanID: "call"})
				require.NoError(t, err)
			},
		},
		{
			name:  "GetLatestMessageByAgentSpanAndSource",
			index: "idx_messages_span_id",
			run: func(t *testing.T) {
				_, err := q.GetLatestMessageByAgentSpanAndSource(t.Context(),
					queries.GetLatestMessageByAgentSpanAndSourceParams{
						AgentID: "agent", SpanID: "call",
						Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
					})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "GetAgentMessageBySpanIDAndSource",
			index: "idx_messages_span_id",
			run: func(t *testing.T) {
				_, err := q.GetAgentMessageBySpanIDAndSource(t.Context(),
					queries.GetAgentMessageBySpanIDAndSourceParams{
						AgentID: "agent", SpanID: "call",
						Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
					})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "CountAgentMessagesBySpanIDAndSource",
			index: "idx_messages_span_id",
			run: func(t *testing.T) {
				count, err := q.CountAgentMessagesBySpanIDAndSource(t.Context(),
					queries.CountAgentMessagesBySpanIDAndSourceParams{
						AgentID: "agent", SpanID: "call",
						Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
					})
				require.NoError(t, err)
				require.Zero(t, count)
			},
		},
		{
			name:  "ListLandmarksByAgentID",
			index: "idx_messages_landmark",
			run: func(t *testing.T) {
				_, err := q.ListLandmarksByAgentID(t.Context(), "agent")
				require.NoError(t, err)
			},
		},
		{
			name:  "ListDigestLandmarksByAgentIDs",
			index: "idx_messages_landmark_time",
			seek:  "SEARCH m USING COVERING INDEX idx_messages_landmark_time (created_at>?)",
			run: func(t *testing.T) {
				rows, err := q.ListDigestLandmarksByAgentIDs(t.Context(), queries.ListDigestLandmarksByAgentIDsParams{
					Since:    sqltime.SQLiteTime{Time: time.Unix(1, 0).UTC()},
					AgentIds: []string{"agent"},
				})
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListActiveAgentFailovers",
			index: "idx_agent_failovers_open_source",
			run: func(t *testing.T) {
				rows, err := q.ListActiveAgentFailovers(t.Context(), queries.ListActiveAgentFailoversParams{
					OwnerUserID: "owner", WorkerID: "worker", HubAuthorityID: "hub",
				})
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "GetControlResponseSourcesForInput",
			index: "idx_control_response_input",
			run: func(t *testing.T) {
				_, err := q.GetControlResponseSourcesForInput(t.Context(),
					queries.GetControlResponseSourcesForInputParams{AgentID: "agent", InputID: "input"})
				require.NoError(t, err)
			},
		},
		{
			name:  "RecordControlResponseExecutionSession",
			index: "idx_control_response_input",
			run: func(t *testing.T) {
				_, err := q.RecordControlResponseExecutionSession(t.Context(),
					queries.RecordControlResponseExecutionSessionParams{AgentID: "agent", InputID: "input"})
				require.NoError(t, err)
			},
		},
		{
			name:  "GetAgentBackgroundTaskByChildAgentID",
			index: "idx_agent_background_tasks_canonical_child",
			run: func(t *testing.T) {
				_, err := q.GetAgentBackgroundTaskByChildAgentID(t.Context(), "child")
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "GetChildAgentsBySpawnSpan",
			index: "idx_agents_spawn_span",
			run: func(t *testing.T) {
				children, err := q.GetChildAgentsBySpawnSpan(t.Context(),
					queries.GetChildAgentsBySpawnSpanParams{ParentAgentID: sql.NullString{String: "parent", Valid: true}, SpawnSpanID: "call"})
				require.NoError(t, err)
				require.Empty(t, children)
			},
		},
		{
			name:   "ListAgentsBySpawnedBy",
			index:  "idx_agents_spawned_by",
			seek:   "SEARCH agents USING INDEX idx_agents_spawned_by",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run: func(t *testing.T) {
				spawned, err := q.ListAgentsBySpawnedBy(t.Context(), "spawner")
				require.NoError(t, err)
				require.Empty(t, spawned)
			},
		},
		{
			name:  "GetSshHostByWorkerID",
			index: "idx_ssh_hosts_worker",
			seek:  "SEARCH ssh_hosts USING INDEX idx_ssh_hosts_worker",
			run: func(t *testing.T) {
				_, err := q.GetSshHostByWorkerID(t.Context(), queries.GetSshHostByWorkerIDParams{
					OwnerUserID: "user-1",
					HubUrl:      "https://hub.example",
					WorkerID:    "wrk-1",
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:   "ListPendingTabTeardowns",
			index:  "idx_tab_creations_teardown_pending",
			seek:   "SEARCH tab_creations USING INDEX idx_tab_creations_teardown_pending",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run: func(t *testing.T) {
				rows, err := q.ListPendingTabTeardowns(t.Context(), queries.ListPendingTabTeardownsParams{
					UserID:   "user-1",
					WorkerID: "wrk-1",
				})
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "FindArtifactFamilyBySourcePath",
			index: "idx_artifact_families_owner_source_path",
			seek:  "SEARCH f USING INDEX idx_artifact_families_owner_source_path",
			run: func(t *testing.T) {
				_, err := q.FindArtifactFamilyBySourcePath(t.Context(), queries.FindArtifactFamilyBySourcePathParams{
					OwnerUserID: "user-1",
					SourcePath:  "/work/README.md",
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:   "ListRootArtifactGroupsVisible",
			index:  "idx_artifact_groups_owner_root_hidden",
			seek:   "SEARCH visible USING INDEX idx_artifact_groups_owner_root_hidden (owner_user_id=? AND hidden_from_library_at=?",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run:    func(t *testing.T) { listNoRootArtifactGroups(t, q, 0) },
		},
		{
			name:   "ListRootArtifactGroupsWithHidden",
			index:  "idx_artifact_groups_owner_root_updated",
			seek:   "SEARCH every USING INDEX idx_artifact_groups_owner_root_updated (owner_user_id=?",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run:    func(t *testing.T) { listNoRootArtifactGroups(t, q, 1) },
		},
		{
			name:  "ListArtifactGroupLabelsHiddenSubgroups",
			index: "idx_artifact_groups_root_hidden",
			seek:  "SEARCH h USING INDEX idx_artifact_groups_root_hidden (root_group_id=? AND depth>?)",
			run: func(t *testing.T) {
				rows, err := q.ListArtifactGroupLabels(t.Context(), queries.ListArtifactGroupLabelsParams{
					OwnerUserID: "user-1", GroupIds: []string{"group-1"},
				})
				require.NoError(t, err)
				assert.Empty(t, rows)
			},
		},
		{
			name:   "ListTopLevelArtifactFamilies",
			index:  "idx_artifact_families_owner_top_latest",
			seek:   "SEARCH f USING INDEX idx_artifact_families_owner_top_latest (owner_user_id=?",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run:    func(t *testing.T) { listNoTopLevelArtifactFamilies(t, q, 0) },
		},
		{
			name:  "GetArtifactFamilyByRootGroupPath",
			index: "idx_artifact_families_root_group_path",
			seek:  "SEARCH artifact_families USING INDEX idx_artifact_families_root_group_path (root_group_id=? AND group_relative_path=?)",
			run: func(t *testing.T) {
				_, err := q.GetArtifactFamilyByRootGroupPath(t.Context(), queries.GetArtifactFamilyByRootGroupPathParams{
					OwnerUserID: "user-1", RootGroupID: "root", RelativePath: "desktop/step-1.png",
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "DeleteUnpinnedEmptySubgroup",
			index: "idx_artifact_families_parent_group",
			seek:  "SEARCH f USING COVERING INDEX idx_artifact_families_parent_group (parent_group_id=?)",
			run: func(t *testing.T) {
				deleted, err := q.DeleteUnpinnedEmptySubgroup(t.Context(), queries.DeleteUnpinnedEmptySubgroupParams{
					OwnerUserID: "user-1", ID: "group",
				})
				require.NoError(t, err)
				assert.Zero(t, deleted)
			},
		},
		{
			name:   "ListUnackedTabAttention",
			index:  "idx_tab_attention_unacked",
			seek:   "SCAN tab_attention USING INDEX idx_tab_attention_unacked",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run: func(t *testing.T) {
				rows, err := q.ListUnackedTabAttention(t.Context())
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:   "ListDueTabAttentionSnoozes",
			index:  "idx_tab_attention_snoozed",
			seek:   "SEARCH tab_attention USING INDEX idx_tab_attention_snoozed",
			forbid: "SCAN tab_attention",
			run: func(t *testing.T) {
				rows, err := q.ListDueTabAttentionSnoozes(t.Context(), sqltime.SQLiteNullTimeOf(time.Now()))
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:   "NextTabAttentionSnoozeDeadline",
			index:  "idx_tab_attention_snoozed",
			forbid: "USE TEMP B-TREE FOR ORDER BY",
			run: func(t *testing.T) {
				_, err := q.NextTabAttentionSnoozeDeadline(t.Context())
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "HasAutomationWebhookDeliveryKey",
			index: "idx_automation_webhook_deliveries_dedup",
			seek:  "SEARCH automation_webhook_deliveries USING INDEX idx_automation_webhook_deliveries_dedup (automation_id=? AND event_id=? AND delivery_key=?)",
			run: func(t *testing.T) {
				found, err := q.HasAutomationWebhookDeliveryKey(t.Context(), queries.HasAutomationWebhookDeliveryKeyParams{
					AutomationID: "automation", EventID: "event", DeliveryKey: "delivery",
					Since: sqltime.NewSQLiteTime(time.Unix(0, 0)), Started: leapmuxv1.AutomationWebhookDeliveryStatus_AUTOMATION_WEBHOOK_DELIVERY_STATUS_STARTED,
				})
				require.NoError(t, err)
				assert.False(t, found)
			},
		},
		{
			name:  "GetRunOfTab",
			index: "idx_automation_runs_agent",
			seek:  "SEARCH automation_runs USING INDEX idx_automation_runs_agent (agent_id=?)",
			run: func(t *testing.T) {
				_, err := q.GetRunOfTab(t.Context(), "tab")
				require.ErrorIs(t, err, sql.ErrNoRows)
			},
		},
		{
			name:  "ListRootAgentIDsForResume",
			index: "idx_automation_runs_agent",
			seek:  "SEARCH r USING INDEX idx_automation_runs_agent (agent_id=?)",
			run: func(t *testing.T) {
				_, err := q.ListRootAgentIDsForResume(t.Context())
				require.NoError(t, err)
			},
		},
		{
			name:  "ListOpenRuns",
			index: "idx_automation_runs_open",
			seek:  "SCAN automation_runs USING INDEX idx_automation_runs_open",
			run: func(t *testing.T) {
				rows, err := q.ListOpenRuns(t.Context())
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListOpenRunsOfAutomation",
			index: "idx_automation_runs_open",
			seek:  "SEARCH automation_runs USING INDEX idx_automation_runs_open (automation_id=?)",
			run: func(t *testing.T) {
				rows, err := q.ListOpenRunsOfAutomation(t.Context(), "automation")
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListRunsWithAlert",
			index: "idx_automation_runs_alert",
			seek:  "SEARCH automation_runs USING INDEX idx_automation_runs_alert (automation_id=?)",
			run: func(t *testing.T) {
				rows, err := q.ListRunsWithAlert(t.Context(), "automation")
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListOpenAgentIDsOfAutomation",
			index: "idx_automation_runs_agent",
			seek:  "SEARCH r EXISTS USING INDEX idx_automation_runs_agent (agent_id=?)",
			run: func(t *testing.T) {
				rows, err := q.ListOpenAgentIDsOfAutomation(t.Context(), "automation")
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListOpenTerminalIDsOfAutomation",
			index: "idx_automation_runs_agent",
			seek:  "SEARCH r EXISTS USING INDEX idx_automation_runs_agent (agent_id=?)",
			run: func(t *testing.T) {
				rows, err := q.ListOpenTerminalIDsOfAutomation(t.Context(), "automation")
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
		{
			name:  "ListUsageSessionChildTurns",
			index: "idx_usage_events_parent_session",
			seek:  "SEARCH usage_events USING INDEX idx_usage_events_parent_session",
			run: func(t *testing.T) {
				rows, err := q.ListUsageSessionChildTurns(t.Context(), queries.ListUsageSessionChildTurnsParams{
					AgentProvider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
					ParentSessionID: "parent-session",
				})
				require.NoError(t, err)
				require.Empty(t, rows)
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.run(t)
			plan := explainPlan(t, connection, recorder.query, recorder.args)
			assert.Containsf(t, plan, c.index,
				"%s must seek %s; plan:\n%s\nquery:\n%s", c.name, c.index, plan, recorder.query)
			if c.seek != "" {
				assert.Containsf(t, plan, c.seek,
					"%s must use the index for the root agent row; plan:\n%s\nquery:\n%s", c.name, plan, recorder.query)
			}
			if c.forbid != "" {
				assert.NotContainsf(t, plan, c.forbid,
					"%s must not require %q; plan:\n%s\nquery:\n%s", c.name, c.forbid, plan, recorder.query)
			}
		})
		covered[c.index] = struct{}{}
	}

	// The case list above is hand-written, so it pins the queries somebody already
	// fixed rather than the RULE. This reads every partial index the schema declares
	// and refuses one that no case covers, which is what makes the next index a test
	// failure instead of a silent table scan.
	//
	// An index whose column no query filters on has nothing to pin, so it states that
	// here rather than growing an empty case.
	unpinned := map[string]string{
		// SQLite PROVES parent_agent_id = ? implies IS NOT NULL, so a query rides
		// this index without repeating the term. That inference is exactly what it
		// cannot make for `<> ''`, which is why idx_agents_spawn_span needs its
		// term spelled and this one does not.
		"idx_agents_provisional_spawn":              "a uniqueness constraint for provisional children, enforced on write rather than read",
		"idx_agents_parent":                         "an IS NOT NULL predicate, which an equality term already implies",
		"idx_agents_closed_at":                      "no query filters on closed_at through this index",
		"idx_agents_open_working_dir":               "no query filters on working_dir through this index",
		"idx_agent_input_queue_one_auto_retry_kind": "a uniqueness constraint, enforced on write rather than read",
		"idx_side_chat_turns_running":               "a uniqueness constraint, enforced on write rather than read",
		"idx_worktrees_path":                        "a uniqueness constraint, enforced on write rather than read",
		"idx_worktrees_deleted_at":                  "no query filters on deleted_at through this index",
		"idx_terminals_closed_at":                   "no query filters on closed_at through this index",
		"idx_terminals_open_working_dir":            "no query filters on working_dir through this index",
		"idx_agent_todos_task_id":                   "a uniqueness constraint, enforced on write rather than read",
	}
	for _, index := range partialIndexes(t, connection) {
		if _, ok := covered[index]; ok {
			continue
		}
		if _, ok := unpinned[index]; ok {
			continue
		}
		t.Errorf("partial index %s has no case here: add one that asserts a query seeks it, "+
			"or state in `unpinned` why no query rides it", index)
	}
}

func listNoRootArtifactGroups(t *testing.T, q *queries.Queries, includeHidden int64) {
	t.Helper()
	rows, err := q.ListRootArtifactGroups(t.Context(), queries.ListRootArtifactGroupsParams{
		OwnerUserID: "user-1", IncludeHidden: includeHidden, ExcludeArchived: 1,
		AgentIdsJson: "[]", WorkingDirsJson: "[]", GroupIdsJson: "[]", ArtifactIdsJson: "[]",
		KindsJson: "[]", PageSize: 51,
	})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func listNoTopLevelArtifactFamilies(t *testing.T, q *queries.Queries, includeHidden int64) {
	t.Helper()
	rows, err := q.ListTopLevelArtifactFamilies(t.Context(), queries.ListTopLevelArtifactFamiliesParams{
		OwnerUserID: "user-1", IncludeHidden: includeHidden,
		KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", ArtifactIdsJson: "[]",
		PageSize: 51,
	})
	require.NoError(t, err)
	assert.Empty(t, rows)
}

// partialIndexes reports every partial index the live schema declares, which is
// what keeps the case list above from stopping at the indexes it was written for.
func partialIndexes(t *testing.T, connection *sql.DB) []string {
	t.Helper()

	rows, err := connection.QueryContext(t.Context(),
		"SELECT name FROM sqlite_master WHERE type = 'index' AND sql LIKE '%WHERE%' ORDER BY name")
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.NotEmpty(t, names, "the schema declares partial indexes; a query that finds none is broken")
	return names
}

// explainPlan returns the detail line of every step SQLite plans for one
// statement, joined with newlines.
func explainPlan(t *testing.T, connection *sql.DB, query string, args []any) string {
	t.Helper()

	rows, err := connection.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	require.NoError(t, err)
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		details = append(details, detail)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	return strings.Join(details, "\n")
}

func TestReconcileAgentMessagesUsesCoveringRevisionIndex(t *testing.T) {
	t.Parallel()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))
	recorder := &queryRecorder{DB: connection}
	q := queries.New(recorder)
	for _, seqs := range [][]int64{{1}, {1, 3, 5}} {
		_, err := q.ListMessageRevisions(t.Context(), queries.ListMessageRevisionsParams{AgentID: "agent", Seqs: seqs})
		require.NoError(t, err)
		assert.Contains(t, explainPlan(t, connection, recorder.query, recorder.args), "USING COVERING INDEX idx_messages_revisions")
	}
}

// inequalityIndexPredicate matches one `column <> ”` or `column <> 0` term of a
// partial index predicate.
//
// That family is the whole subject of the sweep below. SQLite PROVES an equality
// term implies `IS NOT NULL`, so an index predicated on that rides without the term
// spelled; it can make no such inference for `<>`, so every query that wants such an
// index must repeat the term itself.
var inequalityIndexPredicate = regexp.MustCompile(`(\w+)\s*<>\s*(''|0)`)

// sqlcStatementMarker matches the `-- name: X :one` line that opens each statement
// of a sqlc query file.
//
// The MARKER alone, with the body sliced between consecutive markers. A single
// pattern that also captured the body had to consume the NEXT marker as its
// terminator, and Go's regexp has no lookahead -- so FindAll resumed past that
// marker and silently skipped every other statement. The sweep still passed, with
// half its subject matter missing.
var sqlcStatementMarker = regexp.MustCompile(`(?m)^--\s*name:\s*(\w+)\s*:\w+`)

// sqlWhereKeyword matches the WHERE keyword on ANY whitespace, not a space alone.
// Two of these indexes put WHERE at the start of its own line, where a
// space-delimited match finds nothing and the index silently leaves the scan.
var sqlWhereKeyword = regexp.MustCompile(`(?i)\sWHERE\s`)

// TestEveryQueryRepeatsThePartialIndexPredicateItNeeds refuses a query that filters
// an inequality-family partial index's column against a parameter and omits the
// index's own term.
//
// This is the RULE the case list above states but cannot enforce. That list is keyed
// by INDEX, so one pinned query marks its index covered and the NEXT query on the
// same column rides no index at all -- a silent whole-table scan, which is how two
// of these drifted before. This is keyed by QUERY, and it is derived from the sqlc
// files rather than hand-written, so a new query inherits the rule.
//
// It is ADDITIVE, not a replacement. A text sweep proves only that the term is
// PRESENT; the EXPLAIN assertions above prove the planner really seeks the index.
//
// Three limits, each deliberate:
//   - It reads the WHERE clause alone. `child_agent_id` also appears in an INSERT
//     column list, an ON CONFLICT assignment and two RETURNING clauses, and a bare
//     "the statement mentions the column" test reports all four.
//   - A query that filters the column against a LITERAL is exempt. `child_agent_id
//     = ”` deliberately selects the rows the index excludes.
//   - It reaches sqlc statements only. A raw SQL string in Go (inputqueue/store.go
//     builds several) is outside it, and the EXPLAIN cases above are what cover
//     those.
func TestEveryQueryRepeatsThePartialIndexPredicateItNeeds(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))

	// Every inequality term the schema declares, by the table it indexes.
	type indexTerm struct{ index, column, predicate string }
	terms := map[string][]indexTerm{}
	rows, err := connection.QueryContext(t.Context(),
		`SELECT name, tbl_name, sql FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL`)
	require.NoError(t, err)
	for rows.Next() {
		var name, table, create string
		require.NoError(t, rows.Scan(&name, &table, &create))
		where := sqlWhereKeyword.FindStringIndex(create)
		if where == nil {
			continue
		}
		for _, match := range inequalityIndexPredicate.FindAllStringSubmatch(create[where[0]:], -1) {
			terms[table] = append(terms[table], indexTerm{index: name, column: match[1], predicate: match[0]})
		}
	}
	require.NoError(t, errors.Join(rows.Err(), rows.Close()))
	require.Len(t, terms, 10, "the schema declares inequality-family partial indexes on ten tables")

	files, err := filepath.Glob(filepath.Join("queries", "*.sql"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "the worker declares sqlc queries; a scan that finds none is broken")

	checked := 0
	for _, file := range files {
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		text := string(body)
		markers := sqlcStatementMarker.FindAllStringSubmatchIndex(text, -1)
		for i, marker := range markers {
			end := len(text)
			if i+1 < len(markers) {
				end = markers[i+1][0]
			}
			name, statement := text[marker[2]:marker[3]], text[marker[1]:end]
			where := whereClauseOf(statement)
			if where == "" {
				continue
			}
			for table, indexTerms := range terms {
				if !queryReadsTable(statement, table) {
					continue
				}
				for _, term := range indexTerms {
					if !filtersColumnByParameter(where, term.column) {
						continue
					}
					checked++
					assert.Containsf(t, squashSpaces(where), term.predicate,
						"%s (%s) filters %s.%s against a parameter, so it wants %s -- "+
							"but it omits that index's own %q term, and SQLite matches a partial "+
							"index SYNTACTICALLY: without the term the query reads the WHOLE table, "+
							"with no error and no warning",
						name, filepath.Base(file), table, term.column, term.index, term.predicate)
				}
			}
		}
	}
	require.Positive(t, checked, "the sweep found no query to check; the scan is broken")
}

// whereClauseOf returns the statement text from its first WHERE to the end, minus a
// trailing RETURNING clause. It answers an empty string for a statement with no WHERE.
func whereClauseOf(statement string) string {
	start := sqlWhereKeyword.FindStringIndex(statement)
	if start == nil {
		return ""
	}
	clause := statement[start[0]:]
	if end := sqlReturningKeyword.FindStringIndex(clause); end != nil {
		clause = clause[:end[0]]
	}
	return clause
}

var sqlReturningKeyword = regexp.MustCompile(`(?i)\sRETURNING\s`)

// queryReadsTable reports whether the statement names the table after FROM, JOIN,
// UPDATE or DELETE FROM -- the four positions that make the table's indexes relevant.
func queryReadsTable(statement, table string) bool {
	for _, keyword := range []string{"FROM ", "JOIN ", "UPDATE ", "INTO "} {
		if regexp.MustCompile(`(?i)\b` + keyword + table + `\b`).MatchString(statement) {
			return true
		}
	}
	return false
}

// filtersColumnByParameter reports whether the WHERE clause compares the column to a
// bound parameter. A comparison against a LITERAL is deliberately excluded: a query
// that asks for `child_agent_id = ”` selects the rows the index excludes.
func filtersColumnByParameter(where, column string) bool {
	return regexp.MustCompile(`(?i)\b` + column + `\s*=\s*(\?|sqlc\.(arg|narg)\()`).MatchString(where)
}

func squashSpaces(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestListLandmarksByAgentIDSelectsStoredKindsAndFailedRows(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))

	for _, id := range []string{"agent-a", "agent-b"} {
		_, err = connection.ExecContext(t.Context(), `INSERT INTO agents (id) VALUES (?)`, id)
		require.NoError(t, err)
	}

	insert := func(id, agentID string, seq int64, kind any, completion any) {
		_, err := connection.ExecContext(t.Context(), `
			INSERT INTO messages (id, agent_id, seq, source, content, content_compression, landmark_kind, completion)
			VALUES (?, ?, ?, 2, X'7B7D', 1, ?, ?)`,
			id, agentID, seq, kind, completion)
		require.NoError(t, err)
	}

	userMsg := int64(leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	turnEnd := int64(leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END)
	complete := int64(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE)
	interrupted := int64(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED)
	failed := int64(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR)

	insert("m1", "agent-a", 1, nil, nil)
	insert("m2", "agent-a", 2, userMsg, nil)
	insert("m3", "agent-a", 3, turnEnd, interrupted)
	insert("m4", "agent-a", 4, nil, failed)
	insert("m5", "agent-a", 5, nil, complete)
	insert("m6", "agent-b", 1, userMsg, nil)

	q := queries.New(connection)
	rows, err := q.ListLandmarksByAgentID(t.Context(), "agent-a")
	require.NoError(t, err)
	require.Len(t, rows, 3)

	assert.Equal(t, int64(2), rows[0].Seq)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, *rows[0].LandmarkKind)
	assert.Nil(t, rows[0].Completion)
	assert.False(t, rows[0].CreatedAt.IsZero())

	assert.Equal(t, int64(3), rows[1].Seq)
	require.NotNil(t, rows[1].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[1].LandmarkKind)
	require.NotNil(t, rows[1].Completion)
	assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, *rows[1].Completion)
	assert.False(t, rows[1].CreatedAt.IsZero())

	assert.Equal(t, int64(4), rows[2].Seq)
	assert.Nil(t, rows[2].LandmarkKind)
	require.NotNil(t, rows[2].Completion)
	assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR, *rows[2].Completion)
	assert.False(t, rows[2].CreatedAt.IsZero())
}
