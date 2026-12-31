package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"

	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type failOnceSendStreamWriter struct {
	testResponseWriter
	failDataSend bool
}

func (w *failOnceSendStreamWriter) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if w.failDataSend && msg.GetError() == nil && !msg.GetEnd() {
		w.failDataSend = false
		return context.DeadlineExceeded
	}
	return w.testResponseWriter.SendStream(ctx, msg)
}

func TestDeepReviewClusterDRegressions(t *testing.T) {
	t.Parallel()

	t.Run("REMOVALS-4 foreign closed agent refused on include_closed", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, d, _ := setupTestService(t)

		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID:            "foreign-closed-ag",
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			WorkingDir:    t.TempDir(),
			Title:         "Foreign Closed",
			Options:       "{}",
		}))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID: "foreign-owner", WorkerID: svc.WorkerID, TabID: "foreign-closed-ag",
			TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT), State: creationCommitted,
			RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
			PublicationResult: []byte{}, RuntimePayload: []byte{},
		}))
		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
			VALUES ('m-foreign-1', 'foreign-closed-ag', 1, 's1', 2, ?, 1, '2026-01-01T12:00:00.000Z')`,
			[]byte(`{"content":"foreign secret"}`))
		require.NoError(t, err)
		_, err = svc.Queries.CloseAgent(ctx, "foreign-closed-ag")
		require.NoError(t, err)

		wList := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
			AgentId:       "foreign-closed-ag",
			IncludeClosed: true,
		}, wList)
		require.Len(t, wList.rejections(), 1, "ListAgentMessages(include_closed) must reject foreign-owned closed agent")
		assert.EqualValues(t, codes.NotFound, wList.rejections()[0].code)

		wGet := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, &leapmuxv1.GetAgentMessagesRequest{
			AgentId:       "foreign-closed-ag",
			Lookups:       []*leapmuxv1.AgentMessageLookup{{Seq: 1}},
			IncludeClosed: true,
		}, wGet)
		require.Len(t, wGet.rejections(), 1, "GetAgentMessages(include_closed) must reject foreign-owned closed agent")
		assert.EqualValues(t, codes.NotFound, wGet.rejections()[0].code)
	})

	t.Run("TRAPS-6 case-insensitive glob validates range before folding", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		root := t.TempDir()
		svc.HomeDir = root
		for _, name := range []string{"z.txt", "A.txt", "_.txt", "b.txt"} {
			require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("x\n"), 0o600))
		}

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, &leapmuxv1.GlobFilesRequest{
			Path:       root,
			Pattern:    "[Z-a].txt",
			IgnoreCase: true,
		}, w)
		require.Empty(t, w.rejections(), "[Z-a] is a valid ASCII range and must not fail under ignore_case")
		var resp leapmuxv1.GlobFilesResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		assert.ElementsMatch(t, []string{"z.txt", "A.txt", "_.txt"}, resp.GetPaths())

		wBad := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, &leapmuxv1.GlobFilesRequest{
			Path:       root,
			Pattern:    "[z-a].txt",
			IgnoreCase: true,
		}, wBad)
		require.Len(t, wBad.rejections(), 1)
		assert.EqualValues(t, codes.InvalidArgument, wBad.rejections()[0].code)
	})

	t.Run("REMOVALS-1 and REMOVALS-3 SearchFiles hidden files and non-UTF8 text", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		root := t.TempDir()
		svc.HomeDir = root
		require.NoError(t, os.WriteFile(filepath.Join(root, ".env.local"), []byte("SECRET_HIDDEN_KEY=1\n"), 0o600))
		// Latin-1 file with >30% high bytes (no NULs, no control chars).
		latin1 := append([]byte(strings.Repeat("\xe9\xe0\xfc\xf1", 40)), []byte(" LATIN_NEEDLE\n")...)
		require.NoError(t, os.WriteFile(filepath.Join(root, "latin1.txt"), latin1, 0o600))

		wHidden := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, &leapmuxv1.SearchFilesRequest{
			Path:    root,
			Pattern: "SECRET_HIDDEN_KEY",
		}, wHidden)
		require.Empty(t, wHidden.rejections())
		var respHidden leapmuxv1.SearchFilesResponse
		require.NoError(t, proto.Unmarshal(wHidden.responsesSnapshot()[0].GetPayload(), &respHidden))
		require.Len(t, respHidden.GetMatches(), 1, "SearchFiles must search hidden files")
		assert.Equal(t, ".env.local", respHidden.GetMatches()[0].GetPath())

		wLatin := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, &leapmuxv1.SearchFilesRequest{
			Path:    root,
			Pattern: "LATIN_NEEDLE",
		}, wLatin)
		require.Empty(t, wLatin.rejections())
		var respLatin leapmuxv1.SearchFilesResponse
		require.NoError(t, proto.Unmarshal(wLatin.responsesSnapshot()[0].GetPayload(), &respLatin))
		require.Len(t, respLatin.GetMatches(), 1, "SearchFiles must not drop non-UTF-8 text without NUL bytes")
		assert.Equal(t, "latin1.txt", respLatin.GetMatches()[0].GetPath())
	})

	t.Run("HANDOFF-35 WRAPPERS-1 WRAPPERS-2 SearchCode flags inline filters and exhaustive", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		root := t.TempDir()
		svc.HomeDir = root
		require.NoError(t, os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nfunc targetFn() {}\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "app.ts"), []byte("export function targetFn() {}\n"), 0o600))
		var many strings.Builder
		for i := range 600 {
			fmt.Fprintf(&many, "line %d repeated_exhaustive_token\n", i+1)
		}
		require.NoError(t, os.WriteFile(filepath.Join(root, "many.txt"), []byte(many.String()), 0o600))

		// HANDOFF-35: regex && literal rejected.
		wBoth := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "targetFn", Regex: true, Literal: true},
			Roots:  []string{root},
		}, wBoth)
		bothErr := collectSearchStreamError(wBoth)
		require.NotNil(t, bothErr)
		assert.EqualValues(t, codes.InvalidArgument, bothErr.GetCode())

		// WRAPPERS-1: inline filter lang:go parsed instead of literal match.
		wInline := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "lang:go targetFn"},
			Roots:  []string{root},
		}, wInline)
		hitsInline, _, endInline := collectSearchEvents(t, wInline)
		require.NotNil(t, endInline)
		require.Len(t, hitsInline, 1, "lang:go inline filter must narrow SearchCode to app.go")
		assert.Equal(t, "app.go", hitsInline[0].GetCode().GetRelPath())

		// WRAPPERS-2: Exhaustive allows >50 per file and >500 total limit.
		wEx := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
			Common: &leapmuxv1.SearchCommonQuery{
				RawQuery:   "repeated_exhaustive_token",
				Literal:    true,
				Exhaustive: true,
				Limit:      600,
			},
			Roots: []string{root},
		}, wEx)
		hitsEx, _, endEx := collectSearchEvents(t, wEx)
		require.NotNil(t, endEx)
		assert.Len(t, hitsEx, 600, "Exhaustive SearchCode must not cap at 50 per file or 500 total")
	})

	t.Run("SWEEP-8 buildCodeLineSegments highlights exact match span on long lines", func(t *testing.T) {
		t.Parallel()
		// Earlier "foo" inside "foobar" at byte 0; actual whole-word match is "foo" near the end.
		line := "foobar " + strings.Repeat("x", 220) + " foo end"
		matchStart := strings.LastIndex(line, "foo")
		matchEnd := matchStart + 3

		segs := buildCodeLineSegments(line, matchStart, matchEnd, 80)
		var joined strings.Builder
		matchedFound := false
		for _, s := range segs {
			joined.WriteString(s.GetText())
			if s.GetMatched() {
				matchedFound = true
				assert.Equal(t, "foo", s.GetText())
			}
		}
		assert.True(t, matchedFound)
		assert.Contains(t, joined.String(), "end", "snippet must window around the actual match span, not byte 0")
		assert.NotContains(t, joined.String(), "foobar")
	})

	t.Run("WRAPPERS-3 SendHits sends terminal stream error on SendStream failure", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		w := &failOnceSendStreamWriter{failDataSend: true}
		st, ok := svc.openSearchStream(t.Context(), w, 1)
		require.True(t, ok)
		defer st.Close()

		sent := st.SendHits([]*leapmuxv1.SearchHit{{HitId: "h1"}})
		assert.False(t, sent)
		require.NotNil(t, collectSearchStreamError(&w.testResponseWriter), "failed SendHits must terminate the stream with a stream error frame")
	})

	t.Run("WRAPPERS-8 ApplyOwner partial failure clears stale owner and memory cache", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		dataDir := t.TempDir()
		eng := NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
		t.Cleanup(func() { eng.CloseDatabases() })

		oldOwner := userid.MustNew("owner-old")
		require.NoError(t, eng.ApplyOwner(ctx, oldOwner))
		require.True(t, eng.OwnerMatches(oldOwner))
		eng.memCacheMu.Lock()
		eng.memCacheKey = "stale-key"
		eng.memCache = &cachedMemoryCorpus{}
		eng.memCacheMu.Unlock()

		// Make search-code.db path uncreatable by replacing search dir with read-only after locking,
		// or placing a directory at search-code.db so Code.ApplyOwner fails while Docs succeeds or fails.
		newOwner := userid.MustNew("owner-new")
		codeDBPath := filepath.Join(dataDir, "search", "search-code.db")
		require.NoError(t, eng.Code.Close())
		require.NoError(t, os.Remove(codeDBPath))
		require.NoError(t, os.Mkdir(codeDBPath, 0o700))
		// Prevent removal of non-empty dir by adding a child file.
		require.NoError(t, os.WriteFile(filepath.Join(codeDBPath, "blocker"), []byte("x"), 0o600))

		err := eng.ApplyOwner(ctx, newOwner)
		require.Error(t, err)
		assert.False(t, eng.OwnerMatches(oldOwner), "partial ApplyOwner failure must clear prior owner")
		eng.memCacheMu.Lock()
		assert.Nil(t, eng.memCache, "partial ApplyOwner failure must clear memory cache")
		eng.memCacheMu.Unlock()
	})

	t.Run("HANDOFF-34 inline regex highlighted and counted in plan", func(t *testing.T) {
		t.Parallel()
		plan, err := buildSearchQueryPlan(&leapmuxv1.SearchCommonQuery{
			RawQuery: `/err_[0-9]+/`,
		})
		require.NoError(t, err)
		text := "first err_101 and second err_202 done"
		assert.True(t, plan.matches(text))
		assert.Equal(t, uint32(2), plan.countMatches(text))
		segs, start, end := plan.buildSnippet(text, 100)
		assert.Equal(t, uint64(strings.Index(text, "err_101")), start)
		assert.Equal(t, uint64(strings.Index(text, "err_101")+len("err_101")), end)
		hasMatched := false
		for _, s := range segs {
			if s.GetMatched() && s.GetText() == "err_101" {
				hasMatched = true
			}
		}
		assert.True(t, hasMatched, "inline regex must produce highlighted match segment")
	})

	t.Run("SCAN-5 SCAN-22 SCAN-23 HANDOFF-19 transcript verification and fallback", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "ag-d1", WorkspaceID: "ws-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			WorkingDir: t.TempDir(), Title: "Transcript Checks", Options: "{}",
		}))
		// Message with two parts: reply ("beta_part exact phrase here") and tool_call ("alpha_part").
		claudeMultiPart := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"beta_part exact phrase here"},{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"alpha_part"}}]}}`
		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO messages (id, agent_id, seq, agent_session_id, source, content, content_compression, created_at)
			VALUES
				('m-d1-agent', 'ag-d1', 1, 's1', ?, ?, 1, '2026-01-05T12:00:00.000Z'),
				('m-d1-user',  'ag-d1', 2, 's1', ?, ?, 1, '2026-01-10T12:00:00.000Z')`,
			int(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT), []byte(claudeMultiPart),
			int(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER), []byte(`{"content":"exact phrase here alpha_part"}`))
		require.NoError(t, err)

		// SCAN-5: cross-part AND matches; cross-part negation excludes.
		wAnd := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "alpha_part beta_part"},
		}, wAnd)
		hitsAnd, _, _ := collectSearchEvents(t, wAnd)
		require.Len(t, hitsAnd, 1, "cross-part AND must match combined message document")
		assert.Equal(t, int64(1), hitsAnd[0].GetChat().GetSeq())

		wNeg := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "alpha_part -beta_part"},
		}, wNeg)
		hitsNeg, _, _ := collectSearchEvents(t, wNeg)
		require.Len(t, hitsNeg, 1, "cross-part negation must exclude message containing beta_part in another part")
		assert.Equal(t, int64(2), hitsNeg[0].GetChat().GetSeq())

		// SCAN-22: exactPhrase ignores filter prefixes like role:user.
		wExact := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: `role:user "exact phrase here"`},
		}, wExact)
		hitsExact, _, _ := collectSearchEvents(t, wExact)
		require.Len(t, hitsExact, 1)
		assert.True(t, hitsExact[0].GetStats().GetExactPhrase(), "exactPhrase must compare positive query text, not raw filter string")

		// SCAN-23: negated -role:user excludes user messages; unknown role:bogus matches nothing.
		wNegRole := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "-role:user exact"},
		}, wNegRole)
		hitsNegRole, _, _ := collectSearchEvents(t, wNegRole)
		require.Len(t, hitsNegRole, 1)
		assert.Equal(t, int64(1), hitsNegRole[0].GetChat().GetSeq())

		wBogusRole := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "role:bogus exact"},
		}, wBogusRole)
		hitsBogusRole, _, _ := collectSearchEvents(t, wBogusRole)
		assert.Empty(t, hitsBogusRole, "unknown role filter must not match all roles")

		// HANDOFF-19: fallback honors since_rfc3339 / before_rfc3339.
		wSince := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{
				RawQuery:     "exact",
				SinceRfc3339: "2026-01-08T00:00:00Z",
			},
		}, wSince)
		hitsSince, _, _ := collectSearchEvents(t, wSince)
		require.Len(t, hitsSince, 1, "fallbackTranscriptCandidates must filter by since_rfc3339")
		assert.Equal(t, int64(2), hitsSince[0].GetChat().GetSeq())
		assert.Positive(t, hitsSince[0].GetTimestampMs())
	})

	t.Run("SCAN-5 SCAN-18 HANDOFF-17 artifact cross-field group filters and TermFreqs", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, d, _ := setupTestService(t)
		owner := svc.RegisteredBy().String()
		wd1 := t.TempDir()
		wd2 := t.TempDir()
		now := "2026-01-05T12:00:00.000Z"

		_, err := svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_groups (id, owner_user_id, root_group_id, depth, relative_path, title, summary, created_at, updated_at)
			VALUES ('grp-1', ?, 'grp-1', 0, '', 'Alpha Group', 'group summary text', ?, ?)`, owner, now, now)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source, content_compression, uncompressed_size)
			VALUES ('snap-1', ?, 1, 'text/markdown', 'doc.md', ?, 1, 22)`,
			int(leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN), []byte("beta_body_only content"))
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_families (id, owner_user_id, latest_revision_id, parent_group_id, root_group_id, group_relative_path, author_agent_id, working_dir, latest_revision_created_at, created_at)
			VALUES ('art-1', ?, 'rev-1', 'grp-1', 'grp-1', 'doc.md', 'ag-art-1', ?, ?, ?)`, owner, wd1, now, now)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary, author_agent_id, working_dir, created_at)
			VALUES ('rev-1', 'art-1', 1, 'snap-1', 'alpha_title_only', 'rev summary', 'ag-art-1', ?, ?)`, wd1, now)
		require.NoError(t, err)

		runArtSearch := func(req *leapmuxv1.SearchArtifactsRequest) []*leapmuxv1.SearchHit {
			w := newTestWriter()
			raw, mErr := proto.Marshal(req)
			require.NoError(t, mErr)
			d.DispatchWith(ctx, artifactTestCaller(t, svc), &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
				Payload: raw,
			}, w)
			hits, _, _ := collectSearchEvents(t, w)
			return hits
		}

		// SCAN-5: cross-field AND (title + body) matches; cross-field negation rejects.
		hitsAnd := runArtSearch(&leapmuxv1.SearchArtifactsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "alpha_title_only beta_body_only"},
		})
		require.Len(t, hitsAnd, 1, "artifact cross-field AND must match across meta and body")

		hitsNeg := runArtSearch(&leapmuxv1.SearchArtifactsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "beta_body_only -alpha_title_only"},
		})
		assert.Empty(t, hitsNeg, "artifact cross-field negation must exclude match when negated term is in title")

		// SCAN-18: artifact group excluded when AgentIds/WorkingDirs do not match any contributor.
		hitsGrpMissAgent := runArtSearch(&leapmuxv1.SearchArtifactsRequest{
			Common:   &leapmuxv1.SearchCommonQuery{RawQuery: "Alpha Group"},
			AgentIds: []string{"ag-other"},
		})
		assert.Empty(t, hitsGrpMissAgent, "group candidate must respect agent_ids filter")

		hitsGrpMissWD := runArtSearch(&leapmuxv1.SearchArtifactsRequest{
			Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "Alpha Group"},
			WorkingDirs: []string{wd2},
		})
		assert.Empty(t, hitsGrpMissWD, "group candidate must respect working_dirs filter")

		// HANDOFF-17: group hit populates Stats.TermFreqs.
		hitsGrp := runArtSearch(&leapmuxv1.SearchArtifactsRequest{
			Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "Alpha Group"},
			AgentIds:    []string{"ag-art-1"},
			WorkingDirs: []string{wd1},
		})
		require.Len(t, hitsGrp, 1)
		assert.True(t, hitsGrp[0].GetArtifact().GetIsGroup())
		assert.NotEmpty(t, hitsGrp[0].GetStats().GetTermFreqs(), "artifact group hit must populate Stats.TermFreqs")
	})

	t.Run("HANDOFF-56 parseMemoryLevelString maps path-like repo to RepositoryPath", func(t *testing.T) {
		t.Parallel()
		lvlPath, err := parseMemoryLevelString("repo:/Users/dev/project")
		require.NoError(t, err)
		assert.Equal(t, "/Users/dev/project", lvlPath.GetRepositoryPath())

		lvlKey, err := parseMemoryLevelString("repository:repo-key-123")
		require.NoError(t, err)
		assert.Equal(t, "repo-key-123", lvlKey.GetRepositoryKey())
	})

	t.Run("SCAN-20 SCAN-21 SWEEP-7 HANDOFF-15 secondary search and quota validation", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, d, _ := setupTestService(t)
		dataDir := t.TempDir()
		svc.Search = NewSearchEngine(dataDir, svc.DB, svc.Agents.Registry())
		t.Cleanup(func() { svc.Search.CloseDatabases() })
		require.NoError(t, svc.Search.ApplyOwner(ctx, svc.RegisteredBy()))
		owner := svc.RegisteredBy().String()

		// HANDOFF-15: SET_QUOTAS with both 0 returns InvalidArgument.
		wQuota := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, &leapmuxv1.ManageSearchIndexRequest{
			Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS,
		}, wQuota)
		require.Len(t, wQuota.rejections(), 1, "SET_QUOTAS with both quotas 0 must be rejected")
		assert.EqualValues(t, codes.InvalidArgument, wQuota.rejections()[0].code)

		// Seed an automation and two runs (old and new).
		specBytes, err := proto.Marshal(&leapmuxv1.AutomationSpec{
			Name:        "Nightly Check",
			Instruction: "check nightly build",
		})
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at)
			VALUES ('auto-1', ?, 'https://hub.example', 'ws-active', 1, ?, '2026-01-01T00:00:00.000Z', '2026-01-10T00:00:00.000Z')`,
			owner, specBytes)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `
			INSERT INTO automation_runs (id, automation_id, event_id, sequence, status, title, cause_text, agent_id, input_id, notify_when_done, started_at)
			VALUES
				('run-old', 'auto-1', '', 1, 2, 'old run_needle', 'cause old', 'ag-r1', 'in-1', 0, '2026-01-01T00:00:00.000Z'),
				('run-new', 'auto-1', '', 2, 2, 'new run_needle', 'cause new', 'ag-r2', 'in-2', 0, '2026-01-10T00:00:00.000Z')`)
		require.NoError(t, err)

		// SCAN-20 + SCAN-21: repeated token deduplicated in DocFreqs; runs filtered by since and populate TermFreqs + WorkspaceMatch.
		wRuns := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
			Common: &leapmuxv1.SearchCommonQuery{
				RawQuery:          "run_needle run_needle",
				SinceRfc3339:      "2026-01-05T00:00:00Z",
				ActiveWorkspaceId: "ws-active",
			},
			IncludeRuns: true,
		}, wRuns)
		hitsRuns, _, endRuns := collectSearchEvents(t, wRuns)
		require.NotNil(t, endRuns)
		require.Len(t, hitsRuns, 1, "automation runs must respect since_rfc3339")
		assert.Equal(t, "run-new", hitsRuns[0].GetAutomation().GetRunId())
		assert.NotEmpty(t, hitsRuns[0].GetStats().GetTermFreqs(), "automation run hit must populate Stats.TermFreqs")
		assert.True(t, hitsRuns[0].GetStats().GetWorkspaceMatch(), "automation run hit must populate Stats.WorkspaceMatch")
		assert.Len(t, endRuns.GetCorpusStats().GetDocFreqs(), 2, "duplicate query tokens (run_needle run_needle -> run, needle) must be deduplicated in DocFreqs")

		// SWEEP-7: DB error querying automation_runs must return stream error, not Complete:true.
		_, err = svc.DB.ExecContext(ctx, `DROP TABLE automation_runs`)
		require.NoError(t, err)
		wDrop := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, &leapmuxv1.SearchAutomationsRequest{
			Common:      &leapmuxv1.SearchCommonQuery{RawQuery: "Nightly"},
			IncludeRuns: true,
		}, wDrop)
		require.NotNil(t, collectSearchStreamError(wDrop), "automation_runs query error must emit stream error instead of Complete:true")
	})

	t.Run("WRAPPERS-9 canceled context reports Canceled not Internal", func(t *testing.T) {
		t.Parallel()
		_, d, _ := setupTestService(t)
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		w := newTestWriter()
		dispatchWithContext(d, canceledCtx, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"},
		}, w)
		streamErr := collectSearchStreamError(w)
		require.NotNil(t, streamErr)
		assert.EqualValues(t, codes.Canceled, streamErr.GetCode())
	})

	t.Run("REMOVALS-6 explicit missing search root returns NotFound", func(t *testing.T) {
		t.Parallel()
		_, d, _ := setupTestService(t)
		missingPath := filepath.Join(t.TempDir(), "does-not-exist")
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, &leapmuxv1.SearchCodeRequest{
			Common: &leapmuxv1.SearchCommonQuery{RawQuery: "needle"},
			Roots:  []string{missingPath},
		}, w)
		streamErr := collectSearchStreamError(w)
		require.NotNil(t, streamErr)
		assert.EqualValues(t, codes.NotFound, streamErr.GetCode())
	})
}
