package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestFileSearch_GlobPatternEdgeCases(t *testing.T) {
	t.Parallel()

	// SCAN-1: non-ASCII UTF-8 literals must not be split byte-by-byte.
	utf8Fn, err := compileGlobPattern("café*.ts")
	require.NoError(t, err)
	assert.True(t, utf8Fn("café-app.ts"))
	assert.False(t, utf8Fn("cafe-app.ts"))

	krFn, err := compileGlobPattern("한글/?.md")
	require.NoError(t, err)
	assert.True(t, krFn("한글/가.md"))
	assert.False(t, krFn("한글/가나.md"))

	// SCAN-2: negated character class beginning with literal ']'.
	negBracketFn, err := compileGlobPattern("[!]]")
	require.NoError(t, err)
	assert.True(t, negBracketFn("a"))
	assert.False(t, negBracketFn("]"))
	assert.False(t, negBracketFn("/"))
	assert.False(t, negBracketFn("a]"))

	negCaretBracketFn, err := compileGlobPattern("[^]a]")
	require.NoError(t, err)
	assert.True(t, negCaretBracketFn("b"))
	assert.False(t, negCaretBracketFn("]"))
	assert.False(t, negCaretBracketFn("a"))
	assert.False(t, negCaretBracketFn("/"))

	// SCAN-3: backslashes inside [...] are literal, never RE2 shorthand escapes.
	backslashDFn, err := compileGlobPattern(`[\d]`)
	require.NoError(t, err)
	assert.True(t, backslashDFn(`\`))
	assert.True(t, backslashDFn("d"))
	assert.False(t, backslashDFn("5"))

	backslashOnlyFn, err := compileGlobPattern(`[\]`)
	require.NoError(t, err)
	assert.True(t, backslashOnlyFn(`\`))
	assert.False(t, backslashOnlyFn("]"))

	// SCAN-4: "**/" only collapses zero-or-more segments at a segment boundary.
	nonBoundaryFn, err := compileGlobPattern("foo**/bar.go")
	require.NoError(t, err)
	assert.False(t, nonBoundaryFn("foobar.go"))
	assert.True(t, nonBoundaryFn("foo/bar.go"))
	assert.True(t, nonBoundaryFn("foox/bar.go"))

	// Trailing /** matches entries under pkg/, not a file literally equal to "pkg".
	trailingFn, err := compileGlobPattern("pkg/**")
	require.NoError(t, err)
	assert.True(t, trailingFn("pkg/a.go"))
	assert.True(t, trailingFn("pkg/sub/b.go"))
	assert.False(t, trailingFn("pkg"))
}

func TestFileSearch_LocalTimeoutSendsDeadlineExceeded(t *testing.T) {
	// Not parallel: mutates package-level fileSearchTimeout.
	orig := fileSearchTimeout
	fileSearchTimeout = -time.Second
	t.Cleanup(func() { fileSearchTimeout = orig })

	_, d, _ := setupTestService(t)
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0o644))

	wSearch := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, &leapmuxv1.SearchFilesRequest{
		Path:    root,
		Pattern: "hello",
	}, wSearch)
	require.Len(t, wSearch.errors, 1, "expired local timeout must send DeadlineExceeded instead of returning silently")
	assert.Equal(t, int32(codes.DeadlineExceeded), wSearch.errors[0].code)

	wGlob := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, &leapmuxv1.GlobFilesRequest{
		Path:    root,
		Pattern: "*.txt",
	}, wGlob)
	require.Len(t, wGlob.errors, 1, "expired local timeout must send DeadlineExceeded instead of returning silently")
	assert.Equal(t, int32(codes.DeadlineExceeded), wGlob.errors[0].code)
}

func TestAgentSearch_LocalTimeoutSendsDeadlineExceeded(t *testing.T) {
	// Not parallel: mutates package-level agentSearchTimeout.
	orig := agentSearchTimeout
	agentSearchTimeout = -time.Second
	t.Cleanup(func() { agentSearchTimeout = orig })

	svc, d, _ := setupTestService(t)
	seedAgent(t, svc, "agent-timeout")

	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
		Query: "hello",
	}, w)
	require.Len(t, w.errors, 1, "expired local timeout must send DeadlineExceeded instead of returning silently")
	assert.Equal(t, int32(codes.DeadlineExceeded), w.errors[0].code)
}

func TestAgentSearch_IgnoresNonReplyAgentFramesAndReportsQueryErrors(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	seedAgent(t, svc, "agent-search-1")

	ctx := context.Background()
	// Non-reply agent reasoning/tool frames carrying "text" or "content" keys
	// must NOT match transcript search when Provider.ReplyText returns nil.
	_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID:                             "m-reasoning",
		AgentID:                        "agent-search-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:                        []byte(`{"type":"assembled_message","kind":"reasoning","text":"secret internal thinking"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	})
	require.NoError(t, err)
	_, err = svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID:                             "m-tool",
		AgentID:                        "agent-search-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:                        []byte(`{"type":"tool_result","content":"secret tool output"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	})
	require.NoError(t, err)
	// Real user prompt row using Worker's {"content": ...} shape must match.
	_, err = svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID:                             "m-user",
		AgentID:                        "agent-search-1",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:                        []byte(`{"content":"please check secret user prompt"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	})
	require.NoError(t, err)

	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
		Query: "secret",
	}, w)
	require.Empty(t, w.errors)
	var resp leapmuxv1.SearchAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetHits(), 1, "only the user prompt should match, not non-reply agent JSON frames")
	assert.Contains(t, resp.GetHits()[0].GetSnippet(), "secret user prompt")

	// SCAN-7: SQL error while scanning an agent's messages must return Internal, not OK with 0 hits.
	_, err = svc.DB.ExecContext(ctx, `DROP TABLE messages`)
	require.NoError(t, err)

	wErr := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
		Query:    "secret",
		AgentIds: []string{"agent-search-1"},
	}, wErr)
	require.Len(t, wErr.errors, 1, "SQL query error during message scan must return an RPC error")
	assert.Equal(t, int32(codes.Internal), wErr.errors[0].code)
}

func TestAgentSearch_BuildSearchSnippetWindow(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("가", 150)
	suffix := strings.Repeat("나", 150)
	text := prefix + "   NEEDLE\tWORD   " + suffix
	start := strings.Index(text, "NEEDLE")

	snippet := buildSearchSnippet(text, start)
	assert.True(t, strings.HasPrefix(snippet, "…"))
	assert.True(t, strings.HasSuffix(snippet, "…"))
	assert.Contains(t, snippet, "NEEDLE WORD")
	assert.LessOrEqual(t, len([]rune(snippet)), agentSearchSnippetMaxRunes+2)
}

func TestFileSearch_TrackedBuildDirAndPast16KiBLine(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	root := t.TempDir()
	svc.HomeDir = root

	require.NoError(t, os.MkdirAll(filepath.Join(root, "build"), 0o700))
	longLine := strings.Repeat("a", 20*1024) + "marker_after_16kib"
	require.NoError(t, os.WriteFile(filepath.Join(root, "build", "rules.txt"), []byte(longLine+"\n"), 0o600))

	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, &leapmuxv1.SearchFilesRequest{
		Path:    root,
		Pattern: "marker_after_16kib",
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.SearchFilesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetMatches(), 1, "non-ignored build/ file and >16KiB line must both match")
	assert.Equal(t, "build/rules.txt", resp.GetMatches()[0].GetPath())
	assert.Equal(t, int32(1), resp.GetMatches()[0].GetLine())
}

func TestGetAgentMessages_ClosedAgentIncludeClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "closed-ag-1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    "/tmp",
		Title:         "Closed Chat",
		Options:       "{}",
	}))
	seedSideChatAgentCreation(t, svc, "closed-ag-1", svc.RegisteredBy().String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	_, err := svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES ('m-closed-1', 'closed-ag-1', 1, 'sess-1', 2, ?, 1, '2026-01-01T12:00:00.000Z')`,
		[]byte(`{"content":"closed chat searchable message"}`))
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, `UPDATE agents SET closed_at = '2026-01-02T00:00:00.000Z' WHERE id = 'closed-ag-1'`)
	require.NoError(t, err)

	// Default ListAgentMessages and GetAgentMessages return empty for closed agents.
	wListDefault := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId: "closed-ag-1",
	}, wListDefault)
	require.Empty(t, wListDefault.errors)
	var listDefault leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wListDefault.responses[0].GetPayload(), &listDefault))
	assert.Empty(t, listDefault.GetMessages())

	wGetDefault := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
		AgentId: "closed-ag-1",
		Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}},
	}, wGetDefault)
	require.Empty(t, wGetDefault.errors)
	var getDefault leapmuxv1.GetAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wGetDefault.responses[0].GetPayload(), &getDefault))
	assert.Empty(t, getDefault.GetMessages())

	// With include_closed=true, owner with SCOPE_AGENT_READ can read the retained messages.
	wListClosed := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId:       "closed-ag-1",
		IncludeClosed: true,
	}, wListClosed)
	require.Empty(t, wListClosed.errors)
	var listClosed leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wListClosed.responses[0].GetPayload(), &listClosed))
	require.Len(t, listClosed.GetMessages(), 1)

	wGetClosed := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
		AgentId:       "closed-ag-1",
		Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: 1}},
		IncludeClosed: true,
	}, wGetClosed)
	require.Empty(t, wGetClosed.errors)
	var getClosed leapmuxv1.GetAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(wGetClosed.responses[0].GetPayload(), &getClosed))
	require.Len(t, getClosed.GetMessages(), 1)
}

