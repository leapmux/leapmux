package docindex_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

	// Including archived + closed finds it under new workspace ws-beta and updated search_fts.title "RenamedRoot".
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

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains:         []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:          query.Parse("RenamedRoot"),
		WorkspaceID:     "ws-beta",
		IncludeArchived: true,
		IncludeClosed:   true,
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1, "renaming root agent must update search_fts.title for virtual children")
	assert.Equal(t, "m-child", res.Candidates[0].SourceID)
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

	// Mermaid extracts diagram source and optional markdown preview
	mermaidRes := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID,
		[]byte("flowchart TD\nA[Ingress] --> B[Indexer]"), []byte("Search ingestion graph"))
	assert.Contains(t, mermaidRes.Body, "Ingress")
	assert.Contains(t, mermaidRes.Body, "Search ingestion graph")
	assert.Contains(t, mermaidRes.SourceText, "Indexer")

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

func TestPauseDrainsDeletesAndCapsPendingOverflow(t *testing.T) {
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

func TestMultilingualQueryAndPhraseSearchRegressions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	docs := []docindex.DocInput{
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "d-fr-pt-de",
			CreatedAtMs: 1000, UpdatedAtMs: 1000,
			Body: "Voici l'erreur reseau, conectar-se servidor, und pruefen error im Modul",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "d-phrases",
			CreatedAtMs: 2000, UpdatedAtMs: 2000,
			Body: "An error HTTPServer happened; 中文数据库 检索完成; 데이터 오류 발생; prüfen error detected",
		},
	}
	for _, d := range docs {
		require.NoError(t, store.UpsertDocument(ctx, d))
	}

	// VB-1: French elision, Portuguese clitic, and German umlaut query against ASCII dual form.
	for _, tc := range []struct {
		query  string
		wantID string
	}{
		{query: "l'erreur", wantID: "d-fr-pt-de"},
		{query: "conectar-se", wantID: "d-fr-pt-de"},
		{query: "prüfen", wantID: "d-fr-pt-de"},
	} {
		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse(tc.query),
		})
		require.NoError(t, err)
		var ids []string
		for _, c := range res.Candidates {
			ids = append(ids, c.SourceID)
		}
		assert.Contains(t, ids, tc.wantID, "query %q should match %s", tc.query, tc.wantID)
	}

	// VB-2: Quoted phrase queries containing camelCase, German umlaut, CJK 3-char, and 3-syllable Hangul.
	for _, phrase := range []string{
		`"error HTTPServer"`,
		`"prüfen error"`,
		`"数据库 检索"`,
		`"데이터 오류"`,
	} {
		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse(phrase),
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.Candidates, "phrase query %s must match indexed doc", phrase)
	}
}

func TestMatchesExpression_StemsDualFormsAndOrderedPhrases(t *testing.T) {
	t.Parallel()

	// VB-4: Snowball stems across all 5 stemmed languages + German umlaut dual form.
	assert.True(t, docindex.MatchesExpression("The worker is running smoothly", query.Parse("runs").Expr, false))
	assert.True(t, docindex.MatchesExpression("Client is connecting to hub", query.Parse("connected").Expr, false))
	assert.True(t, docindex.MatchesExpression("Tomar uma ação imediata", query.Parse("ações").Expr, false))
	assert.True(t, docindex.MatchesExpression("Error de conexión remota", query.Parse("conexiones").Expr, false))
	assert.True(t, docindex.MatchesExpression("Une erreur critique", query.Parse("erreurs").Expr, false))
	assert.True(t, docindex.MatchesExpression("Sichere Verbindung aktiv", query.Parse("verbindungen").Expr, false))
	assert.True(t, docindex.MatchesExpression("Bitte pruefen Sie das Modul", query.Parse("prüfen").Expr, false))
	assert.True(t, docindex.MatchesExpression("Voici l'erreur reseau", query.Parse("l'erreur").Expr, false))
	assert.True(t, docindex.MatchesExpression("Precisa conectar-se agora", query.Parse("conectar-se").Expr, false))

	// VB-4: Strict ordered/contiguous phrase matching.
	assert.True(t, docindex.MatchesExpression("Le cafe  reseau est ouvert", query.Parse(`"café réseau"`).Expr, false))
	assert.False(t, docindex.MatchesExpression("Le reseau cafe est ouvert", query.Parse(`"café réseau"`).Expr, false))
	assert.False(t, docindex.MatchesExpression("Le cafe est sur le reseau", query.Parse(`"café réseau"`).Expr, false))
	assert.True(t, docindex.MatchesExpression("Bitte pruefen error sofort", query.Parse(`"prüfen error"`).Expr, false))
	assert.False(t, docindex.MatchesExpression("Bitte error pruefen sofort", query.Parse(`"prüfen error"`).Expr, false))
	assert.False(t, docindex.MatchesExpression("데이터 중간 오류", query.Parse(`"데이터 오류"`).Expr, false))
	assert.True(t, docindex.MatchesExpression("데이터 오류 발생", query.Parse(`"데이터 오류"`).Expr, false))
}

