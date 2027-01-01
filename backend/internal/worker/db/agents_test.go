package db_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	queries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestAdvanceAgentReadPosition(t *testing.T) {
	t.Parallel()

	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))

	_, err = connection.ExecContext(t.Context(), `INSERT INTO agents (id, message_seq_hwm) VALUES ('agent-1', 10)`)
	require.NoError(t, err)

	q := queries.New(connection)
	baseTime := time.Date(2026, 11, 26, 13, 0, 0, 0, time.UTC)

	steps := []struct {
		seq     int64
		at      time.Time
		wantSeq int64
	}{
		{seq: 4, at: baseTime.Add(1 * time.Minute), wantSeq: 4},
		{seq: 2, at: baseTime.Add(2 * time.Minute), wantSeq: 4},
		{seq: 50, at: baseTime.Add(3 * time.Minute), wantSeq: 10},
		{seq: 0, at: baseTime.Add(4 * time.Minute), wantSeq: 10},
	}

	for _, step := range steps {
		at := step.at
		rows, err := q.AdvanceAgentReadPosition(t.Context(), queries.AdvanceAgentReadPositionParams{
			Seq:    step.seq,
			ReadAt: sqltime.NewSQLiteNullTime(&at),
			ID:     "agent-1",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), rows)

		agentRow, err := q.GetAgentByID(t.Context(), "agent-1")
		require.NoError(t, err)
		assert.Equal(t, step.wantSeq, agentRow.ReadSeq)
		require.True(t, agentRow.ReadAt.Valid)
		assert.True(t, agentRow.ReadAt.Time.Equal(at), "expected read_at %v, got %v", at, agentRow.ReadAt.Time)
	}

	later := baseTime.Add(5 * time.Minute)
	rows, err := q.AdvanceAgentReadPosition(t.Context(), queries.AdvanceAgentReadPositionParams{
		Seq:    5,
		ReadAt: sqltime.NewSQLiteNullTime(&later),
		ID:     "unknown-agent",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), rows)
}

func TestUpdateAgentSessionHandlePreservesSessionStartSeq(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, q := openMigratedWorkerDB(t)
	require.NoError(t, q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:                     "agent-1",
		WorkingDir:             t.TempDir(),
		AgentProvider:          leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		PendingResumeSessionID: "pending",
	}))
	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-1",
	}))
	_, err := q.CreateMessage(ctx, queries.CreateMessageParams{
		ID:                             "user-1",
		AgentID:                        "agent-1",
		AgentSessionID:                 "session-uuid-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:                        []byte(`{"content":"hi"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SpanLines:                      "[]",
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now().UTC()),
	})
	require.NoError(t, err)

	require.NoError(t, q.UpdateAgentSessionHandle(ctx, queries.UpdateAgentSessionHandleParams{
		ResumeHandle: "/moved/s1.jsonl",
		ID:           "agent-1",
	}))

	agentRow, err := q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "session-uuid-1", agentRow.AgentSessionID, "UpdateAgentSessionHandle must leave immutable agent_session_id untouched")
	assert.Equal(t, "/moved/s1.jsonl", agentRow.ResumeHandle)
	assert.Empty(t, agentRow.PendingResumeSessionID)
	assert.Zero(t, agentRow.SessionStartSeq, "UpdateAgentSessionHandle must not advance session_start_seq")

	hasUser, err := q.HasUserMessages(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, hasUser, "HasUserMessages must stay true after a handle-only update")

	// Replacing agent_session_id clears stale resume_handle, while re-confirming the same ID keeps it.
	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-1",
	}))
	agentRow, err = q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "/moved/s1.jsonl", agentRow.ResumeHandle, "same-session UpdateAgentSessionID must keep resume_handle")

	require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{
		ID:             "agent-1",
		AgentSessionID: "session-uuid-2",
	}))
	agentRow, err = q.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, "session-uuid-2", agentRow.AgentSessionID)
	assert.Empty(t, agentRow.ResumeHandle, "new session ID must clear stale resume_handle")
}

