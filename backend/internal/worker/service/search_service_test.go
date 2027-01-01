package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/util/pathutil"
)

func collectSearchStreamError(w *testResponseWriter) *leapmuxv1.RpcError {
	for _, msg := range w.streamsSnapshot() {
		if msg.GetError() != nil {
			return msg.GetError()
		}
	}
	return nil
}

func collectSearchEvents(t *testing.T, w *testResponseWriter) ([]*leapmuxv1.SearchHit, []*leapmuxv1.SearchMatchLocation, *leapmuxv1.SearchStreamEnd) {
	t.Helper()
	var hits []*leapmuxv1.SearchHit
	var locs []*leapmuxv1.SearchMatchLocation
	var end *leapmuxv1.SearchStreamEnd
	for _, msg := range w.streamsSnapshot() {
		if msg.GetError() != nil {
			t.Fatalf("unexpected stream error: code=%d msg=%s", msg.GetError().GetCode(), msg.GetError().GetMessage())
		}
		if len(msg.GetPayload()) == 0 {
			continue
		}
		var ev leapmuxv1.SearchStreamEvent
		require.NoError(t, proto.Unmarshal(msg.GetPayload(), &ev))
		switch e := ev.Event.(type) {
		case *leapmuxv1.SearchStreamEvent_Hits:
			hits = append(hits, e.Hits.GetHits()...)
		case *leapmuxv1.SearchStreamEvent_Locations:
			locs = append(locs, e.Locations.GetLocations()...)
		case *leapmuxv1.SearchStreamEvent_End:
			end = e.End
		}
	}
	return hits, locs, end
}

func TestSearchService_TranscriptsCodeArtifactsReviewsAndIndexStatus(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	// 1. Seed open + closed agent messages for SearchTranscripts.
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID:            "ag-open",
		WorkspaceID:   "ws-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    dataDir,
		Title:         "Open Chat",
		Options:       "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-open-1', 'ag-open', 1, 's1', ?, ?, 1, '2026-01-01T12:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"distributed bm25 transcript_needle_alpha"}`))
	require.NoError(t, err)

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID:            "ag-closed",
		WorkspaceID:   "ws-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		WorkingDir:    dataDir,
		Title:         "Closed Chat",
		Options:       "{}",
	}))
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-closed-1', 'ag-closed', 1, 's2', ?, ?, 1, '2026-01-01T12:01:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"closed chat transcript_needle_alpha"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = '2026-01-02T00:00:00.000Z' WHERE id = 'ag-closed'`)
	require.NoError(t, err)

	// Drain dirty queue into search.db.
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// Ranked search excludes closed by default.
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "transcript_needle_alpha"},
	}, w)
	hits, _, end := collectSearchEvents(t, w)
	require.NotNil(t, end)
	assert.True(t, end.GetComplete())
	require.Len(t, hits, 1)
	assert.Equal(t, "ag-open", hits[0].GetChat().GetAgentId())

	// With include_closed=true, both open and closed chats match.
	wClosed := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:        &leapmuxv1.SearchCommonQuery{RawQuery: "transcript_needle_alpha"},
		IncludeClosed: true,
	}, wClosed)
	hitsClosed, _, _ := collectSearchEvents(t, wClosed)
	assert.Len(t, hitsClosed, 2)

	// MATCH_LOCATIONS mode returns per-message locations for in-chat Find.
	wLocs := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{
			RawQuery:   "transcript_needle_alpha",
			ResultMode: leapmuxv1.SearchResultMode_SEARCH_RESULT_MODE_MATCH_LOCATIONS,
		},
		AgentIds: []string{"ag-open"},
	}, wLocs)
	_, locs, locEnd := collectSearchEvents(t, wLocs)
	require.NotNil(t, locEnd)
	require.Len(t, locs, 1)
	assert.Equal(t, int64(1), locs[0].GetSeq())

	// 2. SearchCode over explicit root + Worker-wide discovery excluding archived-only worktrees.
	activeDir := t.TempDir()
	archivedDir := t.TempDir()
	svc.HomeDir = filepath.Dir(activeDir)
	require.NoError(t, os.WriteFile(filepath.Join(activeDir, "active.go"), []byte("package main\n// worker_wide_code_token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(archivedDir, "arch.go"), []byte("package main\n// worker_wide_code_token\n"), 0o600))

	// Register archivedDir as archived in agents (tab_locations) and also promote it into search-code.db.
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-active-root", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: activeDir, Title: "Active Root", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-archived-root", WorkspaceID: "ws-arch", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: archivedDir, Title: "Archived Root", Options: "{}",
	}))
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-archived-root'`)
	require.NoError(t, err)
	require.NoError(t, svc.Search.Code.PromoteRoot(ctx, archivedDir))

	// Worker-wide SearchCode (empty roots) finds activeDir and excludes archived-only archivedDir!
	wCode := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "worker_wide_code_token"},
	}, wCode)
	codeHits, _, codeEnd := collectSearchEvents(t, wCode)
	require.NotNil(t, codeEnd)
	require.Len(t, codeHits, 1, "archived-only indexed worktree must be excluded from Worker-wide discovery")
	assert.Equal(t, "active.go", codeHits[0].GetCode().GetRelPath())

	// 3. SearchArtifacts with UTF-8 binary text detection and direct-caller check.
	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"
	binCode := []byte("package demo\n// utf8_binary_artifact_token\n")
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
		VALUES ('snap-bin', ?, 1, 'text/plain', 'demo.go', ?, 1, ?)`,
		int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY), binCode, len(binCode))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, created_at)
		VALUES ('fam-bin', ?, ?, ?)`, owner, now, now)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-bin', 'fam-bin', 1, 'snap-bin', 'Demo Source', ?)`, now)
	require.NoError(t, err)
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	wArt := newTestWriter()
	artCaller := artifactTestCaller(t, svc)
	rawArtReq, err := proto.Marshal(&leapmuxv1.SearchArtifactsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "utf8_binary_artifact_token"},
	})
	require.NoError(t, err)
	d.DispatchWith(ctx, artCaller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
		Payload: rawArtReq,
	}, wArt)
	artHits, _, _ := collectSearchEvents(t, wArt)
	require.Len(t, artHits, 1)
	assert.True(t, artHits[0].GetArtifact().GetUtf8BinaryText())

	// 4. SearchReviews over redesigned review_draft_comments.
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, repo_root, branch_name, anchor_kind, file_path, new_start_line, new_end_line, side, quoted_hunk, body, created_at)
		VALUES ('rev-c-1', ?, 'ws-1', '/repo', 'main', 1, 'pkg/foo.go', 10, 12, 2, 'func foo()', 'review_comment_needle_beta', ?)`,
		owner, now)
	require.NoError(t, err)
	wRev := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "review_comment_needle_beta"},
	}, wRev)
	revHits, _, _ := collectSearchEvents(t, wRev)
	require.Len(t, revHits, 1)
	assert.Equal(t, "rev-c-1", revHits[0].GetReview().GetCommentId())
	assert.Equal(t, "ws-1", revHits[0].GetReview().GetWorkspaceId())
	require.NotNil(t, revHits[0].GetReview().GetAnchor().GetFileDiff())

	// 5. GetSearchIndexStatus filters domains by caller scopes; ManageSearchIndex refuses agents.
	limitedCaller := channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_READ),
	}
	wStatus := newTestWriter()
	rawStatusReq, err := proto.Marshal(&leapmuxv1.GetSearchIndexStatusRequest{})
	require.NoError(t, err)
	d.DispatchWith(ctx, limitedCaller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure,
		Payload: rawStatusReq,
	}, wStatus)
	require.Empty(t, wStatus.rejections())
	var statusResp leapmuxv1.GetSearchIndexStatusResponse
	require.NoError(t, proto.Unmarshal(wStatus.responsesSnapshot()[0].GetPayload(), &statusResp))
	require.NotNil(t, statusResp.GetDocStore(), "caller with SCOPE_AGENT_READ sees doc_store")
	assert.Nil(t, statusResp.GetCodeStore(), "caller without SCOPE_FILE_READ must not see code_store or indexed_roots")
	for _, dom := range statusResp.GetDomains() {
		assert.Equal(t, leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, dom.GetDomain(),
			"caller holding only SCOPE_AGENT_READ must not see CODE or ARTIFACT index status")
	}

	// Agent calling ManageSearchIndex is refused by registerUserOnly.
	agentCaller := channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.UnscopedGrant(),
		Agents: []channel.CallingAgent{{ID: "ag-open", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}},
	}
	wManage := newTestWriter()
	rawManageReq, err := proto.Marshal(&leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE,
	})
	require.NoError(t, err)
	d.DispatchWith(ctx, agentCaller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure,
		Payload: rawManageReq,
	}, wManage)
	require.Len(t, wManage.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), wManage.rejections()[0].code)
}

func TestSearchService_Rev5_FiveAnchorReviewsAndAttachments(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	// Seed all 5 ReviewCommentAnchor kinds across two workspaces + attachment filename.
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, repo_root, branch_name, anchor_kind,
			file_path, working_dir, diff_base, side, old_start_line, old_end_line, new_start_line, new_end_line,
			quoted_hunk, body, created_at
		) VALUES (
			'c-diff', ?, 'ws-1', '/repo', 'feat/search', 1,
			'pkg/diff.go', '/repo', 'merge-base-vs-working', 2, 0, 0, 14, 18,
			'+return err', 'diff body check', ?
		)`, owner, now)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, repo_root, branch_name, anchor_kind,
			file_path, working_dir, diff_base, new_start_line, new_end_line, body, created_at
		) VALUES (
			'c-lines', ?, 'ws-1', '/repo', 'feat/search', 2,
			'pkg/lines.go', '/repo', 'working', 22, 25, 'file lines note', ?
		)`, owner, now)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, repo_root, branch_name, anchor_kind,
			file_path, working_dir, new_start_line, new_end_line, quote_exact, body, created_at
		) VALUES (
			'c-quote', ?, 'ws-1', '/repo', 'feat/search', 3,
			'docs/spec.md', '/repo', 5, 5, 'quoted_markdown_phrase', 'clarify wording', ?
		)`, owner, now)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, anchor_kind,
			artifact_id, artifact_revision_id, artifact_ordinal, artifact_title, artifact_element_id, artifact_element_label,
			body, created_at
		) VALUES (
			'c-art', ?, 'ws-1', 4,
			'art-1', 'rev-1', 2, 'Architecture Plan', 'sec-2', 'Diagram Node Alpha',
			'needs retry sequence', ?
		)`, owner, now)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, anchor_kind,
			chat_agent_id, chat_agent_title, chat_message_seq, chat_message_id, quote_exact,
			body, created_at
		) VALUES (
			'c-chat', ?, 'ws-2', 5,
			'ag-9', 'Migration Planner', 7, 'msg-7', 'drop table',
			'confirm backup first', ?
		)`, owner, now)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comment_attachments (id, comment_id, ordinal, filename, mime_type, data, size_bytes)
		VALUES ('att-1', 'c-art', 0, 'architecture-diagram.png', 'image/png', X'89504E47', 4)`)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (
			id, user_id, workspace_id, anchor_kind, terminal_id, terminal_title, terminal_line_count, quoted_hunk, body, created_at
		) VALUES ('c-term', ?, 'ws-3', 6, 'term-1', 'Integration Build', 2, 'connection refused', 'start the database', ?)`, owner, now)
	require.NoError(t, err)

	runSearch := func(q, ws string) []*leapmuxv1.SearchHit {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
			Common:      &leapmuxv1.SearchCommonQuery{RawQuery: q},
			WorkspaceId: ws,
		}, w)
		hits, _, _ := collectSearchEvents(t, w)
		return hits
	}

	// Match by attachment filename and verify populated anchor + attachment_names.
	attHits := runSearch("architecture-diagram.png", "ws-1")
	require.Len(t, attHits, 1)
	assert.Equal(t, "c-art", attHits[0].GetReview().GetCommentId())
	assert.Equal(t, []string{"architecture-diagram.png"}, attHits[0].GetReview().GetAttachmentNames())
	require.NotNil(t, attHits[0].GetReview().GetAnchor().GetArtifact())
	assert.Equal(t, "Diagram Node Alpha", attHits[0].GetReview().GetAnchor().GetArtifact().GetElementLabel())

	// Match by quote_exact on FILE_QUOTE anchor.
	quoteHits := runSearch("quoted_markdown_phrase", "ws-1")
	require.Len(t, quoteHits, 1)
	require.NotNil(t, quoteHits[0].GetReview().GetAnchor().GetFileQuote())

	// Match by chat_agent_title on CHAT_MESSAGE anchor, filtered by workspace.
	assert.Empty(t, runSearch("Migration Planner", "ws-1"))
	chatHits := runSearch("Migration Planner", "ws-2")
	require.Len(t, chatHits, 1)
	require.NotNil(t, chatHits[0].GetReview().GetAnchor().GetChatMessage())
	assert.Equal(t, int64(7), chatHits[0].GetReview().GetAnchor().GetChatMessage().GetMessageSeq())

	// Match by the title and by the selected text of a TERMINAL anchor.
	for _, q := range []string{"Integration Build", "connection refused"} {
		termHits := runSearch(q, "ws-3")
		require.Len(t, termHits, 1, q)
		assert.Equal(t, "Integration Build", termHits[0].GetTitle())
		assert.Equal(t, "Terminal selection", termHits[0].GetSubtitle())
		assert.Equal(t, "term-1", termHits[0].GetReview().GetAnchor().GetTerminal().GetTerminalId())
	}

	// Empty query with workspace filter returns all 4 ws-1 anchors (FILE_DIFF, FILE_LINES, FILE_QUOTE, ARTIFACT).
	allWS1 := runSearch("", "ws-1")
	assert.Len(t, allWS1, 4)
}