func TestBackfillAdvancesPastEmptySearchTextMessages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	insertAgent(t, wdb, "ag-bf", "", "ws-1", "Backfill Empty Test", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	// Insert 1 older searchable message first (earlier created_at).
	_, err := wdb.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-old-searchable', 'ag-bf', 1, 'sess-1', 1, ?, 1, '2026-01-01T10:00:00.000Z')`,
		[]byte(`{"content":"ancient_needle_must_be_indexed"}`))
	require.NoError(t, err)
	// Insert 140 newer messages with empty SearchText (exceeds backfillBatchSize=128).
	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, 'ag-bf', ?, 'sess-1', 2, ?, 1, '2026-01-01T12:00:00.000Z')`)
	require.NoError(t, err)
	for i := 2; i <= 141; i++ {
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("m-empty-%d", i), i, []byte(`{"type":"system","subtype":"status"}`))
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	// Must converge within a few steps rather than looping forever on the first 128 empty rows.
	converged := false
	for range 10 {
		done, bfErr := store.BackfillStep(ctx)
		require.NoError(t, bfErr)
		if done {
			converged = true
			break
		}
	}
	require.True(t, converged, "BackfillStep must advance past >=128 empty-SearchText messages")
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("ancient_needle_must_be_indexed"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "m-old-searchable", res.Candidates[0].SourceID)
}

func TestPauseDrainsDeletesPastDirtyBatchLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	insertAgent(t, wdb, "ag-pb", "", "ws-1", "Pause Backlog", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertMessage(t, wdb, "m-victim", "ag-pb", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"secret_behind_300_paused_items"}`)
	drainAll(t, ctx, store)

	require.NoError(t, store.Pause(ctx))

	// Insert 280 non-delete messages (> dirtyBatchSize=256) so their tickets precede the delete.
	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, 'ag-pb', ?, 'sess-1', 1, ?, 1, '2026-01-01T12:00:00.000Z')`)
	require.NoError(t, err)
	for i := 2; i <= 281; i++ {
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("m-paused-%d", i), i, []byte(`{"content":"paused filler message"}`))
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())

	// Now delete m-victim (its search_dirty ticket is > 280).
	_, err = wdb.ExecContext(ctx, `DELETE FROM messages WHERE id = 'm-victim'`)
	require.NoError(t, err)

	processed, err := store.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, processed, "paused DrainDirtyOnce must paginate past >256 non-delete tickets to drain deletion")

	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("secret_behind_300_paused_items"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)
}

func TestDeleteRevisionSubgroupAndFailoverSuccessorRefreshFlags(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	now := "2026-01-01T00:00:00.000Z"
	insertAgent(t, wdb, "ag-arch", "", "ws-1", "Archived Author", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, err := wdb.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-arch'`)
	require.NoError(t, err)

	// 1. Deleted artifact_revision: grp-rev-root authored by archived agent, rev-active authored by direct owner (unarchived).
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
		VALUES ('snap-del', 1, 1, 'text/markdown', 'rev_body_token', 1, 14)`)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-rev-root', 'user-1', 'grp-rev-root', 0, '', 'Rev Root', 'rev_root_needle', 'ag-arch', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
		VALUES ('fam-del', 'user-1', ?, 'grp-rev-root', 'grp-rev-root', 'doc.md', ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-active', 'fam-del', 1, 'snap-del', 'Active Rev', ?)`, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	// Initially grp-rev-root is unarchived because rev-active is direct-owner (active).
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("rev_root_needle"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)

	// Deleting rev-active leaves only archived grp-rev-root -> must become archived!
	_, err = wdb.ExecContext(ctx, `DELETE FROM artifact_revisions WHERE id = 'rev-active'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("rev_root_needle"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "deleting last active revision must recompute ancestor root group to archived")

	// 2. Deleted subgroup artifact_group: grp-sub-root authored by archived agent, grp-sub-child authored by direct owner.
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-sub-root', 'user-1', 'grp-sub-root', 0, '', 'Sub Root', 'sub_root_needle', 'ag-arch', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, parent_group_id, depth, relative_path, title, summary, created_at, updated_at)
		VALUES ('grp-sub-child', 'user-1', 'grp-sub-root', 'grp-sub-root', 1, 'sub', 'Active Child', 'child', ?, ?)`, now, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("sub_root_needle"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)

	_, err = wdb.ExecContext(ctx, `DELETE FROM artifact_groups WHERE id = 'grp-sub-child'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("sub_root_needle"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "deleting last active subgroup must recompute root group to archived")

	// 3. Deleted live failover successor agent must mark predecessor as FlagClosed.
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO agents (id, workspace_id, title, agent_provider, closed_at, replaced_by_agent_id)
		VALUES ('ag-prev', 'ws-1', 'Prev Attempt', 1, ?, 'ag-succ')`, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO agents (id, workspace_id, title, agent_provider, replaces_agent_id)
		VALUES ('ag-succ', 'ws-1', 'Live Successor', 1, 'ag-prev')`)
	require.NoError(t, err)
	insertMessage(t, wdb, "m-prev", "ag-prev", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"failover_predecessor_needle"}`)
	drainAll(t, ctx, store)

	// While ag-succ is open, m-prev is searchable by default (not closed).
	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("failover_predecessor_needle"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Zero(t, res.Candidates[0].Flags&docindex.FlagClosed)

	// Delete ag-succ -> predecessor must now be refreshed to FlagClosed.
	_, err = wdb.ExecContext(ctx, `DELETE FROM agents WHERE id = 'ag-succ'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("failover_predecessor_needle"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates, "deleting live failover successor must hide predecessor from default search")

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains:       []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:        query.Parse("failover_predecessor_needle"),
		IncludeClosed: true,
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.NotZero(t, res.Candidates[0].Flags&docindex.FlagClosed)
}

func TestRegexSearchSyntaxLiteralsAndFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	docs := []docindex.DocInput{
		{Domain: leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, SourceID: "r-1", CreatedAtMs: 1000, UpdatedAtMs: 1000, Body: "The color is blue and foo appears here"},
		{Domain: leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, SourceID: "r-2", CreatedAtMs: 2000, UpdatedAtMs: 2000, Body: "British colour spelling and foobar token"},
		{Domain: leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, SourceID: "r-3", CreatedAtMs: 3000, UpdatedAtMs: 3000, Body: "Short go keyword and abba pattern"},
		{Domain: leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT, SourceID: "r-4", CreatedAtMs: 4000, UpdatedAtMs: 4000, Body: "Alternative delta signal"},
	}
	for _, d := range docs {
		require.NoError(t, store.UpsertDocument(ctx, d))
	}

	for _, tc := range []struct {
		raw     string
		wantIDs []string
	}{
		{raw: `/\bfoo\b/`, wantIDs: []string{"r-1"}},
		{raw: `/colou?r/`, wantIDs: []string{"r-1", "r-2"}},
		{raw: `/foo(bar)?/`, wantIDs: []string{"r-1", "r-2"}},
		{raw: `/blue|delta/`, wantIDs: []string{"r-1", "r-4"}},
		{raw: `/[ab]{4}/`, wantIDs: []string{"r-3"}},
		{raw: `/\bgo\b/`, wantIDs: []string{"r-3"}},
	} {
		parsed := query.Parse(tc.raw)
		require.Empty(t, parsed.Error, tc.raw)
		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  parsed,
		})
		require.NoError(t, err, tc.raw)
		var gotIDs []string
		for _, c := range res.Candidates {
			gotIDs = append(gotIDs, c.SourceID)
		}
		for _, want := range tc.wantIDs {
			assert.Contains(t, gotIDs, want, "regex %s must return candidate %s (got %v)", tc.raw, want, gotIDs)
		}
	}
}

func TestConcurrentStopIsRaceFree(t *testing.T) {
	t.Parallel()
	wdb, dir := openTestWorkerDB(t)

	for range 40 {
		ctx, cancel := context.WithCancel(t.Context())
		store := docindex.NewStore(dir, wdb, providers.Registry())
		store.Start(ctx)

		const callers = 8
		start := make(chan struct{})
		done := make(chan struct{}, callers)
		for range callers {
			go func() {
				<-start
				store.Stop()
				done <- struct{}{}
			}()
		}
		close(start)
		for range callers {
			<-done
		}
		cancel()
		require.NoError(t, store.Close())
	}
}

func TestDeletingAgentAuthorAndDirectOwnerAdditionsClearArchived(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	now := "2026-01-01T00:00:00.000Z"
	insertAgent(t, wdb, "ag-arch-1", "", "ws-1", "Archived One", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	insertAgent(t, wdb, "ag-arch-2", "", "ws-1", "Archived Two", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, err := wdb.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id IN ('ag-arch-1', 'ag-arch-2')`)
	require.NoError(t, err)

	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
		VALUES ('snap-a1', 1, 1, 'text/markdown', 'agent_authored_rev_body', 1, 23)`)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-ag-del', 'user-1', 'grp-ag-del', 0, '', 'Agent Group', 'agent_del_group_needle', 'ag-arch-1', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
		VALUES ('fam-ag-del', 'user-1', ?, 'grp-ag-del', 'grp-ag-del', 'note.md', ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, author_agent_id, created_at)
		VALUES ('rev-ag-del', 'fam-ag-del', 1, 'snap-a1', 'Agent Rev', 'ag-arch-1', ?)`, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	// Both group and revision are archived while ag-arch-1 is archived.
	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed: query.Parse("agent_authored_rev_body OR agent_del_group_needle"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)

	// Deleting ag-arch-1 treats missing author as unarchived for both its revision and group.
	_, err = wdb.ExecContext(ctx, `DELETE FROM agents WHERE id = 'ag-arch-1'`)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed: query.Parse("agent_authored_rev_body OR agent_del_group_needle"),
	})
	require.NoError(t, err)
	assert.Len(t, res.Candidates, 2, "deleting authoring agent must unarchive its revision and group")

	// Direct-owner adding a subgroup beneath an archived root group clears root archived flag.
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-do-sub', 'user-1', 'grp-do-sub', 0, '', 'Archived Root Sub', 'direct_owner_sub_root', 'ag-arch-2', ?, ?)`, now, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("direct_owner_sub_root"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)

	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, parent_group_id, depth, relative_path, title, summary, created_at, updated_at)
		VALUES ('grp-do-child', 'user-1', 'grp-do-sub', 'grp-do-sub', 1, 'manual', 'Direct Owner Sub', 'manual', ?, ?)`, now, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("direct_owner_sub_root"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1, "direct-owner subgroup addition must clear archived on root group")

	// Direct-owner adding a revision beneath an archived root group clears root archived flag.
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
		VALUES ('grp-do-rev', 'user-1', 'grp-do-rev', 0, '', 'Archived Root Rev', 'direct_owner_rev_root', 'ag-arch-2', ?, ?)`, now, now)
	require.NoError(t, err)
	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
		VALUES ('fam-do-rev', 'user-1', ?, 'grp-do-rev', 'grp-do-rev', 'manual.md', ?)`, now, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("direct_owner_rev_root"),
	})
	require.NoError(t, err)
	assert.Empty(t, res.Candidates)

	_, err = wdb.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-do-new', 'fam-do-rev', 1, 'snap-a1', 'Manual Rev', ?)`, now)
	require.NoError(t, err)
	drainAll(t, ctx, store)

	res, err = store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
		Parsed:  query.Parse("direct_owner_rev_root"),
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1, "direct-owner revision addition must clear archived on root group")
}

