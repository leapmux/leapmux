package service

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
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
	if common.GetRegex() && common.GetLiteral() {
		stream.SendError(codes.InvalidArgument, "cannot combine regex and literal modes")
		return
	}
	meta, metaErr := parseSearchRequestMeta(common, false, false)
	if metaErr != nil {
		stream.SendError(codes.InvalidArgument, metaErr.Error())
		return
	}
	offset := meta.offset
	limit := meta.limit
	if common.GetExhaustive() && common.GetLimit() > 0 {
		limit = min(int(common.GetLimit()), maxFileSearchLimit)
	}
	snippetChars := meta.snippetChars

	includeGlobs := slices.Clone(r.GetGlob())
	excludeGlobs := slices.Clone(r.GetExcludeGlob())
	languages := slices.Clone(r.GetLanguages())
	includeHidden := r.GetIncludeHidden()
	noIgnore := r.GetNoIgnore()

	codeQuery := queryText
	useRegex := common.GetRegex()
	caseSensitive := resolveCaseSensitive(common.GetCaseMode(), queryText)
	var postPlan searchQueryPlan
	needPostVerify := false

	if !common.GetLiteral() && !common.GetRegex() {
		plan, planErr := buildSearchQueryPlan(common)
		if planErr != nil {
			stream.SendError(codes.InvalidArgument, planErr.Error())
			return
		}
		for _, f := range plan.parsed.Filters {
			val := strings.TrimSpace(f.Value)
			if val == "" {
				continue
			}
			switch f.Key {
			case "lang", "language":
				if !f.Negated {
					languages = append(languages, val)
				}
			case "glob", "path", "file":
				if f.Negated {
					excludeGlobs = append(excludeGlobs, val)
				} else {
					includeGlobs = append(includeGlobs, val)
				}
			case "is":
				if !f.Negated {
					switch strings.ToLower(val) {
					case "hidden":
						includeHidden = true
					case "noignore", "unignored":
						noIgnore = true
					}
				}
			}
		}
		if plan.parsed.Expr == nil {
			stream.SendError(codes.InvalidArgument, "query is required")
			return
		}
		caseSensitive = plan.caseSensitive
		switch plan.parsed.Expr.Kind {
		case query.NodeTerm, query.NodePhrase:
			codeQuery = plan.parsed.Expr.Value
			useRegex = false
		case query.NodeRegex:
			codeQuery = plan.parsed.Expr.Value
			useRegex = true
		default:
			needPostVerify = true
			postPlan = plan
			codeQuery, useRegex = extractCodeIndexQuery(plan)
			if codeQuery == "" {
				stream.SendError(codes.InvalidArgument, "code search requires at least one positive term or regex")
				return
			}
		}
	}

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
			canon := pathutil.Canonicalize(resolved)
			if _, statErr := os.Stat(canon); statErr != nil {
				if os.IsNotExist(statErr) {
					stream.SendError(codes.NotFound, fmt.Sprintf("search path not found: %s", rawRoot))
				} else if os.IsPermission(statErr) {
					stream.SendError(codes.PermissionDenied, "access denied")
				} else {
					stream.SendError(codes.Internal, fmt.Sprintf("failed to stat search path: %v", statErr))
				}
				return
			}
			roots = append(roots, canon)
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

	maxMatches := max(offset+limit*4, 500)
	maxPerFile := 50
	if common.GetExhaustive() {
		maxMatches = max(offset+limit+1, 1000)
		maxPerFile = limit
	}

	searchOpts := codeindex.SearchRootOptions{
		Roots:               roots,
		ActiveWorkingDir:    common.GetActiveWorkingDir(),
		QueryText:           codeQuery,
		Regex:               useRegex,
		CaseSensitive:       caseSensitive,
		WholeWord:           common.GetWholeWord(),
		IncludeGlobs:        includeGlobs,
		ExcludeGlobs:        excludeGlobs,
		Languages:           languages,
		IncludeHidden:       includeHidden,
		NoIgnore:            noIgnore,
		MaxFileBytes:        r.GetMaxFileBytes(),
		ContextLines:        int(common.GetContextLines()),
		MaxMatches:          maxMatches,
		MaxPerFile:          maxPerFile,
		IncludeAllWorktrees: r.GetIncludeAllWorktrees(),
	}

	res, err := codeStore.SearchRoots(stream.ctx, searchOpts)
	if err != nil {
		stream.SendContextOrError(err, codes.InvalidArgument, err.Error())
		return
	}

	canonActive := ""
	if common.GetActiveWorkingDir() != "" {
		canonActive = pathutil.Canonicalize(common.GetActiveWorkingDir())
	}
	nowMs := svc.Clock.Now().UnixMilli()

	hits := make([]*leapmuxv1.SearchHit, 0, len(res.Matches))
	for _, m := range res.Matches {
		if needPostVerify && !postPlan.matches(m.LineText) {
			continue
		}
		wsMatch := canonActive != "" && m.RootPath == canonActive
		score := rank.ScoreCodeHit(m.RelPath, m.LineText, codeQuery, m.MatchStart, m.MatchEnd, m.TotalInFile, m.MtimeMs, nowMs)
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

	sendRankedSearchPage(stream, common, hits, nil, nowMs, offset, limit, &leapmuxv1.SearchStreamEnd{
		HasMore:            res.Truncated,
		SkippedBinaryFiles: res.SkippedBinaryFiles,
		SkippedLargeFiles:  res.SkippedLargeFiles,
	})
}

