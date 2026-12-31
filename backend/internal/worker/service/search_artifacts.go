package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/pathutil"
)

func (svc *Service) handleSearchArtifacts(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchArtifactsRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	// Preserve exact artifact authorization & archive isolation rules.
	launch := svc.artifactLaunch(caller)
	directAccount, authErr := svc.authorizeArtifactCallerIdentity(caller, launch)
	if authErr != nil {
		stream.SendDomainError(codes.PermissionDenied, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, errArtifactAccess.Error())
		return
	}
	if err := verifyArtifactCallerWorkspace(stream.ctx, svc.Queries, caller, launch); err != nil {
		if errors.Is(err, errArtifactAccess) {
			stream.SendDomainError(codes.PermissionDenied, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, errArtifactAccess.Error())
			return
		}
		stream.SendDomainError(codes.Internal, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, "failed to verify artifact caller workspace")
		return
	}
	if !directAccount && r.GetIncludeArchived() {
		stream.SendDomainError(codes.PermissionDenied, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, errArtifactAccess.Error())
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
	ownerStr := caller.UserID.String()

	useIndex := svc.ensureSearchOwnerReady(stream.ctx, caller)
	if useIndex {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
		if !svc.Search.owner.MatchesUser(caller.UserID) {
			stream.SendError(codes.PermissionDenied, workerOwnerDenial)
			return
		}
	}

	opts := docindex.SearchOptions{
		Domains: []leapmuxv1.SearchDocDomain{
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
			leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
		},
		Parsed:          parsed,
		ParentIDs:       r.GetArtifactIds(),
		IncludeArchived: r.GetIncludeArchived() && directAccount,
		IncludeHidden:   r.GetIncludeHidden(),
		IncludeClosed:   true,
		AllVersions:     r.GetAllVersions(),
		SinceMs:         sinceMs,
		BeforeMs:        beforeMs,
		Limit:           max(offset+limit*4, 256),
		StatsOnly:       common.GetStatsOnly(),
	}

	var (
		cands        []docindex.Candidate
		corpusStats  *leapmuxv1.SearchCorpusStats
		approximate  bool
		indexWarming bool
	)
	if useIndex && svc.Search.Docs != nil {
		res, searchErr := svc.Search.Docs.Search(stream.ctx, opts)
		if searchErr != nil {
			stream.SendError(codes.Internal, "artifact search failed")
			return
		}
		cands = res.Candidates
		corpusStats = res.CorpusStats
		approximate = res.Approximate
		indexWarming = res.IndexWarming
	} else {
		var fbErr error
		cands, corpusStats, fbErr = svc.fallbackArtifactCandidates(stream.ctx, ownerStr, opts)
		if fbErr != nil {
			stream.SendError(codes.Internal, "artifact search failed")
			return
		}
	}

	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{
			Complete:     true,
			CorpusStats:  corpusStats,
			Approximate:  approximate,
			IndexWarming: indexWarming,
		})
		return
	}

	hits := svc.verifyArtifactHits(stream.ctx, ownerStr, directAccount, cands, r, parsed, snippetChars, resolveCaseSensitive(common.GetCaseMode(), common.GetRawQuery()))
	rankStats := common.GetGlobalCorpusStats()
	if rankStats == nil {
		rankStats = corpusStats
	}
	nowMs := svc.Clock.Now().UnixMilli()
	rank.SortHits(hits, common.GetSort(), rankStats, nowMs, common.GetActiveWorkspaceId())

	total := uint64(len(hits))
	if offset > len(hits) {
		offset = len(hits)
	}
	pageEnd := min(offset+limit, len(hits))
	pageHits := hits[offset:pageEnd]
	hasMore := pageEnd < len(hits)
	nextCursor := ""
	if hasMore {
		nextCursor = rank.EncodeWorkerCursor(pageEnd)
	}

	if !stream.SendHits(pageHits) {
		return
	}
	stream.SendEnd(&leapmuxv1.SearchStreamEnd{
		Complete:       true,
		HasMore:        hasMore,
		NextCursor:     nextCursor,
		TotalEstimated: total,
		CorpusStats:    corpusStats,
		Approximate:    approximate,
		IndexWarming:   indexWarming,
	})
}

