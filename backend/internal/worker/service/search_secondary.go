package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

func (svc *Service) handleSearchReviews(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchReviewsRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		stream.SendError(codes.PermissionDenied, workerOwnerDenial)
		return
	}
	meta, metaErr := parseSearchRequestMeta(common, true, true)
	if metaErr != nil {
		stream.SendError(codes.InvalidArgument, metaErr.Error())
		return
	}
	plan := meta.plan
	parsed := plan.parsed

	var pathGlobFn func(string) bool
	if gp := strings.TrimSpace(r.GetPathGlob()); gp != "" {
		fn, gErr := codeindex.CompileGlobPattern(gp)
		if gErr != nil {
			stream.SendError(codes.InvalidArgument, fmt.Sprintf("invalid path_glob: %v", gErr))
			return
		}
		pathGlobFn = fn
	}
	repoRoots := make([]string, 0, len(r.GetRepoRoots()))
	for _, rr := range r.GetRepoRoots() {
		if strings.TrimSpace(rr) == "" {
			continue
		}
		resolved, resErr := validate.ResolveLiteralPath(rr, svc.HomeDir)
		if resErr != nil {
			stream.SendError(codes.PermissionDenied, "access denied")
			return
		}
		repoRoots = append(repoRoots, pathutil.Canonicalize(resolved))
	}

	stats := &leapmuxv1.SearchCorpusStats{}
	queryToks := uniqueQueryTokens(parsed.PositiveTerms)
	queryTokSet := uniqueQueryTokenSet(queryToks)
	needLocalDF := common.GetStatsOnly() || common.GetGlobalCorpusStats() == nil
	dfMap := make(map[string]uint32, len(queryToks))
	var hits []*leapmuxv1.SearchHit

	if svc.DB != nil {
		// Preload attachment filenames grouped by comment_id for this owner's draft comments.
		attNamesByComment := make(map[string][]string)
		attRows, attErr := svc.DB.QueryContext(stream.ctx, `
			SELECT a.comment_id, a.filename
			FROM review_draft_comment_attachments a
			JOIN review_draft_comments c ON c.id = a.comment_id
			WHERE c.user_id = ?
			ORDER BY a.comment_id, a.ordinal`, owner)
		if attErr != nil {
			stream.SendContextOrError(attErr, codes.Internal, "failed to search review comments")
			return
		}
		for attRows.Next() {
			var cid, fname string
			if attRows.Scan(&cid, &fname) == nil && fname != "" {
				attNamesByComment[cid] = append(attNamesByComment[cid], fname)
			}
		}
		if attErr := attRows.Err(); attErr != nil {
			_ = attRows.Close()
			stream.SendContextOrError(attErr, codes.Internal, "failed to read review comment attachments")
			return
		}
		_ = attRows.Close()

		rows, qErr := svc.DB.QueryContext(stream.ctx, `
			SELECT id, user_id, workspace_id, repo_root, branch_name, anchor_kind,
			       file_path, working_dir, diff_base, side,
			       old_start_line, old_end_line, new_start_line, new_end_line,
			       quote_exact, quote_prefix, quote_suffix,
			       artifact_id, artifact_revision_id, artifact_ordinal, artifact_title,
			       artifact_element_id, artifact_element_label,
			       chat_agent_id, chat_agent_title, chat_message_seq, chat_message_id,
			       terminal_id, terminal_title, terminal_line_count,
			       quoted_hunk, body, revision, created_at
			FROM review_draft_comments WHERE user_id = ? ORDER BY created_at DESC`, owner)
		if qErr != nil {
			stream.SendContextOrError(qErr, codes.Internal, "failed to search review comments")
			return
		}
		defer func() { _ = rows.Close() }()

		filterWS := strings.TrimSpace(r.GetWorkspaceId())

		for rows.Next() {
			var (
				row          db.ReviewDraftComment
				anchorKind   int32
				sideNull     sql.NullInt32
				createdAtStr string
			)
			if rows.Scan(
				&row.ID, &row.UserID, &row.WorkspaceID, &row.RepoRoot, &row.BranchName, &anchorKind,
				&row.FilePath, &row.WorkingDir, &row.DiffBase, &sideNull,
				&row.OldStartLine, &row.OldEndLine, &row.NewStartLine, &row.NewEndLine,
				&row.QuoteExact, &row.QuotePrefix, &row.QuoteSuffix,
				&row.ArtifactID, &row.ArtifactRevisionID, &row.ArtifactOrdinal, &row.ArtifactTitle,
				&row.ArtifactElementID, &row.ArtifactElementLabel,
				&row.ChatAgentID, &row.ChatAgentTitle, &row.ChatMessageSeq, &row.ChatMessageID,
				&row.TerminalID, &row.TerminalTitle, &row.TerminalLineCount,
				&row.QuotedHunk, &row.Body, &row.Revision, &createdAtStr,
			) != nil {
				continue
			}
			row.AnchorKind = leapmuxv1.ReviewCommentAnchorKind(anchorKind)
			if sideNull.Valid {
				s := leapmuxv1.ReviewCommentSide(sideNull.Int32)
				row.Side = &s
			}
			attNames := attNamesByComment[row.ID]
			searchParts := make([]string, 0, 8+len(attNames))
			for _, field := range []string{
				row.Body,
				row.QuotedHunk,
				row.QuoteExact,
				row.FilePath,
				row.ArtifactTitle,
				row.ArtifactElementLabel,
				row.ChatAgentTitle,
				row.TerminalTitle,
			} {
				if field != "" {
					searchParts = append(searchParts, field)
				}
			}
			searchParts = append(searchParts, attNames...)
			combined := strings.Join(searchParts, "\n")

			toks := analyze.Tokenize(combined)
			stats.DocCount++
			stats.TotalTokenLen += uint64(len(toks))
			if needLocalDF {
				accumulateDocFreqs(toks, queryTokSet, dfMap)
			}
			if common.GetStatsOnly() {
				continue
			}
			if filterWS != "" {
				wsMatch := row.WorkspaceID == filterWS
				cliBranchMatch := row.WorkspaceID == "" && len(repoRoots) > 0 && row.RepoRoot != "" && slices.Contains(repoRoots, pathutil.Canonicalize(row.RepoRoot))
				if !wsMatch && !cliBranchMatch {
					continue
				}
			} else if len(repoRoots) > 0 {
				if row.RepoRoot == "" || !slices.Contains(repoRoots, pathutil.Canonicalize(row.RepoRoot)) {
					continue
				}
			}
			if r.GetBranch() != "" && row.BranchName != r.GetBranch() {
				continue
			}
			if pathGlobFn != nil && (row.FilePath == "" || !pathGlobFn(row.FilePath)) {
				continue
			}
			tsMs := parseWorkerTimeMs(createdAtStr)
			if meta.sinceMs > 0 && tsMs < meta.sinceMs {
				continue
			}
			if meta.beforeMs > 0 && tsMs > meta.beforeMs {
				continue
			}
			if parsed.Expr != nil && !plan.matches(combined) {
				continue
			}

			anchor := reviewAnchorProto(row)
			hitTitle, hitSubtitle, primaryLine := formatReviewHitDisplay(row)
			snippetText := selectReviewSnippetSource(row, attNames, plan)
			segs, startByte, endByte := plan.buildSnippet(snippetText, meta.snippetChars)
			termFreqs := buildTermFreqsFromTokens(toks, queryToks)
			hits = append(hits, &leapmuxv1.SearchHit{
				Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
				HitId:              "review:" + row.ID,
				WorkerId:           svc.WorkerID,
				Title:              hitTitle,
				Subtitle:           hitSubtitle,
				Snippet:            segs,
				TimestampMs:        tsMs,
				TotalMatchesInItem: plan.countMatches(combined),
				Locator: &leapmuxv1.SearchSourceLocator{
					StartByte: startByte,
					EndByte:   endByte,
					Line:      primaryLine,
				},
				Stats: &leapmuxv1.SearchHitStats{
					MatchTier:      1,
					DocTokenLen:    uint32(len(toks)),
					TermFreqs:      termFreqs,
					FieldMask:      rank.FieldMaskBody | rank.FieldMaskPath,
					WorkspaceMatch: common.GetActiveWorkspaceId() != "" && row.WorkspaceID == common.GetActiveWorkspaceId(),
				},
				Target: &leapmuxv1.SearchHit_Review{
					Review: &leapmuxv1.ReviewHitTarget{
						RepoRoot:        row.RepoRoot,
						Branch:          row.BranchName,
						FilePath:        row.FilePath,
						CommentId:       row.ID,
						Anchor:          anchor,
						WorkspaceId:     row.WorkspaceID,
						AttachmentNames: attNames,
					},
				},
			})
		}
		if rErr := rows.Err(); rErr != nil {
			stream.SendContextOrError(rErr, codes.Internal, "failed to read review comments")
			return
		}
	}

	stats.DocFreqs = buildDocFreqs(parsed.PositiveTerms, dfMap)
	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true, CorpusStats: stats})
		return
	}

	sendRankedSearchPage(stream, common, hits, stats, svc.Clock.Now().UnixMilli(), meta.offset, meta.limit, nil)
}