func TestBackfillTenThousandMessages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	const total = 10050
	insertAgent(t, wdb, "ag-10k", "", "ws-10k", "Bulk", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, 'ag-10k', ?, 'sess-1', 1, ?, 1, ?)`)
	require.NoError(t, err)
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= total; i++ {
		ts := baseTime.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")
		var payload string
		switch i {
		case 1:
			payload = `{"content":"oldest_tenk_anchor"}`
		case total:
			payload = `{"content":"newest_tenk_anchor"}`
		default:
			payload = `{"content":"bulk msg"}`
		}
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("m10k-%05d", i), i, []byte(payload), ts)
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	// Clear trigger-generated dirty rows so BackfillStep performs the full 10k backfill.
	_, err = tx.ExecContext(ctx, `DELETE FROM search_dirty`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	steps := 0
	for {
		done, bfErr := store.BackfillStep(ctx)
		require.NoError(t, bfErr)
		steps++
		if done {
			break
		}
		require.Less(t, steps, 200, "10k backfill must converge within the step limit")
	}

	snap := store.Status(ctx)
	assert.True(t, snap.BackfillComplete)
	assert.Equal(t, uint64(total), snap.ChatDocCount)

	for _, needle := range []struct {
		term   string
		wantID string
	}{
		{term: "newest_tenk_anchor", wantID: fmt.Sprintf("m10k-%05d", total)},
		{term: "oldest_tenk_anchor", wantID: "m10k-00001"},
	} {
		res, sErr := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse(needle.term),
		})
		require.NoError(t, sErr)
		require.Len(t, res.Candidates, 1)
		assert.Equal(t, needle.wantID, res.Candidates[0].SourceID)
	}
}

func TestConcurrentLiveWritesDuringBackfill(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	insertAgent(t, wdb, "ag-conc", "", "ws-conc", "Concurrent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	tx, err := wdb.BeginTx(ctx, nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES (?, 'ag-conc', ?, 'sess-1', 1, ?, 1, '2026-01-01T10:00:00.000Z')`)
	require.NoError(t, err)
	for i := 1; i <= 320; i++ {
		_, err = stmt.ExecContext(ctx, fmt.Sprintf("m-pre-%03d", i), i, []byte(fmt.Sprintf(`{"content":"prefill_token_%03d"}`, i)))
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	_, err = tx.ExecContext(ctx, `DELETE FROM search_dirty`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	writeErrCh := make(chan error, 1)
	go func() {
		for i := 1; i <= 30; i++ {
			_, execErr := wdb.ExecContext(ctx, `
				INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
				VALUES (?, 'ag-conc', ?, 'sess-1', 1, ?, 1, '2026-01-01T12:00:00.000Z')`,
				fmt.Sprintf("m-live-%02d", i), 1000+i, []byte(fmt.Sprintf(`{"content":"live_concurrent_token_%02d"}`, i)))
			if execErr != nil {
				writeErrCh <- execErr
				return
			}
		}
		writeErrCh <- nil
	}()

	for range 20 {
		_, dErr := store.DrainDirtyOnce(ctx)
		require.NoError(t, dErr)
		done, bfErr := store.BackfillStep(ctx)
		require.NoError(t, bfErr)
		if done {
			break
		}
	}
	require.NoError(t, <-writeErrCh)
	drainAll(t, ctx, store)
	for range 10 {
		done, bfErr := store.BackfillStep(ctx)
		require.NoError(t, bfErr)
		if done {
			break
		}
	}

	assert.Equal(t, uint64(350), store.Status(ctx).ChatDocCount)
	for _, needle := range []string{"prefill_token_001", "prefill_token_320", "live_concurrent_token_01", "live_concurrent_token_30"} {
		res, sErr := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse(needle),
		})
		require.NoError(t, sErr)
		require.Len(t, res.Candidates, 1, "expected hit for %s", needle)
	}
}