func (svc *Service) verifyArtifactHits(
	ctx context.Context,
	owner string,
	directAccount bool,
	cands []docindex.Candidate,
	r *leapmuxv1.SearchArtifactsRequest,
	parsed query.ParsedQuery,
	snippetChars int,
	caseSensitive bool,
) []*leapmuxv1.SearchHit {
	hits := make([]*leapmuxv1.SearchHit, 0, len(cands))
	normWorkingDirs := make([]string, 0, len(r.GetWorkingDirs()))
	for _, wd := range r.GetWorkingDirs() {
		if strings.TrimSpace(wd) != "" {
			normWorkingDirs = append(normWorkingDirs, pathutil.Canonicalize(wd))
		}
	}

	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		if c.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP {
			if len(r.GetKinds()) > 0 || len(r.GetArtifactIds()) > 0 || r.GetSourcePath() != "" {
				continue
			}
			if hit, ok := svc.verifyArtifactGroupCandidate(ctx, owner, directAccount, c, r, parsed, snippetChars, caseSensitive); ok {
				hits = append(hits, hit)
			}
			continue
		}
		if hit, ok := svc.verifyArtifactRevisionCandidate(ctx, owner, directAccount, c, r, normWorkingDirs, parsed, snippetChars, caseSensitive); ok {
			hits = append(hits, hit)
		}
	}
	return hits
}

