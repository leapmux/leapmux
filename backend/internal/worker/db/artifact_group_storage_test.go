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
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// artifactGroupFixture holds one tree: root > app > nested, and the sibling
// app-v2 whose path starts with the same letters as app.
type artifactGroupFixture struct {
	connection *sql.DB
	q          *db.Queries
	created    sqltime.SQLiteTime
}

func newArtifactGroupFixture(t *testing.T) artifactGroupFixture {
	t.Helper()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(t.Context(), connection))
	f := artifactGroupFixture{
		connection: connection, q: db.New(connection),
		created: sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
	f.group(t, "root", "", "", 0)
	f.group(t, "app", "root", "app", 1)
	f.group(t, "nested", "app", "app/nested", 2)
	f.group(t, "app-v2", "root", "app-v2", 1)
	require.NoError(t, f.q.CreateArtifactSnapshot(t.Context(), db.CreateArtifactSnapshotParams{
		ID: "snapshot", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, SchemaVersion: 1,
		MediaType: "text/markdown", Source: []byte("x"),
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, UncompressedSize: 1,
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}))
	return f
}

func (f artifactGroupFixture) group(t *testing.T, id, parent, path string, depth int64) {
	t.Helper()
	require.NoError(t, f.q.CreateArtifactGroup(t.Context(), db.CreateArtifactGroupParams{
		ID: id, OwnerUserID: "user", ParentGroupID: sql.NullString{String: parent, Valid: parent != ""},
		RootGroupID: "root", Depth: depth, RelativePath: path, Title: id, CreatedAt: f.created,
	}))
}

func (f artifactGroupFixture) artifact(t *testing.T, id, parent, path string, created sqltime.SQLiteTime) {
	t.Helper()
	require.NoError(t, f.q.CreateArtifactFamily(t.Context(), db.CreateArtifactFamilyParams{
		ID: id, OwnerUserID: "user", ParentGroupID: sql.NullString{String: parent, Valid: true},
		RootGroupID: "root", GroupRelativePath: path, CreatedAt: created,
	}))
	f.revise(t, id, id+"-v1", created)
}

func (f artifactGroupFixture) revise(t *testing.T, family, revision string, created sqltime.SQLiteTime) {
	t.Helper()
	_, err := f.q.AppendArtifactRevision(t.Context(), db.AppendArtifactRevisionParams{
		ID: revision, ArtifactID: family, SnapshotID: "snapshot", Title: revision, CreatedAt: created,
	})
	require.NoError(t, err)
}

func (f artifactGroupFixture) updatedAt(t *testing.T, id string) time.Time {
	t.Helper()
	row, err := f.q.GetArtifactGroupByID(t.Context(), db.GetArtifactGroupByIDParams{OwnerUserID: "user", ID: id})
	require.NoError(t, err)
	return row.UpdatedAt.Time
}

func TestArtifactRevisionMovesUpdatedAtOfEachContainingGroup(t *testing.T) {
	t.Parallel()
	f := newArtifactGroupFixture(t)
	later := sqltime.NewSQLiteTime(f.created.Add(time.Hour))
	f.artifact(t, "leaf", "nested", "app/nested/leaf.md", later)

	for _, id := range []string{"root", "app", "nested"} {
		assert.Equal(t, later.Time, f.updatedAt(t, id), id)
	}
	assert.Equal(t, f.created.Time, f.updatedAt(t, "app-v2"), "a sibling with a common name prefix stays unchanged")

	f.revise(t, "leaf", "leaf-v2", f.created)
	assert.Equal(t, later.Time, f.updatedAt(t, "root"), "an older revision never moves the time back")
}

func TestArtifactGroupRowsRefuseInconsistentTrees(t *testing.T) {
	t.Parallel()
	f := newArtifactGroupFixture(t)
	later := sqltime.NewSQLiteTime(f.created.Add(time.Hour))
	f.artifact(t, "leaf", "app", "app/leaf.md", later)

	for name, statement := range map[string]string{
		"a subgroup without a path":          `UPDATE artifact_groups SET relative_path = '' WHERE id = 'app'`,
		"a subgroup that is its own root":    `UPDATE artifact_groups SET root_group_id = 'app' WHERE id = 'app'`,
		"a root with a path":                 `UPDATE artifact_groups SET relative_path = 'x' WHERE id = 'root'`,
		"a depth past the limit":             `UPDATE artifact_groups SET depth = 9 WHERE id = 'nested'`,
		"a retained subgroup":                `UPDATE artifact_groups SET retained_in_library = 1 WHERE id = 'app'`,
		"two subgroups with one path":        `UPDATE artifact_groups SET relative_path = 'app' WHERE id = 'app-v2'`,
		"a retained grouped artifact":        `UPDATE artifact_families SET retained_in_library = 1 WHERE id = 'leaf'`,
		"a grouped artifact without a path":  `UPDATE artifact_families SET group_relative_path = '' WHERE id = 'leaf'`,
		"a standalone artifact with a path":  `UPDATE artifact_families SET parent_group_id = NULL WHERE id = 'leaf'`,
		"a grouped artifact without a group": `UPDATE artifact_families SET parent_group_id = 'absent' WHERE id = 'leaf'`,
	} {
		_, err := f.connection.ExecContext(t.Context(), statement)
		assert.Error(t, err, name)
	}
}