func TestAgentSearch_FastPathMatchesArchivedOpenAgentsDashLiteralsAndPartialTokens(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	dataDir := t.TempDir()
	svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
	t.Cleanup(func() { svc.Search.CloseDatabases() })
	require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "ag-sa5-active", WorkspaceID: "ws-active", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Active Agent", Options: "{}",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "ag-sa5-archived", WorkspaceID: "ws-archived", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir: dataDir, Title: "Archived Open Agent", Options: "{}",
	}))
	_, err := svc.DB.ExecContext(ctx, `UPDATE agents SET workspace_archived = 1 WHERE id = 'ag-sa5-archived'`)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(ctx, `
		INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
		VALUES
			('m-sa5-dash', 'ag-sa5-active', 1, 's1', ?, ?, 1, '2026-01-01T12:00:01.000Z'),
			('m-sa5-partial', 'ag-sa5-active', 2, 's1', ?, ?, 1, '2026-01-01T12:00:02.000Z'),
			('m-sa5-arch', 'ag-sa5-archived', 1, 's2', ?, ?, 1, '2026-01-01T12:00:03.000Z')`,
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"run cli with flag -v enabled"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"upstream returned err_404 and catalog mismatch"}`),
		int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"archived_open_agent_fastpath_needle"}`))
	require.NoError(t, err)

	// Drain dirty queue and finish backfill so trySearchAgentMessagesFastPath is active.
	_, err = svc.Search.Docs.DrainDirtyOnce(ctx)
	require.NoError(t, err)
	for range 10 {
		done, bfErr := svc.Search.Docs.BackfillStep(ctx)
		require.NoError(t, bfErr)
		if done {
			break
		}
	}
	require.True(t, svc.Search.Docs.Status(ctx).BackfillComplete)

	search := func(q string) []*leapmuxv1.AgentMessageSearchHit {
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, &leapmuxv1.SearchAgentMessagesRequest{
			Query: q,
		}, w)
		require.Empty(t, w.rejections())
		var resp leapmuxv1.SearchAgentMessagesResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return resp.GetHits()
	}

	// 1. Archived open agent must still match (matching ListOpenAgentsForSearch).
	archHits := search("archived_open_agent_fastpath_needle")
	require.Len(t, archHits, 1, "fast path must include archived open agents")
	assert.Equal(t, "ag-sa5-archived", archHits[0].GetAgentId())

	// 2. Dash-prefixed literal ("flag -v" and "-v") must match literally, not as boolean negation.
	dashHits := search("flag -v")
	require.Len(t, dashHits, 1, "fast path must match 'flag -v' literally")
	assert.Equal(t, int64(1), dashHits[0].GetSeq())

	bareDashHits := search("-v")
	require.Len(t, bareDashHits, 1, "fast path must match '-v' literally")
	assert.Equal(t, int64(1), bareDashHits[0].GetSeq())

	// 3. Partial-token substrings ("err_4" -> "err_404", "cat" -> "catalog") must match.
	errHits := search("err_4")
	require.Len(t, errHits, 1, "fast path must match partial token 'err_4' against 'err_404'")
	assert.Equal(t, int64(2), errHits[0].GetSeq())

	catHits := search("cat")
	require.Len(t, catHits, 1, "fast path must match partial token 'cat' against 'catalog'")
	assert.Equal(t, int64(2), catHits[0].GetSeq())
}