func (svc *Service) verifyArtifactRevisionCandidate(
	ctx context.Context,
	owner string,
	directAccount bool,
	c docindex.Candidate,
	r *leapmuxv1.SearchArtifactsRequest,
	normWorkingDirs []string,
	parsed query.ParsedQuery,
	snippetChars int,
	caseSensitive bool,
) (*leapmuxv1.SearchHit, bool) {
	if svc.DB == nil {
		return nil, false
	}
	var (
		artifactID       string
		ordinal          uint32
		snapshotID       string
		title            string
		summary          string
		authorAgentID    string
		authorTerminalID string
		sourcePath       string
		workingDir       string
		createdAtStr     string
		familyOwner      string
		familyLatestID   string
		familyHiddenAt   sql.NullString
		familyRootGrpID  string
		familyGrpPath    string
		snapKind         int32
		snapFileName     string
		snapSource       []byte
		snapComp         int32
		snapSize         int
		snapPreview      []byte
		snapPreviewComp  int32
		snapPreviewSize  int
	)
	err := svc.DB.QueryRowContext(ctx, `
		SELECT r.artifact_id, r.ordinal, r.snapshot_id, r.title, r.summary,
		       r.author_agent_id, r.author_terminal_id, r.source_path, r.working_dir, r.created_at,
		       f.owner_user_id, f.latest_revision_id, f.hidden_from_library_at, f.root_group_id, f.group_relative_path,
		       s.kind, s.file_name, s.source, s.content_compression, s.uncompressed_size,
		       s.markdown_preview, s.markdown_preview_compression, s.markdown_preview_size
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		JOIN artifact_snapshots s ON s.id = r.snapshot_id
		WHERE r.id = ?`, c.SourceID).Scan(
		&artifactID, &ordinal, &snapshotID, &title, &summary,
		&authorAgentID, &authorTerminalID, &sourcePath, &workingDir, &createdAtStr,
		&familyOwner, &familyLatestID, &familyHiddenAt, &familyRootGrpID, &familyGrpPath,
		&snapKind, &snapFileName, &snapSource, &snapComp, &snapSize,
		&snapPreview, &snapPreviewComp, &snapPreviewSize)
	if err != nil || familyOwner != owner {
		return nil, false
	}

	kind := leapmuxv1.ArtifactKind(snapKind)
	if len(r.GetKinds()) > 0 && !slices.Contains(r.GetKinds(), kind) {
		return nil, false
	}
	if len(r.GetArtifactIds()) > 0 && !slices.Contains(r.GetArtifactIds(), artifactID) {
		return nil, false
	}
	if len(r.GetGroupIds()) > 0 && !slices.Contains(r.GetGroupIds(), familyRootGrpID) {
		return nil, false
	}
	if len(r.GetAgentIds()) > 0 && !slices.Contains(r.GetAgentIds(), authorAgentID) {
		return nil, false
	}
	if len(normWorkingDirs) > 0 {
		canonWD := pathutil.Canonicalize(workingDir)
		if !slices.Contains(normWorkingDirs, canonWD) {
			return nil, false
		}
	}
	if sp := strings.TrimSpace(r.GetSourcePath()); sp != "" {
		if !strings.Contains(strings.ToLower(sourcePath), strings.ToLower(sp)) &&
			!strings.Contains(strings.ToLower(snapFileName), strings.ToLower(sp)) {
			return nil, false
		}
	}
	if !r.GetAllVersions() && familyLatestID != c.SourceID {
		return nil, false
	}

	archived := svc.isArtifactAuthorArchived(ctx, authorAgentID, authorTerminalID)
	if archived && (!r.GetIncludeArchived() || !directAccount) {
		return nil, false
	}
	hidden := familyHiddenAt.Valid && familyHiddenAt.String != ""
	if !hidden && familyRootGrpID != "" {
		hidden = svc.isAnyAncestorArtifactGroupHidden(ctx, owner, familyRootGrpID, familyGrpPath)
	}
	if hidden && !r.GetIncludeHidden() {
		return nil, false
	}

	var extracted docindex.ExtractedArtifact
	if !r.GetMetadataOnly() {
		rawBytes, decErr := artifact.DecodeSnapshot(artifact.Snapshot{
			Source:           snapSource,
			Compression:      leapmuxv1.ContentCompression(snapComp),
			UncompressedSize: snapSize,
		})
		if decErr == nil {
			var previewBytes []byte
			if len(snapPreview) > 0 && snapPreviewSize > 0 {
				previewBytes, _ = msgcodec.DecompressExact(snapPreview, leapmuxv1.ContentCompression(snapPreviewComp), snapPreviewSize, contracts.MaxArtifactSourceBytes)
			}
			extracted = docindex.ExtractArtifactText(kind, rawBytes, previewBytes)
		}
	}

	metaText := strings.TrimSpace(strings.Join([]string{title, summary, snapFileName, sourcePath, familyGrpPath}, "\n"))
	bodyText := extracted.Body
	sourceText := ""
	if r.GetSearchSource() {
		sourceText = extracted.SourceText
	}

	matchedInSource := false
	snippetTarget := bodyText
	if snippetTarget == "" {
		snippetTarget = metaText
	}
	if parsed.Expr != nil {
		inMeta := docindex.MatchesExpression(metaText, parsed.Expr, caseSensitive)
		inBody := !r.GetMetadataOnly() && bodyText != "" && docindex.MatchesExpression(bodyText, parsed.Expr, caseSensitive)
		inSrc := !r.GetMetadataOnly() && r.GetSearchSource() && sourceText != "" && docindex.MatchesExpression(sourceText, parsed.Expr, caseSensitive)
		if !inMeta && !inBody && !inSrc {
			return nil, false
		}
		if inBody {
			snippetTarget = bodyText
		} else if inSrc {
			snippetTarget = sourceText
			matchedInSource = true
		} else {
			snippetTarget = metaText
		}
	}

	segs, startByte, endByte := docindex.BuildVerifiedSnippet(snippetTarget, parsed.PositiveTerms, snippetChars, caseSensitive)
	tfMap := docindex.CountTermFreqs(metaText+"\n"+bodyText+"\n"+sourceText, parsed.PositiveTerms)
	termFreqs := make([]*leapmuxv1.SearchTermCount, 0, len(tfMap))
	for term, cnt := range tfMap {
		termFreqs = append(termFreqs, &leapmuxv1.SearchTermCount{Term: term, Count: cnt})
	}
	fieldMask := rank.FieldMaskBody
	if parsed.Expr != nil && docindex.MatchesExpression(title, parsed.Expr, caseSensitive) {
		fieldMask |= rank.FieldMaskTitle
	}
	if parsed.Expr != nil && docindex.MatchesExpression(snapFileName+" "+sourcePath, parsed.Expr, caseSensitive) {
		fieldMask |= rank.FieldMaskPath
	}

	tsMs := c.UpdatedAtMs
	if tsMs == 0 {
		tsMs = parseWorkerTimeMs(createdAtStr)
	}
	sub := fmt.Sprintf("v%d", ordinal)
	if snapFileName != "" {
		sub = fmt.Sprintf("%s · v%d", snapFileName, ordinal)
	}
	return &leapmuxv1.SearchHit{
		Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
		HitId:              fmt.Sprintf("artifact:%s:%s", artifactID, c.SourceID),
		WorkerId:           svc.WorkerID,
		Title:              title,
		Subtitle:           sub,
		Snippet:            segs,
		TimestampMs:        tsMs,
		TotalMatchesInItem: countLiteralOccurrences(snippetTarget, parsed.PositiveTerms, caseSensitive),
		IsArchived:         archived,
		IsHidden:           hidden,
		Locator: &leapmuxv1.SearchSourceLocator{
			StartByte:     startByte,
			EndByte:       endByte,
			SourceVersion: snapshotID,
		},
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   c.MatchTier,
			DocTokenLen: c.TokenLen,
			TermFreqs:   termFreqs,
			FieldMask:   fieldMask,
		},
		Target: &leapmuxv1.SearchHit_Artifact{
			Artifact: &leapmuxv1.ArtifactHitTarget{
				ArtifactId:      artifactID,
				RevisionId:      c.SourceID,
				RevisionNumber:  ordinal,
				GroupId:         familyRootGrpID,
				Kind:            kind,
				MatchedInSource: matchedInSource,
				Utf8BinaryText:  extracted.UTF8BinaryText,
			},
		},
	}, true
}