func TestSearchService_Rev5_FailoverPredecessorDefaultSearchAndExactIncludeClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	// Create failover chain: ag-old (closed, replaced by ag-live) -> ag-live (open in ws-live).
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-old", WorkspaceID: "ws-old", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Original Attempt", Options: "{}",
	}))
	seedSideChatAgentCreation(t, svc, "ag-old", svc.RegisteredBy().String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-live", WorkspaceID: "ws-live", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		WorkingDir: dataDir, Title: "Live Successor", Options: "{}",
	}))
	seedSideChatAgentCreation(t, svc, "ag-live", svc.RegisteredBy().String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-old-1', 'ag-old', 1, 's-old', ?, ?, 1, '2026-01-01T12:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"failover_predecessor_token_xyz"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-live-1', 'ag-live', 1, 's-live', ?, ?, 1, '2026-01-01T12:05:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"successor_only_token"}`))
	require.NoError(t, err)

	// Link failover replacement and mark ag-old closed while ag-live remains open.
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = '2026-01-01T12:04:00.000Z', replaced_by_agent_id = 'ag-live' WHERE id = 'ag-old'`)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET replaces_agent_id = 'ag-old' WHERE id = 'ag-live'`)
	require.NoError(t, err)

	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// Default SearchTranscripts (include_closed=false) MUST find ag-old because ag-live is open,
	// inheriting ws-live and marking is_historical_attempt=true + live_agent_id="ag-live".
	wDefault := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "failover_predecessor_token_xyz"},
		WorkspaceId: "ws-live",
	}, wDefault)
	hits, _, _ := collectSearchEvents(t, wDefault)
	require.Len(t, hits, 1)
	assert.False(t, hits[0].GetIsClosed())
	assert.Equal(t, "ag-old", hits[0].GetChat().GetAgentId())
	assert.True(t, hits[0].GetChat().GetIsHistoricalAttempt())
	assert.Equal(t, "ag-live", hits[0].GetChat().GetLiveAgentId())
	assert.Equal(t, "ws-live", hits[0].GetChat().GetWorkspaceId())

	// ListAgentMessages & GetAgentMessages with include_closed=true read exact ag-old rows without redirecting to ag-live.
	wList := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId:       "ag-old",
		IncludeClosed: true,
	}, wList)
	require.Empty(t, wList.rejections())
	var listResp leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wList.responsesSnapshot()[0].GetPayload(), &listResp))
	require.Len(t, listResp.GetMessages(), 1)
	assert.Equal(t, "m-old-1", listResp.GetMessages()[0].GetId())

	wGet := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
		AgentId:       "ag-old",
		Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: 1}},
		IncludeClosed: true,
	}, wGet)
	require.Empty(t, wGet.rejections())
	var getResp leapmuxv1.GetAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wGet.responsesSnapshot()[0].GetPayload(), &getResp))
	require.Len(t, getResp.GetMessages(), 1)
	assert.Equal(t, "m-old-1", getResp.GetMessages()[0].GetId())

	// Now close ag-live; trigger + kind-5 backward chain drain must move ag-old behind is:closed!
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = '2026-01-01T13:00:00.000Z' WHERE id = 'ag-live'`)
	require.NoError(t, err)
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	wAfterClose := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "failover_predecessor_token_xyz"},
	}, wAfterClose)
	hitsAfterClose, _, _ := collectSearchEvents(t, wAfterClose)
	assert.Empty(t, hitsAfterClose, "predecessor of a closed failover chain must stay hidden without include_closed")

	wAfterCloseInc := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:        &leapmuxv1.SearchCommonQuery{RawQuery: "failover_predecessor_token_xyz"},
		IncludeClosed: true,
	}, wAfterCloseInc)
	hitsAfterCloseInc, _, _ := collectSearchEvents(t, wAfterCloseInc)
	require.Len(t, hitsAfterCloseInc, 1)
	assert.True(t, hitsAfterCloseInc[0].GetIsClosed())
	assert.True(t, hitsAfterCloseInc[0].GetChat().GetIsHistoricalAttempt())
	assert.Empty(t, hitsAfterCloseInc[0].GetChat().GetLiveAgentId())
}

func TestSearchService_Rev5_ListArtifactsMultilingualFullTextAndFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"
	mdBody := []byte("# Runbook\n\nExponential retrying handles 网络延迟 gracefully.\n")
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
		VALUES ('snap-ml', ?, 1, 'text/markdown', 'runbook.md', ?, 1, ?)`,
		int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), mdBody, len(mdBody))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_id, latest_revision_created_at, created_at)
		VALUES ('fam-ml', ?, 'rev-ml', ?, ?)`, owner, now, now)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary, created_at)
		VALUES ('rev-ml', 'fam-ml', 1, 'snap-ml', 'Operations Guide', 'Plain summary', ?)`, now)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_groups (id, owner_user_id, root_group_id, title, summary, relative_path, retained_in_library, created_at, updated_at)
		VALUES ('grp-ml', ?, 'grp-ml', '网络延迟手册', 'Exponential retrying group', '', 1, ?, ?)`, owner, now, now)
	require.NoError(t, err)

	// Complete backfill & drain so docindex is READY.
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	done, err := svc.Search.Docs.BackfillStep(ctx)
	require.NoError(t, err)
	require.True(t, done)

	callListMode := func(q string, mode leapmuxv1.ArtifactListMode) *leapmuxv1.ListArtifactsResponse {
		w := newTestWriter()
		raw, mErr := proto.Marshal(&leapmuxv1.ListArtifactsRequest{
			Query: q,
			Mode:  mode,
		})
		require.NoError(t, mErr)
		d.DispatchWith(ctx, artifactTestCaller(t, svc), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
			Payload: raw,
		}, w)
		require.Empty(t, w.rejections())
		var resp leapmuxv1.ListArtifactsResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return &resp
	}
	callList := func(q string) *leapmuxv1.ListArtifactsResponse {
		return callListMode(q, leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY)
	}

	// Stemmed body term ("retry" matches "retrying" inside Markdown body) & Traditional Chinese ("網絡延遲" matches Simplified "网络延迟").
	stemResp := callList("retry")
	require.Len(t, stemResp.GetEntries(), 1)
	assert.Equal(t, "fam-ml", stemResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())

	tcResp := callList("網絡延遲")
	require.Len(t, tcResp.GetEntries(), 1)
	assert.Equal(t, "fam-ml", tcResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())

	// Group tree search matches artifact_groups via docindex SC<->TC folding.
	grpResp := callListMode("網絡延遲", leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY)
	require.Len(t, grpResp.GetEntries(), 1)
	assert.Equal(t, "grp-ml", grpResp.GetEntries()[0].GetGroup().GetGroupId())

	// Pausing docindex falls back to SQL metadata LIKE (title still matches, body-only / SC<->TC does not).
	require.NoError(t, svc.Search.Docs.Pause(ctx))
	assert.Empty(t, callList("網絡延遲").GetEntries())
	assert.Empty(t, callListMode("網絡延遲", leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY).GetEntries())
	titleResp := callList("Operations Guide")
	require.Len(t, titleResp.GetEntries(), 1)
}

func TestGlobFiles_Rev5_CodeIndexGitFastPathParity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	root := filepath.Join(svc.HomeDir, "git-glob-parity")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "routes"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".config"), 0o755))

	gitInit := exec.CommandContext(ctx, "git", "init", root)
	require.NoError(t, gitInit.Run())

	for rel, body := range map[string]string{
		".env.auth":       "SECRET=1\n",
		".config/auth.go": "package cfg\n",
		"AuthService.go":  "package main\n",
		"routes/[id].tsx": "export default null\n",
		"ignored.log":     "noise\n",
		".gitignore":      "*.log\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o600))
	}

	runGlob := func(req *leapmuxv1.GlobFilesRequest) *leapmuxv1.GlobFilesResponse {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, req, w)
		require.Empty(t, w.rejections())
		var resp leapmuxv1.GlobFilesResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return &resp
	}

	// Literal + ignore_case matches bracketed route without InvalidArgument and skips gitignored files.
	litResp := runGlob(&leapmuxv1.GlobFilesRequest{
		Path:       root,
		Pattern:    "[ID]",
		IgnoreCase: true,
		Literal:    true,
	})
	assert.ElementsMatch(t, []string{"routes/[id].tsx"}, litResp.GetPaths())

	// exclude_hidden=true skips dotfiles/dotdirs on the git ls-files fast path.
	noHidden := runGlob(&leapmuxv1.GlobFilesRequest{
		Path:          root,
		Pattern:       "*AUTH*",
		IgnoreCase:    true,
		ExcludeHidden: true,
	})
	assert.ElementsMatch(t, []string{"AuthService.go"}, noHidden.GetPaths())

	// exclude_hidden=false includes dotfiles/dotdirs on the git ls-files fast path while skipping .git.
	withHidden := runGlob(&leapmuxv1.GlobFilesRequest{
		Path:          root,
		Pattern:       "*AUTH*",
		IgnoreCase:    true,
		ExcludeHidden: false,
	})
	assert.ElementsMatch(t, []string{".env.auth", ".config/auth.go", "AuthService.go"}, withHidden.GetPaths())
}