func TestExpiredArtifactGroupSweepKeepsATreeWithOnePin(t *testing.T) {
	t.Parallel()
	pins := map[string]string{
		"a tab on a nested group":         `INSERT INTO artifact_group_tab_refs (user_id, tab_id, group_id) VALUES ('user', 'tab', 'nested')`,
		"a message on the root group":     `INSERT INTO artifact_group_message_refs (message_id, block_locator, group_id) VALUES ('message', 'published', 'root')`,
		"a tab on a nested artifact":      `INSERT INTO artifact_tab_refs (user_id, tab_id, revision_id) VALUES ('user', 'tab', 'leaf-v1')`,
		"a message on a nested artifact":  `INSERT INTO artifact_message_refs (message_id, block_locator, revision_id) VALUES ('message', 'group-preview:0', 'leaf-v1')`,
		"a recent change of a subgroup":   `UPDATE artifact_groups SET updated_at = '2026-01-20T00:00:00.000Z' WHERE id = 'app-v2'`,
		"a recent revision of an item":    `UPDATE artifact_revisions SET created_at = '2026-01-20T00:00:00.000Z' WHERE id = 'leaf-v1'`,
		"library retention of the root":   `UPDATE artifact_groups SET retained_in_library = 1 WHERE id = 'root'`,
		"a root hidden after the cutoff":  `UPDATE artifact_groups SET retained_in_library = 1, hidden_from_library_at = '2026-01-20T00:00:00.000Z' WHERE id = 'root'`,
		"":                                "",
		"a retained root hidden long ago": `UPDATE artifact_groups SET retained_in_library = 1, hidden_from_library_at = '2026-01-02T00:00:00.000Z' WHERE id = 'root'`,
	}
	for name, statement := range pins {
		t.Run("with "+name, func(t *testing.T) {
			t.Parallel()
			f := newArtifactGroupFixture(t)
			f.artifact(t, "leaf", "nested", "app/nested/leaf.md", f.created)
			for _, setup := range []string{
				`INSERT INTO agents (id) VALUES ('agent')`,
				`INSERT INTO messages (id, agent_id, seq, source, content, content_compression) VALUES ('message', 'agent', 1, 3, X'7B7D', 1)`,
				`INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('user', 'tab', 9, X'')`,
			} {
				_, err := f.connection.ExecContext(t.Context(), setup)
				require.NoError(t, err)
			}
			if statement != "" {
				_, err := f.connection.ExecContext(t.Context(), statement)
				require.NoError(t, err)
			}
			cutoff := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
			result, err := f.q.DeleteExpiredArtifactGroups(t.Context(), db.DeleteExpiredArtifactGroupsParams{
				Cutoff: sqltime.NewSQLiteNullTime(&cutoff), BatchSize: 32,
			})
			require.NoError(t, err)
			_, err = result.RowsAffected()
			require.NoError(t, err)

			var groups, families int
			require.NoError(t, f.connection.QueryRowContext(t.Context(),
				`SELECT (SELECT COUNT(*) FROM artifact_groups), (SELECT COUNT(*) FROM artifact_families)`).Scan(&groups, &families))
			if name == "" || name == "a retained root hidden long ago" {
				assert.Zero(t, groups, "the whole tree must go")
				assert.Zero(t, families, "the artifacts must go with their tree")
				return
			}
			assert.Equal(t, 4, groups, "one pin must keep the whole tree")
			assert.Equal(t, 1, families)
		})
	}
}

func TestExpiredFamilySweepLeavesGroupedArtifactsToTheGroupSweep(t *testing.T) {
	t.Parallel()
	f := newArtifactGroupFixture(t)
	f.artifact(t, "leaf", "app", "app/leaf.md", f.created)
	result, err := f.q.DeleteExpiredArtifactFamilies(t.Context(), db.DeleteExpiredArtifactFamiliesParams{
		Cutoff: sqltime.NewSQLiteTime(f.created.Add(30 * 24 * time.Hour)), BatchSize: 32,
	})
	require.NoError(t, err)
	deleted, err := result.RowsAffected()
	require.NoError(t, err)
	assert.Zero(t, deleted)
}