func formatFileReviewDisplay(filePath, branch, fallbackSubtitle string, start, end int64) (title, subtitle string, line uint32) {
	if start > 0 {
		line = uint32(start)
		title = fmt.Sprintf("%s:%d-%d", filePath, start, max(start, end))
	} else {
		title = filePath
	}
	subtitle = branch
	if subtitle == "" {
		subtitle = fallbackSubtitle
	}
	return title, subtitle, line
}

func formatReviewHitDisplay(row db.ReviewDraftComment) (title, subtitle string, line uint32) {
	switch row.AnchorKind {
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF:
		start, end := row.NewStartLine, row.NewEndLine
		if start == 0 {
			start, end = row.OldStartLine, row.OldEndLine
		}
		return formatFileReviewDisplay(row.FilePath, row.BranchName, "Diff comment", start, end)
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_LINES:
		return formatFileReviewDisplay(row.FilePath, row.BranchName, "File comment", row.NewStartLine, row.NewEndLine)
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_QUOTE:
		return formatFileReviewDisplay(row.FilePath, row.BranchName, "Quote comment", row.NewStartLine, row.NewEndLine)
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_ARTIFACT:
		title = row.ArtifactTitle
		if row.ArtifactElementLabel != "" {
			title = fmt.Sprintf("%s · %s", title, row.ArtifactElementLabel)
		}
		if row.ArtifactOrdinal > 0 {
			subtitle = fmt.Sprintf("Artifact v%d", row.ArtifactOrdinal)
		} else {
			subtitle = "Artifact comment"
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_CHAT_MESSAGE:
		title = row.ChatAgentTitle
		if title == "" {
			title = row.ChatAgentID
		}
		if row.ChatMessageSeq > 0 {
			subtitle = fmt.Sprintf("Chat #%d", row.ChatMessageSeq)
		} else {
			subtitle = "Chat comment"
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_TERMINAL:
		title = row.TerminalTitle
		subtitle = "Terminal selection"
	default:
		title = row.FilePath
		if title == "" {
			title = row.ID
		}
		subtitle = row.BranchName
	}
	return title, subtitle, line
}

func selectReviewSnippetSource(row db.ReviewDraftComment, attNames []string, plan searchQueryPlan) string {
	if plan.parsed.Expr == nil || plan.matches(row.Body) {
		return row.Body
	}
	candidates := []string{
		row.QuoteExact,
		row.QuotedHunk,
		strings.Join(attNames, ", "),
		row.ArtifactElementLabel,
		row.ArtifactTitle,
		row.ChatAgentTitle,
		row.TerminalTitle,
		row.FilePath,
	}
	for _, cand := range candidates {
		if cand != "" && plan.matchesAnyPositive(cand) {
			return cand
		}
	}
	return row.Body
}

func (svc *Service) handleSearchAutomations(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchAutomationsRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		stream.SendError(codes.PermissionDenied, workerOwnerDenial)
		return
	}
	meta, metaErr := parseSearchRequestMeta(common, true, true)
	if metaErr != nil {
		stream.SendError(codes.InvalidArgument, metaErr.Error())
		return
	}
	plan := meta.plan
	parsed := plan.parsed

	stats := &leapmuxv1.SearchCorpusStats{}
	queryToks := uniqueQueryTokens(parsed.PositiveTerms)
	queryTokSet := uniqueQueryTokenSet(queryToks)
	needLocalDF := common.GetStatsOnly() || common.GetGlobalCorpusStats() == nil
	dfMap := make(map[string]uint32, len(queryToks))
	var hits []*leapmuxv1.SearchHit

	if svc.DB != nil {
		rows, qErr := svc.DB.QueryContext(stream.ctx, `
			SELECT id, workspace_id, spec, updated_at
			FROM automations WHERE owner_user_id = ?`, owner)
		if qErr != nil {
			stream.SendContextOrError(qErr, codes.Internal, "failed to search automations")
			return
		}

		type autoMeta struct {
			id, wsID, name string
		}
		var autos []autoMeta

		for rows.Next() {
			var id, wsID, updatedAtStr string
			var specBytes []byte
			if rows.Scan(&id, &wsID, &specBytes, &updatedAtStr) != nil {
				continue
			}
			var spec leapmuxv1.AutomationSpec
			if proto.Unmarshal(specBytes, &spec) != nil {
				continue
			}
			autos = append(autos, autoMeta{id: id, wsID: wsID, name: spec.GetName()})
			body := spec.GetInstruction()
			combined := spec.GetName() + "\n" + body
			toks := analyze.Tokenize(combined)
			stats.DocCount++
			stats.TotalTokenLen += uint64(len(toks))
			if needLocalDF {
				accumulateDocFreqs(toks, queryTokSet, dfMap)
			}
			if common.GetStatsOnly() {
				continue
			}
			if r.GetWorkspaceId() != "" && wsID != r.GetWorkspaceId() {
				continue
			}
			tsMs := parseWorkerTimeMs(updatedAtStr)
			if meta.sinceMs > 0 && tsMs < meta.sinceMs {
				continue
			}
			if meta.beforeMs > 0 && tsMs > meta.beforeMs {
				continue
			}
			if parsed.Expr != nil && !plan.matches(combined) {
				continue
			}
			snippetTarget := body
			if snippetTarget == "" {
				snippetTarget = spec.GetName()
			}
			segs, startByte, endByte := plan.buildSnippet(snippetTarget, meta.snippetChars)
			termFreqs := buildTermFreqsFromTokens(toks, queryToks)
			hits = append(hits, &leapmuxv1.SearchHit{
				Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION,
				HitId:              "automation:" + id,
				WorkerId:           svc.WorkerID,
				Title:              spec.GetName(),
				Subtitle:           "Automation",
				Snippet:            segs,
				TimestampMs:        tsMs,
				TotalMatchesInItem: plan.countMatches(combined),
				Locator:            &leapmuxv1.SearchSourceLocator{StartByte: startByte, EndByte: endByte},
				Stats: &leapmuxv1.SearchHitStats{
					MatchTier:      1,
					DocTokenLen:    uint32(len(toks)),
					TermFreqs:      termFreqs,
					FieldMask:      rank.FieldMaskTitle | rank.FieldMaskBody,
					WorkspaceMatch: common.GetActiveWorkspaceId() != "" && wsID == common.GetActiveWorkspaceId(),
				},
				Target: &leapmuxv1.SearchHit_Automation{
					Automation: &leapmuxv1.AutomationHitTarget{
						AutomationId: id,
						WorkspaceId:  wsID,
					},
				},
			})
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			stream.SendContextOrError(rowsErr, codes.Internal, "failed to read automations")
			return
		}

		if r.GetIncludeRuns() {
			for _, a := range autos {
				if r.GetWorkspaceId() != "" && a.wsID != r.GetWorkspaceId() {
					continue
				}
				runRows, runErr := svc.DB.QueryContext(stream.ctx, `
					SELECT id, title, cause_text, started_at
					FROM automation_runs WHERE automation_id = ? ORDER BY sequence DESC LIMIT 100`, a.id)
				if runErr != nil {
					stream.SendContextOrError(runErr, codes.Internal, "failed to search automation runs")
					return
				}
				for runRows.Next() {
					var runID, runTitle, causeText, startedAtStr string
					if runRows.Scan(&runID, &runTitle, &causeText, &startedAtStr) != nil {
						continue
					}
					combined := runTitle + "\n" + causeText
					toks := analyze.Tokenize(combined)
					stats.DocCount++
					stats.TotalTokenLen += uint64(len(toks))
					if needLocalDF {
						accumulateDocFreqs(toks, queryTokSet, dfMap)
					}
					if common.GetStatsOnly() {
						continue
					}
					tsMs := parseWorkerTimeMs(startedAtStr)
					if meta.sinceMs > 0 && tsMs < meta.sinceMs {
						continue
					}
					if meta.beforeMs > 0 && tsMs > meta.beforeMs {
						continue
					}
					if parsed.Expr != nil && !plan.matches(combined) {
						continue
					}
					segs, startByte, endByte := plan.buildSnippet(combined, meta.snippetChars)
					termFreqs := buildTermFreqsFromTokens(toks, queryToks)
					hits = append(hits, &leapmuxv1.SearchHit{
						Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION,
						HitId:              "automation_run:" + runID,
						WorkerId:           svc.WorkerID,
						Title:              runTitle,
						Subtitle:           a.name + " · Run",
						Snippet:            segs,
						TimestampMs:        tsMs,
						TotalMatchesInItem: plan.countMatches(combined),
						Locator:            &leapmuxv1.SearchSourceLocator{StartByte: startByte, EndByte: endByte},
						Stats: &leapmuxv1.SearchHitStats{
							MatchTier:      1,
							DocTokenLen:    uint32(len(toks)),
							TermFreqs:      termFreqs,
							FieldMask:      rank.FieldMaskBody,
							WorkspaceMatch: common.GetActiveWorkspaceId() != "" && a.wsID == common.GetActiveWorkspaceId(),
						},
						Target: &leapmuxv1.SearchHit_Automation{
							Automation: &leapmuxv1.AutomationHitTarget{
								AutomationId: a.id,
								RunId:        runID,
								WorkspaceId:  a.wsID,
								IsRun:        true,
							},
						},
					})
				}
				runRowsErr := runRows.Err()
				_ = runRows.Close()
				if runRowsErr != nil {
					stream.SendContextOrError(runRowsErr, codes.Internal, "failed to read automation runs")
					return
				}
			}
		}
	}

	stats.DocFreqs = buildDocFreqs(parsed.PositiveTerms, dfMap)
	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true, CorpusStats: stats})
		return
	}

	sendRankedSearchPage(stream, common, hits, stats, svc.Clock.Now().UnixMilli(), meta.offset, meta.limit, nil)
}