func TestDeepReviewClusterARegressions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("TRAPS-5 deterministic JSON artifact extraction", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"zeta":"last","alpha":"first","middle":"mid","beta":"second","gamma":"third"}`)
		first := docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE, raw, nil).Body
		for range 25 {
			assert.Equal(t, first, docindex.ExtractArtifactText(leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE, raw, nil).Body)
		}
	})

	t.Run("TRAPS-2 BuildVerifiedSnippet handles Unicode case-fold byte-length drift", func(t *testing.T) {
		t.Parallel()
		text := "İ K alpha_target suffix"
		segs, start, end := docindex.BuildVerifiedSnippet(text, []string{"alpha_target"}, 60, false)
		require.NotEmpty(t, segs)
		wantStart := strings.Index(text, "alpha_target")
		assert.Equal(t, uint64(wantStart), start)
		assert.Equal(t, uint64(wantStart+len("alpha_target")), end)
		var matched string
		for _, s := range segs {
			if s.GetMatched() {
				matched += s.GetText()
			}
		}
		assert.Equal(t, "alpha_target", matched)
	})

	t.Run("TRAPS-3 SQLite URI escaping for ? and # paths", func(t *testing.T) {
		t.Parallel()
		wdb, _ := openTestWorkerDB(t)
		dirName := "dir#with?special%chars"
		if runtime.GOOS == "windows" {
			dirName = "dir#with%20special%chars"
		}
		specialDir := filepath.Join(t.TempDir(), dirName)
		store := docindex.NewStore(specialDir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		_, statErr := os.Stat(store.DBPath())
		require.NoError(t, statErr, "search.db must be created at the exact path with special URI characters")
	})

	t.Run("SCAN-6 fallback filter-only scan marks Approximate when capped", func(t *testing.T) {
		t.Parallel()
		wdb, dir := openTestWorkerDB(t)
		store := docindex.NewStore(dir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		for i := range 140 {
			require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
				Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
				SourceID:    fmt.Sprintf("cap-%03d", i),
				CreatedAtMs: int64(1000 + i),
				UpdatedAtMs: int64(1000 + i),
				Body:        fmt.Sprintf("message body %03d", i),
			}))
		}
		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse("-nonexistent_term"),
			Limit:   10,
		})
		require.NoError(t, err)
		assert.True(t, res.Approximate, "capped queryFilterOnly fallback must report Approximate=true")
	})

	t.Run("SCAN-7 mergePendingRows reflects pending agent rename before drain", func(t *testing.T) {
		t.Parallel()
		wdb, dir := openTestWorkerDB(t)
		store := docindex.NewStore(dir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		insertAgent(t, wdb, "ag-pend", "", "ws-1", "Original Title", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		insertMessage(t, wdb, "m-pend", "ag-pend", 1, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"content":"body content"}`)
		drainAll(t, ctx, store)

		_, err := wdb.ExecContext(ctx, `UPDATE agents SET title = 'RenamedUniqueHeader' WHERE id = 'ag-pend'`)
		require.NoError(t, err)

		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  query.Parse("RenamedUniqueHeader"),
		})
		require.NoError(t, err)
		require.Len(t, res.Candidates, 1, "pending AGENT dirty ticket must be reflected immediately in live search")
		assert.Equal(t, "m-pend", res.Candidates[0].SourceID)
	})

	t.Run("SCAN-8 paused deletion does not re-upsert surviving docs after Clear", func(t *testing.T) {
		t.Parallel()
		wdb, dir := openTestWorkerDB(t)
		store := docindex.NewStore(dir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		now := "2026-01-01T00:00:00.000Z"
		_, err := wdb.ExecContext(ctx, `
			INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
			VALUES ('snap-p', 1, 1, 'text/markdown', 'body_paused_clear', 1, 17)`)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, created_at, updated_at)
			VALUES ('grp-p-root', 'user-1', 'grp-p-root', 0, '', 'Paused Root', 'root', ?, ?)`, now, now)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
			VALUES ('fam-p', 'user-1', ?, 'grp-p-root', 'grp-p-root', 'a.md', ?)`, now, now)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
			VALUES ('rev-p-1', 'fam-p', 1, 'snap-p', 'Rev 1', ?)`, now)
		require.NoError(t, err)
		drainAll(t, ctx, store)

		require.NoError(t, store.Clear(ctx))
		assert.Zero(t, store.Status(ctx).DocCount)

		_, err = wdb.ExecContext(ctx, `DELETE FROM artifact_revisions WHERE id = 'rev-p-1'`)
		require.NoError(t, err)
		_, err = store.DrainDirtyOnce(ctx)
		require.NoError(t, err)
		assert.Zero(t, store.Status(ctx).DocCount, "paused deletion must never re-upsert surviving docs into a cleared index")
	})

	t.Run("HANDOFF-31 deleting entire artifact_family recomputes former root group archived flag", func(t *testing.T) {
		t.Parallel()
		wdb, dir := openTestWorkerDB(t)
		store := docindex.NewStore(dir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		now := "2026-01-01T00:00:00.000Z"
		insertAgent(t, wdb, "ag-fam-arch", "", "ws-1", "Archived", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		_, err := wdb.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-fam-arch'`)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, source, content_compression, uncompressed_size)
			VALUES ('snap-fam', 1, 1, 'text/markdown', 'body', 1, 4)`)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, author_agent_id, created_at, updated_at)
			VALUES ('grp-fam-root', 'user-1', 'grp-fam-root', 0, '', 'Fam Root', 'fam_del_root_needle', 'ag-fam-arch', ?, ?)`, now, now)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, parent_group_id, root_group_id, group_relative_path, created_at)
			VALUES ('fam-del-whole', 'user-1', ?, 'grp-fam-root', 'grp-fam-root', 'doc.md', ?)`, now, now)
		require.NoError(t, err)
		_, err = wdb.ExecContext(ctx, `
			INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
			VALUES ('rev-fam-whole', 'fam-del-whole', 1, 'snap-fam', 'Direct Rev', ?)`, now)
		require.NoError(t, err)
		drainAll(t, ctx, store)

		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
			Parsed:  query.Parse("fam_del_root_needle"),
		})
		require.NoError(t, err)
		require.Len(t, res.Candidates, 1)

		_, err = wdb.ExecContext(ctx, `DELETE FROM artifact_families WHERE id = 'fam-del-whole'`)
		require.NoError(t, err)
		drainAll(t, ctx, store)

		res, err = store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP},
			Parsed:  query.Parse("fam_del_root_needle"),
		})
		require.NoError(t, err)
		assert.Empty(t, res.Candidates, "deleting entire artifact_family must recompute former root group archived flag")
	})

	t.Run("SCAN-9 failed Rebuild clears rebuilding and records LastError", func(t *testing.T) {
		t.Parallel()
		wdb, _ := openTestWorkerDB(t)
		roDir := t.TempDir()
		roStore := docindex.NewStore(roDir, wdb, providers.Registry())
		defer func() { _ = roStore.Close() }()
		require.NoError(t, roStore.ApplyOwner(ctx, "user-1"))

		// Cancel context so OpenWriterReader fails deterministically on every platform (including Windows and root).
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		err := roStore.Rebuild(canceledCtx)
		require.Error(t, err)
		snap := roStore.Status(ctx)
		assert.Equal(t, leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_ERROR, snap.State, "failed Rebuild must transition to ERROR, not stay REBUILDING")
		assert.NotEmpty(t, snap.LastError)
	})

	t.Run("SCAN-15 lowering doc_quota_bytes evicts oldest documents", func(t *testing.T) {
		t.Parallel()
		wdb, dir := openTestWorkerDB(t)
		store := docindex.NewStore(dir, wdb, providers.Registry())
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		// Insert enough large unique-token documents to exceed 1 MiB.
		payload := strings.Repeat("token_alpha_beta_gamma_delta_epsilon ", 180)
		for i := range 220 {
			require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
				Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
				SourceID:    fmt.Sprintf("quota-%04d", i),
				CreatedAtMs: int64(1000 + i),
				UpdatedAtMs: int64(1000 + i),
				Body:        fmt.Sprintf("unique_doc_%04d %s", i, payload),
			}))
		}
		before := store.Status(ctx)
		require.Equal(t, uint64(220), before.DocCount)
		require.Greater(t, before.DiskBytes, uint64(1048576), "test corpus must exceed 1 MiB minimum quota")

		require.NoError(t, store.SetQuotaBytes(ctx, 1048576))
		after := store.Status(ctx)
		assert.Less(t, after.DocCount, before.DocCount, "enforcing doc_quota_bytes must evict oldest docs")
		assert.LessOrEqual(t, after.DiskBytes, uint64(1048576), "disk usage must shrink to or below doc_quota_bytes")
	})
}

func TestCorpusStatsDocFreqsAreDomainScoped(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "chat-1",
		CreatedAtMs: 1000,
		UpdatedAtMs: 1000,
		Body:        "rarecrossterm commonchatterm",
	}))
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "chat-2",
		CreatedAtMs: 1001,
		UpdatedAtMs: 1001,
		Body:        "commonchatterm",
	}))
	for i := range 5 {
		require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			SourceID:    fmt.Sprintf("art-%d", i),
			CreatedAtMs: int64(2000 + i),
			UpdatedAtMs: int64(2000 + i),
			Body:        "rarecrossterm artifactbody",
		}))
	}

	dfOf := func(stats *leapmuxv1.SearchCorpusStats, term string) uint32 {
		for _, tc := range stats.GetDocFreqs() {
			if tc.GetTerm() == term {
				return tc.GetCount()
			}
		}
		return 0
	}

	chatRes, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("rarecrossterm commonchatterm"),
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(2), chatRes.CorpusStats.GetDocCount())
	assert.Equal(t, uint32(1), dfOf(chatRes.CorpusStats, "rarecrossterm"), "CHAT doc_freq must not include ARTIFACT docs")
	assert.Equal(t, uint32(2), dfOf(chatRes.CorpusStats, "commonchatterm"))

	artRes, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT},
		Parsed:  query.Parse("rarecrossterm"),
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(5), artRes.CorpusStats.GetDocCount())
	assert.Equal(t, uint32(5), dfOf(artRes.CorpusStats, "rarecrossterm"), "ARTIFACT doc_freq must not include CHAT docs")

	bothRes, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		},
		Parsed: query.Parse("rarecrossterm"),
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(6), dfOf(bothRes.CorpusStats, "rarecrossterm"))

	// Replace one artifact doc removing the term, and delete another artifact doc.
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		SourceID:    "art-0",
		CreatedAtMs: 2000,
		UpdatedAtMs: 3000,
		Body:        "replacementonly",
	}))
	require.NoError(t, store.DeleteDocumentBySourceID(ctx, "art-1"))

	artResAfter, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT},
		Parsed:  query.Parse("rarecrossterm"),
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(3), dfOf(artResAfter.CorpusStats, "rarecrossterm"))

	chatResAfter, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("rarecrossterm"),
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(1), dfOf(chatResAfter.CorpusStats, "rarecrossterm"))
}

func TestCompiledExpressionWholeWordPositiveRegexesAndSnippetSpan(t *testing.T) {
	t.Parallel()

	// DESIGN-5: CompileExpressionWithOptions supports WholeWord and PositiveRegexes.
	parsed := query.Parse(`foo /err_\d+/ -/skip_\d+/`)
	ce := docindex.CompileExpressionWithOptions(parsed.Expr, docindex.CompileOptions{
		CaseSensitive: false,
		WholeWord:     true,
	})
	assert.Len(t, ce.PositiveRegexes(), 1, "only non-negated inline regexes belong in PositiveRegexes")
	assert.True(t, ce.MatchText("foo err_42 ok"))
	assert.False(t, ce.MatchText("foobar err_42 ok"), "wholeWord must reject substring match")
	assert.False(t, ce.MatchText("foo err_42x ok"), "wholeWord must reject regex match lacking word boundary")
	assert.False(t, ce.MatchText("foo err_42 skip_99"), "negated inline regex must still exclude")

	// BuildSnippetForByteSpan preserves UTF-8 rune boundaries around multibyte neighbors.
	text := "가나다라 target 마바사아"
	start := strings.Index(text, "target")
	end := start + len("target")
	segs, gotStart, gotEnd := docindex.BuildSnippetForByteSpan(text, start, end, 12)
	assert.Equal(t, uint64(start), gotStart)
	assert.Equal(t, uint64(end), gotEnd)
	var matched string
	for _, seg := range segs {
		if seg.GetMatched() {
			matched = seg.GetText()
		}
	}
	assert.Equal(t, "target", matched)
}

func TestPendingMergeHonorsCaseSensitiveAndWholeWord(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	insertAgent(t, wdb, "ag-pend", "", "ws-1", "Pending Agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, err := wdb.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('mp-1', 'ag-pend', 1, 's1', ?, ?, 1, '2026-01-05T12:00:00.000Z'),
			('mp-2', 'ag-pend', 2, 's1', ?, ?, 1, '2026-01-05T12:01:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"alpha lowerbeta pending"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"alpha betaGamma pending"}`))
	require.NoError(t, err)
	// Intentionally do NOT drain so rows stay in search_dirty and go through mergePendingRows.

	resCase, err := store.Search(ctx, docindex.SearchOptions{
		Domains:       []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:        query.Parse("alpha -Lowerbeta"),
		CaseSensitive: true,
	})
	require.NoError(t, err)
	var caseIDs []string
	for _, c := range resCase.Candidates {
		caseIDs = append(caseIDs, c.SourceID)
	}
	assert.Contains(t, caseIDs, "mp-1", "pending merge must honor CaseSensitive on NOT")

	resWord, err := store.Search(ctx, docindex.SearchOptions{
		Domains:   []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:    query.Parse("alpha -beta"),
		WholeWord: true,
	})
	require.NoError(t, err)
	var wordIDs []string
	for _, c := range resWord.Candidates {
		wordIDs = append(wordIDs, c.SourceID)
	}
	assert.Contains(t, wordIDs, "mp-2", "pending merge must honor WholeWord on NOT")
}

