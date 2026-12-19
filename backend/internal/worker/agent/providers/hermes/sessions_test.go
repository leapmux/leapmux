package hermes

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The columns that the query reads, from the schema of Hermes 1.0.5.
const sessionsDDL = `CREATE TABLE sessions (
	id TEXT PRIMARY KEY, source TEXT NOT NULL, chat_id TEXT, parent_session_id TEXT, started_at REAL NOT NULL,
	message_count INTEGER DEFAULT 0, cwd TEXT, title TEXT, last_activity_at REAL,
	archived INTEGER NOT NULL DEFAULT 0, hidden INTEGER NOT NULL DEFAULT 0
)`

type storedRow struct {
	id, source, chat, cwd, title string
	started                      float64
	active                       any
	messages, archived, hidden   int
}

func writeSessions(t *testing.T, home string, rows ...storedRow) {
	t.Helper()
	agenttest.WriteFixtureFile(t, filepath.Join(home, ".keep"), "")
	db := agenttest.NewFixtureDB(t, filepath.Join(home, "state.db"), sessionsDDL)
	for _, row := range rows {
		_, err := db.Exec(`INSERT INTO sessions (id, source, chat_id, cwd, title, started_at, last_activity_at, message_count, archived, hidden) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, row.source, row.chat, row.cwd, row.title, row.started, row.active, row.messages, row.archived, row.hidden)
		require.NoError(t, err)
	}
}

func TestListStoredSessionsReadsTheDatabaseOfHermes(t *testing.T) {
	t.Parallel()
	agenttest.RequireReadsSessionStore(t, Registration().Plugin, func(t *testing.T, home, workingDir string) string {
		writeSessions(t, filepath.Join(home, ".hermes"), storedRow{id: "local-1", source: "local", cwd: workingDir, title: "Fix", started: 1, messages: 2})
		return "local-1"
	})
}

func TestStoredSessionsShowEachConversationOnce(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "project")
	writeSessions(t, filepath.Join(home, ".hermes"),
		storedRow{id: "local-1", source: "local", chat: "local-1", cwd: dir, title: "Before the reset", started: 100, active: 110.0, messages: 2},
		storedRow{id: "seg-2", source: "local", chat: "local-1", cwd: dir, title: "After the reset", started: 200, active: 300.5, messages: 2},
		storedRow{id: "seg-3", source: "local", chat: "local-1", cwd: dir, started: 250, messages: 1},
		storedRow{id: "cli-1", source: "cli", cwd: dir, title: "From the terminal", started: 400, messages: 1},
		storedRow{id: "elsewhere", source: "local", chat: "elsewhere", cwd: filepath.Join(home, "other"), started: 500, messages: 1},
		storedRow{id: "child", source: "subagent", chat: "child", cwd: dir, started: 500, messages: 1},
		storedRow{id: "telegram", source: "telegram", cwd: dir, started: 500, messages: 1},
		storedRow{id: "empty", source: "local", chat: "empty", cwd: dir, started: 500},
		storedRow{id: "archived", source: "local", cwd: dir, started: 500, messages: 1, archived: 1},
		storedRow{id: "hidden", source: "local", cwd: dir, started: 500, messages: 1, hidden: 1},
	)
	sessions, err := hermesProvider{}.ListStoredSessions(t.Context(), agent.StoredSessionQuery{WorkingDir: dir, HomeDir: home, Getenv: agenttest.FixtureEnv(nil)})
	require.NoError(t, err)
	assert.Equal(t, []agent.StoredSession{
		{Handle: "cli-1", Title: "From the terminal", UpdatedAt: time.Unix(400, 0)},
		{Handle: "local-1", Title: "After the reset", UpdatedAt: time.UnixMilli(300_500)},
	}, sessions)
}

func TestAProfileWithoutADatabaseHasNoSessions(t *testing.T) {
	t.Parallel()
	sessions, err := hermesProvider{}.ListStoredSessions(t.Context(), agent.StoredSessionQuery{WorkingDir: t.TempDir(), HomeDir: t.TempDir(), Getenv: agenttest.FixtureEnv(nil)})
	require.NoError(t, err)
	assert.Empty(t, sessions)
}

func TestProfileHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(home, ".hermes")
	query := func(env map[string]string) agent.StoredSessionQuery {
		return agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(env)}
	}
	// On Windows the default home is in LOCALAPPDATA, so state the home there.
	plain := query(map[string]string{"HERMES_HOME": root})
	assert.Equal(t, root, profileHome(plain))
	for content, want := range map[string]string{
		"work\n": filepath.Join(root, "profiles", "work"), byteOrderMark + "work": filepath.Join(root, "profiles", "work"),
		"default": root, "": root, "../other": root, "..": root, ".": root, "a/b": root,
	} {
		agenttest.WriteFixtureFile(t, filepath.Join(root, "active_profile"), content)
		assert.Equal(t, want, profileHome(plain), "%q", content)
	}
	agenttest.WriteFixtureFile(t, filepath.Join(root, "active_profile"), "work")
	stated := filepath.Join(root, "profiles", "stated")
	assert.Equal(t, stated, profileHome(query(map[string]string{"HERMES_HOME": stated})), "a home that states a profile is final")
}

func TestEpochSeconds(t *testing.T) {
	t.Parallel()
	assert.True(t, epochSeconds(0).IsZero())
	assert.True(t, epochSeconds(-1).IsZero())
	assert.Equal(t, time.UnixMilli(1500), epochSeconds(1.5))
}