func TestSearchService_TranscriptsCloneCollapseAndIncludeSuperseded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-orig", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Original Session", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-clone-1", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Resumed Session 1", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-clone-2", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Resumed Session 2", Options: "{}",
	}))

	// Original message in closed agent + 2 cloned copies (ag-clone-1 closed, ag-clone-2 open).
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-orig-1', 'ag-orig', 1, 's1', ?, ?, 1, '2026-01-01T10:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"clone_collapse_unique_needle"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, artifact_original_message_id, artifact_original_agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('ag-clone-1:1', 'ag-clone-1', 'm-orig-1', 'ag-orig', 1, 's1', ?, ?, 1, '2026-01-01T10:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"clone_collapse_unique_needle"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, artifact_original_message_id, artifact_original_agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('ag-clone-2:1', 'ag-clone-2', 'm-orig-1', 'ag-orig', 1, 's1', ?, ?, 1, '2026-01-01T10:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"clone_collapse_unique_needle"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = '2026-01-01T11:00:00.000Z' WHERE id = 'ag-orig'`)
	require.NoError(t, err)

	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// Default (include_superseded=false, include_closed=false): collapses ag-clone-1 and ag-clone-2 to 1 canonical copy with DuplicateSummary.
	wCollapsed := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "clone_collapse_unique_needle"},
	}, wCollapsed)
	hitsCollapsed, _, _ := collectSearchEvents(t, wCollapsed)
	require.Len(t, hitsCollapsed, 1, "cloned open copies must collapse when include_superseded is false")
	assert.Equal(t, "Also in 1 earlier copy", hitsCollapsed[0].GetDuplicateSummary())

	// With include_closed=true and include_superseded=false: all 3 copies collapse to 1 open canonical copy with "Also in 2 copies".
	wCollapsedAll := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:        &leapmuxv1.SearchCommonQuery{RawQuery: "clone_collapse_unique_needle"},
		IncludeClosed: true,
	}, wCollapsedAll)
	hitsCollapsedAll, _, _ := collectSearchEvents(t, wCollapsedAll)
	require.Len(t, hitsCollapsedAll, 1, "all 3 copies must collapse into one canonical hit")
	assert.False(t, hitsCollapsedAll[0].GetIsClosed(), "open copy must win over closed original")
	assert.Equal(t, "Also in 2 copies", hitsCollapsedAll[0].GetDuplicateSummary())

	// With include_closed=true and include_superseded=true: returns all 3 copies without collapsing.
	wAll := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:            &leapmuxv1.SearchCommonQuery{RawQuery: "clone_collapse_unique_needle"},
		IncludeClosed:     true,
		IncludeSuperseded: true,
	}, wAll)
	hitsAll, _, _ := collectSearchEvents(t, wAll)
	assert.Len(t, hitsAll, 3, "include_superseded=true must return every copy")
	for _, h := range hitsAll {
		assert.Empty(t, h.GetDuplicateSummary())
	}
}

func TestSearchService_SearchReviewsEscapingRepoPathRefusal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	validRepo := filepath.Join(svc.HomeDir, "my-repo")
	require.NoError(t, os.MkdirAll(validRepo, 0o755))

	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, repo_root, branch_name, anchor_kind, file_path, new_start_line, new_end_line, body, created_at)
		VALUES ('rev-home', ?, 'ws-1', ?, 'main', 2, 'a.go', 1, 2, 'repo_validation_needle', ?)`,
		owner, validRepo, now)
	require.NoError(t, err)

	// Escaping traversal and non-absolute repo_roots must be refused with PermissionDenied.
	for _, badRoot := range []string{
		validRepo + "/../escape",
		"~/../etc",
		"relative/repo",
	} {
		wEscape := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
			Common:    &leapmuxv1.SearchCommonQuery{RawQuery: "repo_validation_needle"},
			RepoRoots: []string{badRoot},
		}, wEscape)
		streamErr := collectSearchStreamError(wEscape)
		require.NotNil(t, streamErr, "escaping repo_root %q must fail with PermissionDenied", badRoot)
		assert.Equal(t, int32(codes.PermissionDenied), streamErr.GetCode())
		assert.Equal(t, "access denied", streamErr.GetMessage())
	}

	// Valid repo inside svc.HomeDir (and tilde-expanded form) succeeds.
	for _, goodRoot := range []string{validRepo, "~/my-repo"} {
		wValid := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
			Common:    &leapmuxv1.SearchCommonQuery{RawQuery: "repo_validation_needle"},
			RepoRoots: []string{goodRoot},
		}, wValid)
		hits, _, end := collectSearchEvents(t, wValid)
		require.NotNil(t, end)
		require.Len(t, hits, 1, "expected match for valid repo root %q", goodRoot)
		assert.Equal(t, "rev-home", hits[0].GetReview().GetCommentId())
	}
}

func TestSearchService_SearchArtifactsSubgroupAncestry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	// Tree:
	//   grp-root ("")
	//     ├── grp-docs ("docs")
	//     │     └── grp-api ("docs/api") -> fam-deep ("docs/api/spec.md")
	//     └── grp-docs-extra ("docs-extra") -> fam-sibling ("docs-extra/other.md")
	for _, stmt := range []struct {
		id, parent, root, rel, title string
		depth                        int
	}{
		{"grp-root", "", "grp-root", "", "Root Bundle ancestry_needle", 0},
		{"grp-docs", "grp-root", "grp-root", "docs", "Docs Subgroup ancestry_needle", 1},
		{"grp-api", "grp-docs", "grp-root", "docs/api", "API Subgroup ancestry_needle", 2},
		{"grp-docs-extra", "grp-root", "grp-root", "docs-extra", "Sibling Trap ancestry_needle", 1},
	} {
		var parentVal any
		retained := 1
		if stmt.parent != "" {
			parentVal = stmt.parent
			retained = 0
		}
		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_groups (id, owner_user_id, parent_group_id, root_group_id, depth, relative_path, title, summary, retained_in_library, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'group summary', ?, ?, ?)`,
			stmt.id, owner, parentVal, stmt.root, stmt.depth, stmt.rel, stmt.title, retained, now, now)
		require.NoError(t, err)
	}

	seedGroupedRev := func(famID, revID, snapID, parentGrpID, relPath, title string) {
		body := []byte("ancestry_needle body content for " + famID)
		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
			VALUES (?, ?, 1, 'text/markdown', 'doc.md', ?, 1, ?)`,
			snapID, int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), body, len(body))
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_families (id, owner_user_id, latest_revision_id, parent_group_id, root_group_id, group_relative_path, latest_revision_created_at, created_at)
			VALUES (?, ?, ?, ?, 'grp-root', ?, ?, ?)`,
			famID, owner, revID, parentGrpID, relPath, now, now)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
			VALUES (?, ?, 1, ?, ?, ?)`,
			revID, famID, snapID, title, now)
		require.NoError(t, err)
	}
	seedGroupedRev("fam-deep", "rev-deep", "snap-deep", "grp-api", "docs/api/spec.md", "Deep Spec")
	seedGroupedRev("fam-sibling", "rev-sibling", "snap-sibling", "grp-docs-extra", "docs-extra/other.md", "Sibling Doc")

	_, err := svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	runArtSearch := func(groupIDs []string) []string {
		w := newTestWriter()
		raw, mErr := proto.Marshal(&leapmuxv1.SearchArtifactsRequest{
			Common:   &leapmuxv1.SearchCommonQuery{RawQuery: "ancestry_needle"},
			GroupIds: groupIDs,
		})
		require.NoError(t, mErr)
		d.DispatchWith(ctx, artifactTestCaller(t, svc), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
			Payload: raw,
		}, w)
		hits, _, _ := collectSearchEvents(t, w)
		ids := make([]string, 0, len(hits))
		for _, h := range hits {
			ids = append(ids, h.GetHitId())
		}
		return ids
	}

	// Filtering by intermediate subgroup grp-docs must include grp-docs, descendant grp-api, and descendant rev-deep,
	// while excluding sibling prefix trap grp-docs-extra, rev-sibling, and ancestor grp-root.
	gotDocs := runArtSearch([]string{"grp-docs"})
	assert.ElementsMatch(t, []string{
		"artifact_group:grp-docs",
		"artifact_group:grp-api",
		"artifact:fam-deep:rev-deep",
	}, gotDocs)

	// Filtering by leaf subgroup grp-api matches only grp-api and rev-deep.
	gotAPI := runArtSearch([]string{"grp-api"})
	assert.ElementsMatch(t, []string{
		"artifact_group:grp-api",
		"artifact:fam-deep:rev-deep",
	}, gotAPI)
}

func TestAgentSearch_DocindexFastPathCreatedAtAndSince(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-fast", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Fast Path Agent", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-old', 'ag-fast', 1, 's1', ?, ?, 1, '2026-01-01T10:00:00.000Z'),
			('m-new', 'ag-fast', 2, 's1', ?, ?, 1, '2026-01-05T15:30:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"fastpath_timestamp_needle old"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"fastpath_timestamp_needle new"}`))
	require.NoError(t, err)

	// Complete backfill & drain so handleSearchAgentMessages takes the docindex fast path.
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	done, err := svc.Search.Docs.BackfillStep(ctx)
	require.NoError(t, err)
	require.True(t, done)

	// Search with Since between m-old and m-new must exclude m-old and populate CreatedAt on m-new.
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
		Query: "fastpath_timestamp_needle",
		Since: "2026-01-03T00:00:00Z",
	}, w)
	require.Empty(t, w.rejections())
	var resp leapmuxv1.SearchAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
	require.Len(t, resp.GetHits(), 1)
	assert.Equal(t, int64(2), resp.GetHits()[0].GetSeq())
	assert.Equal(t, "2026-01-05T15:30:00.000Z", resp.GetHits()[0].GetCreatedAt())
}