func extractCodeIndexQuery(plan searchQueryPlan) (string, bool) {
	if len(plan.parsed.PositiveTerms) == 1 && len(plan.inlineRegexes) == 0 {
		return plan.parsed.PositiveTerms[0], false
	}
	var branches []string
	for _, term := range plan.parsed.PositiveTerms {
		if term != "" {
			branches = append(branches, regexp.QuoteMeta(term))
		}
	}
	collectRawPositiveRegexes(plan.parsed.Expr, false, &branches)
	if len(branches) == 0 {
		return "", false
	}
	if len(branches) == 1 && len(plan.inlineRegexes) == 0 && len(plan.parsed.PositiveTerms) == 1 {
		return plan.parsed.PositiveTerms[0], false
	}
	return strings.Join(branches, "|"), true
}

func collectRawPositiveRegexes(node *query.Node, negated bool, out *[]string) {
	if node == nil {
		return
	}
	switch node.Kind {
	case query.NodeNot:
		if len(node.Children) > 0 {
			collectRawPositiveRegexes(node.Children[0], !negated, out)
		}
	case query.NodeRegex:
		if !negated && node.Value != "" {
			*out = append(*out, "(?:"+node.Value+")")
		}
	default:
		for _, ch := range node.Children {
			collectRawPositiveRegexes(ch, negated, out)
		}
	}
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
		queryDirList := func(sqlQuery string, arg any) []string {
			rows, err := svc.DB.QueryContext(ctx, sqlQuery, arg)
			if err != nil {
				return nil
			}
			defer func() { _ = rows.Close() }()
			var dirs []string
			for rows.Next() {
				var dir string
				if rows.Scan(&dir) == nil {
					dirs = append(dirs, dir)
				}
			}
			_ = rows.Err()
			return dirs
		}

		// 1. Active tab_locations
		for _, dir := range queryDirList(`
			SELECT DISTINCT working_dir FROM tab_locations
			WHERE workspace_archived = 0 AND working_dir <> '' AND user_id IN ('', ?)`, owner) {
			addActive(dir)
		}
		// 2. checkout_pin_payloads
		for _, dir := range queryDirList(`
			SELECT DISTINCT path FROM checkout_pin_payloads
			WHERE owner_user_id = ? AND path <> ''`, owner) {
			addActive(dir)
		}
		// Archived tab_locations exclusion set
		for _, dir := range queryDirList(`
			SELECT DISTINCT working_dir FROM tab_locations
			WHERE workspace_archived = 1 AND working_dir <> '' AND user_id IN ('', ?)`, owner) {
			if strings.TrimSpace(dir) != "" {
				archivedRoots[pathutil.Canonicalize(dir)] = struct{}{}
			}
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
	if utf8.RuneCountInString(line) <= maxChars {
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
	segs, _, _ := buildSnippetForByteSpan(line, matchStart, matchEnd, maxChars)
	return segs
}