func TestAltitude5_AnalyzedVsSubstringAndVocabCompound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	// Seed indexed German compound doc + standalone remainder "Verbindung" so
	// Tier 4 checked-compound splitting can verify "datenbank" + "verbindung".
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "idx-de-1",
		CreatedAtMs: 1000,
		UpdatedAtMs: 1000,
		Body:        "Datenbankverbindung stabil",
	}))
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
		SourceID:    "idx-de-2",
		CreatedAtMs: 1001,
		UpdatedAtMs: 1001,
		Body:        "Verbindung hergestellt",
	}))

	// 1. Analyzed mode (AllowSubstring: false) rejects substring false positives and accepts compound via VocabLookup.
	ceTable := docindex.CompileExpressionWithOptions(query.Parse("table").Expr, docindex.CompileOptions{
		AllowSubstring: false,
	})
	assert.False(t, ceTable.MatchText("very comfortable chair"), "analyzed mode must reject substring 'table' inside 'comfortable'")
	assert.True(t, ceTable.MatchText("database table schema"), "analyzed mode must match real token 'table'")

	ceRunNotTable := docindex.CompileExpressionWithOptions(query.Parse("running -table").Expr, docindex.CompileOptions{
		AllowSubstring: false,
	})
	assert.True(t, ceRunNotTable.MatchText("running comfortably in a comfortable room"), "NOT -table must not exclude 'comfortable'")

	cePhrase := docindex.CompileExpressionWithOptions(query.Parse(`"he cat"`).Expr, docindex.CompileOptions{
		AllowSubstring: false,
	})
	assert.False(t, cePhrase.MatchText("bathe caterpillar"), "analyzed phrase must not match across word interiors")
	assert.True(t, cePhrase.MatchText("he cat jumped"), "analyzed phrase must match real token sequence")

	ceCompound := docindex.CompileExpressionWithOptions(query.Parse("datenbank").Expr, docindex.CompileOptions{
		AllowSubstring: false,
		VocabLookup:    store.VocabLookup(ctx),
	})
	assert.True(t, ceCompound.MatchText("Datenbankverbindung stabil"), "VocabLookup must preserve Tier 4 compound matches")

	// 2. Pending-row merge uses AllowSubstring: false so pending rows match FTS5 semantics.
	insertAgent(t, wdb, "ag-alt5", "", "ws-1", "ALT5 Agent", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	_, err := wdb.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-alt5-comf', 'ag-alt5', 1, 's1', ?, ?, 1, '2026-01-05T12:00:00.000Z'),
			('m-alt5-real', 'ag-alt5', 2, 's1', ?, ?, 1, '2026-01-05T12:01:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"running comfortable setup"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"running table setup"}`))
	require.NoError(t, err)

	resTable, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("table"),
	})
	require.NoError(t, err)
	var tableIDs []string
	for _, c := range resTable.Candidates {
		tableIDs = append(tableIDs, c.SourceID)
	}
	assert.Contains(t, tableIDs, "m-alt5-real")
	assert.NotContains(t, tableIDs, "m-alt5-comf", "pending merge must not match 'table' inside 'comfortable'")

	resNotTable, err := store.Search(ctx, docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Parsed:  query.Parse("running -table"),
	})
	require.NoError(t, err)
	var notTableIDs []string
	for _, c := range resNotTable.Candidates {
		notTableIDs = append(notTableIDs, c.SourceID)
	}
	assert.Contains(t, notTableIDs, "m-alt5-comf", "pending merge running -table must keep 'comfortable'")
	assert.NotContains(t, notTableIDs, "m-alt5-real")

	// 3. Unindexed substring mode (AllowSubstring: true) stays intact for Memory/Reviews/Automations.
	ceSub := docindex.CompileExpressionWithOptions(query.Parse("table").Expr, docindex.CompileOptions{
		AllowSubstring: true,
	})
	assert.True(t, ceSub.MatchText("comfortable"))
}