func TestSearchService_RegexLiteralWholeWordAcrossDomains(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	// Transcripts: one message with "catalog err_404", one with "cat -excluded err_500".
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-qmode", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Query Modes", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-qm-1', 'ag-qmode', 1, 's1', ?, ?, 1, '2026-01-01T12:00:00.000Z'),
			('m-qm-2', 'ag-qmode', 2, 's1', ?, ?, 1, '2026-01-01T12:01:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"catalog err_404 excluded"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"cat -excluded err_500"}`))
	require.NoError(t, err)
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// Invalid regex returns InvalidArgument.
	wBadRe := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "[unclosed", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX},
	}, wBadRe)
	badErr := collectSearchStreamError(wBadRe)
	require.NotNil(t, badErr)
	assert.Equal(t, int32(codes.InvalidArgument), badErr.GetCode())

	// Regex alternation matches both err_404 and err_500.
	wRe := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: `err_(404|500)`, QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX},
	}, wRe)
	reHits, _, _ := collectSearchEvents(t, wRe)
	assert.Len(t, reHits, 2)

	// Whole word "cat" matches only m-qm-2 ("cat"), not m-qm-1 ("catalog").
	wWW := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cat", WholeWord: true},
	}, wWW)
	wwHits, _, _ := collectSearchEvents(t, wWW)
	require.Len(t, wwHits, 1)
	assert.Equal(t, "m-qm-2", wwHits[0].GetChat().GetMessageId())

	// Literal "-excluded" matches m-qm-2 literally without treating '-' as negation.
	wLit := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "-excluded", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL},
	}, wLit)
	litHits, _, _ := collectSearchEvents(t, wLit)
	require.Len(t, litHits, 1)
	assert.Equal(t, "m-qm-2", litHits[0].GetChat().GetMessageId())

	// Reviews: whole_word + regex + literal.
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO review_draft_comments (id, user_id, workspace_id, repo_root, branch_name, anchor_kind, file_path, new_start_line, new_end_line, body, created_at)
		VALUES
			('rev-qm-1', ?, 'ws-1', '/repo', 'main', 2, 'a.go', 1, 2, 'catalog err_404 excluded', ?),
			('rev-qm-2', ?, 'ws-1', '/repo', 'main', 2, 'b.go', 1, 2, 'cat -excluded err_500', ?)`,
		owner, now, owner, now)
	require.NoError(t, err)

	wRevWW := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cat", WholeWord: true},
	}, wRevWW)
	revWWHits, _, _ := collectSearchEvents(t, wRevWW)
	require.Len(t, revWWHits, 1)
	assert.Equal(t, "rev-qm-2", revWWHits[0].GetReview().GetCommentId())

	wRevLit := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "-excluded", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL},
	}, wRevLit)
	revLitHits, _, _ := collectSearchEvents(t, wRevLit)
	require.Len(t, revLitHits, 1)
	assert.Equal(t, "rev-qm-2", revLitHits[0].GetReview().GetCommentId())

	wRevBadRe := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "(bad", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX},
	}, wRevBadRe)
	require.NotNil(t, collectSearchStreamError(wRevBadRe))
	assert.Equal(t, int32(codes.InvalidArgument), collectSearchStreamError(wRevBadRe).GetCode())
}

func TestSearchService_ManageSearchIndexActionsQuotasAndScopeFiltering(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	codeRoot := filepath.Join(svc.HomeDir, "managed-repo")
	require.NoError(t, os.MkdirAll(codeRoot, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(codeRoot, "main.go"), []byte("package main\n// manage_root_token\n"), 0o600))
	require.NoError(t, svc.Search.Code.PromoteRoot(ctx, codeRoot))

	adminCaller := channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.UnscopedGrant(),
	}
	callManage := func(caller channel.Caller, req *leapmuxv1.ManageSearchIndexRequest) (*leapmuxv1.ManageSearchIndexResponse, []testError) {
		w := newTestWriter()
		raw, err := proto.Marshal(req)
		require.NoError(t, err)
		d.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure,
			Payload: raw,
		}, w)
		if len(w.rejections()) > 0 {
			return nil, w.rejections()
		}
		var resp leapmuxv1.ManageSearchIndexResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return &resp, nil
	}
	findDomain := func(doms []*leapmuxv1.SearchIndexDomainStatus, target leapmuxv1.SearchDomain) *leapmuxv1.SearchIndexDomainStatus {
		for _, ds := range doms {
			if ds.GetDomain() == target {
				return ds
			}
		}
		return nil
	}

	// PAUSE
	resp, errs := callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE,
	})
	require.Empty(t, errs)
	require.True(t, resp.GetDocStore().GetPaused())
	require.True(t, resp.GetCodeStore().GetPaused())

	// RESUME
	resp, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME,
	})
	require.Empty(t, errs)
	require.False(t, resp.GetDocStore().GetPaused())
	require.False(t, resp.GetCodeStore().GetPaused())

	// SET_QUOTAS (valid)
	const wantDocQuota = 64 * 1024 * 1024
	const wantCodeQuota = 128 * 1024 * 1024
	resp, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action:         leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS,
		DocQuotaBytes:  wantDocQuota,
		CodeQuotaBytes: wantCodeQuota,
	})
	require.Empty(t, errs)
	assert.Equal(t, uint64(wantDocQuota), resp.GetDocStore().GetQuotaBytes())
	assert.Equal(t, uint64(wantCodeQuota), resp.GetCodeStore().GetQuotaBytes())

	// SET_QUOTAS (invalid < 1 MiB)
	_, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action:        leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS,
		DocQuotaBytes: 512,
	})
	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.InvalidArgument), errs[0].code)

	_, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action:         leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS,
		CodeQuotaBytes: 512,
	})
	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.InvalidArgument), errs[0].code)

	// FORGET_ROOT (empty path -> InvalidArgument, valid path -> removes root)
	_, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT,
	})
	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.InvalidArgument), errs[0].code)

	resp, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action:   leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT,
		RootPath: codeRoot,
	})
	require.Empty(t, errs)
	assert.NotContains(t, resp.GetCodeStore().GetIndexedRoots(), pathutil.Canonicalize(codeRoot))

	// CLEAR & REBUILD
	resp, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR,
	})
	require.Empty(t, errs)
	assert.True(t, resp.GetDocStore().GetPaused())

	resp, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD,
	})
	require.Empty(t, errs)
	assert.False(t, resp.GetDocStore().GetPaused())

	// Invalid actions (UNSPECIFIED and unknown enum value)
	for _, badAction := range []leapmuxv1.SearchIndexAction{
		leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_UNSPECIFIED,
		leapmuxv1.SearchIndexAction(999),
	} {
		_, errs = callManage(adminCaller, &leapmuxv1.ManageSearchIndexRequest{Action: badAction})
		require.Len(t, errs, 1)
		assert.Equal(t, int32(codes.InvalidArgument), errs[0].code)
	}

	// Response scope filtering on ManageSearchIndexResponse:
	// caller with WORKER_ADMIN + AGENT_READ (no FILE_READ or ARTIFACT_READ) sees doc_store and CHAT only, never code_store or indexed_roots.
	require.NoError(t, svc.Search.Code.PromoteRoot(ctx, codeRoot))
	scopedAdmin := channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_ADMIN, leapmuxv1.Scope_SCOPE_AGENT_READ),
	}
	resp, errs = callManage(scopedAdmin, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME,
	})
	require.Empty(t, errs)
	require.NotNil(t, resp.GetDocStore())
	assert.Nil(t, resp.GetCodeStore())
	require.Len(t, resp.GetDomains(), 1)
	assert.Equal(t, leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, resp.GetDomains()[0].GetDomain())
	_ = findDomain(resp.GetDomains(), leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT)
}

func TestApplyWorkerIdentity_SearchIndexRestartPreservationSeededAndOwnerChangeReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	dataDir := t.TempDir()
	ownerA := svc.RegisteredBy()
	ownerB := userid.MustNew("user-owner-b")

	// Seed a chat message and a code root.
	codeRoot := filepath.Join(svc.HomeDir, "identity-repo")
	require.NoError(t, os.MkdirAll(codeRoot, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(codeRoot, "app.go"), []byte("package app\n// identity_code_token\n"), 0o600))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-id", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: codeRoot, Title: "Owner A Chat", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-id-1', 'ag-id', 1, 's1', ?, ?, 1, '2026-01-01T12:00:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"owner_a_persisted_token"}`))
	require.NoError(t, err)

	// Phase 1: Zero-owner startup stays idle until ApplyWorkerIdentity delivers owner A.
	svc.owner.Store(nil)
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	drained, err := svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, drained, "zero-owner worker must keep search_dirty draining idle")
	assert.NoFileExists(t, filepath.Join(dataDir, "search", "search.db"))
	assert.NoFileExists(t, filepath.Join(dataDir, "search", "search-code.db"))

	// Deliver owner A via ApplyWorkerIdentity -> opens both DBs, stamps owner A.
	require.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: ownerA.String(), RegisteredByUsername: "alice"}))
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	require.NoError(t, svc.Search.Code.PromoteRoot(ctx, codeRoot))
	const customDocQuota = 80 * 1024 * 1024
	const customCodeQuota = 160 * 1024 * 1024
	require.NoError(t, svc.Search.Docs.SetQuotaBytes(ctx, customDocQuota))
	require.NoError(t, svc.Search.Code.SetQuotaBytes(ctx, customCodeQuota))
	assert.Equal(t, uint64(1), svc.Search.Docs.Status(ctx).ChatDocCount)
	assert.Contains(t, svc.Search.Code.Status(ctx).IndexedRoots, pathutil.Canonicalize(codeRoot))
	svc.Search.CloseDatabases()

	// Phase 2: Standalone restart (zero owner -> same owner A) preserves both DBs, indexed docs/roots, and custom quotas.
	svc.owner.Store(nil)
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	drained, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, drained, "zero-owner restart must stay idle until ApplyWorkerIdentity")
	require.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: ownerA.String(), RegisteredByUsername: "alice"}))
	assert.Equal(t, uint64(1), svc.Search.Docs.Status(ctx).ChatDocCount, "same-owner restart must preserve search.db docs")
	assert.Equal(t, uint64(customDocQuota), svc.Search.Docs.Status(ctx).DocQuotaBytes, "same-owner restart must preserve doc quota")
	assert.Contains(t, svc.Search.Code.Status(ctx).IndexedRoots, pathutil.Canonicalize(codeRoot), "same-owner restart must preserve search-code.db roots")
	assert.Equal(t, uint64(customCodeQuota), svc.Search.Code.Status(ctx).CodeQuotaBytes, "same-owner restart must preserve code quota")
	svc.Search.CloseDatabases()

	// Phase 3: Seeded-owner startup (SeedRegisteredBy + immediate ApplyOwner + Hub IdentitySameOwner) preserves both DBs.
	svc.owner.Store(&workerOwner{id: ownerA, username: "alice"})
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))
	require.Equal(t, IdentitySameOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: ownerA.String(), RegisteredByUsername: "alice"}))
	assert.Equal(t, uint64(1), svc.Search.Docs.Status(ctx).ChatDocCount)
	assert.Equal(t, uint64(customDocQuota), svc.Search.Docs.Status(ctx).DocQuotaBytes)
	assert.Contains(t, svc.Search.Code.Status(ctx).IndexedRoots, pathutil.Canonicalize(codeRoot))
	assert.Equal(t, uint64(customCodeQuota), svc.Search.Code.Status(ctx).CodeQuotaBytes)

	// Phase 4: True owner-change (ownerA -> ownerB) unlinks and rebuilds BOTH search.db and search-code.db.
	require.Equal(t, IdentityNewOwner, svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: ownerB.String(), RegisteredByUsername: "bob"}))
	assert.True(t, svc.Search.OwnerMatches(ownerB))
	assert.False(t, svc.Search.OwnerMatches(ownerA))
	assert.Equal(t, uint64(0), svc.Search.Docs.Status(ctx).ChatDocCount, "owner change must reset search.db")
	assert.Empty(t, svc.Search.Code.Status(ctx).IndexedRoots, "owner change must reset search-code.db")
}

