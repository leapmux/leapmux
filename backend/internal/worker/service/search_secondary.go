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
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/pathutil"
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
	parsed := query.Parse(common.GetRawQuery())
	if parsed.Error != "" {
		stream.SendError(codes.InvalidArgument, parsed.Error)
		return
	}
	offset, err := resolveSearchOffset(common, rank.DecodeWorkerCursor)
	if err != nil {
		stream.SendError(codes.InvalidArgument, err.Error())
		return
	}
	sinceMs, err := parseRFC3339Ms(common.GetSinceRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid since_rfc3339: "+err.Error())
		return
	}
	beforeMs, err := parseRFC3339Ms(common.GetBeforeRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid before_rfc3339: "+err.Error())
		return
	}
	limit := clampSearchLimit(common.GetLimit())
	snippetChars := clampSnippetChars(common.GetMaxSnippetChars())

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
		if strings.TrimSpace(rr) != "" {
			repoRoots = append(repoRoots, pathutil.Canonicalize(rr))
		}
	}

	stats := &leapmuxv1.SearchCorpusStats{}
	dfMap := make(map[string]uint32)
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
			stream.SendError(codes.Internal, "failed to search review comments")
			return
		}
		for attRows.Next() {
			var cid, fname string
			if attRows.Scan(&cid, &fname) == nil && fname != "" {
				attNamesByComment[cid] = append(attNamesByComment[cid], fname)
			}
		}
		if attRows.Err() != nil {
			_ = attRows.Close()
			stream.SendError(codes.Internal, "failed to read review comment attachments")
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
			       quoted_hunk, body, revision, created_at
			FROM review_draft_comments WHERE user_id = ? ORDER BY created_at DESC`, owner)
		if qErr != nil {
			stream.SendError(codes.Internal, "failed to search review comments")
			return
		}
		defer func() { _ = rows.Close() }()

		caseSensitive := resolveCaseSensitive(common.GetCaseMode(), common.GetRawQuery())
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
			seen := make(map[string]struct{}, len(toks))
			for _, tok := range toks {
				if _, dup := seen[tok]; !dup {
					seen[tok] = struct{}{}
					dfMap[tok]++
				}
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
			if sinceMs > 0 && tsMs < sinceMs {
				continue
			}
			if beforeMs > 0 && tsMs > beforeMs {
				continue
			}
			if parsed.Expr != nil && !docindex.MatchesExpression(combined, parsed.Expr, caseSensitive) {
				continue
			}

			anchor := reviewAnchorProto(row)
			hitTitle, hitSubtitle, primaryLine := formatReviewHitDisplay(row)
			snippetText := selectReviewSnippetSource(row, attNames, parsed, caseSensitive)
			segs, startByte, endByte := docindex.BuildVerifiedSnippet(snippetText, parsed.PositiveTerms, snippetChars, caseSensitive)
			tfMap := docindex.CountTermFreqs(combined, parsed.PositiveTerms)
			termFreqs := make([]*leapmuxv1.SearchTermCount, 0, len(tfMap))
			for term, cnt := range tfMap {
				termFreqs = append(termFreqs, &leapmuxv1.SearchTermCount{Term: term, Count: cnt})
			}
			hits = append(hits, &leapmuxv1.SearchHit{
				Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
				HitId:              "review:" + row.ID,
				WorkerId:           svc.WorkerID,
				Title:              hitTitle,
				Subtitle:           hitSubtitle,
				Snippet:            segs,
				TimestampMs:        tsMs,
				TotalMatchesInItem: countLiteralOccurrences(combined, parsed.PositiveTerms, caseSensitive),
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
		if rows.Err() != nil {
			stream.SendError(codes.Internal, "failed to read review comments")
			return
		}
	}

	for _, term := range parsed.PositiveTerms {
		for _, tok := range analyze.TokenizeQuery(term) {
			stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{Term: tok, Count: dfMap[tok]})
		}
	}
	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true, CorpusStats: stats})
		return
	}

	rankStats := common.GetGlobalCorpusStats()
	if rankStats == nil {
		rankStats = stats
	}
	rank.SortHits(hits, common.GetSort(), rankStats, svc.Clock.Now().UnixMilli(), common.GetActiveWorkspaceId())
	total := uint64(len(hits))
	if offset > len(hits) {
		offset = len(hits)
	}
	pageEnd := min(offset+limit, len(hits))
	hasMore := pageEnd < len(hits)
	nextCursor := ""
	if hasMore {
		nextCursor = rank.EncodeWorkerCursor(pageEnd)
	}
	if !stream.SendHits(hits[offset:pageEnd]) {
		return
	}
	stream.SendEnd(&leapmuxv1.SearchStreamEnd{
		Complete:       true,
		HasMore:        hasMore,
		NextCursor:     nextCursor,
		TotalEstimated: total,
		CorpusStats:    stats,
	})
}

func formatReviewHitDisplay(row db.ReviewDraftComment) (title, subtitle string, line uint32) {
	switch row.AnchorKind {
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF:
		start, end := row.NewStartLine, row.NewEndLine
		if start == 0 {
			start, end = row.OldStartLine, row.OldEndLine
		}
		if start > 0 {
			line = uint32(start)
			title = fmt.Sprintf("%s:%d-%d", row.FilePath, start, max(start, end))
		} else {
			title = row.FilePath
		}
		subtitle = row.BranchName
		if subtitle == "" {
			subtitle = "Diff comment"
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_LINES:
		if row.NewStartLine > 0 {
			line = uint32(row.NewStartLine)
			title = fmt.Sprintf("%s:%d-%d", row.FilePath, row.NewStartLine, max(row.NewStartLine, row.NewEndLine))
		} else {
			title = row.FilePath
		}
		subtitle = row.BranchName
		if subtitle == "" {
			subtitle = "File comment"
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_QUOTE:
		if row.NewStartLine > 0 {
			line = uint32(row.NewStartLine)
			title = fmt.Sprintf("%s:%d-%d", row.FilePath, row.NewStartLine, max(row.NewStartLine, row.NewEndLine))
		} else {
			title = row.FilePath
		}
		subtitle = row.BranchName
		if subtitle == "" {
			subtitle = "Quote comment"
		}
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
	default:
		title = row.FilePath
		if title == "" {
			title = row.ID
		}
		subtitle = row.BranchName
	}
	return title, subtitle, line
}

func selectReviewSnippetSource(row db.ReviewDraftComment, attNames []string, parsed query.ParsedQuery, caseSensitive bool) string {
	if parsed.Expr == nil || docindex.MatchesExpression(row.Body, parsed.Expr, caseSensitive) {
		return row.Body
	}
	candidates := []string{
		row.QuoteExact,
		row.QuotedHunk,
		strings.Join(attNames, ", "),
		row.ArtifactElementLabel,
		row.ArtifactTitle,
		row.ChatAgentTitle,
		row.FilePath,
	}
	for _, cand := range candidates {
		if cand != "" && docindex.MatchesExpression(cand, parsed.Expr, caseSensitive) {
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
	parsed := query.Parse(common.GetRawQuery())
	if parsed.Error != "" {
		stream.SendError(codes.InvalidArgument, parsed.Error)
		return
	}
	offset, err := resolveSearchOffset(common, rank.DecodeWorkerCursor)
	if err != nil {
		stream.SendError(codes.InvalidArgument, err.Error())
		return
	}
	sinceMs, err := parseRFC3339Ms(common.GetSinceRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid since_rfc3339: "+err.Error())
		return
	}
	beforeMs, err := parseRFC3339Ms(common.GetBeforeRfc3339())
	if err != nil {
		stream.SendError(codes.InvalidArgument, "invalid before_rfc3339: "+err.Error())
		return
	}
	limit := clampSearchLimit(common.GetLimit())
	snippetChars := clampSnippetChars(common.GetMaxSnippetChars())

	stats := &leapmuxv1.SearchCorpusStats{}
	dfMap := make(map[string]uint32)
	var hits []*leapmuxv1.SearchHit

	if svc.DB != nil {
		rows, qErr := svc.DB.QueryContext(stream.ctx, `
			SELECT id, workspace_id, spec, updated_at
			FROM automations WHERE owner_user_id = ?`, owner)
		if qErr != nil {
			stream.SendError(codes.Internal, "failed to search automations")
			return
		}
		defer func() { _ = rows.Close() }()

		caseSensitive := resolveCaseSensitive(common.GetCaseMode(), common.GetRawQuery())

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
			seen := make(map[string]struct{}, len(toks))
			for _, tok := range toks {
				if _, dup := seen[tok]; !dup {
					seen[tok] = struct{}{}
					dfMap[tok]++
				}
			}
			if common.GetStatsOnly() {
				continue
			}
			if r.GetWorkspaceId() != "" && wsID != r.GetWorkspaceId() {
				continue
			}
			tsMs := parseWorkerTimeMs(updatedAtStr)
			if sinceMs > 0 && tsMs < sinceMs {
				continue
			}
			if beforeMs > 0 && tsMs > beforeMs {
				continue
			}
			if parsed.Expr != nil && !docindex.MatchesExpression(combined, parsed.Expr, caseSensitive) {
				continue
			}
			snippetTarget := body
			if snippetTarget == "" {
				snippetTarget = spec.GetName()
			}
			segs, startByte, endByte := docindex.BuildVerifiedSnippet(snippetTarget, parsed.PositiveTerms, snippetChars, caseSensitive)
			tfMap := docindex.CountTermFreqs(combined, parsed.PositiveTerms)
			termFreqs := make([]*leapmuxv1.SearchTermCount, 0, len(tfMap))
			for term, cnt := range tfMap {
				termFreqs = append(termFreqs, &leapmuxv1.SearchTermCount{Term: term, Count: cnt})
			}
			hits = append(hits, &leapmuxv1.SearchHit{
				Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION,
				HitId:              "automation:" + id,
				WorkerId:           svc.WorkerID,
				Title:              spec.GetName(),
				Subtitle:           "Automation",
				Snippet:            segs,
				TimestampMs:        tsMs,
				TotalMatchesInItem: countLiteralOccurrences(combined, parsed.PositiveTerms, caseSensitive),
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
		if rows.Err() != nil {
			stream.SendError(codes.Internal, "failed to read automations")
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
					continue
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
					if common.GetStatsOnly() {
						continue
					}
					if parsed.Expr != nil && !docindex.MatchesExpression(combined, parsed.Expr, caseSensitive) {
						continue
					}
					segs, startByte, endByte := docindex.BuildVerifiedSnippet(combined, parsed.PositiveTerms, snippetChars, caseSensitive)
					hits = append(hits, &leapmuxv1.SearchHit{
						Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_AUTOMATION,
						HitId:              "automation_run:" + runID,
						WorkerId:           svc.WorkerID,
						Title:              runTitle,
						Subtitle:           a.name + " · Run",
						Snippet:            segs,
						TimestampMs:        parseWorkerTimeMs(startedAtStr),
						TotalMatchesInItem: countLiteralOccurrences(combined, parsed.PositiveTerms, caseSensitive),
						Locator:            &leapmuxv1.SearchSourceLocator{StartByte: startByte, EndByte: endByte},
						Stats: &leapmuxv1.SearchHitStats{
							MatchTier:   1,
							DocTokenLen: uint32(len(toks)),
							FieldMask:   rank.FieldMaskBody,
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
				_ = runRows.Err()
				_ = runRows.Close()
			}
		}
	}

	for _, term := range parsed.PositiveTerms {
		for _, tok := range analyze.TokenizeQuery(term) {
			stats.DocFreqs = append(stats.DocFreqs, &leapmuxv1.SearchTermCount{Term: tok, Count: dfMap[tok]})
		}
	}
	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true, CorpusStats: stats})
		return
	}

	rankStats := common.GetGlobalCorpusStats()
	if rankStats == nil {
		rankStats = stats
	}
	rank.SortHits(hits, common.GetSort(), rankStats, svc.Clock.Now().UnixMilli(), common.GetActiveWorkspaceId())
	total := uint64(len(hits))
	if offset > len(hits) {
		offset = len(hits)
	}
	pageEnd := min(offset+limit, len(hits))
	hasMore := pageEnd < len(hits)
	nextCursor := ""
	if hasMore {
		nextCursor = rank.EncodeWorkerCursor(pageEnd)
	}
	if !stream.SendHits(hits[offset:pageEnd]) {
		return
	}
	stream.SendEnd(&leapmuxv1.SearchStreamEnd{
		Complete:       true,
		HasMore:        hasMore,
		NextCursor:     nextCursor,
		TotalEstimated: total,
		CorpusStats:    stats,
	})
}

func (svc *Service) collectSearchIndexStatus(ctx context.Context, caller channel.Caller) []*leapmuxv1.SearchIndexDomainStatus {
	var all []*leapmuxv1.SearchIndexDomainStatus
	if svc.Search != nil && svc.Search.Docs != nil {
		snap := svc.Search.Docs.Status(ctx)
		all = append(all,
			&leapmuxv1.SearchIndexDomainStatus{
				Domain:           leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
				State:            snap.State,
				DocCount:         snap.ChatDocCount,
				DiskBytes:        snap.DiskBytes,
				ProgressPercent:  snap.ProgressPercent,
				Paused:           snap.Paused,
				DocQuotaBytes:    snap.DocQuotaBytes,
				LastReconciledMs: snap.LastReconciledMs,
				LastError:        snap.LastError,
			},
			&leapmuxv1.SearchIndexDomainStatus{
				Domain:           leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
				State:            snap.State,
				DocCount:         snap.ArtifactDocCount,
				DiskBytes:        snap.DiskBytes,
				ProgressPercent:  snap.ProgressPercent,
				Paused:           snap.Paused,
				DocQuotaBytes:    snap.DocQuotaBytes,
				LastReconciledMs: snap.LastReconciledMs,
				LastError:        snap.LastError,
			},
		)
	}
	if svc.Search != nil && svc.Search.Code != nil {
		snap := svc.Search.Code.Status(ctx)
		all = append(all, &leapmuxv1.SearchIndexDomainStatus{
			Domain:           leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
			State:            snap.State,
			DocCount:         snap.DocCount,
			DiskBytes:        snap.DiskBytes,
			ProgressPercent:  snap.ProgressPercent,
			Paused:           snap.Paused,
			IndexedRoots:     snap.IndexedRoots,
			CodeQuotaBytes:   snap.CodeQuotaBytes,
			LastReconciledMs: snap.LastReconciledMs,
			LastError:        snap.LastError,
		})
	}
	return filterIndexStatusByCallerScope(all, caller)
}

func (svc *Service) handleGetSearchIndexStatus(ctx context.Context, caller channel.Caller, _ *leapmuxv1.GetSearchIndexStatusRequest, sender channel.ResponseWriter) {
	_ = svc.ensureSearchOwnerReady(ctx, caller)
	sendProtoResponse(sender, &leapmuxv1.GetSearchIndexStatusResponse{
		Domains: svc.collectSearchIndexStatus(ctx, caller),
	})
}

func (svc *Service) handleManageSearchIndex(ctx context.Context, caller channel.Caller, r *leapmuxv1.ManageSearchIndexRequest, sender channel.ResponseWriter) {
	if r.GetAction() == leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_UNSPECIFIED {
		sendInvalidArgument(sender, "action is required")
		return
	}
	if svc.Search == nil {
		sendProtoResponse(sender, &leapmuxv1.ManageSearchIndexResponse{})
		return
	}
	_ = svc.ensureSearchOwnerReady(ctx, caller)

	dom := r.GetDomain()
	applyDoc := dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_UNSPECIFIED ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT
	applyCode := dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_UNSPECIFIED ||
		dom == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE

	var err error
	switch r.GetAction() {
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD:
		if applyDoc && svc.Search.Docs != nil {
			err = svc.Search.Docs.Rebuild(ctx)
		}
		if err == nil && applyCode && svc.Search.Code != nil {
			err = svc.Search.Code.Rebuild(ctx)
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE:
		if applyDoc && svc.Search.Docs != nil {
			err = svc.Search.Docs.Pause(ctx)
		}
		if err == nil && applyCode && svc.Search.Code != nil {
			err = svc.Search.Code.Pause(ctx)
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME:
		if applyDoc && svc.Search.Docs != nil {
			err = svc.Search.Docs.Resume(ctx)
		}
		if err == nil && applyCode && svc.Search.Code != nil {
			err = svc.Search.Code.Resume(ctx)
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR:
		if applyDoc && svc.Search.Docs != nil {
			err = svc.Search.Docs.Clear(ctx)
		}
		if err == nil && applyCode && svc.Search.Code != nil {
			err = svc.Search.Code.Clear(ctx)
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT:
		if strings.TrimSpace(r.GetRootPath()) == "" {
			sendInvalidArgument(sender, "root_path is required for FORGET_ROOT")
			return
		}
		if svc.Search.Code != nil {
			err = svc.Search.Code.ForgetRoot(ctx, r.GetRootPath())
		}
	case leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS:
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
	sendProtoResponse(sender, &leapmuxv1.ManageSearchIndexResponse{
		Domains: svc.collectSearchIndexStatus(ctx, caller),
	})
}