func TestAgentRepositoryRoleInstructionsCheck(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, q := openMigratedWorkerDB(t)
	dir := t.TempDir()

	// Repository role without instructions is rejected by the CHECK constraint.
	err := q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:            "repo-null",
		WorkingDir:    dir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		RoleID:        "repository:Reviewer",
	})
	require.Error(t, err)

	// Non-repository role with repository_role_instructions is rejected.
	err = q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:                         "user-with-instr",
		WorkingDir:                 dir,
		AgentProvider:              leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		RoleID:                     "user-role-1",
		RepositoryRoleInstructions: sql.NullString{String: "rules", Valid: true},
	})
	require.Error(t, err)

	// No role with repository_role_instructions is rejected.
	err = q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:                         "none-with-instr",
		WorkingDir:                 dir,
		AgentProvider:              leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		RepositoryRoleInstructions: sql.NullString{String: "", Valid: true},
	})
	require.Error(t, err)

	// Repository role with empty (non-NULL) instructions is accepted.
	require.NoError(t, q.CreateAgent(ctx, queries.CreateAgentParams{
		ID:                         "repo-empty",
		WorkingDir:                 dir,
		AgentProvider:              leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		RoleID:                     "repository:Reviewer",
		RepositoryRoleInstructions: sql.NullString{String: "", Valid: true},
	}))
	row, err := q.GetAgentByID(ctx, "repo-empty")
	require.NoError(t, err)
	assert.Equal(t, "repository:Reviewer", row.RoleID)
	assert.True(t, row.RepositoryRoleInstructions.Valid)
	assert.Empty(t, row.RepositoryRoleInstructions.String)

	// SetAgentRole enforces the same invariant in both directions.
	require.Error(t, q.SetAgentRole(ctx, queries.SetAgentRoleParams{
		ID:     "repo-empty",
		RoleID: "repository:Other",
	}))
	require.NoError(t, q.SetAgentRole(ctx, queries.SetAgentRoleParams{
		ID:     "repo-empty",
		RoleID: "",
	}))
	row, err = q.GetAgentByID(ctx, "repo-empty")
	require.NoError(t, err)
	assert.Empty(t, row.RoleID)
	assert.False(t, row.RepositoryRoleInstructions.Valid)
}

