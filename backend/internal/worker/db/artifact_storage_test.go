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
		ID: "fam-archived-v1", ArtifactID: "fam-archived", SnapshotID: "snap-pdf", Title: "Archived Report", CreatedAt: t3,
	})
	require.NoError(t, err)

	// List all ordered by latest revision created_at DESC: fam-agent (t4), fam-archived (t3), fam-term (t2).
	rows, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{"fam-agent", "fam-archived", "fam-term"}, []string{rows[0].ArtifactFamily.ID, rows[1].ArtifactFamily.ID, rows[2].ArtifactFamily.ID})
	assert.EqualValues(t, 2, rows[0].RevisionCount)

	// Exclude archived author agents/terminals.
	nonArchived, err := q.ListArtifactFamilies(ctx, db.ListArtifactFamiliesParams{
		OwnerUserID: "user", KindsJson: "[]", AgentIdsJson: "[]", WorkingDirsJson: "[]", ExcludeArchived: 1, PageSize: 10,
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
		OwnerUserID: "user", FilterKinds: 1, KindsJson: "[12,13]", AgentIdsJson: "[]", WorkingDirsJson: "[]", PageSize: 10,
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
