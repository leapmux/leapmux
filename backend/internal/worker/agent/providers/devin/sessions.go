package devin

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// Devin keeps its sessions in one SQLite database, `<data>/devin/cli/sessions.db`. LeapMux opens it for reading only.

// devinSessionsSQL selects the sessions of one working directory that a user can continue. A session gets its title with
// its first prompt, so a session without one holds no conversation. Devin marks the sessions of its own side tasks as
// hidden.
const devinSessionsSQL = `
SELECT id, COALESCE(title, ''), last_activity_at
FROM sessions
WHERE working_directory = ?
  AND hidden = 0
  AND COALESCE(title, '') <> ''
ORDER BY last_activity_at DESC
LIMIT ?`

// devinDataDir returns the data directory of the CLI, or "" when it is unknown. Devin follows the XDG layout on macOS
// too, and it uses the roaming application data on Windows.
func devinDataDir(q agent.StoredSessionQuery) string {
	return devinDataDirForPlatform(q, runtime.GOOS)
}

func devinDataDirForPlatform(q agent.StoredSessionQuery, platform string) string {
	base := q.Env("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home := q.Home()
		switch {
		case platform == "windows" && q.Env("APPDATA") != "":
			base = q.Env("APPDATA")
		case home == "":
			return ""
		case platform == "windows":
			base = filepath.Join(home, "AppData", "Roaming")
		default:
			base = filepath.Join(home, ".local", "share")
		}
	}
	return filepath.Join(base, "devin", "cli")
}

// devinStorePath returns the path of the session database, or "".
func devinStorePath(q agent.StoredSessionQuery) string {
	dir := devinDataDir(q)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "sessions.db")
}

// devinStoredSessions is the Provider.ListStoredSessions of Devin.
func devinStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return sessionstore.Query(ctx, devinStorePath(q), devinSessionsSQL, q, scanDevinSession)
}

// scanDevinSession reads one row. Devin states each time in seconds.
func scanDevinSession(rows *sql.Rows) (agent.StoredSession, bool) {
	var (
		id, title string
		updated   int64
	)
	if err := rows.Scan(&id, &title, &updated); err != nil {
		return agent.StoredSession{}, false
	}
	return agent.StoredSession{
		Handle:    strings.TrimSpace(id),
		Title:     sessionstore.TrimTitle(title),
		UpdatedAt: sessionstore.EpochMillis(updated * 1000),
	}, true
}