func (svc *Service) verifyArtifactGroupCandidate(
	ctx context.Context,
	owner string,
	directAccount bool,
	c docindex.Candidate,
	r *leapmuxv1.SearchArtifactsRequest,
	parsed query.ParsedQuery,
	snippetChars int,
	caseSensitive bool,
) (*leapmuxv1.SearchHit, bool) {
	if svc.DB == nil || svc.Queries == nil {
		return nil, false
	}
	var (
		rootGroupID  string
		relPath      string
		title        string
		summary      string
		hiddenAt     sql.NullString
		updatedAtStr string
	)
	err := svc.DB.QueryRowContext(ctx, `
		SELECT root_group_id, relative_path, title, summary, hidden_from_library_at, updated_at
		FROM artifact_groups WHERE owner_user_id = ? AND id = ?`, owner, c.SourceID).Scan(
		&rootGroupID, &relPath, &title, &summary, &hiddenAt, &updatedAtStr)
	if err != nil {
		return nil, false
	}
	if len(r.GetGroupIds()) > 0 && !slices.Contains(r.GetGroupIds(), c.SourceID) && !slices.Contains(r.GetGroupIds(), rootGroupID) {
		return nil, false
	}
	active, err := svc.Queries.CountActiveArtifactGroupContributors(ctx, dbCountGroupParams(owner, c.SourceID))
	if err != nil {
		return nil, false
	}
	archived := active == 0
	if archived && (!r.GetIncludeArchived() || !directAccount) {
		return nil, false
	}
	hidden := (hiddenAt.Valid && hiddenAt.String != "") || svc.isAnyAncestorArtifactGroupHidden(ctx, owner, rootGroupID, relPath)
	if hidden && !r.GetIncludeHidden() {
		return nil, false
	}
	combined := strings.TrimSpace(strings.Join([]string{title, summary, relPath}, "\n"))
	if parsed.Expr != nil && !docindex.MatchesExpression(combined, parsed.Expr, caseSensitive) {
		return nil, false
	}
	segs, startByte, endByte := docindex.BuildVerifiedSnippet(combined, parsed.PositiveTerms, snippetChars, caseSensitive)
	tsMs := c.UpdatedAtMs
	if tsMs == 0 {
		tsMs = parseWorkerTimeMs(updatedAtStr)
	}
	return &leapmuxv1.SearchHit{
		Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
		HitId:              "artifact_group:" + c.SourceID,
		WorkerId:           svc.WorkerID,
		Title:              title,
		Subtitle:           "Artifact Group",
		Snippet:            segs,
		TimestampMs:        tsMs,
		TotalMatchesInItem: 1,
		IsArchived:         archived,
		IsHidden:           hidden,
		Locator: &leapmuxv1.SearchSourceLocator{
			StartByte: startByte,
			EndByte:   endByte,
		},
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   c.MatchTier,
			DocTokenLen: c.TokenLen,
			FieldMask:   rank.FieldMaskTitle,
		},
		Target: &leapmuxv1.SearchHit_Artifact{
			Artifact: &leapmuxv1.ArtifactHitTarget{
				GroupId: c.SourceID,
				IsGroup: true,
			},
		},
	}, true
}

