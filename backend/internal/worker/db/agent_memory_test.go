package db_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// memoryRecord is what the database says about the present session of "agent".
type memoryRecord struct {
	session, startText string
	objects            []string
}

type agentMemoryStore struct {
	*db.Queries
	t        *testing.T
	database *sql.DB
}

func newAgentMemoryStore(t *testing.T) agentMemoryStore {
	t.Helper()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	s := agentMemoryStore{Queries: db.New(database), t: t, database: database}
	require.NoError(t, s.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}))
	return s
}

// begin records a session that starts, as the Worker does before a launch and before a clear.
func (s agentMemoryStore) begin(startText string, objects ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	require.NoError(s.t, s.DeleteStartingMemoryObjects(ctx, "agent"))
	require.NoError(s.t, s.DeleteStartingMemorySession(ctx, "agent"))
	require.NoError(s.t, s.PutStartingMemorySession(ctx, db.PutStartingMemorySessionParams{AgentID: "agent", StartText: startText}))
	for _, object := range objects {
		require.NoError(s.t, s.PutStartingMemoryObject(ctx, db.PutStartingMemoryObjectParams{AgentID: "agent", ObjectID: object, StartChangeID: sql.NullString{String: "c", Valid: true}}))
	}
}

func (s agentMemoryStore) report(sessionID string) {
	s.t.Helper()
	require.NoError(s.t, s.UpdateAgentSessionID(s.t.Context(), db.UpdateAgentSessionIDParams{ID: "agent", AgentSessionID: sessionID}))
}

func (s agentMemoryStore) present() memoryRecord {
	s.t.Helper()
	session, err := s.GetPresentMemorySession(s.t.Context(), "agent")
	require.NoError(s.t, err)
	rows, err := s.ListPresentMemoryObjects(s.t.Context(), "agent")
	require.NoError(s.t, err)
	record := memoryRecord{session: session.AgentSessionID, startText: session.StartText}
	for _, row := range rows {
		assert.Equal(s.t, session.AgentSessionID, row.AgentSessionID)
		record.objects = append(record.objects, row.ObjectID)
	}
	return record
}

func (s agentMemoryStore) sessions() []string {
	s.t.Helper()
	rows, err := s.database.QueryContext(s.t.Context(), "SELECT agent_session_id FROM agent_memory_sessions WHERE agent_id = 'agent' ORDER BY agent_session_id")
	require.NoError(s.t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(s.t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(s.t, rows.Err())
	return out
}

func TestAgentMemory_TheRecordFollowsTheSession(t *testing.T) {
	t.Parallel()
	s := newAgentMemoryStore(t)
	assert.Equal(t, memoryRecord{}, s.present(), "an agent without a session")

	s.begin("one", "memory/a")
	want := memoryRecord{startText: "one", objects: []string{"memory/a"}}
	assert.Equal(t, want, s.present(), "the program did not report an ID yet")
	s.report("s1")
	want.session = "s1"
	assert.Equal(t, want, s.present())
	assert.Equal(t, []string{"s1"}, s.sessions(), "the ID moves the record")

	holds, unknown := leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_HOLDS, leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_UNKNOWN
	for _, object := range []string{"memory/a", "memory/later"} {
		require.NoError(t, s.PutMemoryBlockObject(t.Context(), db.PutMemoryBlockObjectParams{AgentID: "agent", ObjectID: object, BlockState: &holds, BlockChangeID: sql.NullString{String: "c2", Valid: true}, BlockInputID: "in"}))
	}
	require.NoError(t, s.PutMemoryQuestion(t.Context(), db.PutMemoryQuestionParams{AgentID: "agent", ObjectID: "question/q"}))
	s.report("s1-renamed")
	want.session, want.objects = "s1-renamed", []string{"memory/a", "question/q"}
	assert.Equal(t, want, s.present(), "the program changed the ID by itself, so nobody knows whether the conversation is the same")
	rows, err := s.ListPresentMemoryObjects(t.Context(), "agent")
	require.NoError(t, err)
	assert.Equal(t, db.AgentMemoryObject{AgentID: "agent", AgentSessionID: "s1-renamed", ObjectID: "memory/a", StartChangeID: sql.NullString{String: "c", Valid: true}}, rows[0], "the process keeps its system prompt")
	assert.Equal(t, &unknown, rows[1].BlockState, "the question waits also in the new session")
	assert.Equal(t, []string{"s1", "s1-renamed"}, s.sessions())

	// A clear without a start text: the mark says that the new session knows nothing.
	s.begin("")
	assert.Equal(t, memoryRecord{}, s.present(), "the new session counts before its ID is there")
	s.report("s2")
	assert.Equal(t, memoryRecord{session: "s2"}, s.present(), "nothing of the cleared session came along")

	s.report("s1")
	assert.Equal(t, memoryRecord{session: "s1", startText: "one", objects: []string{"memory/a", "memory/later", "question/q"}}, s.present(), "a known session keeps its own record")

	// A session that starts replaces an older record with the same ID.
	s.begin("again", "memory/b")
	s.report("s2")
	assert.Equal(t, memoryRecord{session: "s2", startText: "again", objects: []string{"memory/b"}}, s.present())
}

func TestAgentMemory_AnAbsentRecordStaysAbsent(t *testing.T) {
	t.Parallel()
	s := newAgentMemoryStore(t)
	s.report("s1")
	s.report("s2")
	assert.Equal(t, memoryRecord{session: "s2"}, s.present())
	assert.Empty(t, s.sessions())
}

// A tab that continues a chosen session has its ID before the program confirms it.
func TestAgentMemory_AChosenSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ pending, fromFile string }{
		"by its ID": {pending: "s1"},
		"by a file": {pending: "/sessions/s1.jsonl", fromFile: "s1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newAgentMemoryStore(t)
			_, err := s.database.ExecContext(t.Context(), "UPDATE agents SET pending_resume_session_id = ?, selected_file_session_id = ? WHERE id = 'agent'", tc.pending, tc.fromFile)
			require.NoError(t, err)
			_, err = s.database.ExecContext(t.Context(), "INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text) VALUES ('agent', 's1', 'one')")
			require.NoError(t, err)
			assert.Equal(t, memoryRecord{session: "s1", startText: "one"}, s.present())
			s.report("s2")
			assert.Equal(t, memoryRecord{session: "s2", startText: "one"}, s.present(), "the program continued the session under a new ID")
		})
	}
}

func TestAgentMemory_ASubagentHasNoRecord(t *testing.T) {
	t.Parallel()
	s := newAgentMemoryStore(t)
	s.begin("one", "memory/a")
	require.NoError(t, s.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child", ParentAgentID: sql.NullString{String: "agent", Valid: true}, SpawnSpanID: "span", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	n, err := s.BindChildSessionID(t.Context(), db.BindChildSessionIDParams{ID: "child", AgentSessionID: "c1"})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	assert.Equal(t, memoryRecord{startText: "one", objects: []string{"memory/a"}}, s.present())
}
