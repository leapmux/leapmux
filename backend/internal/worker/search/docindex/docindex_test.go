package docindex_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
)

func openTestWorkerDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	wdbPath := filepath.Join(dir, "worker.db")
	conn, err := workerdb.Open(wdbPath, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), conn))
	return conn, dir
}

func insertAgent(t *testing.T, wdb *sql.DB, id, parentID, workspaceID, title string, provider leapmuxv1.AgentProvider) {
	t.Helper()
	var parent any
	if parentID != "" {
		parent = parentID
	}
	_, err := wdb.ExecContext(t.Context(), `
		INSERT INTO agents (id, parent_agent_id, workspace_id, title, agent_provider)
		VALUES (?, ?, ?, ?, ?)`, id, parent, workspaceID, title, int(provider))
	require.NoError(t, err)
}

func insertMessage(t *testing.T, wdb *sql.DB, id, agentID string, seq int64, source leapmuxv1.MessageSource, contentJSON string) {
	t.Helper()
	_, err := wdb.ExecContext(t.Context(), `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, ?, ?, 'sess-1', ?, ?, 1, '2026-01-01T12:00:00.000Z')`,
		id, agentID, seq, int(source), []byte(contentJSON))
	require.NoError(t, err)
}

func drainAll(t *testing.T, ctx context.Context, store *docindex.Store) {
	t.Helper()
	for range 64 {
		n, err := store.DrainDirtyOnce(ctx)
		require.NoError(t, err)
		if n == 0 {
			return
		}
	}
	t.Fatal("DrainDirtyOnce did not converge")
}

func TestOwnerIsolationIdleAndCorruptionRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	insertAgent(t, wdb, "ag-1", "", "ws-1", "Owner Test", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertMessage(t, wdb, "m-1", "ag-1", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"alpha owner isolation"}`)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()

	// Idle while owner is empty: search.db does not exist and search_dirty stays intact.
	require.NoError(t, store.ApplyOwner(ctx, ""))
	n, err := store.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	_, statErr := os.Stat(store.DBPath())
	assert.True(t, os.IsNotExist(statErr), "search.db must not be created while owner is empty")
	cnt, err := gendb.New(wdb).CountSearchDirty(ctx)
	require.NoError(t, err)
	assert.Positive(t, cnt)

	// Apply owner user-a: opens search.db and drains.
	require.NoError(t, store.ApplyOwner(ctx, "user-a"))
	require.NoError(t, store.SetQuotaBytes(ctx, 2*1024*1024))
	drainAll(t, ctx, store)

	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("isolation"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "m-1", res.Candidates[0].SourceID)
	require.NoError(t, store.Close())

	// Same owner reopen preserves persisted docs and custom quota.
	store2 := docindex.NewStore(dir, wdb, providers.Registry())
	require.NoError(t, store2.ApplyOwner(ctx, "user-a"))
	snap := store2.Status(ctx)
	assert.Equal(t, uint64(1), snap.DocCount)
	assert.Equal(t, uint64(2*1024*1024), snap.DocQuotaBytes)

	// Different owner unlinks and rebuilds cleanly without touching worker.db.
	require.NoError(t, store2.ApplyOwner(ctx, "user-b"))
	assert.Equal(t, uint64(0), store2.Status(ctx).DocCount)
	var workerMsgCount int
	require.NoError(t, wdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&workerMsgCount))
	assert.Equal(t, 1, workerMsgCount, "worker.db must remain untouched on owner switch")
	require.NoError(t, store2.Close())

	// Corrupted search.db auto-rebuilds on ApplyOwner.
	require.NoError(t, os.WriteFile(store2.DBPath(), []byte("not a sqlite file at all!!!"), 0o600))
	store3 := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store3.Close() }()
	require.NoError(t, store3.ApplyOwner(ctx, "user-b"))
	done, err := store3.BackfillStep(ctx)
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, uint64(1), store3.Status(ctx).DocCount)
}

func TestLivePendingMergeAndVirtualChildInheritance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	insertAgent(t, wdb, "root-ag", "", "ws-alpha", "Root Workspace", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertAgent(t, wdb, "child-ag", "root-ag", "", "Child Helper", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertMessage(t, wdb, "m-child", "child-ag", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"pending_zero_lag_token"}`)

	// Before draining search_dirty, live pending merge surfaces the message immediately with root workspace_id.
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains:     []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:      query.Parse("pending_zero_lag_token"),
		WorkspaceID: "ws-alpha",
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "m-child", res.Candidates[0].SourceID)
	assert.Equal(t, "ws-alpha", res.Candidates[0].WorkspaceID)
	assert.True(t, res.Candidates[0].FromPending)

	// After draining, it comes from search.db FTS5.
	drainAll(t, ctx, store)
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains:     []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:      query.Parse("pending_zero_lag_token"),
		WorkspaceID: "ws-alpha",
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.False(t, res.Candidates[0].FromPending)

	// Archiving and closing root-ag propagates to child-ag's indexed messages.
	_, err = wdb.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1, closed_at = '2026-01-02T00:00:00.000Z', workspace_id = 'ws-beta', title = 'RenamedRoot' WHERE id = 'root-ag'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	// Default search excludes archived and closed.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("pending_zero_lag_token"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)

	// Including archived + closed finds it under new workspace ws-beta.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains:         []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:          query.Parse("pending_zero_lag_token"),
		WorkspaceID:     "ws-beta",
		IncludeArchived: true,
		IncludeClosed:   true,
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.NotZero(t, res.Candidates[0].Flags&docindex.FlagArchived)
	assert.NotZero(t, res.Candidates[0].Flags&docindex.FlagClosed)
}