func (svc *Service) isArtifactAuthorArchived(ctx context.Context, agentID, terminalID string) bool {
	if svc.DB == nil {
		return false
	}
	if agentID != "" {
		var arch int
		if err := svc.DB.QueryRowContext(ctx, `SELECT workspace_archived FROM agents WHERE id = ?`, agentID).Scan(&arch); err == nil {
			return arch != 0
		}
		return false
	}
	if terminalID != "" {
		var arch int
		if err := svc.DB.QueryRowContext(ctx, `SELECT workspace_archived FROM terminals WHERE id = ?`, terminalID).Scan(&arch); err == nil {
			return arch != 0
		}
		return false
	}
	return false
}

func (svc *Service) isAnyAncestorArtifactGroupHidden(ctx context.Context, owner, rootGroupID, relPath string) bool {
	if svc.DB == nil {
		return false
	}
	var cnt int
	err := svc.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM artifact_groups
		WHERE owner_user_id = ? AND root_group_id = ? AND hidden_from_library_at IS NOT NULL
		  AND (relative_path = '' OR relative_path = ? OR substr(?, 1, length(relative_path) + 1) = relative_path || '/')`,
		owner, rootGroupID, relPath, relPath).Scan(&cnt)
	return err == nil && cnt > 0
}

func (svc *Service) fallbackArtifactCandidates(ctx context.Context, owner string, opts docindex.SearchOptions) ([]docindex.Candidate, *leapmuxv1.SearchCorpusStats, error) {
	stats := &leapmuxv1.SearchCorpusStats{}
	if svc.DB == nil {
		return nil, stats, nil
	}
	var out []docindex.Candidate
	revRows, err := svc.DB.QueryContext(ctx, `
		SELECT r.id, r.artifact_id, r.created_at FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		WHERE f.owner_user_id = ? ORDER BY r.created_at DESC LIMIT ?`, owner, max(opts.Limit, 500))
	if err == nil {
		for revRows.Next() {
			var rid, fid, createdAt string
			if revRows.Scan(&rid, &fid, &createdAt) == nil {
				stats.DocCount++
				out = append(out, docindex.Candidate{
					Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
					SourceID:    rid,
					ParentID:    fid,
					UpdatedAtMs: parseWorkerTimeMs(createdAt),
					MatchTier:   1,
				})
			}
		}
		_ = revRows.Err()
		_ = revRows.Close()
	}
	grpRows, err := svc.DB.QueryContext(ctx, `
		SELECT id, root_group_id, updated_at FROM artifact_groups
		WHERE owner_user_id = ? ORDER BY updated_at DESC LIMIT ?`, owner, max(opts.Limit, 200))
	if err == nil {
		for grpRows.Next() {
			var gid, rgid, updatedAt string
			if grpRows.Scan(&gid, &rgid, &updatedAt) == nil {
				stats.DocCount++
				out = append(out, docindex.Candidate{
					Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
					SourceID:    gid,
					ParentID:    rgid,
					UpdatedAtMs: parseWorkerTimeMs(updatedAt),
					MatchTier:   1,
				})
			}
		}
		_ = grpRows.Err()
		_ = grpRows.Close()
	}
	_ = analyze.AnalyzerVersion
	return out, stats, nil
}

func parseWorkerTimeMs(raw string) int64 {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.000Z",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}