func TestAltitude8_ArtifactMetaColumnPushdown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:        leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		SourceID:      "rev-md-a",
		ParentID:      "art-1",
		Flags:         docindex.FlagLatestVersion,
		ArtifactKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		AuthorAgentID: "ag-1",
		WorkingDir:    "/repo/alpha",
		CreatedAtMs:   1000,
		UpdatedAtMs:   1000,
		Body:          "shared_meta_pushdown_token",
	}))
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:        leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		SourceID:      "rev-html-b",
		ParentID:      "art-2",
		Flags:         docindex.FlagLatestVersion,
		ArtifactKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		AuthorAgentID: "ag-2",
		WorkingDir:    "/repo/beta",
		CreatedAtMs:   1001,
		UpdatedAtMs:   1001,
		Body:          "shared_meta_pushdown_token",
	}))
	require.NoError(t, store.UpsertDocument(ctx, docindex.DocInput{
		Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		SourceID:    "grp-1",
		ParentID:    "grp-1",
		CreatedAtMs: 1002,
		UpdatedAtMs: 1002,
		Body:        "shared_meta_pushdown_token",
	}))

	res, err := store.Search(ctx, docindex.SearchOptions{
		Domains:        []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT},
		Parsed:         query.Parse("shared_meta_pushdown_token"),
		ArtifactKinds:  []leapmuxv1.ArtifactKind{leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML},
		AuthorAgentIDs: []string{"ag-2"},
		WorkingDirs:    []string{"/repo/beta"},
	})
	require.NoError(t, err)
	require.Len(t, res.Candidates, 1)
	assert.Equal(t, "rev-html-b", res.Candidates[0].SourceID)
}