func TestSearchService_SearchCodeExplicitRootsEmptyDirAndCrossOwnerPayloadExclusion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	rootA := filepath.Join(svc.HomeDir, "code-a")
	rootB := filepath.Join(svc.HomeDir, "code-b")
	otherOwnerRoot := filepath.Join(svc.HomeDir, "code-other-owner")
	for _, dir := range []string{rootA, rootB, otherOwnerRoot} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "a.go"), []byte("package a\n// cross_owner_code_needle\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(rootB, "b.go"), []byte("package b\n// cross_owner_code_needle\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(otherOwnerRoot, "secret.go"), []byte("package s\n// cross_owner_code_needle\n"), 0o600))

	// Put a .git dir inside rootA with matching content to verify .git is never returned.
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, ".git", "HEAD"), []byte("cross_owner_code_needle\n"), 0o600))

	// Active agent in rootA, active agent with empty working_dir, and another owner's FILE payload tab in otherOwnerRoot.
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-code-a", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: rootA, Title: "Code A", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-empty-wd", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: "", Title: "Empty WD", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, working_dir, workspace_archived, payload)
		VALUES ('other-owner-user', 'file-tab-other', 3, ?, 0, X'01')`, otherOwnerRoot)
	require.NoError(t, err)

	// Explicit root searches ONLY rootB.
	wExplicit := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cross_owner_code_needle"},
		Roots:  []string{rootB},
	}, wExplicit)
	explicitHits, _, _ := collectSearchEvents(t, wExplicit)
	require.Len(t, explicitHits, 1)
	assert.Equal(t, "b.go", explicitHits[0].GetCode().GetRelPath())

	// Escaping explicit root is refused with PermissionDenied.
	wBadRoot := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cross_owner_code_needle"},
		Roots:  []string{rootA + "/../escape"},
	}, wBadRoot)
	badErr := collectSearchStreamError(wBadRoot)
	require.NotNil(t, badErr)
	assert.Equal(t, int32(codes.PermissionDenied), badErr.GetCode())

	// Worker-wide discovery (empty roots) finds rootA (skipping .git), skips empty working_dir, and excludes otherOwnerRoot.
	wWide := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cross_owner_code_needle"},
	}, wWide)
	wideHits, _, _ := collectSearchEvents(t, wWide)
	require.Len(t, wideHits, 1)
	assert.Equal(t, "a.go", wideHits[0].GetCode().GetRelPath())
	assert.Equal(t, pathutil.Canonicalize(rootA), wideHits[0].GetCode().GetRootPath())
}

func TestSearchService_TranscriptsStatsOnlyArchivedPartsAndScopes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-parts", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Parts Chat", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-arch", WorkspaceID: "ws-arch", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Archived Chat", Options: "{}",
	}))
	// Assistant messages: one thinking-only frame and one reply text frame (Claude wire shape).
	thinkingMsg := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"deep_reasoning_part_needle"}]}}`
	replyMsg := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"visible_reply_part_needle"}]}}`
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-parts-think', 'ag-parts', 1, 's1', ?, ?, 1, '2026-01-01T12:00:00.000Z'),
			('m-parts-reply', 'ag-parts', 2, 's1', ?, ?, 1, '2026-01-01T12:00:30.000Z'),
			('m-arch-1', 'ag-arch', 1, 's2', ?, ?, 1, '2026-01-01T12:01:00.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT), []byte(thinkingMsg),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT), []byte(replyMsg),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"visible_reply_part_needle archived"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-arch'`)
	require.NoError(t, err)
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// stats_only returns single End with CorpusStats and zero hits.
	wStats := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "visible_reply_part_needle", StatsOnly: true},
	}, wStats)
	statsHits, _, statsEnd := collectSearchEvents(t, wStats)
	assert.Empty(t, statsHits)
	require.NotNil(t, statsEnd)
	assert.True(t, statsEnd.GetComplete())
	require.NotNil(t, statsEnd.GetCorpusStats())
	assert.GreaterOrEqual(t, statsEnd.GetCorpusStats().GetDocCount(), uint64(3))

	// include_archived=false excludes ag-arch; include_archived=true includes it.
	wNoArch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "visible_reply_part_needle"},
	}, wNoArch)
	noArchHits, _, _ := collectSearchEvents(t, wNoArch)
	require.Len(t, noArchHits, 1)
	assert.Equal(t, "ag-parts", noArchHits[0].GetChat().GetAgentId())

	wIncArch := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common:          &leapmuxv1.SearchCommonQuery{RawQuery: "visible_reply_part_needle"},
		IncludeArchived: true,
	}, wIncArch)
	incArchHits, _, _ := collectSearchEvents(t, wIncArch)
	assert.Len(t, incArchHits, 2)

	// parts filter restricts to thinking vs reply.
	wThink := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "deep_reasoning_part_needle"},
		Parts:  []string{"thinking"},
	}, wThink)
	thinkHits, _, _ := collectSearchEvents(t, wThink)
	require.Len(t, thinkHits, 1)
	assert.Equal(t, "thinking", thinkHits[0].GetChat().GetPartField())

	wThinkExcluded := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "deep_reasoning_part_needle"},
		Parts:  []string{"reply"},
	}, wThinkExcluded)
	thinkExcludedHits, _, _ := collectSearchEvents(t, wThinkExcluded)
	assert.Empty(t, thinkExcludedHits)

	// Owner + SCOPE_AGENT_READ allowed vs missing SCOPE_AGENT_READ denied.
	rawReq, err := proto.Marshal(&leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "visible_reply_part_needle"},
	})
	require.NoError(t, err)

	wAllowed := newTestWriter()
	d.DispatchWith(ctx, channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_READ),
	}, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, Payload: rawReq}, wAllowed)
	require.Empty(t, wAllowed.rejections())
	allowedHits, _, _ := collectSearchEvents(t, wAllowed)
	assert.Len(t, allowedHits, 1)

	wDenied := newTestWriter()
	d.DispatchWith(ctx, channel.Caller{
		UserID: svc.RegisteredBy(),
		Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_FILE_READ),
	}, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, Payload: rawReq}, wDenied)
	require.Len(t, wDenied.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), wDenied.rejections()[0].code)
}

