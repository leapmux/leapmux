package hermes

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// Stored sessions.
//
// Hermes keeps the sessions of a profile in the SQLite database `state.db` of the
// profile home. The gateway could list them too, but a list for the picker must
// not start a gateway.
//
// One conversation can have several rows: a reset and a compression that rotates
// the conversation each start a new row. `chat_id` holds the id that clients use
// for all of them. An older row without it is its own conversation.

// storedSessionsSQL selects the conversations of one directory that a local
// client can resume. The source `subagent` marks a child, and a messaging platform
// has its own sources. A row without messages is a window that nobody used.
const storedSessionsSQL = `
SELECT COALESCE(NULLIF(chat_id, ''), id) AS conversation,
       COALESCE((SELECT newest.title FROM sessions newest
                 WHERE COALESCE(NULLIF(newest.chat_id, ''), newest.id) = COALESCE(NULLIF(sessions.chat_id, ''), sessions.id)
                   AND COALESCE(newest.title, '') <> ''
                 ORDER BY newest.started_at DESC LIMIT 1), ''),
       MAX(COALESCE(last_activity_at, started_at)) AS updated
FROM sessions
WHERE cwd = ?
  AND source IN ('local', 'cli', 'tui', 'gui', 'desktop')
  AND hidden = 0 AND archived = 0 AND message_count > 0
GROUP BY conversation
ORDER BY updated DESC
LIMIT ?`

// storedSessions lists the conversations of the query's directory.
func storedSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	home := profileHome(q)
	if home == "" {
		return nil, nil
	}
	return sessionstore.Query(ctx, filepath.Join(home, "state.db"), storedSessionsSQL, q, scanStoredSession)
}

func scanStoredSession(rows *sql.Rows) (agent.StoredSession, bool) {
	var (
		id      string
		title   string
		updated float64
	)
	if rows.Scan(&id, &title, &updated) != nil || strings.TrimSpace(id) == "" {
		return agent.StoredSession{}, false
	}
	return agent.StoredSession{Handle: id, Title: sessionstore.TrimTitle(title), UpdatedAt: epochSeconds(updated)}, true
}

func epochSeconds(seconds float64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.UnixMicro(int64(seconds * 1e6))
}

// byteOrderMark can start a file that an editor on Windows wrote.
const byteOrderMark = "\uFEFF"

// profileHome returns the home of the profile that a plain `hermes` command uses:
// HERMES_HOME, or the default home, and in either one the profile that `hermes
// profile use` selected.
func profileHome(q agent.StoredSessionQuery) string {
	root := defaultHome(q)
	if root == "" || filepath.Base(filepath.Dir(root)) == "profiles" {
		return root
	}
	raw, err := regularfile.Read(filepath.Join(root, "active_profile"), regularfile.ConfigLimit)
	if err != nil {
		return root
	}
	name := strings.TrimSpace(strings.TrimPrefix(string(raw), byteOrderMark))
	if name == "" || name == "default" || name != filepath.Base(name) || name == ".." || name == "." {
		return root
	}
	return filepath.Join(root, "profiles", name)
}

func defaultHome(q agent.StoredSessionQuery) string {
	if runtime.GOOS == "windows" && strings.TrimSpace(q.Env("HERMES_HOME")) == "" {
		if local := strings.TrimSpace(q.Env("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "hermes")
		}
	}
	return sessionstore.HomeDirFromEnv(q, "HERMES_HOME", ".hermes")
}
