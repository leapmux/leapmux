package service

import (
	"context"
	"fmt"
	"os"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

func (svc *Service) handleSearchCode(parentCtx context.Context, caller channel.Caller, r *leapmuxv1.SearchCodeRequest, sender channel.ResponseWriter) {
	common := r.GetCommon()
	stream, ok := svc.openSearchStream(parentCtx, sender, common.GetQueryGeneration())
	if !ok {
		return
	}
	defer stream.Close()

	queryText := strings.TrimSpace(common.GetRawQuery())
	if queryText == "" {
		stream.SendError(codes.InvalidArgument, "query is required")
		return
	}
	offset, err := resolveSearchOffset(common, rank.DecodeWorkerCursor)
	if err != nil {
		stream.SendError(codes.InvalidArgument, err.Error())
		return
	}
	limit := clampSearchLimit(common.GetLimit())
	snippetChars := clampSnippetChars(common.GetMaxSnippetChars())

	useIndex := svc.ensureSearchOwnerReady(stream.ctx, caller)
	if useIndex {
		svc.Search.ownerMu.RLock()
		defer svc.Search.ownerMu.RUnlock()
		if !svc.Search.owner.MatchesUser(caller.UserID) {
			stream.SendError(codes.PermissionDenied, workerOwnerDenial)
			return
		}
	}

	var roots []string
	if len(r.GetRoots()) > 0 {
		for _, rawRoot := range r.GetRoots() {
			resolved, resErr := validate.ResolveLiteralPath(rawRoot, svc.HomeDir)
			if resErr != nil {
				stream.SendError(codes.PermissionDenied, "access denied")
				return
			}
			roots = append(roots, pathutil.Canonicalize(resolved))
		}
	} else {
		roots = svc.discoverWorkerCodeRoots(stream.ctx, caller.UserID.String(), useIndex)
	}

	if common.GetStatsOnly() {
		stream.SendEnd(&leapmuxv1.SearchStreamEnd{Complete: true})
		return
	}

	var codeStore *codeindex.Store
	if useIndex && svc.Search != nil {
		codeStore = svc.Search.Code
	}
	if codeStore == nil {
		codeStore = codeindex.NewStore("")
	}

	searchOpts := codeindex.SearchRootOptions{
		Roots:               roots,
		ActiveWorkingDir:    common.GetActiveWorkingDir(),
		QueryText:           queryText,
		Regex:               common.GetRegex(),
		CaseSensitive:       resolveCaseSensitive(common.GetCaseMode(), queryText),
		WholeWord:           common.GetWholeWord(),
		IncludeGlobs:        r.GetGlob(),
		ExcludeGlobs:        r.GetExcludeGlob(),
		Languages:           r.GetLanguages(),
		IncludeHidden:       r.GetIncludeHidden(),
		NoIgnore:            r.GetNoIgnore(),
		MaxFileBytes:        r.GetMaxFileBytes(),
		ContextLines:        int(common.GetContextLines()),
		MaxMatches:          max(offset+limit*4, 500),
		MaxPerFile:          50,
		IncludeAllWorktrees: r.GetIncludeAllWorktrees(),
	}

	res, err := codeStore.SearchRoots(stream.ctx, searchOpts)
	if err != nil {
		if stream.ctx.Err() != nil {
			stream.SendError(codes.DeadlineExceeded, "code search timed out")
			return
		}
		stream.SendError(codes.InvalidArgument, err.Error())
		return
	}

	canonActive := ""
	if common.GetActiveWorkingDir() != "" {
		canonActive = pathutil.Canonicalize(common.GetActiveWorkingDir())
	}
	nowMs := svc.Clock.Now().UnixMilli()

	hits := make([]*leapmuxv1.SearchHit, 0, len(res.Matches))
	for _, m := range res.Matches {
		wsMatch := canonActive != "" && m.RootPath == canonActive
		score := rank.ScoreCodeHit(m.RelPath, m.LineText, queryText, m.MatchStart, m.MatchEnd, m.TotalInFile, wsMatch, m.MtimeMs, nowMs)
		segs := buildCodeLineSegments(m.LineText, m.MatchStart, m.MatchEnd, snippetChars)
		hits = append(hits, &leapmuxv1.SearchHit{
			Domain:             leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
			HitId:              fmt.Sprintf("code:%s:%s:%d:%d", m.RootPath, m.RelPath, m.Line, m.Column),
			WorkerId:           svc.WorkerID,
			Title:              m.RelPath,
			Subtitle:           fmt.Sprintf("%s:%d", m.RelPath, m.Line),
			Snippet:            segs,
			TimestampMs:        m.MtimeMs,
			TotalMatchesInItem: m.TotalInFile,
			DuplicateSummary:   m.DuplicateSummary,
			Locator: &leapmuxv1.SearchSourceLocator{
				StartByte: m.StartByte,
				EndByte:   m.EndByte,
				Line:      m.Line,
				Column:    m.Column,
			},
			Stats: &leapmuxv1.SearchHitStats{
				MatchTier:      1,
				WorkspaceMatch: wsMatch,
				DomainScore:    score,
			},
			Target: &leapmuxv1.SearchHit_Code{
				Code: &leapmuxv1.CodeHitTarget{
					RootPath:      m.RootPath,
					RelPath:       m.RelPath,
					AbsPath:       m.AbsPath,
					Language:      m.Language,
					FileSizeBytes: m.FileSizeBytes,
					ContextBefore: m.ContextBefore,
					ContextAfter:  m.ContextAfter,
				},
			},
		})
	}

	rank.SortHits(hits, common.GetSort(), nil, nowMs, common.GetActiveWorkspaceId())
	total := uint64(len(hits))
	if offset > len(hits) {
		offset = len(hits)
	}
	pageEnd := min(offset+limit, len(hits))
	pageHits := hits[offset:pageEnd]
	hasMore := pageEnd < len(hits) || res.Truncated
	nextCursor := ""
	if pageEnd < len(hits) {
		nextCursor = rank.EncodeWorkerCursor(pageEnd)
	}

	if !stream.SendHits(pageHits) {
		return
	}
	stream.SendEnd(&leapmuxv1.SearchStreamEnd{
		Complete:           true,
		HasMore:            hasMore,
		NextCursor:         nextCursor,
		TotalEstimated:     total,
		SkippedBinaryFiles: res.SkippedBinaryFiles,
		SkippedLargeFiles:  res.SkippedLargeFiles,
	})
}

// discoverWorkerCodeRoots collects deduplicated canonical roots for Worker-wide
// ("Everywhere") code search from:
//  1. Active tab_locations (workspace_archived = 0)
//  2. checkout_pin_payloads for owner
//  3. Indexed worktrees in search-code.db MINUS any worktree appearing ONLY in
//     archived tab_locations (workspace_archived = 1) and NOT in active tabs/pins.
func (svc *Service) discoverWorkerCodeRoots(ctx context.Context, owner string, useIndex bool) []string {
	activeRoots := make(map[string]struct{})
	archivedRoots := make(map[string]struct{})
	var ordered []string
	addActive := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		canon := pathutil.Canonicalize(trimmed)
		if _, err := os.Stat(canon); err != nil {
			return
		}
		if _, dup := activeRoots[canon]; dup {
			return
		}
		activeRoots[canon] = struct{}{}
		ordered = append(ordered, canon)
	}

	if svc.DB != nil {
		// 1. Active tab_locations
		if rows, err := svc.DB.QueryContext(ctx, `
			SELECT DISTINCT working_dir FROM tab_locations
			WHERE workspace_archived = 0 AND working_dir <> '' AND user_id IN ('', ?)`, owner); err == nil {
			for rows.Next() {
				var dir string
				if rows.Scan(&dir) == nil {
					addActive(dir)
				}
			}
			_ = rows.Err()
			_ = rows.Close()
		}
		// 2. checkout_pin_payloads
		if rows, err := svc.DB.QueryContext(ctx, `
			SELECT DISTINCT path FROM checkout_pin_payloads
			WHERE owner_user_id = ? AND path <> ''`, owner); err == nil {
			for rows.Next() {
				var dir string
				if rows.Scan(&dir) == nil {
					addActive(dir)
				}
			}
			_ = rows.Err()
			_ = rows.Close()
		}
		// Archived tab_locations exclusion set
		if rows, err := svc.DB.QueryContext(ctx, `
			SELECT DISTINCT working_dir FROM tab_locations
			WHERE workspace_archived = 1 AND working_dir <> '' AND user_id IN ('', ?)`, owner); err == nil {
			for rows.Next() {
				var dir string
				if rows.Scan(&dir) == nil && strings.TrimSpace(dir) != "" {
					archivedRoots[pathutil.Canonicalize(dir)] = struct{}{}
				}
			}
			_ = rows.Err()
			_ = rows.Close()
		}
	}

	// 3. Previously indexed worktrees not exclusively archived (only when the
	// caller holds ownerMu.RLock and owns svc.Search).
	if useIndex && svc.Search != nil && svc.Search.Code != nil {
		for _, wt := range svc.Search.Code.ListIndexedWorktrees(ctx) {
			canon := pathutil.Canonicalize(wt)
			if _, ok := activeRoots[canon]; ok {
				continue
			}
			if _, arch := archivedRoots[canon]; arch {
				continue
			}
			addActive(canon)
		}
	}
	return ordered
}

func buildCodeLineSegments(line string, matchStart, matchEnd, maxChars int) []*leapmuxv1.SearchTextSegment {
	if line == "" {
		return nil
	}
	if matchStart < 0 || matchEnd <= matchStart || matchEnd > len(line) {
		return []*leapmuxv1.SearchTextSegment{{Text: truncateRunes(line, maxChars), Matched: false}}
	}
	if len(line) <= maxChars {
		var segs []*leapmuxv1.SearchTextSegment
		if matchStart > 0 {
			segs = append(segs, &leapmuxv1.SearchTextSegment{Text: line[:matchStart], Matched: false})
		}
		segs = append(segs, &leapmuxv1.SearchTextSegment{Text: line[matchStart:matchEnd], Matched: true})
		if matchEnd < len(line) {
			segs = append(segs, &leapmuxv1.SearchTextSegment{Text: line[matchEnd:], Matched: false})
		}
		return segs
	}
	segs, _, _ := docindex.BuildVerifiedSnippet(line, []string{line[matchStart:matchEnd]}, maxChars, true)
	return segs
}