func TestSearchService_ArtifactsIsolationVersionsHiddenMetadataOnlyAndSearchSource(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newArchiveFixture(t)
	dataDir := t.TempDir()
	f.svc.Search = NewSearchEngine(dataDir, f.svc.DB, f.svc.Agents.Registry())
	t.Cleanup(func() { f.svc.Search.CloseDatabases() })
	require.NoError(t, f.svc.Search.ApplyOwner(ctx, f.svc.RegisteredBy()))

	owner := f.svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	// Archive tab-a so v1 is archived while v2 (tab-b) stays active.
	f.archive(t, "tab-a")

	// Seed an HTML artifact with raw-source-only attribute/class and visible text, plus a hidden artifact.
	htmlSrc := []byte(`<div class="raw_html_source_only_attr">Visible html_body_needle_text</div>`)
	_, err := f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
		VALUES ('snap-html', ?, 1, 'text/html', 'report.html', ?, 1, ?)`,
		int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML), htmlSrc, len(htmlSrc))
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_id, latest_revision_created_at, created_at)
		VALUES ('fam-html', ?, 'rev-html', ?, ?)`, owner, now, now)
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary, created_at)
		VALUES ('rev-html', 'fam-html', 1, 'snap-html', 'HTML Report Title', 'summary_meta_needle', ?)`, now)
	require.NoError(t, err)

	hiddenBody := []byte("secret_hidden_artifact_needle")
	_, err = f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
		VALUES ('snap-hid', ?, 1, 'text/markdown', 'hidden.md', ?, 1, ?)`,
		int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), hiddenBody, len(hiddenBody))
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_families (id, owner_user_id, latest_revision_id, hidden_from_library_at, latest_revision_created_at, created_at)
		VALUES ('fam-hid', ?, 'rev-hid', ?, ?, ?)`, owner, now, now, now)
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(ctx, `
		INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
		VALUES ('rev-hid', 'fam-hid', 1, 'snap-hid', 'Hidden Doc', ?)`, now)
	require.NoError(t, err)

	_, err = f.svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	runArt := func(caller channel.Caller, req *leapmuxv1.SearchArtifactsRequest) *testResponseWriter {
		w := newTestWriter()
		raw, mErr := proto.Marshal(req)
		require.NoError(t, mErr)
		f.dispatcher.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
			Payload: raw,
		}, w)
		return w
	}

	// 1. Delegated tab caller requesting include_archived=true is refused with PermissionDenied (ARTIFACT domain).
	wDelArch := runArt(f.tabB, &leapmuxv1.SearchArtifactsRequest{
		Common:          &leapmuxv1.SearchCommonQuery{RawQuery: "Original plan"},
		IncludeArchived: true,
		AllVersions:     true,
	})
	delErr := collectSearchStreamError(wDelArch)
	require.NotNil(t, delErr)
	assert.Equal(t, int32(codes.PermissionDenied), delErr.GetCode())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, delErr.GetDomain())

	// Delegated tab caller with all_versions=true and include_archived=false cannot see archived v1.
	wDelNoArch := runArt(f.tabB, &leapmuxv1.SearchArtifactsRequest{
		Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "Original plan"},
		AllVersions: true,
	})
	delHits, _, _ := collectSearchEvents(t, wDelNoArch)
	assert.Empty(t, delHits)

	// 2. Direct owner with all_versions=true + include_archived=true sees historical v1; all_versions=false sees only latest v2.
	wAllVer := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:          &leapmuxv1.SearchCommonQuery{RawQuery: "v1 OR v2"},
		AllVersions:     true,
		IncludeArchived: true,
	})
	allVerHits, _, _ := collectSearchEvents(t, wAllVer)
	assert.Len(t, allVerHits, 2)

	wLatestOnly := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:          &leapmuxv1.SearchCommonQuery{RawQuery: "v1 OR v2"},
		AllVersions:     false,
		IncludeArchived: true,
	})
	latestHits, _, _ := collectSearchEvents(t, wLatestOnly)
	require.Len(t, latestHits, 1)
	assert.Equal(t, uint32(2), latestHits[0].GetArtifact().GetRevisionNumber())

	// 3. include_hidden=false excludes hidden family; include_hidden=true includes it.
	wNoHid := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "secret_hidden_artifact_needle"},
	})
	noHidHits, _, _ := collectSearchEvents(t, wNoHid)
	assert.Empty(t, noHidHits)

	wIncHid := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:        &leapmuxv1.SearchCommonQuery{RawQuery: "secret_hidden_artifact_needle"},
		IncludeHidden: true,
	})
	incHidHits, _, _ := collectSearchEvents(t, wIncHid)
	require.Len(t, incHidHits, 1)
	assert.True(t, incHidHits[0].GetIsHidden())

	// 4. metadata_only matches title/summary, does NOT match body-only text.
	wMetaBody := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:       &leapmuxv1.SearchCommonQuery{RawQuery: "html_body_needle_text"},
		MetadataOnly: true,
	})
	metaBodyHits, _, _ := collectSearchEvents(t, wMetaBody)
	assert.Empty(t, metaBodyHits)

	wMetaTitle := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:       &leapmuxv1.SearchCommonQuery{RawQuery: "summary_meta_needle"},
		MetadataOnly: true,
	})
	metaTitleHits, _, _ := collectSearchEvents(t, wMetaTitle)
	require.Len(t, metaTitleHits, 1)
	assert.Equal(t, "fam-html", metaTitleHits[0].GetArtifact().GetArtifactId())

	// 5. search_source=false does NOT match raw HTML class attribute; search_source=true DOES and sets MatchedInSource=true.
	wNoSrc := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:       &leapmuxv1.SearchCommonQuery{RawQuery: "raw_html_source_only_attr"},
		SearchSource: false,
	})
	noSrcHits, _, _ := collectSearchEvents(t, wNoSrc)
	assert.Empty(t, noSrcHits)

	wWithSrc := runArt(f.direct, &leapmuxv1.SearchArtifactsRequest{
		Common:       &leapmuxv1.SearchCommonQuery{RawQuery: "raw_html_source_only_attr"},
		SearchSource: true,
	})
	withSrcHits, _, _ := collectSearchEvents(t, wWithSrc)
	require.Len(t, withSrcHits, 1)
	assert.True(t, withSrcHits[0].GetArtifact().GetMatchedInSource())
}

func TestSearchService_SearchMemoryAdmitsLevelsOutboxArchiveToggleAndFlags(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newMemoryFixture(t)
	f.svc.Search = NewSearchEngine(t.TempDir(), f.svc.DB, f.svc.Agents.Registry())
	t.Cleanup(func() { f.svc.Search.CloseDatabases() })

	runMemSearch := func(caller channel.Caller, req *leapmuxv1.SearchMemoryRequest) *testResponseWriter {
		w := newTestWriter()
		raw, err := proto.Marshal(req)
		require.NoError(t, err)
		f.d.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure,
			Payload: raw,
		}, w)
		return w
	}

	// 1. memoryView.admits: when memory is disabled, agent caller is refused with memory.ErrOff's FailedPrecondition code.
	wDisabled := runMemSearch(agentTabCaller("agent-1"), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "anything"},
	})
	disErr := collectSearchStreamError(wDisabled)
	require.NotNil(t, disErr)
	assert.Equal(t, int32(codes.FailedPrecondition), disErr.GetCode())

	// Enable memory and populate user entry, workspace entries (ws1, ws2), deleted entry, role, and instructions.
	f.enable()
	f.apply(direct(),
		addEntry("e-user", onUser(), "mem_shared_needle user catalog"),
		addEntry("e-ws1", onWorkspace("ws1"), "mem_shared_needle ws1 cat -excluded"),
		addEntry("e-ws2", onWorkspace("ws2"), "mem_shared_needle ws2 other"),
		addEntry("e-del", onUser(), "mem_deleted_needle removed"),
	)
	f.apply(direct(), deleteEntry("e-del"))
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: "role-reviewer", Role: &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "mem_role_needle audit"}, ChangeId: f.nextChange(),
	}, &leapmuxv1.SaveMemoryRoleResponse{})
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, &leapmuxv1.SetMemoryInstructionsRequest{
		Level: onUser(), Text: "mem_instructions_needle always verify", ChangeId: f.nextChange(),
	}, &leapmuxv1.SetMemoryInstructionsResponse{})

	// 2. listedLevels: agent-1 in ws1 sees user + ws1, NOT ws2; direct owner with explicit levels sees requested level.
	wAgent := runMemSearch(agentTabCaller("agent-1"), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "mem_shared_needle"},
	})
	agentHits, _, _ := collectSearchEvents(t, wAgent)
	var agentIDs []string
	for _, h := range agentHits {
		agentIDs = append(agentIDs, h.GetMemory().GetEntryId())
	}
	assert.ElementsMatch(t, []string{"e-user", "e-ws1"}, agentIDs)

	wLevelWS2 := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "mem_shared_needle"},
		Levels: []string{"workspace:ws2"},
	})
	ws2Hits, _, _ := collectSearchEvents(t, wLevelWS2)
	require.Len(t, ws2Hits, 1)
	assert.Equal(t, "e-ws2", ws2Hits[0].GetMemory().GetEntryId())

	// 3. include_deleted, include_roles, include_instructions toggles.
	wNoDel := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "mem_deleted_needle"},
	})
	noDelHits, _, _ := collectSearchEvents(t, wNoDel)
	assert.Empty(t, noDelHits)

	wIncDel := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common:         &leapmuxv1.SearchCommonQuery{RawQuery: "mem_deleted_needle"},
		IncludeDeleted: true,
	})
	incDelHits, _, _ := collectSearchEvents(t, wIncDel)
	require.Len(t, incDelHits, 1)
	assert.Equal(t, "e-del", incDelHits[0].GetMemory().GetEntryId())

	wNoRole := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "mem_role_needle"},
	})
	noRoleHits, _, _ := collectSearchEvents(t, wNoRole)
	assert.Empty(t, noRoleHits)

	wIncRole := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common:       &leapmuxv1.SearchCommonQuery{RawQuery: "mem_role_needle"},
		IncludeRoles: true,
	})
	incRoleHits, _, _ := collectSearchEvents(t, wIncRole)
	require.Len(t, incRoleHits, 1)
	assert.True(t, incRoleHits[0].GetMemory().GetIsRole())

	wNoIns := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "mem_instructions_needle"},
	})
	noInsHits, _, _ := collectSearchEvents(t, wNoIns)
	assert.Empty(t, noInsHits)

	wIncIns := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common:              &leapmuxv1.SearchCommonQuery{RawQuery: "mem_instructions_needle"},
		IncludeInstructions: true,
	})
	incInsHits, _, _ := collectSearchEvents(t, wIncIns)
	require.Len(t, incInsHits, 1)
	assert.True(t, incInsHits[0].GetMemory().GetIsInstruction())

	// 4. Local outbox replacement refreshes cached corpus immediately + workspace archive toggle updates per-query visibility.
	f.apply(direct(), replacePart("e-ws1", "ws1 cat -excluded", "ws1 replaced_outbox_needle"))
	wOutbox := runMemSearch(agentTabCaller("agent-1"), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "replaced_outbox_needle"},
	})
	outboxHits, _, _ := collectSearchEvents(t, wOutbox)
	require.Len(t, outboxHits, 1)
	assert.Equal(t, "e-ws1", outboxHits[0].GetMemory().GetEntryId())

	// Archive agent-1's workspace -> agent-1 must no longer see ws1 memory without cache invalidation lag.
	_, err := f.svc.DB.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'agent-1'`)
	require.NoError(t, err)
	wArchivedWS := runMemSearch(agentTabCaller("agent-1"), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "replaced_outbox_needle"},
	})
	archWSHits, _, _ := collectSearchEvents(t, wArchivedWS)
	assert.Empty(t, archWSHits, "archiving agent workspace must hide workspace memory on subsequent SearchMemory")

	// 5. VD-6 check on SearchMemory: whole_word, regex, literal.
	wMemWW := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cat", WholeWord: true},
	})
	memWWHits, _, _ := collectSearchEvents(t, wMemWW)
	assert.Empty(t, memWWHits, "whole_word 'cat' must not match 'catalog'")

	wMemRe := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "replaced_(outbox|other)_needle", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX},
	})
	memReHits, _, _ := collectSearchEvents(t, wMemRe)
	require.Len(t, memReHits, 1)

	// 6. D-1 check: repository_path:/repo_path: resolves through svc.statedLevels and rejects escaping/empty paths.
	f.apply(direct(),
		addEntry("e-repo-pay", onRepository("git.example.com/acme/payments"), "repo_path_needle payments"),
		addEntry("e-repo-other", onRepository("git.example.com/acme/other"), "repo_path_needle other"),
	)
	for _, prefix := range []string{"repository_path:", "repo_path:"} {
		wRepoPath := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "repo_path_needle"},
			Levels: []string{prefix + f.repo},
		})
		repoPathHits, _, _ := collectSearchEvents(t, wRepoPath)
		require.Len(t, repoPathHits, 1, "prefix %s", prefix)
		assert.Equal(t, "e-repo-pay", repoPathHits[0].GetMemory().GetEntryId(), "prefix %s", prefix)
	}

	// A non-Git directory must return zero hits (not silently widen to all levels).
	nonGitDir := t.TempDir()
	wNonGit := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "repo_path_needle"},
		Levels: []string{"repository_path:" + nonGitDir},
	})
	nonGitHits, _, _ := collectSearchEvents(t, wNonGit)
	assert.Empty(t, nonGitHits, "non-Git repository_path must not widen to unrelated repositories")

	// A relative or empty repository_path must fail with InvalidArgument.
	for _, badLevel := range []string{"repository_path:../relative-escape", "repository_path:"} {
		wBad := runMemSearch(direct(), &leapmuxv1.SearchMemoryRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "repo_path_needle"},
			Levels: []string{badLevel},
		})
		badErr := collectSearchStreamError(wBad)
		require.NotNil(t, badErr, "bad level %q must fail", badLevel)
		assert.Equal(t, int32(codes.InvalidArgument), badErr.GetCode(), "bad level %q", badLevel)
	}
}

func TestSearchService_SearchAutomationsWithRunsAndQueryModes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"

	spec1, err := proto.Marshal(&leapmuxv1.AutomationSpec{
		Name:        "Nightly Audit",
		Instruction: "check catalog and run err_503 check",
	})
	require.NoError(t, err)
	spec2, err := proto.Marshal(&leapmuxv1.AutomationSpec{
		Name:        "Cat Watcher",
		Instruction: "watch cat -excluded err_504 alerts",
	})
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at)
		VALUES
			('auto-1', ?, 'https://hub.example', 'ws-1', 1, ?, ?, ?),
			('auto-2', ?, 'https://hub.example', 'ws-2', 1, ?, ?, ?)`,
		owner, spec1, now, now, owner, spec2, now, now)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO automation_runs (id, automation_id, event_id, status, title, cause_text, agent_id, input_id, notify_when_done, started_at)
		VALUES ('run-1', 'auto-1', '', 2, 'Run #1', 'auto_run_only_needle triggered', 'ag-run-1', 'inp-run-1', 0, ?)`, now)
	require.NoError(t, err)

	// Workspace filter + exclude runs by default.
	wNoRuns := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
		Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "auto_run_only_needle"},
		WorkspaceId: "ws-1",
	}, wNoRuns)
	noRunHits, _, _ := collectSearchEvents(t, wNoRuns)
	assert.Empty(t, noRunHits)

	// include_runs=true finds automation run.
	wWithRuns := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
		Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "auto_run_only_needle"},
		WorkspaceId: "ws-1",
		IncludeRuns: true,
	}, wWithRuns)
	runHits, _, _ := collectSearchEvents(t, wWithRuns)
	require.Len(t, runHits, 1)
	assert.True(t, runHits[0].GetAutomation().GetIsRun())
	assert.Equal(t, "run-1", runHits[0].GetAutomation().GetRunId())

	// VD-6 query modes: whole_word, literal, regex.
	wWW := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "cat", WholeWord: true},
	}, wWW)
	wwHits, _, _ := collectSearchEvents(t, wWW)
	require.Len(t, wwHits, 1)
	assert.Equal(t, "auto-2", wwHits[0].GetAutomation().GetAutomationId())

	wLit := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "-excluded", QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL},
	}, wLit)
	litHits, _, _ := collectSearchEvents(t, wLit)
	require.Len(t, litHits, 1)
	assert.Equal(t, "auto-2", litHits[0].GetAutomation().GetAutomationId())

	wRe := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: `err_(503|504)`, QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX},
	}, wRe)
	reHits, _, _ := collectSearchEvents(t, wRe)
	assert.Len(t, reHits, 2)
}