func TestAgentRestartResumeIntent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	for _, operation := range []string{"confirm", "clear", "close", "replace", "move"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			_, q := openMigratedWorkerDB(t)
			const id = "root"
			handle, fileID := "thread-a", ""
			if operation != "confirm" {
				handle, fileID = "/a.jsonl", "thread-a"
			}
			require.NoError(t, q.CreateAgent(ctx, queries.CreateAgentParams{ID: id, AgentProvider: provider, PendingResumeSessionID: handle, SelectedFileSessionID: fileID, Resumed: 1}))
			read := func() queries.Agent { t.Helper(); a, err := q.GetAgentByID(ctx, id); require.NoError(t, err); return a }
			for range 2 {
				require.NoError(t, q.SetAgentStartupError(ctx, queries.SetAgentStartupErrorParams{ID: id, StartupError: "launch failed"}))
				a := read()
				require.Empty(t, a.PendingResumeSessionID)
				require.Equal(t, handle, a.FailedResumeHandle)
				require.Equal(t, fileID, a.SelectedFileSessionID)
				for _, key := range []string{handle, "thread-a"} {
					open, err := q.HasOpenAgentForNativeSession(ctx, queries.HasOpenAgentForNativeSessionParams{AgentProvider: provider, SessionID: key, TargetAgentID: "other"})
					require.NoError(t, err)
					assert.False(t, open)
				}
			}
			claim := func(key string, want int64) {
				t.Helper()
				n, err := q.ClaimFailedAgentResume(ctx, queries.ClaimFailedAgentResumeParams{ID: id, Handle: key, SelectedFileSessionID: fileID})
				require.NoError(t, err)
				require.Equal(t, want, n)
			}
			archive := func(set bool) {
				t.Helper()
				n, err := q.SetAgentWorkspaceArchived(ctx, queries.SetAgentWorkspaceArchivedParams{ID: id, WorkspaceArchived: set})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}
			setID := func(value string) {
				t.Helper()
				require.NoError(t, q.UpdateAgentSessionID(ctx, queries.UpdateAgentSessionIDParams{ID: id, AgentSessionID: value}))
			}
			claim("stale", 0)
			archive(true)
			claim(handle, 0)
			require.Equal(t, handle, read().FailedResumeHandle)
			archive(false)
			switch operation {
			case "close":
				_, err := q.CloseAgent(ctx, id)
				require.NoError(t, err)
				claim(handle, 0)
			case "clear":
				setID("")
				claim(handle, 0)
			default:
				claim(handle, 1)
				claim(handle, 0)
				n, err := q.SetAgentRestartError(ctx, queries.SetAgentRestartErrorParams{ID: id, StartupError: "again"})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				require.Equal(t, handle, read().PendingResumeSessionID)
				setID("thread-a")
				mark := func(session string, want int64) {
					t.Helper()
					n, err := q.MarkAgentRestartResume(ctx, queries.MarkAgentRestartResumeParams{ID: id, SessionID: session})
					require.NoError(t, err)
					require.Equal(t, want, n)
				}
				mark("stale", 0)
				archive(true)
				mark("thread-a", 0)
				archive(false)
				mark("thread-a", 1)
				setID("thread-a")
				assert.True(t, read().RestartResume)
				if operation == "move" {
					require.NoError(t, q.UpdateAgentSessionHandle(ctx, queries.UpdateAgentSessionHandleParams{ID: id, ResumeHandle: "/new.jsonl"}))
					assert.Equal(t, "/new.jsonl", read().ResumeHandle)
					assert.True(t, read().RestartResume)
				}
				if operation == "replace" {
					setID("thread-b")
				} else {
					setID("")
				}
			}
			a := read()
			assert.False(t, a.RestartResume)
			assert.Empty(t, a.FailedResumeHandle)
			assert.Empty(t, a.SelectedFileSessionID)
			assert.Empty(t, a.PendingResumeSessionID)
		})
	}
	for _, other := range [][2]string{{"thread-a", ""}, {"/b.jsonl", "thread-a"}, {"/a.jsonl", "thread-b"}} {
		for _, reverse := range []bool{false, true} {
			_, q := openMigratedWorkerDB(t)
			insert := func(id string, pair [2]string) error {
				return q.CreateAgent(ctx, queries.CreateAgentParams{ID: id, AgentProvider: provider, PendingResumeSessionID: pair[0], SelectedFileSessionID: pair[1]})
			}
			first, second := [2]string{"/a.jsonl", "thread-a"}, other
			if reverse {
				first, second = second, first
			}
			require.NoError(t, insert("first", first))
			require.ErrorContains(t, insert("second", second), "UNIQUE")
			require.NoError(t, q.SetAgentStartupError(ctx, queries.SetAgentStartupErrorParams{ID: "first", StartupError: "failed"}))
			require.NoError(t, insert("second", second))
		}
	}
}

// The ids sort in the reverse order of the depths, so an order by id alone
// returns a child before its parent.
func TestListAgentDescendantsForResumeReturnsParentsFirst(t *testing.T) {
	t.Parallel()

	connection, q := openMigratedWorkerDB(t, "root", "other-root")
	_, err := connection.ExecContext(t.Context(), `INSERT INTO agents (id, parent_agent_id) VALUES
		('c-child', 'root'), ('d-child', 'root'), ('b-grandchild', 'd-child'), ('a-great-grandchild', 'b-grandchild'),
		('other-child', 'other-root')`)
	require.NoError(t, err)

	parent := func(id string) sql.NullString { return sql.NullString{String: id, Valid: true} }
	descendants, err := q.ListAgentDescendantsForResume(t.Context(), parent("root"))
	require.NoError(t, err)
	assert.Equal(t, []queries.ListAgentDescendantsForResumeRow{
		{ID: "c-child", ParentAgentID: parent("root")},
		{ID: "d-child", ParentAgentID: parent("root")},
		{ID: "b-grandchild", ParentAgentID: parent("d-child")},
		{ID: "a-great-grandchild", ParentAgentID: parent("b-grandchild")},
	}, descendants)

	descendants, err = q.ListAgentDescendantsForResume(t.Context(), parent("a-great-grandchild"))
	require.NoError(t, err)
	assert.Empty(t, descendants)
}
