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
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/pathutil"
)

type artifactVerifyCache struct {
	authorArchived map[string]bool
	ancestorHidden map[string]bool
	groupMatches   map[string]bool
}

func newArtifactVerifyCache() *artifactVerifyCache {
	return &artifactVerifyCache{
		authorArchived: make(map[string]bool),
		ancestorHidden: make(map[string]bool),
		groupMatches:   make(map[string]bool),
	}
}

type loadedArtifactRevision struct {
	revisionID        string
	artifactID        string
	ordinal           uint32
	snapshotID        string
	title             string
	summary           string
	authorAgentID     string
	authorTerminalID  string
	sourcePath        string
	workingDir        string
	createdAtStr      string
	familyOwner       string
	familyLatestID    string
	familyHiddenAt    sql.NullString
	familyParentGrpID sql.NullString
	familyRootGrpID   string
	familyGrpPath     string
	snapKind          leapmuxv1.ArtifactKind
	snapFileName      string
	snapSource        []byte
	snapComp          leapmuxv1.ContentCompression
	snapSize          int
	snapPreview       []byte
	snapPreviewComp   leapmuxv1.ContentCompression
	snapPreviewSize   int
	// fromCapture marks browser and desktop snapshots that can contain untrusted text.
	fromCapture bool
}

type loadedArtifactGroup struct {
	groupID       string
	parentGroupID sql.NullString
	rootGroupID   string
	relPath       string
	title         string
	summary       string
	hiddenAt      sql.NullString
	updatedAtStr  string
}

func dbCountGroupParams(owner, groupID string) db.CountActiveArtifactGroupContributorsParams {
	return db.CountActiveArtifactGroupContributorsParams{
		OwnerUserID: owner,
		GroupID:     groupID,
	}
}

func (svc *Service) loadArtifactRevisionRow(ctx context.Context, owner, revisionID string) (*loadedArtifactRevision, bool) {
	if svc.DB == nil || revisionID == "" {
		return nil, false
	}
	row := &loadedArtifactRevision{revisionID: revisionID}
	var snapKind, snapComp, snapPreviewComp int32
	err := svc.DB.QueryRowContext(ctx, `
		SELECT r.artifact_id, r.ordinal, r.snapshot_id, r.title, r.summary,
		       r.author_agent_id, r.author_terminal_id, r.source_path, r.working_dir, r.created_at,
		       f.owner_user_id, f.latest_revision_id, f.hidden_from_library_at, f.parent_group_id, f.root_group_id, f.group_relative_path,
		       s.kind, s.file_name, s.source, s.content_compression, s.uncompressed_size,
		       s.markdown_preview, s.markdown_preview_compression, s.markdown_preview_size,
		       EXISTS (SELECT 1 FROM artifact_snapshot_provenance p WHERE p.snapshot_id = s.id)
               OR EXISTS (SELECT 1 FROM artifact_snapshot_computer_provenance c WHERE c.snapshot_id = s.id)
		FROM artifact_revisions r
		JOIN artifact_families f ON f.id = r.artifact_id
		JOIN artifact_snapshots s ON s.id = r.snapshot_id
		WHERE r.id = ?`, revisionID).Scan(
		&row.artifactID, &row.ordinal, &row.snapshotID, &row.title, &row.summary,
		&row.authorAgentID, &row.authorTerminalID, &row.sourcePath, &row.workingDir, &row.createdAtStr,
		&row.familyOwner, &row.familyLatestID, &row.familyHiddenAt, &row.familyParentGrpID, &row.familyRootGrpID, &row.familyGrpPath,
		&snapKind, &row.snapFileName, &row.snapSource, &snapComp, &row.snapSize,
		&row.snapPreview, &snapPreviewComp, &row.snapPreviewSize, &row.fromCapture)
	if err != nil || row.familyOwner != owner {
		return nil, false
	}
	row.snapKind = leapmuxv1.ArtifactKind(snapKind)
	row.snapComp = leapmuxv1.ContentCompression(snapComp)
	row.snapPreviewComp = leapmuxv1.ContentCompression(snapPreviewComp)
	return row, true
}