type budgetedSearchWriter struct {
	*testResponseWriter
	budget      int
	cancelAfter int
	mu          sync.Mutex
	sentFrames  int
}

func (w *budgetedSearchWriter) MaxPayloadBudget() int { return w.budget }

func (w *budgetedSearchWriter) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	if err := w.testResponseWriter.SendStream(ctx, m); err != nil {
		return err
	}
	w.mu.Lock()
	w.sentFrames++
	shouldCancel := w.cancelAfter > 0 && w.sentFrames == w.cancelAfter
	w.mu.Unlock()
	if shouldCancel {
		w.deliverStreamRequest(nil, true)
	}
	return nil
}

func TestSearchService_PayloadBudgetChunkingStreamCancelAndInvalidCursors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-chunk", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Chunking Chat", Options: "{}",
	}))
	padding := strings.Repeat("chunkpad ", 80) // ~720 bytes per snippet
	for i := 1; i <= 25; i++ {
		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
			VALUES (?, 'ag-chunk', ?, 's1', ?, ?, 1, ?)`,
			fmt.Sprintf("m-chunk-%02d", i), i,
			int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER),
			[]byte(fmt.Sprintf(`{"content":"chunk_budget_needle %s #%d"}`, padding, i)),
			fmt.Sprintf("2026-01-01T12:00:%02d.000Z", i))
		require.NoError(t, err)
	}
	_, err := svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// 1. Payload-budget chunking: tight 5 KiB budget splits 25 large hits across multiple SearchHitsBatch frames.
	bw := &budgetedSearchWriter{
		testResponseWriter: newTestWriter(),
		budget:             5120,
	}
	rawChunkReq, err := proto.Marshal(&leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{
			RawQuery:        "chunk_budget_needle",
			Limit:           25,
			MaxSnippetChars: 800,
		},
	})
	require.NoError(t, err)
	d.DispatchWith(ctx, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure,
		Payload: rawChunkReq,
	}, bw)
	chunkHits, _, chunkEnd := collectSearchEvents(t, bw.testResponseWriter)
	require.NotNil(t, chunkEnd)
	assert.Len(t, chunkHits, 25)
	hitBatchFrames := 0
	for _, msg := range bw.streamsSnapshot() {
		var ev leapmuxv1.SearchStreamEvent
		require.NoError(t, proto.Unmarshal(msg.GetPayload(), &ev))
		if ev.GetHits() != nil {
			hitBatchFrames++
			assert.LessOrEqual(t, len(msg.GetPayload()), 5120, "each SearchHitsBatch frame must stay within payload budget")
		}
	}
	assert.Greater(t, hitBatchFrames, 1, "large result set under tight budget must split across multiple frames")

	// 2. StreamCancel mid-stream stops subsequent frames cleanly.
	cancelWriter := &budgetedSearchWriter{
		testResponseWriter: newTestWriter(),
		budget:             5120,
		cancelAfter:        1,
	}
	d.DispatchWith(ctx, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure,
		Payload: rawChunkReq,
	}, cancelWriter)
	assert.Len(t, cancelWriter.streamsSnapshot(), 1, "canceling stream after first batch must stop remaining frames and End")

	// 3. Invalid cursor errors across all 6 streaming search RPCs return InvalidArgument.
	badCommon := &leapmuxv1.SearchCommonQuery{RawQuery: "test", Cursor: "%%%invalid-cursor%%%"}
	cases := []struct {
		name      string
		procedure string
		req       proto.Message
		caller    channel.Caller
	}{
		{"transcripts", leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{Common: badCommon}, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}},
		{"code", leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{Common: badCommon}, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}},
		{"artifacts", leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure, &leapmuxv1.SearchArtifactsRequest{Common: badCommon}, artifactTestCaller(t, svc)},
		{"memory", leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, &leapmuxv1.SearchMemoryRequest{Common: badCommon}, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}},
		{"reviews", leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, &leapmuxv1.SearchReviewsRequest{Common: badCommon}, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}},
		{"automations", leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{Common: badCommon}, channel.Caller{UserID: svc.RegisteredBy(), Scopes: authscope.UnscopedGrant()}},
	}
	for _, tc := range cases {
		t.Run("invalid_cursor_"+tc.name, func(t *testing.T) {
			w := newTestWriter()
			raw, mErr := proto.Marshal(tc.req)
			require.NoError(t, mErr)
			d.DispatchWith(ctx, tc.caller, &leapmuxv1.InnerRpcRequest{Method: tc.procedure, Payload: raw}, w)
			sErr := collectSearchStreamError(w)
			require.NotNil(t, sErr, "invalid cursor on %s must return stream error", tc.name)
			assert.Equal(t, int32(codes.InvalidArgument), sErr.GetCode())
		})
	}

	// Ensure concurrent ApplyOwner and SearchAgentMessages fast-path hold ownerMu cleanly without data races.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 5 {
			_ = svc.Search.ApplyOwner(ctx, svc.RegisteredBy())
		}
	}()
	go func() {
		defer wg.Done()
		for range 5 {
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
				Query: "chunk_budget_needle",
			}, w)
		}
	}()
	wg.Wait()
}

func TestListArtifacts_SearchVerifiesExpressionAndDelegatedArchivePendingKind5(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	direct := artifactTestCaller(t, svc)
	dirA := pathutil.CanonicalizeAbsent(t.TempDir())
	dirB := pathutil.CanonicalizeAbsent(t.TempDir())
	seedArtifactTerminal(t, svc, "term-active", dirA)
	seedArtifactTerminal(t, svc, "term-to-archive", dirB)
	tabActive := terminalArtifactCaller(t, svc, "term-active", "launch-active")
	tabToArchive := terminalArtifactCaller(t, svc, "term-to-archive", "launch-to-archive")

	var famPhrase, famNeg, famMatch, famLeakV1, famLeakV2 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, tabActive, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "sa1-phrase", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "alpha beta gamma",
		Source: []byte("alpha beta gamma"), SourcePath: filepath.Join(dirA, "phrase.md"),
	}, &famPhrase)
	callArtifactRPC(t, dispatcher, tabActive, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "sa1-neg", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "alpha",
		Source: []byte("alpha beta"), SourcePath: filepath.Join(dirA, "neg.md"),
	}, &famNeg)
	callArtifactRPC(t, dispatcher, tabActive, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "sa1-match", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "exact",
		Source: []byte("alpha gamma"), SourcePath: filepath.Join(dirA, "match.md"),
	}, &famMatch)
	callArtifactRPC(t, dispatcher, tabActive, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "sa1-leak-v1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "public report",
		Source: []byte("public content"), SourcePath: filepath.Join(dirA, "report.md"),
	}, &famLeakV1)
	callArtifactRPC(t, dispatcher, tabToArchive, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "sa1-leak-v2", Base: testArtifactAddress(&famLeakV1), Title: "classified report",
		Source: []byte("archived_kind5_secret_needle"), SourcePath: filepath.Join(dirB, "report.md"),
	}, &famLeakV2)

	// Publish an artifact group whose title contains non-adjacent phrase tokens.
	var grpPhrase leapmuxv1.PublishArtifactGroupResponse
	callArtifactRPC(t, dispatcher, tabActive, leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, groupBatchRequest(&leapmuxv1.ArtifactGroupBatch{
		RequestId: "sa1-grp-phrase", Title: "alpha beta gamma", Summary: "non-adjacent group",
		Items: []*leapmuxv1.ArtifactGroupItemInput{
			{RelativePath: "note.md", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "group note", Source: []byte("plain text")},
		},
	}), &grpPhrase)

	// Drain dirty queue and complete backfill so augmentArtifactFilterWithSearch uses docindex.
	_, err := svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	for range 10 {
		done, bfErr := svc.Search.Docs.BackfillStep(ctx)
		require.NoError(t, bfErr)
		if done {
			break
		}
	}
	require.True(t, svc.Search.Docs.Status(ctx).BackfillComplete)

	// Archive term-to-archive WITHOUT draining search_dirty kind 5.
	_, err = svc.DB.ExecContext(ctx, `UPDATE terminals SET workspace_archived = 1 WHERE id = 'term-to-archive'`)
	require.NoError(t, err)

	listArtifacts := func(caller channel.Caller, req *leapmuxv1.ListArtifactsRequest) *leapmuxv1.ListArtifactsResponse {
		var resp leapmuxv1.ListArtifactsResponse
		callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, req, &resp)
		return &resp
	}

	// 1. Phrase query "\"alpha gamma\"" must NOT match "alpha beta gamma".
	phraseResp := listArtifacts(direct, &leapmuxv1.ListArtifactsRequest{
		Query: `"alpha gamma"`,
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY,
	})
	require.Len(t, phraseResp.GetEntries(), 1, "phrase query must reject non-adjacent FTS5 candidates")
	assert.Equal(t, famMatch.GetRevision().GetRef().GetArtifactId(), phraseResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())

	// 2. Negated regex query "alpha -/beta/" must reject both famPhrase and famNeg.
	negRegexResp := listArtifacts(direct, &leapmuxv1.ListArtifactsRequest{
		Query: `alpha -/beta/`,
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY,
	})
	require.Len(t, negRegexResp.GetEntries(), 1, "negated regex query must reject documents matching excluded pattern")
	assert.Equal(t, famMatch.GetRevision().GetRef().GetArtifactId(), negRegexResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())

	// 3. Group phrase query "\"alpha gamma\"" must NOT match group titled "alpha beta gamma".
	grpPhraseResp := listArtifacts(direct, &leapmuxv1.ListArtifactsRequest{
		Query: `"alpha gamma"`,
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY,
	})
	assert.Empty(t, grpPhraseResp.GetEntries(), "group phrase query must reject non-adjacent FTS5 candidates")

	// 4. Delegated caller must NOT see famLeak matched by its archived v2 while search_dirty kind 5 is pending.
	delegatedResp := listArtifacts(tabActive, &leapmuxv1.ListArtifactsRequest{
		Query: "archived_kind5_secret_needle",
		Mode:  leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY,
	})
	assert.Empty(t, delegatedResp.GetEntries(), "delegated ListArtifacts must not leak archived revision matches while kind 5 is pending")
}

func TestSearchService_SmartCaseExcludesBooleanORAndStructuredFilters(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	// Unit checks on buildSearchQueryPlan.
	planOR, err := buildSearchQueryPlan(&leapmuxv1.SearchCommonQuery{
		RawQuery: "retry OR timeout",
		CaseMode: leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART,
	})
	require.NoError(t, err)
	assert.False(t, planOR.caseSensitive, "boolean OR operator must not trigger smart case-sensitivity")

	planFilter, err := buildSearchQueryPlan(&leapmuxv1.SearchCommonQuery{
		RawQuery: "role:USER retry",
		CaseMode: leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART,
	})
	require.NoError(t, err)
	assert.False(t, planFilter.caseSensitive, "uppercase structured filter value must not trigger smart case-sensitivity")

	planUpperTerm, err := buildSearchQueryPlan(&leapmuxv1.SearchCommonQuery{
		RawQuery: "Retry OR timeout",
		CaseMode: leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART,
	})
	require.NoError(t, err)
	assert.True(t, planUpperTerm.caseSensitive, "uppercase search term must trigger smart case-sensitivity")

	// End-to-end SearchTranscripts check: "retry OR timeout" under SMART matches "Retry" and "Retrying".
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-smart", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Smart Case Chat", Options: "{}",
	}))
	for i, text := range []string{
		"Retry connection now",
		"Retrying request after backoff",
		"Timeout while connecting",
	} {
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
			VALUES (?, 'ag-smart', ?, 's1', ?, ?, 1, ?)`,
			fmt.Sprintf("m-smart-%d", i+1), i+1,
			int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER),
			[]byte(fmt.Sprintf(`{"content":%q}`, text)),
			fmt.Sprintf("2026-01-01T12:00:0%d.000Z", i+1))
		require.NoError(t, err)
	}
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
		Common: &leapmuxv1.SearchCommonQuery{
			RawQuery: "retry OR timeout",
			CaseMode: leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SMART,
		},
	}, w)
	hits, _, end := collectSearchEvents(t, w)
	require.NotNil(t, end)
	assert.Len(t, hits, 3, "retry OR timeout with SMART case must match Retry, Retrying, and Timeout")
}