func (svc *Service) collectSearchIndexStatus(
	ctx context.Context,
	caller channel.Caller,
) (*leapmuxv1.SearchIndexStoreStatus, *leapmuxv1.SearchIndexStoreStatus, []*leapmuxv1.SearchIndexDomainStatus) {
	var (
		docStore  *leapmuxv1.SearchIndexStoreStatus
		codeStore *leapmuxv1.SearchIndexStoreStatus
		all       []*leapmuxv1.SearchIndexDomainStatus
	)
	if svc.Search != nil && svc.Search.Docs != nil {
		snap := svc.Search.Docs.Status(ctx)
		docStore = &leapmuxv1.SearchIndexStoreStatus{
			State:            snap.State,
			DiskBytes:        snap.DiskBytes,
			QuotaBytes:       snap.DocQuotaBytes,
			ProgressPercent:  snap.ProgressPercent,
			Paused:           snap.Paused,
			LastReconciledMs: snap.LastReconciledMs,
			LastError:        snap.LastError,
		}
		all = append(all,
			&leapmuxv1.SearchIndexDomainStatus{
				Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
				DocCount: snap.ChatDocCount,
			},
			&leapmuxv1.SearchIndexDomainStatus{
				Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
				DocCount: snap.ArtifactDocCount,
			},
		)
	}
	if svc.Search != nil && svc.Search.Code != nil {
		snap := svc.Search.Code.Status(ctx)
		codeStore = &leapmuxv1.SearchIndexStoreStatus{
			State:            snap.State,
			DiskBytes:        snap.DiskBytes,
			QuotaBytes:       snap.CodeQuotaBytes,
			ProgressPercent:  snap.ProgressPercent,
			Paused:           snap.Paused,
			IndexedRoots:     snap.IndexedRoots,
			LastReconciledMs: snap.LastReconciledMs,
			LastError:        snap.LastError,
		}
		all = append(all, &leapmuxv1.SearchIndexDomainStatus{
			Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
			DocCount: snap.DocCount,
		})
	}
	return filterIndexStatusByCallerScope(docStore, codeStore, all, caller)
}