func TestArtifactGroupAndAuthorFlagPropagation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	now := "2026-01-01T00:00:00.000Z"
	insertAgent(t, wdb, "ag-author", "", "ws-1", "Author", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	_, err := wdb.ExecContext(ctx, `INSERT INTO terminals (id, workspace_archived) VALUES ('term-author', 0)`)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
		VALUES ('snap-1', 1, 1, 'text/markdown', ?, 1, ?)`,
		[]byte("Architecture blueprint quartz_token"), len("Architecture blueprint quartz_token"))
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-root', 'user-1', 'grp-root', 0, '', 'Root Group', 'Topical summary quartz_group', 'ag-author', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, parent_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-child', 'user-1', 'grp-root', 'grp-root', 1, 'sub', 'Child Group', 'Nested summary', 'ag-author', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
		VALUES ('fam-1', 'user-1', ?, 'grp-child', 'grp-root', 'sub/doc.md', ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, author_terminal_id, created_at)
		VALUES ('rev-1', 'fam-1', 1, 'snap-1', 'Blueprint Rev', 'term-author', ?)`, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	// Both group and revision are unarchived initially.
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed: query.Parse("quartz_token OR quartz_group"),
	})
	require.NoError(t, err)
	assert.Len(t, res.Candidates, 2)

	// Archiving both ag-author and term-author archives both the revision and the root group.
	_, err = wdb.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-author'`)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `UPDATE terminals SET workspace_archived = 1 WHERE id = 'term-author'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed: query.Parse("quartz_token OR quartz_group"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "archived contributors must archive both revision and group")

	// Deleting term-author treats missing author as unarchived, unarchiving rev-1 and grp-root.
	_, err = wdb.ExecContext(ctx, `DELETE FROM terminals WHERE id = 'term-author'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed: query.Parse("quartz_token OR quartz_group"),
	})
	require.NoError(t, err)
	assert.Len(t, res.Candidates, 2, "deleted terminal author must unarchive revision and ancestor group")

	// Hiding grp-root hides descendant grp-child and member rev-1.
	_, err = wdb.ExecContext(ctx, `UPDATE artifact_groups SET hidden_from_library_at = ? WHERE id = 'grp-root'`, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT},
		Parsed:  query.Parse("quartz_token"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "hiding ancestor group must hide member revisions")

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains:       []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT},
		Parsed:        query.Parse("quartz_token"),
		IncludeHidden: true,
	})
	require.NoError(t, err)
	assert.Len(t, res.Candidates, 1)
}

func TestExtractArtifactTextAllKinds(t *testing.T) {
	t.Parallel()

	// Markdown
	md := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, []byte("# Title\nBody text"), nil)
	assert.Contains(t, md.Body, "Title")

	// HTML strips script/style
	htmlRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		[]byte(`<html><head><style>.a{color:red}</style><script>var secret_js=1;</script></head><body><h1>Visible Heading</h1><p>Hello</p></body></html>`), nil)
	assert.Contains(t, htmlRes.Body, "Visible Heading")
	assert.NotContains(t, htmlRes.Body, "secret_js")
	assert.Contains(t, htmlRes.SourceText, "secret_js")

	// SVG extracts text/title/desc
	svgRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG,
		[]byte(`<svg><title>Flow</title><desc>Pipeline</desc><text>NodeA</text><path d="M0 0"/></svg>`), nil)
	assert.Contains(t, svgRes.Body, "Flow")
	assert.Contains(t, svgRes.Body, "NodeA")

	// Chart JSON
	chartRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART,
		[]byte(`{"title":"Latency","series":[{"name":"p99"}]}`), nil)
	assert.Contains(t, chartRes.Body, "Latency")
	assert.Contains(t, chartRes.Body, "p99")

	// Table JSON
	tblRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE,
		[]byte(`{"columns":["Service","Status"],"rows":[["Hub","Healthy"]]}`), nil)
	assert.Contains(t, tblRes.Body, "Healthy")

	// CSV / TSV
	csvRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, []byte("a,b\n1,hello\n"), nil)
	assert.Contains(t, csvRes.Body, "hello")
	tsvRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV, []byte("a\tb\n1\tworld\n"), nil)
	assert.Contains(t, tsvRes.Body, "world")

	// Carousel JSON
	carRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
		[]byte(`{"slides":[{"caption":"Slide One"}]}`), nil)
	assert.Contains(t, carRes.Body, "Slide One")

	// PDF / Image use markdown preview
	pdfRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, []byte("%PDF-1.7"), []byte("Extracted PDF summary"))
	assert.Equal(t, "Extracted PDF summary", pdfRes.Body)
	imgRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, []byte{0x89, 'P', 'N', 'G'}, []byte("Diagram alt text"))
	assert.Equal(t, "Diagram alt text", imgRes.Body)

	// Binary: validated UTF-8 text indexed vs real binary skipped.
	utf8Bin := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte("package main\nfunc hello() {}\n"), nil)
	assert.True(t, utf8Bin.UTF8BinaryText)
	assert.Contains(t, utf8Bin.Body, "func hello()")

	realBin := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, []byte{0x7f, 'E', 'L', 'F', 0x00, 0xff}, nil)
	assert.False(t, realBin.UTF8BinaryText)
	assert.Empty(t, realBin.Body)
}

func TestTieredMultilingualAndCheckedCompoundMatching(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	docs := []docindex.DocInput{
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "d-en",
			CreatedAtMs: 1000, UpdatedAtMs: 1000,
			Body: "The worker is running smoothly and comfortable on the server",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "d-de",
			CreatedAtMs: 2000, UpdatedAtMs: 2000,
			Body: "Die Datenbankverbindung und Verbindung nutzen eine sichere Straße über TLS",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "d-cjk",
			CreatedAtMs: 3000, UpdatedAtMs: 3000,
			Body: "中文数据库检索 認証トークンエラー 인증토큰",
		},
	}
	for _, d := range docs {
		require.NoError(t, store.UpsertDocument(ctx, d))
	}

	// Tier 3 English stemming: "runs" matches "running".
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("runs"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "d-en", res.Candidates[0].SourceID)
	assert.Equal(t, uint32(3), res.Candidates[0].MatchTier)

	// Tier 4 checked-compound: "datenbank" matches "datenbankverbindung" because "verbindung" is in vocab.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("datenbank"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "d-de", res.Candidates[0].SourceID)
	assert.Equal(t, uint32(4), res.Candidates[0].MatchTier)

	// Tier 4 anti-false-positive: "table" MUST NOT match "comfortable" ("comfor" is not in vocab).
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("table"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "checked-compound must reject 'table' matching 'comfortable'")

	// Chinese Traditional query matches Simplified indexed text via Tier 3 SC<->TC folding.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("數據庫"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "d-cjk", res.Candidates[0].SourceID)

	// Korean particle-attached query matches bare root.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("인증토큰을"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "d-cjk", res.Candidates[0].SourceID)

	// Japanese Katakana with prolonged sound mark matches.
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("トークン"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "d-cjk", res.Candidates[0].SourceID)
}

func TestPhysicalScrubZeroBytesAndBusyRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	canary := "xyzzysecretcanary998877"
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "m-secret",
		CreatedAtMs: time.Now().UnixMilli(),
		UpdatedAtMs: time.Now().UnixMilli(),
		Body:        "Confidential token " + canary + " must be physically erased",
	}))
	// Keep one surviving doc so FTS5 and vocab remain non-empty.
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "m-keep",
		CreatedAtMs: time.Now().UnixMilli(),
		UpdatedAtMs: time.Now().UnixMilli(),
		Body:        "Public hello world surviving document",
	}))

	// Delete the secret document.
	require.NoError(t, store.DeleteDocumentBySourceID(ctx, "m-secret"))

	// Hold an external read transaction open against search.db to simulate an active reader (busy == 1).
	extReader, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=busy_timeout(1000)", store.DBPath()))
	require.NoError(t, err)
	defer func() { _ = extReader.Close() }()
	readTx, err := extReader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	var dummy int
	require.NoError(t, readTx.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_docs`).Scan(&dummy))

	// Scrub while reader holds WAL snapshot: busy != 0 so physical_scrub_pending stays set.
	scrubbed, err := store.PhysicalScrub(ctx)
	require.NoError(t, err)
	assert.False(t, scrubbed, "scrub must report busy while an external reader holds a snapshot")

	// Release reader and retry scrub.
	require.NoError(t, readTx.Commit())
	require.NoError(t, extReader.Close())

	scrubbed, err = store.PhysicalScrub(ctx)
	require.NoError(t, err)
	assert.True(t, scrubbed)

	// Verify FTS5 integrity-check on search_vocab_tri and zero vocab rows for canary.
	verifyDB, err := sql.Open("sqlite", store.DBPath())
	require.NoError(t, err)
	defer func() { _ = verifyDB.Close() }()
	_, err = verifyDB.ExecContext(ctx, `INSERT INTO search_vocab_tri(search_vocab_tri) VALUES('integrity-check')`)
	require.NoError(t, err)
	var vocabCnt int
	require.NoError(t, verifyDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_vocab WHERE term = ?`, canary).Scan(&vocabCnt))
	assert.Zero(t, vocabCnt)
	require.NoError(t, verifyDB.Close())

	// Close store so WAL is flushed cleanly, then scan raw bytes of search.db and search.db-wal.
	require.NoError(t, store.Close())
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, readErr := os.ReadFile(store.DBPath() + suffix)
		if os.IsNotExist(readErr) {
			continue
		}
		require.NoError(t, readErr)
		assert.False(t, bytes.Contains(bytes.ToLower(raw), []byte(canary)),
			"deleted canary bytes must not remain in %s", store.DBPath()+suffix)
	}
}

func TestPauseDrainsDeletesAndBoundsPendingOverflow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	insertAgent(t, wdb, "ag-p", "", "ws-1", "Pause Test", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertMessage(t, wdb, "m-del", "ag-p", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"to_be_deleted_while_paused"}`)
	drainAll(t, ctx, store)

	// Pause indexing.
	require.NoError(t, store.Pause(ctx))
	// Delete m-del and insert m-new.
	_, err := wdb.ExecContext(ctx, `DELETE FROM messages WHERE id = 'm-del'`)
	require.NoError(t, err)
	insertMessage(t, wdb, "m-new", "ag-p", 2, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"inserted_while_paused"}`)

	processed, err := store.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, processed, "paused drain must process deletion only")

	// m-del is gone from search_docs; m-new stays pending in search_dirty.
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("to_be_deleted_while_paused"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)

	// Push pending dirty queue past SearchPendingMergeMaxRows to verify approximate=true cap.
	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO search_dirty (kind, source_id) VALUES (1, ?)`)
	require.NoError(t, err)
	for i := 0; i <= contracts.SearchPendingMergeMaxRows+5; i++ {
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("synthetic-pending-%d", i))
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("inserted_while_paused"),
	})
	require.NoError(t, err)
	assert.True(t, res.Approximate, "overflowing pending rows must flag approximate=true")
	assert.True(t, res.IndexWarming)

	// Snippet helper sanity check.
	segs, start, end := docindex.BuildVerifiedSnippet("Hello world from LeapMux full-text search engine", []string{"LeapMux"}, 30, false)
	assert.NotEmpty(t, segs)
	assert.Equal(t, uint64(strings.Index("Hello world from LeapMux full-text search engine", "LeapMux")), start)
	assert.Equal(t, start+uint64(len("LeapMux")), end)
}