func TestSearchService_OwnerGatingAndRaceSafetyOnStatusManageAndCodeRoots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })

	ownerA := svc.RegisteredBy()
	ownerB := userid.MustNew("user-other-sa3")
	require.NoError(t, svc.Search.ApplyOwner(ctx, ownerA))

	ownerARoot := filepath.Join(svc.HomeDir, "owner-a-secret-repo")
	require.NoError(t, os.MkdirAll(ownerARoot, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ownerARoot, "secret.go"), []byte("package s\n// owner_a_only_code_token\n"), 0o600))
	require.NoError(t, svc.Search.Code.PromoteRoot(ctx, ownerARoot))

	otherCaller := channel.Caller{
		UserID: ownerB,
		Scopes: authscope.UnscopedGrant(),
	}
	ownerCaller := channel.Caller{
		UserID: ownerA,
		Scopes: authscope.UnscopedGrant(),
	}

	// 1. handleGetSearchIndexStatus must reject non-owner with PermissionDenied.
	wStatus := newTestWriter()
	svc.handleGetSearchIndexStatus(ctx, otherCaller, &leapmuxv1.GetSearchIndexStatusRequest{}, wStatus)
	require.Len(t, wStatus.rejections(), 1, "handleGetSearchIndexStatus must return PermissionDenied on owner mismatch")
	assert.Equal(t, int32(codes.PermissionDenied), wStatus.rejections()[0].code)

	// 2. handleManageSearchIndex must reject non-owner with PermissionDenied without mutating index.
	wManage := newTestWriter()
	svc.handleManageSearchIndex(ctx, otherCaller, &leapmuxv1.ManageSearchIndexRequest{
		Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE,
	}, wManage)
	require.Len(t, wManage.rejections(), 1, "handleManageSearchIndex must return PermissionDenied on owner mismatch")
	assert.Equal(t, int32(codes.PermissionDenied), wManage.rejections()[0].code)
	assert.False(t, svc.Search.Docs.Status(ctx).Paused, "rejected ManageSearchIndex must not pause owner index")

	// 3. handleSearchCode !useIndex path must NOT read svc.Search.Code.ListIndexedWorktrees.
	wCode := newTestWriter()
	svc.handleSearchCode(ctx, otherCaller, &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{RawQuery: "owner_a_only_code_token"},
	}, wCode)
	codeHits, _, codeEnd := collectSearchEvents(t, wCode)
	require.NotNil(t, codeEnd)
	assert.Empty(t, codeHits, "!useIndex handleSearchCode must not leak indexed worktrees from another owner")

	// 4. Concurrent ApplyOwner + GetSearchIndexStatus + ManageSearchIndex + SearchCode under -race.
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for range 8 {
			_ = svc.Search.ApplyOwner(ctx, ownerA)
		}
	}()
	go func() {
		defer wg.Done()
		for range 8 {
			w := newTestWriter()
			svc.handleGetSearchIndexStatus(ctx, ownerCaller, &leapmuxv1.GetSearchIndexStatusRequest{}, w)
		}
	}()
	go func() {
		defer wg.Done()
		for range 8 {
			w := newTestWriter()
			svc.handleManageSearchIndex(ctx, ownerCaller, &leapmuxv1.ManageSearchIndexRequest{
				Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME,
			}, w)
		}
	}()
	go func() {
		defer wg.Done()
		for range 8 {
			w := newTestWriter()
			svc.handleSearchCode(ctx, ownerCaller, &leapmuxv1.SearchCodeRequest{
				Common: &leapmuxv1.SearchCommonQuery{RawQuery: "owner_a_only_code_token"},
			}, w)
		}
	}()
	wg.Wait()
}

func TestSearchService_RegexNarrowingAndLiteralPartialTokenSubstrings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-sa4", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "SA4 Chat", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-sa4-err', 'ag-sa4', 1, 's1', ?, ?, 1, '2026-01-01T12:00:01.000Z'),
			('m-sa4-cat', 'ag-sa4', 2, 's1', ?, ?, 1, '2026-01-01T12:00:02.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"gateway returned err_404 from upstream"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"browse the catalog for items"}`))
	require.NoError(t, err)
	for i := 3; i <= 12; i++ {
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
			VALUES (?, 'ag-sa4', ?, 's1', ?, ?, 1, ?)`,
			fmt.Sprintf("m-sa4-noise-%d", i), i,
			int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER),
			[]byte(fmt.Sprintf(`{"content":"unrelated noise message number %d"}`, i)),
			fmt.Sprintf("2026-01-01T12:00:%02d.000Z", i))
		require.NoError(t, err)
	}

	// Seed artifacts with err_404 and catalog too.
	owner := svc.RegisteredBy().String()
	now := "2026-01-01T12:00:00.000Z"
	for _, item := range []struct {
		id, title, body string
	}{
		{"sa4-err", "Error Report", "gateway returned err_404 from upstream"},
		{"sa4-cat", "Catalog Doc", "browse the catalog for items"},
	} {
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
			VALUES (?, ?, 1, 'text/markdown', 'doc.md', ?, 1, ?)`,
			"snap-"+item.id, int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), []byte(item.body), len(item.body))
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_families (id, owner_user_id, latest_revision_created_at, created_at)
			VALUES (?, ?, ?, ?)`, "fam-"+item.id, owner, now, now)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, created_at)
			VALUES (?, ?, 1, ?, ?, ?)`, "rev-"+item.id, "fam-"+item.id, "snap-"+item.id, item.title, now)
		require.NoError(t, err)
	}

	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)

	// 1. Regex query passes NodeRegex directly to docindex so FTS5 + search_vocab_tri narrows candidates.
	rePlan, err := buildSearchQueryPlan(&leapmuxv1.SearchCommonQuery{RawQuery: `err_(404|500)`, QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX})
	require.NoError(t, err)
	reOpts := rePlan.docindexOptions(docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_CHAT},
		Limit:   50,
	})
	require.NotNil(t, reOpts.Parsed.Expr, "regex docindexOptions must preserve Parsed.Expr for FTS5 narrowing")
	assert.Equal(t, query.NodeRegex, reOpts.Parsed.Expr.Kind)
	reRes, err := svc.Search.Docs.Search(ctx, reOpts)
	require.NoError(t, err)
	require.Len(t, reRes.Candidates, 1, "regex FTS5 narrowing must exclude unrelated docs instead of full filter-only scan")
	assert.Equal(t, "m-sa4-err", reRes.Candidates[0].SourceID)

	// 2. Partial-token literal queries on SearchTranscripts ("err_4" -> "err_404", "cat" -> "catalog").
	for _, tc := range []struct {
		query, wantMsgID string
	}{
		{"err_4", "m-sa4-err"},
		{"cat", "m-sa4-cat"},
	} {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: tc.query, QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL},
		}, w)
		hits, _, _ := collectSearchEvents(t, w)
		require.Len(t, hits, 1, "literal SearchTranscripts %q must match partial token", tc.query)
		assert.Equal(t, tc.wantMsgID, hits[0].GetChat().GetMessageId())
	}

	// 3. Partial-token literal queries on SearchArtifacts ("err_4" -> "err_404", "cat" -> "catalog").
	artCaller := artifactTestCaller(t, svc)
	for _, tc := range []struct {
		query, wantArtID string
	}{
		{"err_4", "fam-sa4-err"},
		{"cat", "fam-sa4-cat"},
	} {
		w := newTestWriter()
		rawReq, mErr := proto.Marshal(&leapmuxv1.SearchArtifactsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: tc.query, QueryMode: leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL},
		})
		require.NoError(t, mErr)
		d.DispatchWith(ctx, artCaller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
			Payload: rawReq,
		}, w)
		hits, _, _ := collectSearchEvents(t, w)
		require.Len(t, hits, 1, "literal SearchArtifacts %q must match partial token", tc.query)
		assert.Equal(t, tc.wantArtID, hits[0].GetArtifact().GetArtifactId())
	}
}

func TestSearchOwnerGatesRefuseZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, _, _ := setupTestService(t)
	svc.owner.Store(nil)
	svc.Search = NewSearchEngine(t.TempDir(), svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })

	ownerA := userid.MustNew("owner-a")
	ownerB := userid.MustNew("owner-b")

	// Zero-owner engine and zero caller must fail closed on both OwnerMatches and ensureSearchOwnerReady.
	assert.False(t, svc.Search.OwnerMatches(userid.UserID{}))
	assert.False(t, svc.Search.OwnerMatches(ownerA))
	assert.False(t, svc.ensureSearchOwnerReady(ctx, channel.Caller{UserID: userid.UserID{}}))
	assert.False(t, svc.ensureSearchOwnerReady(ctx, channel.Caller{UserID: ownerA}))

	// Once the Worker has registered ownerA, zero and foreign callers stay refused while ownerA initializes lazily.
	svc.SetRegisteredBy(ownerA)
	assert.False(t, svc.ensureSearchOwnerReady(ctx, channel.Caller{UserID: userid.UserID{}}))
	assert.False(t, svc.ensureSearchOwnerReady(ctx, channel.Caller{UserID: ownerB}))
	assert.True(t, svc.ensureSearchOwnerReady(ctx, channel.Caller{UserID: ownerA}))

	// With ownerA applied, OwnerMatches accepts only ownerA and refuses zero and foreign callers.
	assert.False(t, svc.Search.OwnerMatches(userid.UserID{}))
	assert.False(t, svc.Search.OwnerMatches(ownerB))
	assert.True(t, svc.Search.OwnerMatches(ownerA))
}