func (svc *Service) loadArtifactGroupRow(ctx context.Context, owner, groupID string) (*loadedArtifactGroup, bool) {
	if svc.DB == nil || groupID == "" {
		return nil, false
	}
	row := &loadedArtifactGroup{groupID: groupID}
	err := svc.DB.QueryRowContext(ctx, `
		SELECT parent_group_id, root_group_id, relative_path, title, summary, hidden_from_library_at, updated_at
		FROM artifact_groups WHERE owner_user_id = ? AND id = ?`, owner, groupID).Scan(
		&row.parentGroupID, &row.rootGroupID, &row.relPath, &row.title, &row.summary, &row.hiddenAt, &row.updatedAtStr)
	if err != nil {
		return nil, false
	}
	return row, true
}

func decodeAndExtractArtifact(row *loadedArtifactRevision) docindex.ExtractedArtifact {
	rawBytes, decErr := artifact.DecodeSnapshot(artifact.Snapshot{
		Source:           row.snapSource,
		Compression:      row.snapComp,
		UncompressedSize: row.snapSize,
	})
	if decErr != nil {
		return docindex.ExtractedArtifact{}
	}
	var previewBytes []byte
	if len(row.snapPreview) > 0 && row.snapPreviewSize > 0 {
		previewBytes, _ = msgcodec.DecompressExact(row.snapPreview, row.snapPreviewComp, row.snapPreviewSize, contracts.MaxArtifactSourceBytes)
	}
	return docindex.ExtractArtifactText(row.snapKind, rawBytes, previewBytes)
}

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
		if stream.ctx.Err() != nil {
			stream.SendContextOrError(err, codes.Internal, "failed to verify artifact caller workspace")
			return
		}
		stream.SendDomainError(codes.Internal, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, "failed to verify artifact caller workspace")
		return
	}
	if !directAccount && r.GetIncludeArchived() {
		stream.SendDomainError(codes.PermissionDenied, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, errArtifactAccess.Error())
		return
	}

	meta, metaErr := parseSearchRequestMeta(common, true, true)
	if metaErr != nil {
		stream.SendError(codes.InvalidArgument, metaErr.Error())
		return
	}
	plan := meta.plan
	ownerStr := caller.UserID.String()

	useIndex := svc.ensureSearchOwnerReady(stream.ctx, caller)
	if useIndex {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
		if !svc.Search.ownerMatchesLocked(caller.UserID) {
			stream.SendError(codes.PermissionDenied, workerOwnerDenial)
			return
		}
	}

	var vocabLookup func(terms []string) map[string]struct{}
	if useIndex && svc.Search.Docs != nil {
		vocabLookup = svc.Search.Docs.VocabLookup(stream.ctx)
	}
	plan = plan.withDocIndexMatcher(vocabLookup)

	domains := []leapmuxv1.SearchDocDomain{
		leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
		leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
	}
	if len(r.GetKinds()) > 0 || len(r.GetArtifactIds()) > 0 || strings.TrimSpace(r.GetSourcePath()) != "" {
		domains = []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT}
	}
	normWorkingDirs := make([]string, 0, len(r.GetWorkingDirs()))
	for _, wd := range r.GetWorkingDirs() {
		if strings.TrimSpace(wd) != "" {
			normWorkingDirs = append(normWorkingDirs, pathutil.Canonicalize(wd))
		}
	}

	opts := plan.docindexOptions(docindex.SearchOptions{
		Domains:         domains,
		ParentIDs:       r.GetArtifactIds(),
		ArtifactKinds:   r.GetKinds(),
		AuthorAgentIDs:  r.GetAgentIds(),
		WorkingDirs:     normWorkingDirs,
		IncludeArchived: r.GetIncludeArchived() && directAccount,
		IncludeHidden:   r.GetIncludeHidden(),
		IncludeClosed:   true,
		AllVersions:     r.GetAllVersions(),
		SinceMs:         meta.sinceMs,
		BeforeMs:        meta.beforeMs,
		Limit:           max(meta.offset+meta.limit*4, 256),
		StatsOnly:       common.GetStatsOnly(),
	})

	var (
		cands        []docindex.Candidate
		corpusStats  *leapmuxv1.SearchCorpusStats
		approximate  bool
		indexWarming bool
	)
	if useIndex && svc.Search.Docs != nil {
		res, searchErr := svc.Search.Docs.Search(stream.ctx, opts)
		if searchErr != nil {
			stream.SendContextOrError(searchErr, codes.Internal, "artifact search failed")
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
			stream.SendContextOrError(fbErr, codes.Internal, "artifact search failed")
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

	hits := svc.verifyArtifactHits(stream.ctx, ownerStr, directAccount, cands, r, plan, meta.snippetChars)
	sendRankedSearchPage(stream, common, hits, corpusStats, svc.Clock.Now().UnixMilli(), meta.offset, meta.limit, &leapmuxv1.SearchStreamEnd{
		Approximate:  approximate,
		IndexWarming: indexWarming,
	})
}

func (svc *Service) verifyArtifactHits(
	ctx context.Context,
	owner string,
	directAccount bool,
	cands []docindex.Candidate,
	r *leapmuxv1.SearchArtifactsRequest,
	plan searchQueryPlan,
	snippetChars int,
) []*leapmuxv1.SearchHit {
	hits := make([]*leapmuxv1.SearchHit, 0, len(cands))
	normWorkingDirs := make([]string, 0, len(r.GetWorkingDirs()))
	for _, wd := range r.GetWorkingDirs() {
		if strings.TrimSpace(wd) != "" {
			normWorkingDirs = append(normWorkingDirs, pathutil.Canonicalize(wd))
		}
	}
	cache := newArtifactVerifyCache()

	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		if c.Domain == leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP {
			if len(r.GetKinds()) > 0 || len(r.GetArtifactIds()) > 0 || r.GetSourcePath() != "" {
				continue
			}
			if hit, ok := svc.verifyArtifactGroupCandidate(ctx, owner, directAccount, c, r, normWorkingDirs, plan, snippetChars, cache); ok {
				hits = append(hits, hit)
			}
			continue
		}
		if hit, ok := svc.verifyArtifactRevisionCandidate(ctx, owner, directAccount, c, r, normWorkingDirs, plan, snippetChars, cache); ok {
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
	plan searchQueryPlan,
	snippetChars int,
	cache *artifactVerifyCache,
) (*leapmuxv1.SearchHit, bool) {
	row, ok := svc.loadArtifactRevisionRow(ctx, owner, c.SourceID)
	if !ok {
		return nil, false
	}
	parsed := plan.parsed

	if len(r.GetKinds()) > 0 && !slices.Contains(r.GetKinds(), row.snapKind) {
		return nil, false
	}
	if len(r.GetArtifactIds()) > 0 && !slices.Contains(r.GetArtifactIds(), row.artifactID) {
		return nil, false
	}
	if len(r.GetGroupIds()) > 0 && !svc.matchesArtifactGroupFilterCached(ctx, owner, row.familyRootGrpID, row.familyParentGrpID.String, "", row.familyGrpPath, r.GetGroupIds(), cache) {
		return nil, false
	}
	if len(r.GetAgentIds()) > 0 && !slices.Contains(r.GetAgentIds(), row.authorAgentID) {
		return nil, false
	}
	if len(normWorkingDirs) > 0 {
		canonWD := pathutil.Canonicalize(row.workingDir)
		if !slices.Contains(normWorkingDirs, canonWD) {
			return nil, false
		}
	}
	if sp := strings.TrimSpace(r.GetSourcePath()); sp != "" {
		if !strings.Contains(strings.ToLower(row.sourcePath), strings.ToLower(sp)) &&
			!strings.Contains(strings.ToLower(row.snapFileName), strings.ToLower(sp)) {
			return nil, false
		}
	}
	if !r.GetAllVersions() && row.familyLatestID != c.SourceID {
		return nil, false
	}

	archived := svc.isArtifactAuthorArchivedCached(ctx, row.authorAgentID, row.authorTerminalID, cache)
	if archived && (!r.GetIncludeArchived() || !directAccount) {
		return nil, false
	}
	hidden := row.familyHiddenAt.Valid && row.familyHiddenAt.String != ""
	if !hidden && row.familyRootGrpID != "" {
		hidden = svc.isAnyAncestorArtifactGroupHiddenCached(ctx, owner, row.familyRootGrpID, row.familyGrpPath, cache)
	}
	if hidden && !r.GetIncludeHidden() {
		return nil, false
	}

	var extracted docindex.ExtractedArtifact
	if !r.GetMetadataOnly() {
		extracted = decodeAndExtractArtifact(row)
	}

	metaText := strings.TrimSpace(strings.Join([]string{row.title, row.summary, row.snapFileName, row.sourcePath, row.familyGrpPath}, "\n"))
	bodyText := extracted.Body
	sourceText := ""
	if r.GetSearchSource() {
		sourceText = extracted.SourceText
	}

	var combinedBuilder strings.Builder
	combinedBuilder.WriteString(metaText)
	if !r.GetMetadataOnly() && bodyText != "" {
		combinedBuilder.WriteByte('\n')
		combinedBuilder.WriteString(bodyText)
	}
	if !r.GetMetadataOnly() && r.GetSearchSource() && sourceText != "" {
		combinedBuilder.WriteByte('\n')
		combinedBuilder.WriteString(sourceText)
	}
	combined := combinedBuilder.String()

	matchedInSource := false
	snippetTarget := bodyText
	if snippetTarget == "" {
		snippetTarget = metaText
	}
	if parsed.Expr != nil {
		if !plan.matches(combined) {
			return nil, false
		}
		switch {
		case !r.GetMetadataOnly() && bodyText != "" && plan.matchesAnyPositive(bodyText):
			snippetTarget = bodyText
		case !r.GetMetadataOnly() && r.GetSearchSource() && sourceText != "" && plan.matchesAnyPositive(sourceText):
			snippetTarget = sourceText
			matchedInSource = true
		default:
			snippetTarget = metaText
		}
	}

	segs, startByte, endByte := plan.buildSnippet(snippetTarget, snippetChars)
	termFreqs := buildTermFreqs(combined, parsed.PositiveTerms)
	fieldMask := rank.FieldMaskBody
	if parsed.Expr != nil && plan.matchesAnyPositive(row.title) {
		fieldMask |= rank.FieldMaskTitle
	}
	if parsed.Expr != nil && plan.matchesAnyPositive(row.snapFileName+" "+row.sourcePath) {
		fieldMask |= rank.FieldMaskPath
	}

	tsMs := c.UpdatedAtMs
	if tsMs == 0 {
		tsMs = parseWorkerTimeMs(row.createdAtStr)
	}
	sub := fmt.Sprintf("v%d", row.ordinal)
	if row.snapFileName != "" {
		sub = fmt.Sprintf("%s · v%d", row.snapFileName, row.ordinal)
	}
	return &leapmuxv1.SearchHit{
		Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
		HitId:              fmt.Sprintf("artifact:%s:%s", row.artifactID, c.SourceID),
		WorkerId:           svc.WorkerID,
		Title:              row.title,
		Subtitle:           sub,
		Snippet:            segs,
		TimestampMs:        tsMs,
		TotalMatchesInItem: plan.countMatches(snippetTarget),
		IsArchived:         archived,
		IsHidden:           hidden,
		Locator: &leapmuxv1.SearchSourceLocator{
			StartByte:     startByte,
			EndByte:       endByte,
			SourceVersion: row.snapshotID,
		},
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   c.MatchTier,
			DocTokenLen: c.TokenLen,
			TermFreqs:   termFreqs,
			FieldMask:   fieldMask,
		},
		Target: &leapmuxv1.SearchHit_Artifact{
			Artifact: &leapmuxv1.ArtifactHitTarget{
				ArtifactId:      row.artifactID,
				RevisionId:      c.SourceID,
				RevisionNumber:  row.ordinal,
				GroupId:         row.familyRootGrpID,
				Kind:            row.snapKind,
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
	normWorkingDirs []string,
	plan searchQueryPlan,
	snippetChars int,
	cache *artifactVerifyCache,
) (*leapmuxv1.SearchHit, bool) {
	if svc.Queries == nil {
		return nil, false
	}
	row, ok := svc.loadArtifactGroupRow(ctx, owner, c.SourceID)
	if !ok {
		return nil, false
	}
	if len(r.GetGroupIds()) > 0 && !svc.matchesArtifactGroupFilterCached(ctx, owner, row.rootGroupID, row.parentGroupID.String, c.SourceID, row.relPath, r.GetGroupIds(), cache) {
		return nil, false
	}
	if len(r.GetAgentIds()) > 0 || len(normWorkingDirs) > 0 {
		if !svc.artifactGroupMatchesContributorFilters(ctx, owner, row.rootGroupID, row.relPath, r.GetAgentIds(), normWorkingDirs) {
			return nil, false
		}
	}
	ownerUID, ownerOK := userid.New(owner)
	if !ownerOK {
		return nil, false
	}
	active, err := svc.Queries.CountActiveArtifactGroupContributors(ctx, dbCountGroupParams(ownerUID.String(), c.SourceID))
	if err != nil {
		return nil, false
	}
	archived := active == 0
	if archived && (!r.GetIncludeArchived() || !directAccount) {
		return nil, false
	}
	hidden := (row.hiddenAt.Valid && row.hiddenAt.String != "") || svc.isAnyAncestorArtifactGroupHiddenCached(ctx, owner, row.rootGroupID, row.relPath, cache)
	if hidden && !r.GetIncludeHidden() {
		return nil, false
	}
	combined := strings.TrimSpace(strings.Join([]string{row.title, row.summary, row.relPath}, "\n"))
	if plan.parsed.Expr != nil && !plan.matches(combined) {
		return nil, false
	}
	segs, startByte, endByte := plan.buildSnippet(combined, snippetChars)
	termFreqs := buildTermFreqs(combined, plan.parsed.PositiveTerms)
	tsMs := c.UpdatedAtMs
	if tsMs == 0 {
		tsMs = parseWorkerTimeMs(row.updatedAtStr)
	}
	return &leapmuxv1.SearchHit{
		Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
		HitId:              "artifact_group:" + c.SourceID,
		WorkerId:           svc.WorkerID,
		Title:              row.title,
		Subtitle:           "Artifact Group",
		Snippet:            segs,
		TimestampMs:        tsMs,
		TotalMatchesInItem: plan.countMatches(combined),
		IsArchived:         archived,
		IsHidden:           hidden,
		Locator: &leapmuxv1.SearchSourceLocator{
			StartByte: startByte,
			EndByte:   endByte,
		},
		Stats: &leapmuxv1.SearchHitStats{
			MatchTier:   c.MatchTier,
			DocTokenLen: c.TokenLen,
			TermFreqs:   termFreqs,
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

func (svc *Service) artifactGroupMatchesContributorFilters(
	ctx context.Context,
	owner, rootGroupID, groupRelPath string,
	agentIDs, normWorkingDirs []string,
) bool {
	if svc.DB == nil {
		return false
	}
	rows, err := svc.DB.QueryContext(ctx, `
		SELECT DISTINCT r.author_agent_id, r.working_dir
		FROM artifact_families f
		JOIN artifact_revisions r ON r.id = f.latest_revision_id
		WHERE f.owner_user_id = ? AND f.root_group_id = ?
		  AND (? = '' OR f.group_relative_path = ? OR substr(f.group_relative_path, 1, length(?) + 1) = ? || '/')`,
		owner, rootGroupID, groupRelPath, groupRelPath, groupRelPath, groupRelPath)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var authorAgentID, workingDir string
		if rows.Scan(&authorAgentID, &workingDir) != nil {
			continue
		}
		if len(agentIDs) > 0 && !slices.Contains(agentIDs, authorAgentID) {
			continue
		}
		if len(normWorkingDirs) > 0 && !slices.Contains(normWorkingDirs, pathutil.Canonicalize(workingDir)) {
			continue
		}
		return true
	}
	_ = rows.Err()
	return false
}

func (svc *Service) matchesArtifactGroupFilterCached(
	ctx context.Context,
	owner, rootGroupID, parentGroupID, selfGroupID, relPath string,
	groupIDs []string,
	cache *artifactVerifyCache,
) bool {
	if len(groupIDs) == 0 {
		return true
	}
	if selfGroupID != "" && slices.Contains(groupIDs, selfGroupID) {
		return true
	}
	if rootGroupID != "" && slices.Contains(groupIDs, rootGroupID) {
		return true
	}
	if parentGroupID != "" && slices.Contains(groupIDs, parentGroupID) {
		return true
	}
	if svc.DB == nil || rootGroupID == "" {
		return false
	}
	key := rootGroupID + "\x00" + relPath
	if cache != nil {
		if v, ok := cache.groupMatches[key]; ok {
			return v
		}
	}
	matched := svc.matchesArtifactGroupFilter(ctx, owner, rootGroupID, parentGroupID, selfGroupID, relPath, groupIDs)
	if cache != nil {
		cache.groupMatches[key] = matched
	}
	return matched
}

func (svc *Service) matchesArtifactGroupFilter(ctx context.Context, owner, rootGroupID, parentGroupID, selfGroupID, relPath string, groupIDs []string) bool {
	if len(groupIDs) == 0 {
		return true
	}
	if selfGroupID != "" && slices.Contains(groupIDs, selfGroupID) {
		return true
	}
	if rootGroupID != "" && slices.Contains(groupIDs, rootGroupID) {
		return true
	}
	if parentGroupID != "" && slices.Contains(groupIDs, parentGroupID) {
		return true
	}
	if svc.DB == nil || rootGroupID == "" {
		return false
	}
	validIDs := make([]string, 0, len(groupIDs))
	for _, id := range groupIDs {
		if id != "" {
			validIDs = append(validIDs, id)
		}
	}
	if len(validIDs) == 0 {
		return false
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(validIDs)), ",")
	args := make([]any, 0, 4+len(validIDs))
	args = append(args, owner, rootGroupID, relPath, relPath)
	for _, id := range validIDs {
		args = append(args, id)
	}
	var cnt int
	err := svc.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM artifact_groups
		WHERE owner_user_id = ? AND root_group_id = ?
		  AND (relative_path = '' OR relative_path = ? OR substr(?, 1, length(relative_path) + 1) = relative_path || '/')
		  AND id IN (`+placeholders+`)`,
		args...).Scan(&cnt)
	return err == nil && cnt > 0
}

func (svc *Service) isArtifactAuthorArchivedCached(ctx context.Context, agentID, terminalID string, cache *artifactVerifyCache) bool {
	if agentID == "" && terminalID == "" {
		return false
	}
	key := agentID + "\x00" + terminalID
	if cache != nil {
		if v, ok := cache.authorArchived[key]; ok {
			return v
		}
	}
	res := svc.isArtifactAuthorArchived(ctx, agentID, terminalID)
	if cache != nil {
		cache.authorArchived[key] = res
	}
	return res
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

func (svc *Service) isAnyAncestorArtifactGroupHiddenCached(ctx context.Context, owner, rootGroupID, relPath string, cache *artifactVerifyCache) bool {
	if rootGroupID == "" {
		return false
	}
	key := rootGroupID + "\x00" + relPath
	if cache != nil {
		if v, ok := cache.ancestorHidden[key]; ok {
			return v
		}
	}
	res := svc.isAnyAncestorArtifactGroupHidden(ctx, owner, rootGroupID, relPath)
	if cache != nil {
		cache.ancestorHidden[key] = res
	}
	return res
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
	if err != nil {
		return nil, stats, err
	}
	for revRows.Next() {
		var rid, fid, createdAt string
		if revRows.Scan(&rid, &fid, &createdAt) == nil {
			tsMs := parseWorkerTimeMs(createdAt)
			if opts.SinceMs > 0 && tsMs > 0 && tsMs < opts.SinceMs {
				continue
			}
			if opts.BeforeMs > 0 && tsMs > 0 && tsMs > opts.BeforeMs {
				continue
			}
			stats.DocCount++
			out = append(out, docindex.Candidate{
				Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
				SourceID:    rid,
				ParentID:    fid,
				UpdatedAtMs: tsMs,
				MatchTier:   1,
			})
		}
	}
	revErr := revRows.Err()
	_ = revRows.Close()
	if revErr != nil {
		return nil, stats, revErr
	}

	grpRows, err := svc.DB.QueryContext(ctx, `
		SELECT id, root_group_id, updated_at FROM artifact_groups
		WHERE owner_user_id = ? ORDER BY updated_at DESC LIMIT ?`, owner, max(opts.Limit, 200))
	if err != nil {
		return nil, stats, err
	}
	for grpRows.Next() {
		var gid, rgid, updatedAt string
		if grpRows.Scan(&gid, &rgid, &updatedAt) == nil {
			tsMs := parseWorkerTimeMs(updatedAt)
			if opts.SinceMs > 0 && tsMs > 0 && tsMs < opts.SinceMs {
				continue
			}
			if opts.BeforeMs > 0 && tsMs > 0 && tsMs > opts.BeforeMs {
				continue
			}
			stats.DocCount++
			out = append(out, docindex.Candidate{
				Domain:      leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
				SourceID:    gid,
				ParentID:    rgid,
				UpdatedAtMs: tsMs,
				MatchTier:   1,
			})
		}
	}
	grpErr := grpRows.Err()
	_ = grpRows.Close()
	if grpErr != nil {
		return nil, stats, grpErr
	}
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
			return t.UTC().UnixMilli()
		}
	}
	return 0
}
