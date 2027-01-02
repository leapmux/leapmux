package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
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

func TestArtifactSnapshotsStoreNoCorruptionDigests(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))

	var count int
	err = connection.QueryRowContext(ctx, `
		SELECT count(*) FROM pragma_table_info('artifact_snapshots')
		WHERE name IN ('sha256', 'markdown_preview_sha256')
	`).Scan(&count)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestArtifactStorageCollectsOnlyExpiredUnreferencedFamilies(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))
	q := db.New(connection)
	expired := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cutoff := sqltime.NewSQLiteTime(time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC))
	body := []byte{0, 255}
	require.NoError(t, q.CreateArtifactSnapshot(ctx, db.CreateArtifactSnapshotParams{
		ID:                         "shared",
		Kind:                       leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
		SchemaVersion:              1,
		MediaType:                  "application/octet-stream",
		Source:                     body,
		ContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		UncompressedSize:           int64(len(body)),
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}))
	for _, family := range []struct {
		id   string
		time sqltime.SQLiteTime
	}{
		{"message", expired},
		{"viewer", expired},
		{"unused", expired},
		{"at-cutoff", cutoff},
	} {
		require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: family.id, OwnerUserID: "user", AuthorAgentID: "agent", CreatedAt: family.time,
		}))
		revision, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
			ID: family.id + "-v1", ArtifactID: family.id, SnapshotID: "shared", Title: "Results", CreatedAt: family.time,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, revision.Ordinal)
	}

	_, err = connection.ExecContext(ctx, "INSERT INTO agents (id) VALUES ('agent')")
	require.NoError(t, err)
	_, err = connection.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, source, content, content_compression)
		VALUES ('reply', 'agent', 1, ?, X'7B7D', ?)`,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE)
	require.NoError(t, err)
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "published", RevisionID: "message-v1",
	}))
	const promoted = "message-v2"
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: promoted, ArtifactID: "message", SnapshotID: "shared", Title: "Promoted results", CreatedAt: expired,
	})
	require.NoError(t, err)
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "md:v1:0:0:20", RevisionID: "viewer-v1",
	}))
	require.NoError(t, q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
		MessageID: "reply", BlockLocator: "linked:message-v1", RevisionID: promoted,
	}))
	require.NoError(t, q.CreateArtifactRevisionLink(ctx, db.CreateArtifactRevisionLinkParams{
		BaseRevisionID: "message-v1", CandidateRevisionID: "viewer-v1",
		CandidateMessageID: "reply", PromotedRevisionID: promoted,
	}))

	for _, tab := range []struct {
		id   string
		kind leapmuxv1.TabType
	}{
		{"file", leapmuxv1.TabType_TAB_TYPE_FILE},
		{"image", leapmuxv1.TabType_TAB_TYPE_IMAGE},
		{"viewer", leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
	} {
		_, err := connection.ExecContext(ctx, `
			INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload) VALUES ('user', ?, ?, X'00')`, tab.id, tab.kind)
		require.NoError(t, err)
		payload, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: "user", TabID: tab.id})
		require.NoError(t, err)
		assert.EqualValues(t, tab.kind, payload.TabType)
	}
	require.NoError(t, q.BindArtifactTab(ctx, db.BindArtifactTabParams{
		UserID: "user", TabID: "viewer", RevisionID: "viewer-v1",
	}))

	_, err = q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "other-user", ID: "message-v1"})
	require.ErrorIs(t, err, sql.ErrNoRows)
	sweep := func(cutoff sqltime.SQLiteTime, expectedFamilies, expectedSnapshots int64) {
		t.Helper()
		tx, err := connection.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		queries := q.WithTx(tx)
		result, err := queries.DeleteExpiredArtifactFamilies(ctx, db.DeleteExpiredArtifactFamiliesParams{Cutoff: cutoff, BatchSize: 32})
		require.NoError(t, err)
		families, err := result.RowsAffected()
		require.NoError(t, err)
		assert.Equal(t, expectedFamilies, families)
		snapshots, err := queries.DeleteUnreferencedArtifactSnapshots(ctx)
		require.NoError(t, err)
		assert.Equal(t, expectedSnapshots, snapshots)
		require.NoError(t, tx.Commit())
	}
	sweep(cutoff, 1, 0)
	for _, revisionID := range []string{"message-v1", promoted, "viewer-v1", "at-cutoff-v1"} {
		_, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: revisionID})
		require.NoError(t, err)
	}

	_, err = connection.ExecContext(ctx, "DELETE FROM agents WHERE id = 'agent'")
	require.NoError(t, err)
	_, err = q.DeleteWorkerTabPayload(ctx, db.DeleteWorkerTabPayloadParams{UserID: "user", TabID: "viewer"})
	require.NoError(t, err)
	_, err = q.GetArtifactHead(ctx, "viewer")
	require.NoError(t, err, "closing a viewer only releases its reference")
	staleLink, err := q.GetArtifactRevisionLink(ctx, "message-v1")
	require.NoError(t, err, "removing the source and viewer leaves the receipt until collection")
	assert.Equal(t, promoted, staleLink.PromotedRevisionID)
	sweep(cutoff, 2, 0)
	_, err = q.GetArtifactRevisionLink(ctx, "message-v1")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetArtifactHead(ctx, "message")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetArtifactHead(ctx, "viewer")
	require.ErrorIs(t, err, sql.ErrNoRows)
	retained, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "at-cutoff-v1"})
	require.NoError(t, err)
	assert.Equal(t, body, retained.ArtifactSnapshot.Source)
	sweep(sqltime.NewSQLiteTime(time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)), 1, 1)
}

func TestArtifactLibraryQueriesAndRetention(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))
	q := db.New(connection)

	t1 := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	t2 := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC))
	t3 := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	t4 := sqltime.NewSQLiteTime(time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC))
	cutoff := sqltime.NewSQLiteTime(time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC))

	_, err = connection.ExecContext(ctx, "INSERT INTO agents (id, workspace_archived) VALUES ('agent-active', 0), ('agent-archived', 1)")
	require.NoError(t, err)
	_, err = connection.ExecContext(ctx, "INSERT INTO terminals (id, workspace_archived) VALUES ('term-active', 0), ('term-archived', 1)")
	require.NoError(t, err)

	for _, snap := range []struct {
		id       string
		kind     leapmuxv1.ArtifactKind
		media    string
		fileName string
	}{
		{"snap-md", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "text/markdown", "spec.md"},
		{"snap-svg", leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, "image/svg+xml", "diagram.svg"},
		{"snap-pdf", leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, "application/pdf", "paper.pdf"},
	} {
		require.NoError(t, q.CreateArtifactSnapshot(ctx, db.CreateArtifactSnapshotParams{
			ID:                         snap.id,
			Kind:                       snap.kind,
			SchemaVersion:              1,
			MediaType:                  snap.media,
			FileName:                   snap.fileName,
			Source:                     []byte("x"),
			ContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			UncompressedSize:           1,
			MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		}))
	}

	// 1. Agent-authored family that later gets retained via FileViewer revision.
	require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "fam-agent", OwnerUserID: "user", AuthorAgentID: "agent-active", WorkingDir: "/work/a", CreatedAt: t1,
	}))
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "fam-agent-v1", ArtifactID: "fam-agent", SnapshotID: "snap-md", Title: "Design Spec", Summary: "Initial", CreatedAt: t1,
	})
	require.NoError(t, err)
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "fam-agent-v2", ArtifactID: "fam-agent", SnapshotID: "snap-md", Title: "Design Spec v2", Summary: "Auth notes", CreatedAt: t4,
	})
	require.NoError(t, err)
	require.NoError(t, q.MarkArtifactFamilyRetainedInLibrary(ctx, db.MarkArtifactFamilyRetainedInLibraryParams{
		OwnerUserID: "user", ID: "fam-agent", SourcePath: "/work/a/spec.md", WorkingDir: "/work/a",
	}))

	// 2. Terminal-authored retained family.
	require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "fam-term", OwnerUserID: "user", AuthorTerminalID: "term-active", WorkingDir: "/work/b", RetainedInLibrary: 1, CreatedAt: t2,
	}))
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "fam-term-v1", ArtifactID: "fam-term", SnapshotID: "snap-svg", Title: "Architecture Diagram", CreatedAt: t2,
	})
	require.NoError(t, err)

	// 3. Archived agent-authored non-retained family.
	require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "fam-archived", OwnerUserID: "user", AuthorAgentID: "agent-archived", WorkingDir: "/work/c", CreatedAt: t3,
	}))
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "fam-archived-v1", ArtifactID: "fam-archived", SnapshotID: "snap-pdf", Title: "Archived Report", AuthorAgentID: "agent-archived", CreatedAt: t3,
	})
	require.NoError(t, err)

	// 4. Zero-revision family (no AppendArtifactRevision yet): stores canonical
	// latest_revision_created_at = created_at, revision_count = 0, and is excluded by ListArtifactFamilies.
	require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "fam-empty", OwnerUserID: "user", WorkingDir: "/work/empty", RetainedInLibrary: 1, CreatedAt: t4,
	}))
	emptyFam, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-empty"})
	require.NoError(t, err)
	assert.Empty(t, emptyFam.LatestRevisionID)
	assert.Equal(t, t4, emptyFam.LatestRevisionCreatedAt)
	assert.Zero(t, emptyFam.RevisionCount)

	// List all ordered by latest revision created_at DESC: fam-agent (t4), fam-archived (t3), fam-term (t2).
	rows, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{"fam-agent", "fam-archived", "fam-term"}, []string{rows[0].ArtifactFamily.ID, rows[1].ArtifactFamily.ID, rows[2].ArtifactFamily.ID})
	assert.EqualValues(t, 2, rows[0].ArtifactFamily.RevisionCount)
	assert.Equal(t, "fam-agent-v2", rows[0].ArtifactFamily.LatestRevisionID)
	assert.Equal(t, t4, rows[0].ArtifactFamily.LatestRevisionCreatedAt)

	// EnforceScope=1 with empty agent_ids and working_dirs returns zero rows instead of falling back Worker-wide.
	emptyScoped, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", EnforceScope: 1, AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, emptyScoped)

	// Trigger keeps latest_revision_created_at in sync when head revision created_at updates,
	// and ignores created_at updates on non-head revisions.
	t5 := sqltime.NewSQLiteTime(t4.Add(2 * time.Hour))
	t0 := sqltime.NewSQLiteTime(t1.Add(-2 * time.Hour))
	_, err = connection.ExecContext(ctx, `UPDATE artifact_revisions SET created_at = ? WHERE id = 'fam-agent-v1'`, t0)
	require.NoError(t, err)
	famAfterOldUpdate, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-agent"})
	require.NoError(t, err)
	assert.Equal(t, t4, famAfterOldUpdate.LatestRevisionCreatedAt)

	_, err = connection.ExecContext(ctx, `UPDATE artifact_revisions SET created_at = ? WHERE id = 'fam-agent-v2'`, t5)
	require.NoError(t, err)
	famAfterHeadUpdate, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-agent"})
	require.NoError(t, err)
	assert.Equal(t, t5, famAfterHeadUpdate.LatestRevisionCreatedAt)
	// Restore t4 so downstream pagination assertions observe the original timestamps.
	_, err = connection.ExecContext(ctx, `UPDATE artifact_revisions SET created_at = ? WHERE id = 'fam-agent-v2'`, t4)
	require.NoError(t, err)

	// Exclude archived author agents/terminals.
	nonArchived, err := q.ListActiveArtifactFamilies(ctx, db.ListActiveArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", ArtifactIdsJson: "[]", GroupIdsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, nonArchived, 2)
	assert.Equal(t, []string{"fam-agent", "fam-term"}, []string{nonArchived[0].ArtifactFamily.ID, nonArchived[1].ArtifactFamily.ID})

	// Combine agent_ids OR working_dirs.
	combined, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", FilterAgents: 1, AgentIdsJson: `["agent-active"]`,
		FilterWorkingDirs: 1, WorkingDirsJson: `["/work/b"]`, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, combined, 2)
	assert.Equal(t, []string{"fam-agent", "fam-term"}, []string{combined[0].ArtifactFamily.ID, combined[1].ArtifactFamily.ID})

	// Filter by kinds, query, and source_path.
	byKind, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", FilterKinds: 1,
		KindsJson:       fmt.Sprintf("[%d,%d]", leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF),
		AgentIdsJson:    "[]",
		WorkingDirsJson: "[]",
		PageSize:        10,
	})
	require.NoError(t, err)
	require.Len(t, byKind, 2)

	byQuery, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", QueryLower: "auth notes", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, byQuery, 1)
	assert.Equal(t, "fam-agent", byQuery[0].ArtifactFamily.ID)

	foundByPath, err := q.FindArtifactFamilyBySourcePath(ctx, db.FindArtifactFamilyBySourcePathParams{
		OwnerUserID: "user", SourcePath: "/work/a/spec.md",
	})
	require.NoError(t, err)
	assert.Equal(t, "fam-agent", foundByPath.ID)

	bySourcePath, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]",
		SourcePath: "/work/a/spec.md", PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, bySourcePath, 1)
	assert.Equal(t, "fam-agent", bySourcePath[0].ArtifactFamily.ID)

	noSourcePath, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]",
		SourcePath: "/work/a/does-not-exist.md", PageSize: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, noSourcePath)

	// Keyset pagination.
	page1, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 2,
	})
	require.NoError(t, err)
	require.Len(t, page1, 2)
	page2, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]",
		HasCursor: 1, CursorCreatedAt: page1[1].ArtifactRevision.CreatedAt, CursorArtifactID: page1[1].ArtifactFamily.ID, PageSize: 2,
	})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.Equal(t, "fam-term", page2[0].ArtifactFamily.ID)

	// Soft-hide hides from default listing but stays visible with include_hidden = 1.
	updated, err := q.HideArtifactFamily(ctx, db.HideArtifactFamilyParams{
		HiddenFromLibraryAt: sqltime.NewSQLiteNullTime(&t3.Time), OwnerUserID: "user", ID: "fam-term",
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, updated)

	visibleAfterHide, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	assert.Len(t, visibleAfterHide, 2)

	withHidden, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", IncludeHidden: 1, KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	assert.Len(t, withHidden, 3)

	// Sweep at cutoff: fam-archived (retained=0) and fam-term (retained=1, hidden at t3 < cutoff) are collected;
	// fam-agent (agent-authored v1 + direct-user v2, retained=1, hidden=NULL) survives!
	res, err := q.DeleteExpiredArtifactFamilies(ctx, db.DeleteExpiredArtifactFamiliesParams{Cutoff: cutoff, BatchSize: 32})
	require.NoError(t, err)
	deleted, err := res.RowsAffected()
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)

	_, err = q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-agent"})
	require.NoError(t, err, "visible library-retained family must survive GC")
	_, err = q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-term"})
	require.ErrorIs(t, err, sql.ErrNoRows, "hidden retained family past cutoff must be collected")
	_, err = q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-archived"})
	require.ErrorIs(t, err, sql.ErrNoRows, "expired non-retained family must be collected")

	// Hiding and then unhiding fam-agent restores hidden_from_library_at = NULL.
	_, err = q.HideArtifactFamily(ctx, db.HideArtifactFamilyParams{
		HiddenFromLibraryAt: sqltime.NewSQLiteNullTime(&t3.Time), OwnerUserID: "user", ID: "fam-agent",
	})
	require.NoError(t, err)
	_, err = q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{OwnerUserID: "user", ID: "fam-agent"})
	require.NoError(t, err)
	fam, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: "user", ID: "fam-agent"})
	require.NoError(t, err)
	assert.False(t, fam.HiddenFromLibraryAt.Valid)
}

func TestListArtifactFamiliesQueryPlanUsesCoveringIndexWithoutTempSort(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))

	rawSQL, err := os.ReadFile("queries/artifacts.sql")
	require.NoError(t, err)
	const header = "-- name: ListArtifactFamilies :many\n"
	start := strings.Index(string(rawSQL), header)
	require.GreaterOrEqual(t, start, 0, "ListArtifactFamilies query must exist in queries/artifacts.sql")
	stmt := string(rawSQL)[start+len(header):]
	if end := strings.Index(stmt, "\n-- name:"); end >= 0 {
		stmt = stmt[:end]
	}
	stmt = strings.TrimSpace(stmt)
	// Replace sqlc.embed / sqlc.arg placeholders so SQLite can plan the exact statement.
	stmt = strings.ReplaceAll(stmt, "sqlc.embed(f)", "f.id")
	stmt = strings.ReplaceAll(stmt, "sqlc.embed(r)", "r.id")
	for _, arg := range []string{
		"owner_user_id", "include_hidden", "source_path", "filter_kinds", "kinds_json",
		"query_lower", "enforce_scope", "filter_agents", "filter_working_dirs", "filter_artifact_ids",
		"filter_group_ids", "agent_ids_json", "working_dirs_json", "artifact_ids_json", "group_ids_json",
		"has_cursor", "cursor_created_at", "cursor_artifact_id", "page_size",
	} {
		stmt = strings.ReplaceAll(stmt, "sqlc.arg("+arg+")", ":"+arg)
	}

	planRows, err := connection.QueryContext(ctx, "EXPLAIN QUERY PLAN "+stmt,
		sql.Named("owner_user_id", "user"),
		sql.Named("include_hidden", 0),
		sql.Named("source_path", ""),
		sql.Named("filter_kinds", 0),
		sql.Named("kinds_json", "[]"),
		sql.Named("query_lower", ""),
		sql.Named("enforce_scope", 0),
		sql.Named("filter_agents", 0),
		sql.Named("filter_working_dirs", 0),
		sql.Named("filter_artifact_ids", 0),
		sql.Named("filter_group_ids", 0),
		sql.Named("agent_ids_json", "[]"),
		sql.Named("working_dirs_json", "[]"),
		sql.Named("artifact_ids_json", "[]"),
		sql.Named("group_ids_json", "[]"),
		sql.Named("has_cursor", 0),
		sql.Named("cursor_created_at", "2026-01-01T00:00:00Z"),
		sql.Named("cursor_artifact_id", ""),
		sql.Named("page_size", 51),
	)
	require.NoError(t, err)
	defer func() { _ = planRows.Close() }()

	var details []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, planRows.Scan(&id, &parent, &notused, &detail))
		details = append(details, detail)
	}
	require.NoError(t, planRows.Err())
	plan := strings.Join(details, "\n")
	assert.Contains(t, plan, "idx_artifact_families_owner_", "ListArtifactFamilies must scan the denormalized owner/latest index: %s", plan)
	assert.Contains(t, plan, "SEARCH r USING INDEX sqlite_autoindex_artifact_revisions_1 (id=?)", "ListArtifactFamilies must join the head revision by primary key: %s", plan)
	assert.NotContains(t, plan, "USE TEMP B-TREE FOR ORDER BY", "ListArtifactFamilies must not sort via a temp B-tree: %s", plan)
	assert.NotContains(t, plan, "SCAN v", "a contributor lookup must seek the revisions of one family: %s", plan)
	assert.Contains(t, plan, "SEARCH v USING INDEX sqlite_autoindex_artifact_revisions_2 (artifact_id=?)", "a contributor lookup must seek the revisions of one family: %s", plan)
}

func TestArtifactSnapshotProvenanceCascadeAndChecks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))
	q := db.New(connection)

	now := sqltime.NewSQLiteTime(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC))
	require.NoError(t, q.CreateArtifactSnapshot(ctx, db.CreateArtifactSnapshotParams{
		ID:                         "snap-prov",
		Kind:                       leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		SchemaVersion:              1,
		MediaType:                  "image/png",
		FileName:                   "shot.png",
		Source:                     []byte{0x89, 'P', 'N', 'G'},
		ContentCompression:         leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		UncompressedSize:           4,
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}))
	require.NoError(t, q.CreateArtifactSnapshotProvenance(ctx, db.CreateArtifactSnapshotProvenanceParams{
		SnapshotID:       "snap-prov",
		CaptureKind:      int64(leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT),
		BrowserTabID:     "tab-1",
		PageID:           "p1",
		SanitizedUrl:     "http://localhost:5173/settings",
		PageTitle:        "Settings",
		ViewportWidth:    1440,
		ViewportHeight:   900,
		ElementLabel:     "",
		CapturedAtUnixMs: 1765110000000,
		ImageWidth:       2880,
		ImageHeight:      1800,
	}))
	require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: "fam-prov", OwnerUserID: "user", WorkingDir: "/work", RetainedInLibrary: 1, CreatedAt: now,
	}))
	_, err = q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: "rev-prov", ArtifactID: "fam-prov", SnapshotID: "snap-prov", Title: "Settings", CreatedAt: now,
	})
	require.NoError(t, err)

	rev, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "rev-prov"})
	require.NoError(t, err)
	require.True(t, rev.CaptureKind.Valid)
	assert.Equal(t, int64(leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT), rev.CaptureKind.Int64)
	assert.Equal(t, "tab-1", rev.BrowserTabID.String)
	assert.Equal(t, "http://localhost:5173/settings", rev.SanitizedUrl.String)
	assert.Equal(t, int64(1440), rev.ViewportWidth.Int64)
	assert.Equal(t, int64(900), rev.ViewportHeight.Int64)
	assert.Equal(t, int64(2880), rev.ImageWidth.Int64)
	assert.Equal(t, int64(1800), rev.ImageHeight.Int64)

	meta, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: "user", ID: "rev-prov"})
	require.NoError(t, err)
	require.True(t, meta.CaptureKind.Valid)
	assert.Equal(t, "p1", meta.PageID.String)
	assert.Equal(t, int64(2880), meta.ImageWidth.Int64)
	assert.Equal(t, int64(1800), meta.ImageHeight.Int64)

	// Negative numeric fields and over-length strings must be refused by CHECK constraints.
	for name, sqlStmt := range map[string]string{
		"negative viewport_width":      "UPDATE artifact_snapshot_provenance SET viewport_width = -1 WHERE snapshot_id = 'snap-prov'",
		"negative viewport_height":     "UPDATE artifact_snapshot_provenance SET viewport_height = -1 WHERE snapshot_id = 'snap-prov'",
		"negative image_width":         "UPDATE artifact_snapshot_provenance SET image_width = -1 WHERE snapshot_id = 'snap-prov'",
		"negative image_height":        "UPDATE artifact_snapshot_provenance SET image_height = -1 WHERE snapshot_id = 'snap-prov'",
		"negative captured_at_unix_ms": "UPDATE artifact_snapshot_provenance SET captured_at_unix_ms = -1 WHERE snapshot_id = 'snap-prov'",
		"over-length browser_tab_id":   "UPDATE artifact_snapshot_provenance SET browser_tab_id = '" + strings.Repeat("a", 129) + "' WHERE snapshot_id = 'snap-prov'",
		"over-length page_id":          "UPDATE artifact_snapshot_provenance SET page_id = '" + strings.Repeat("p", 65) + "' WHERE snapshot_id = 'snap-prov'",
		"over-length sanitized_url":    "UPDATE artifact_snapshot_provenance SET sanitized_url = '" + strings.Repeat("u", 2049) + "' WHERE snapshot_id = 'snap-prov'",
		"over-length page_title":       "UPDATE artifact_snapshot_provenance SET page_title = '" + strings.Repeat("t", 257) + "' WHERE snapshot_id = 'snap-prov'",
		"over-length element_label":    "UPDATE artifact_snapshot_provenance SET element_label = '" + strings.Repeat("e", 257) + "' WHERE snapshot_id = 'snap-prov'",
	} {
		_, err := connection.ExecContext(ctx, sqlStmt)
		assert.ErrorContains(t, err, "CHECK constraint failed", name)
	}

	// Deleting the family + unreferenced snapshot cascades to artifact_snapshot_provenance.
	_, err = connection.ExecContext(ctx, "DELETE FROM artifact_families WHERE id = 'fam-prov'")
	require.NoError(t, err)
	deleted, err := q.DeleteUnreferencedArtifactSnapshots(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	var remaining int
	require.NoError(t, connection.QueryRowContext(ctx, "SELECT count(*) FROM artifact_snapshot_provenance WHERE snapshot_id = 'snap-prov'").Scan(&remaining))
	assert.Zero(t, remaining)
}

func TestArtifactSnapshotComputerProvenanceAndGroupedReads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	connection, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, connection.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, connection))
	q := db.New(connection)

	now := sqltime.NewSQLiteTime(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	require.NoError(t, q.CreateArtifactGroup(ctx, db.CreateArtifactGroupParams{
		ID: "grp-1", OwnerUserID: "user", RootGroupID: "grp-1", Depth: 0,
		RelativePath: "", SortOrder: 0, Title: "Captures", RetainedInLibrary: 1, CreatedAt: now,
	}))

	for _, snap := range []struct {
		id, name, media string
	}{
		{"snap-plain", "notes.txt", "text/plain"},
		{"snap-browser", "page.png", "image/png"},
		{"snap-computer", "desktop.png", "image/png"},
	} {
		require.NoError(t, q.CreateArtifactSnapshot(ctx, db.CreateArtifactSnapshotParams{
			ID: snap.id, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
			SchemaVersion: 1, MediaType: snap.media, FileName: snap.name,
			Source: []byte{1, 2, 3, 4}, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			UncompressedSize: 4, MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		}))
	}
	require.NoError(t, q.CreateArtifactSnapshotProvenance(ctx, db.CreateArtifactSnapshotProvenanceParams{
		SnapshotID:   "snap-browser",
		CaptureKind:  int64(leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_CLIP),
		BrowserTabID: "bt-1", PageID: "p1", SanitizedUrl: "https://example.com", PageTitle: "Example",
		ViewportWidth: 1280, ViewportHeight: 720, ElementLabel: "button", CapturedAtUnixMs: 1000,
		ImageWidth: 1280, ImageHeight: 720,
	}))
	require.NoError(t, q.CreateArtifactSnapshotComputerProvenance(ctx, db.CreateArtifactSnapshotComputerProvenanceParams{
		SnapshotID:    "snap-computer",
		CaptureKind:   int64(leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT),
		ComputerTabID: "ct-1", DisplayID: "disp-1", AppName: "Finder", WindowTitle: "Desktop",
		ElementLabel: "AXButton Save", CapturedAtUnixMs: 2000, ImageWidth: 1920, ImageHeight: 1080,
	}))

	parentID := sql.NullString{String: "grp-1", Valid: true}
	for i, item := range []struct {
		fam, rev, snap, path string
	}{
		{"fam-plain", "rev-plain", "snap-plain", "plain.txt"},
		{"fam-browser", "rev-browser", "snap-browser", "browser.png"},
		{"fam-computer", "rev-computer", "snap-computer", "computer.png"},
	} {
		require.NoError(t, q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: item.fam, OwnerUserID: "user", ParentGroupID: parentID,
			RootGroupID: "grp-1", GroupRelativePath: item.path, GroupSortOrder: int64(i), CreatedAt: now,
		}))
		_, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
			ID: item.rev, ArtifactID: item.fam, SnapshotID: item.snap, Title: item.fam, CreatedAt: now,
		})
		require.NoError(t, err)
	}

	// Verify LEFT JOIN reads across plain, Browser, and Computer artifacts without NULL scan errors.
	plainRev, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "rev-plain"})
	require.NoError(t, err)
	assert.False(t, plainRev.CaptureKind.Valid)
	assert.False(t, plainRev.ComputerCaptureKind.Valid)

	browserRev, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "rev-browser"})
	require.NoError(t, err)
	assert.True(t, browserRev.CaptureKind.Valid)
	assert.Equal(t, int64(leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_CLIP), browserRev.CaptureKind.Int64)
	assert.False(t, browserRev.ComputerCaptureKind.Valid)

	compRev, err := q.GetArtifactRevision(ctx, db.GetArtifactRevisionParams{OwnerUserID: "user", ID: "rev-computer"})
	require.NoError(t, err)
	assert.False(t, compRev.CaptureKind.Valid)
	require.True(t, compRev.ComputerCaptureKind.Valid)
	assert.Equal(t, int64(leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT), compRev.ComputerCaptureKind.Int64)
	assert.Equal(t, "ct-1", compRev.ComputerTabID.String)
	assert.Equal(t, "disp-1", compRev.DisplayID.String)
	assert.Equal(t, "Finder", compRev.AppName.String)
	assert.Equal(t, "Desktop", compRev.WindowTitle.String)
	assert.Equal(t, "AXButton Save", compRev.ComputerElementLabel.String)
	assert.Equal(t, int64(2000), compRev.ComputerCapturedAtUnixMs.Int64)
	assert.Equal(t, int64(1920), compRev.ComputerImageWidth.Int64)
	assert.Equal(t, int64(1080), compRev.ComputerImageHeight.Int64)

	// Verify ListGroupedArtifactsByRoots converts cleanly to ListArtifactFamiliesRow and preserves provenance.
	grouped, err := q.ListGroupedArtifactsByRoots(ctx, db.ListGroupedArtifactsByRootsParams{
		OwnerUserID: "user", RootGroupIds: []string{"grp-1"}, ExcludeArchived: 0,
	})
	require.NoError(t, err)
	require.Len(t, grouped, 3)
	for _, row := range grouped {
		converted := db.ListArtifactFamiliesRow(row)
		switch converted.ArtifactFamily.ID {
		case "fam-plain":
			assert.False(t, converted.CaptureKind.Valid)
			assert.False(t, converted.ComputerCaptureKind.Valid)
		case "fam-browser":
			assert.True(t, converted.CaptureKind.Valid)
			assert.False(t, converted.ComputerCaptureKind.Valid)
		case "fam-computer":
			assert.False(t, converted.CaptureKind.Valid)
			assert.True(t, converted.ComputerCaptureKind.Valid)
			assert.Equal(t, "Finder", converted.AppName.String)
		}
	}

	// Verify CHECK constraints on artifact_snapshot_computer_provenance.
	for name, sqlStmt := range map[string]string{
		"zero capture_kind":            "UPDATE artifact_snapshot_computer_provenance SET capture_kind = 0 WHERE snapshot_id = 'snap-computer'",
		"out of range capture_kind":    "UPDATE artifact_snapshot_computer_provenance SET capture_kind = 5 WHERE snapshot_id = 'snap-computer'",
		"fractional capture_kind":      "UPDATE artifact_snapshot_computer_provenance SET capture_kind = 1.5 WHERE snapshot_id = 'snap-computer'",
		"negative image_width":         "UPDATE artifact_snapshot_computer_provenance SET image_width = -1 WHERE snapshot_id = 'snap-computer'",
		"negative captured_at_unix_ms": "UPDATE artifact_snapshot_computer_provenance SET captured_at_unix_ms = -1 WHERE snapshot_id = 'snap-computer'",
		"over-length computer_tab_id":  "UPDATE artifact_snapshot_computer_provenance SET computer_tab_id = '" + strings.Repeat("c", 129) + "' WHERE snapshot_id = 'snap-computer'",
	} {
		_, err := connection.ExecContext(ctx, sqlStmt)
		assert.ErrorContains(t, err, "CHECK constraint failed", name)
	}
}
