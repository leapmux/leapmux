package devin

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// devinStoreDDL is the part of the schema of Devin 3000.17.20 that LeapMux reads.
const devinStoreDDL = `
CREATE TABLE sessions (
  id TEXT PRIMARY KEY, working_directory TEXT NOT NULL, backend_type TEXT NOT NULL, model TEXT NOT NULL, agent_mode TEXT NOT NULL,
  created_at INTEGER NOT NULL, last_activity_at INTEGER NOT NULL, title TEXT, hidden INTEGER NOT NULL DEFAULT 0);
CREATE TABLE message_nodes (
  row_id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, node_id INTEGER NOT NULL, parent_node_id INTEGER,
  chat_message TEXT NOT NULL, created_at INTEGER NOT NULL, metadata TEXT, UNIQUE(session_id, node_id));`

func newDevinStore(t *testing.T, home string) *sql.DB {
	t.Helper()
	return agenttest.NewFixtureDB(t, devinStorePath(agent.StoredSessionQuery{HomeDir: home, Getenv: agenttest.FixtureEnv(nil)}), devinStoreDDL)
}

func insertDevinSession(t *testing.T, db *sql.DB, id, dir string, title any, hidden int, updated time.Time) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO sessions VALUES (?, ?, 'windsurf', 'm', 'accept-edits', ?, ?, ?, ?)`, id, dir, updated.Unix(), updated.Unix(), title, hidden)
	require.NoError(t, err)
}

func TestDevinReadsItsSessionStore(t *testing.T) {
	t.Parallel()
	agenttest.RequireReadsSessionStore(t, Registration().Plugin, func(t *testing.T, home, dir string) string {
		insertDevinSession(t, newDevinStore(t, home), "suave-muskox", dir, "Fix the build", 0, time.Now())
		return "suave-muskox"
	})
}

func TestDevinListsTheSessionsThatAUserCanContinue(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "project")
	db := newDevinStore(t, home)
	now := time.Now().UTC().Truncate(time.Second)
	insertDevinSession(t, db, "older", dir, "Older", 0, now.Add(-time.Hour))
	insertDevinSession(t, db, "newer", dir, "Newer", 0, now)
	insertDevinSession(t, db, "untitled", dir, nil, 0, now)
	insertDevinSession(t, db, "empty-title", dir, "", 0, now)
	insertDevinSession(t, db, "hidden", dir, "A side task", 1, now)
	insertDevinSession(t, db, "elsewhere", filepath.Join(home, "other"), "Other", 0, now)
	insertDevinSession(t, db, "below", filepath.Join(dir, "sub"), "Below", 0, now)

	got, err := devinStoredSessions(context.Background(), agent.StoredSessionQuery{WorkingDir: dir, HomeDir: home, Getenv: agenttest.FixtureEnv(nil)})

	require.NoError(t, err)
	require.Equal(t, []string{"newer", "older"}, agenttest.Handles(got))
	assert.Equal(t, "Newer", got[0].Title)
	assert.True(t, got[0].UpdatedAt.Equal(now), "Devin states its times in seconds")
}

func TestDevinSessionStoreAbsenceIsNotAFailure(t *testing.T) {
	t.Parallel()
	got, err := devinStoredSessions(context.Background(), agent.StoredSessionQuery{WorkingDir: "/project", HomeDir: t.TempDir(), Getenv: agenttest.FixtureEnv(nil)})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDevinDataDirectory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	for name, tc := range map[string]struct {
		platform string
		home     string
		env      map[string]string
		want     string
	}{
		"macOS uses the XDG layout": {"darwin", home, nil, filepath.Join(home, ".local", "share", "devin", "cli")},
		"Linux":                     {"linux", home, nil, filepath.Join(home, ".local", "share", "devin", "cli")},
		"XDG_DATA_HOME":             {"linux", home, map[string]string{"XDG_DATA_HOME": data}, filepath.Join(data, "devin", "cli")},
		"a relative XDG_DATA_HOME":  {"linux", home, map[string]string{"XDG_DATA_HOME": "data"}, filepath.Join(home, ".local", "share", "devin", "cli")},
		"Windows":                   {"windows", home, map[string]string{"APPDATA": data}, filepath.Join(data, "devin", "cli")},
		"Windows without APPDATA":   {"windows", home, nil, filepath.Join(home, "AppData", "Roaming", "devin", "cli")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, devinDataDirForPlatform(agent.StoredSessionQuery{HomeDir: tc.home, Getenv: agenttest.FixtureEnv(tc.env)}, tc.platform))
		})
	}
}