func (svc *Service) handleGetSearchIndexStatus(ctx context.Context, caller channel.Caller, _ *leapmuxv1.GetSearchIndexStatusRequest, sender channel.ResponseWriter) {
	if svc.Search == nil {
		sendProtoResponse(sender, &leapmuxv1.GetSearchIndexStatusResponse{})
		return
	}
	_ = svc.ensureSearchOwnerReady(ctx, caller)
	svc.Search.ownerMu.RLock()
	defer svc.Search.ownerMu.RUnlock()
	if !svc.Search.ownerMatchesLocked(caller.UserID) {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}
	docStore, codeStore, domains := svc.collectSearchIndexStatus(ctx, caller)
	sendProtoResponse(sender, &leapmuxv1.GetSearchIndexStatusResponse{
		DocStore:  docStore,
		CodeStore: codeStore,
		Domains:   domains,
	})
}

func (svc *Service) handleManageSearchIndex(ctx context.Context, caller channel.Caller, r *leapmuxv1.ManageSearchIndexRequest, sender channel.ResponseWriter) {
	action := r.GetAction()
	if action == leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_UNSPECIFIED {
		sendInvalidArgument(sender, "action is required")
		return
	}
	if svc.Search == nil {
		sendProtoResponse(sender, &leapmuxv1.ManageSearchIndexResponse{})
		return
	}
	_ = svc.ensureSearchOwnerReady(ctx, caller)

	// REBUILD and CLEAR close and recreate SQLite handles, so acquire the
	// exclusive write lock to serialize against concurrent search readers.
	needsWriteLock := action == leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD ||
		action == leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR
	if needsWriteLock {
		svc.Search.ownerMu.Lock()
		defer svc.Search.ownerMu.Unlock()
	} else {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
	}
	if !svc.Search.ownerMatchesLocked(caller.UserID) {
		sendPermissionDenied(sender, workerOwnerDenial)
		return
	}

	dom := r.GetDomain()
	applyDoc := dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_UNSPECIFIED ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT
	applyCode := dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_UNSPECIFIED ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE

	type lifecycleStore interface {
		Rebuild(context.Context) error
		Pause(context.Context) error
		Resume(context.Context) error
		Clear(context.Context) error
	}
	applyLifecycle := func(fn func(lifecycleStore) error) error {
		if applyDoc && svc.Search.Docs != nil {
			if e := fn(svc.Search.Docs); e != nil {
				return e
			}
		}
		if applyCode && svc.Search.Code != nil {
			return fn(svc.Search.Code)
		}
		return nil
	}

	var err error
	switch action {
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD:
		err = applyLifecycle(func(st lifecycleStore) error { return st.Rebuild(ctx) })
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE:
		err = applyLifecycle(func(st lifecycleStore) error { return st.Pause(ctx) })
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME:
		err = applyLifecycle(func(st lifecycleStore) error { return st.Resume(ctx) })
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR:
		err = applyLifecycle(func(st lifecycleStore) error { return st.Clear(ctx) })
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT:
		if strings.TrimSpace(r.GetRootPath()) == "" {
			sendInvalidArgument(sender, "root_path is required for FORGET_ROOT")
			return
		}
		if svc.Search.Code != nil {
			err = svc.Search.Code.ForgetRoot(ctx, r.GetRootPath())
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS:
		if r.GetDocQuotaBytes() == 0 && r.GetCodeQuotaBytes() == 0 {
			sendInvalidArgument(sender, "at least one of doc_quota_bytes or code_quota_bytes must be positive")
			return
		}
		if r.GetDocQuotaBytes() > 0 && svc.Search.Docs != nil {
			err = svc.Search.Docs.SetQuotaBytes(ctx, r.GetDocQuotaBytes())
		}
		if err == nil && r.GetCodeQuotaBytes() > 0 && svc.Search.Code != nil {
			err = svc.Search.Code.SetQuotaBytes(ctx, r.GetCodeQuotaBytes())
		}
	default:
		sendInvalidArgument(sender, "unsupported search index action")
		return
	}

	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	docStore, codeStore, domains := svc.collectSearchIndexStatus(ctx, caller)
	sendProtoResponse(sender, &leapmuxv1.ManageSearchIndexResponse{
		DocStore:  docStore,
		CodeStore: codeStore,
		Domains:   domains,
	})
}