func TestDocIndex_CJKAndKoreanJosaEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wdb, dir := openTestWorkerDB(t)

	store := docindex.NewStore(dir, wdb, providers.Registry())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	docs := []docindex.DocInput{
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "ko-inflected",
			ParentID:    "ag-cjk",
			CreatedAtMs: 1000,
			UpdatedAtMs: 1000,
			Body:        "워크스페이스에서 데이터베이스를 초기화하고 인덱스를 재구축합니다. API 호출과 JWT토큰 검증, 고양이가 잠듭니다.",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "ko-split-decoy",
			ParentID:    "ag-cjk",
			CreatedAtMs: 1001,
			UpdatedAtMs: 1001,
			Body:        "인덱 구간과 덱스 구간은 서로 떨어져 있고 고양시에서 양이 늘었습니다.",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "zh-tc",
			ParentID:    "ag-cjk",
			CreatedAtMs: 1002,
			UpdatedAtMs: 1002,
			Body:        "系統設定已完成，數據庫連接錯誤已修復。",
		},
		{
			Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT,
			SourceID:    "ja-mixed",
			ParentID:    "ag-cjk",
			CreatedAtMs: 1003,
			UpdatedAtMs: 1003,
			Body:        "新しい設定ファイルを読み込み、データベース接続エラーを解決しました。半角カタカナ対応。",
		},
	}
	for _, doc := range docs {
		require.NoError(t, store.UpsertDocument(ctx, doc))
	}

	assertMatch := func(q, wantID string) {
		t.Helper()
		parsed := query.Parse(q)
		res, err := store.Search(ctx, docindex.SearchOptions{
			Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
			Parsed:  parsed,
		})
		require.NoError(t, err, "query=%q", q)
		var ids []string
		for _, c := range res.Candidates {
			ids = append(ids, c.SourceID)
		}
		assert.Contains(t, ids, wantID, "FTS search for %q must find %s (got %v)", q, wantID, ids)
		for _, doc := range docs {
			if doc.SourceID == wantID {
				assert.True(t, docindex.MatchesExpression(doc.Body, parsed.Expr, false),
					"MatchesExpression for %q must match %s", q, wantID)
			}
		}
	}

	// 1. Bare 3+ syllable Korean nouns match inflected documents with 조사.
	assertMatch("인덱스", "ko-inflected")
	assertMatch("데이터베이스", "ko-inflected")
	assertMatch("워크스페이스", "ko-inflected")
	assertMatch("고양이", "ko-inflected")

	// 2. Differently-inflected Korean queries match inflected documents.
	assertMatch("인덱스가", "ko-inflected")
	assertMatch("데이터베이스에", "ko-inflected")
	assertMatch("워크스페이스를", "ko-inflected")
	assertMatch("고양이를", "ko-inflected")

	// 3. Mixed English/ASCII + Korean 조사 queries match bare ASCII/mixed docs.
	assertMatch("API를", "ko-inflected")
	assertMatch("API에서", "ko-inflected")
	assertMatch("JWT토큰을", "ko-inflected")

	// 4. Split-word bigram decoys ("인덱 ... 덱스", "고양시 ... 양이") must NOT pass verification.
	assert.False(t, docindex.MatchesExpression(docs[1].Body, query.Parse("인덱스").Expr, false))
	assert.False(t, docindex.MatchesExpression(docs[1].Body, query.Parse("고양이").Expr, false))

	// 5. Simplified Chinese queries match Traditional Chinese doc (including 系统 -> 系統).
	assertMatch("系统", "zh-tc")
	assertMatch("数据库", "zh-tc")
	assertMatch("连接错误", "zh-tc")

	// 6. Japanese mixed Kanji+Hiragana+Katakana + halfwidth Katakana NFKC parity.
	assertMatch("設定ファイル", "ja-mixed")
	assertMatch("データベース接続", "ja-mixed")
	assertMatch("新しい設定", "ja-mixed")
	assertMatch("ｶﾀｶﾅ", "ja-mixed")

	// 7. Verified snippets highlight Korean 조사 roots and Chinese SC<->TC variants.
	koText := strings.Repeat("앞부분 설명 문장입니다. ", 25) + "여기에 데이터베이스를 연결했습니다."
	segs, startOff, endOff := docindex.BuildVerifiedSnippet(koText, []string{"데이터베이스에서"}, 80, false)
	require.Greater(t, endOff, startOff)
	assert.Equal(t, "데이터베이스", koText[startOff:endOff])
	assert.True(t, slices.ContainsFunc(segs, func(s *leapmuxv1.SearchTextSegment) bool {
		return s.GetMatched() && s.GetText() == "데이터베이스"
	}))

	zhText := strings.Repeat("前置說明文字內容。", 25) + "這是系統設定與數據庫連接。"
	zhSegs, zhStart, zhEnd := docindex.BuildVerifiedSnippet(zhText, []string{"系统"}, 80, false)
	require.Greater(t, zhEnd, zhStart)
	assert.Equal(t, "系統", zhText[zhStart:zhEnd])
	assert.True(t, slices.ContainsFunc(zhSegs, func(s *leapmuxv1.SearchTextSegment) bool {
		return s.GetMatched() && s.GetText() == "系統"
	}))
}
