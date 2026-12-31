package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/worker/channel"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
)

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
	for _, dom := range statusResp.GetDomains() {
		assert.Equal(t, leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, dom.GetDomain(),
			"caller holding only SCOPE_AGENT_READ must not see CODE or ARTIFACT index status or roots")
		assert.Empty(t, dom.GetIndexedRoots())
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
	require.NoError(t, svc.Queries.CreateAgent(ctx, gendb.CreateAgentParams{
		ID: "ag-live", WorkspaceID: "ws-live", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		WorkingDir: dataDir, Title: "Live Successor", Options: "{}",
	}))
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
