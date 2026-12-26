package grok

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestReadNotes(t *testing.T) {
	t.Parallel()
	const (
		// The program wrote both forms, with a fake model.
		observation = "---\nschema_version: 2\ntype: project\ntopic_hint: \"test database\"\nkeywords: [\"database\",\"port\"]\naliases: []\nsession_id: \"s\"\nfrom_turn: 1\n---\n\n# The test database of payments-api needs port 5433.\n\nFound while the tests failed.\n"
		short       = "---\nschema_version: 2\ntype: user\ntopic_hint: null\n---\n\n# The user prefers small commits.\n"
		topic       = "# Test database\nHow the tests reach the database.\n\n## Port\n- The test database of payments-api needs port 5433.\n"
	)
	const workspace = ".grok/memory-v2/workspaces/payments-api-570a83df/"
	topicNote := func(id, folder string, ofUser bool) agent.Note {
		return agent.Note{ID: id, Title: "Test database", Text: "How the tests reach the database.\n\n## Port\n- The test database of payments-api needs port 5433.", Folder: folder, OfUser: ofUser}
	}
	repository := func(home, scope, key string) func(*testing.T) {
		return func(t *testing.T) {
			dir := filepath.Join(home, filepath.FromSlash(scope))
			require.NoError(t, os.MkdirAll(dir, 0o755))
			db, err := sqlitedb.Open(filepath.Join(dir, "memory_state.sqlite"), sqlitedb.Config{})
			require.NoError(t, err)
			_, err = db.Exec("CREATE TABLE memory_v2_server_store (id INTEGER PRIMARY KEY CHECK (id = 1), repo_key TEXT NOT NULL)")
			require.NoError(t, err)
			_, err = db.Exec("INSERT INTO memory_v2_server_store VALUES (1, ?)", key)
			require.NoError(t, err)
			require.NoError(t, db.Close())
		}
	}
	agenttest.RunNoteReader(t, Registration(), map[string]func(string) agenttest.NoteCase{
		"topics and observations": func(home string) agenttest.NoteCase {
			payments, other := filepath.Join(home, "payments"), filepath.Join(home, "other")
			return agenttest.NoteCase{
				Files: map[string]string{
					".grok/memory-v2/global/topics/test-database.md": topic, ".grok/memory-v2/global/MEMORY.md": "index",
					workspace + "topics/test-database.md": topic, workspace + "observations/_inbox/s__n000.md": observation,
					workspace + "observations/_inbox/s__n001.md": short, workspace + "archive/batch_dream_1/s__n002.md": observation,
				},
				Prepare:   repository(home, workspace, "Acme/payments-api"),
				Checkouts: [][]string{{other}, {}, {payments, filepath.Join(home, "tree")}},
				RepositoryKeys: map[string]string{
					other: "github.com/evil-acme/payments-api", payments: "github.com/acme/payments-api",
				},
				Want: []agent.Note{
					topicNote(".grok/memory-v2/global/topics/test-database.md", "", true),
					topicNote(workspace+"topics/test-database.md", payments, false),
					{ID: workspace + "observations/_inbox/s__n000.md", Title: "The test database of payments-api needs port 5433.", Text: "Found while the tests failed.", Folder: payments},
					{ID: workspace + "observations/_inbox/s__n001.md", Title: "The user prefers small commits.", Text: "The user prefers small commits.", Folder: payments, OfUser: true},
				},
			}
		},
		"two repositories with this name, and another home folder": func(home string) agenttest.NoteCase {
			scope := "grok/memory-v2/workspaces/x-1/"
			a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
			return agenttest.NoteCase{
				Files: map[string]string{scope + "topics/test-database.md": topic}, Prepare: repository(home, scope, "acme/x"),
				Env: []string{"GROK_HOME=" + filepath.Join(home, "grok")}, Checkouts: [][]string{{a}, {b}},
				RepositoryKeys: map[string]string{a: "github.com/acme/x", b: "gitlab.com/acme/x"},
				Want:           []agent.Note{topicNote(scope+"topics/test-database.md", "", false)},
			}
		},
		"an observation of another version": func(string) agenttest.NoteCase {
			return agenttest.NoteCase{Files: map[string]string{
				workspace + "topics/test-database.md": topic, workspace + "observations/_inbox/a.md": "---\nschema_version: 3\n---\n# x",
			}, Unknown: true}
		},
	})
}
