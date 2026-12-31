package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	defaultFileSearchLimit  = 100
	maxFileSearchLimit      = 1000
	defaultFileGlobLimit    = 200
	maxFileGlobLimit        = 2000
	maxSearchableFileBytes  = 2 * 1024 * 1024 // 2 MiB
	maxSearchLineTextLength = 500
)

var fileSearchTimeout = 30 * time.Second

func registerFileSearchHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, dispatchPlain, svc.handleSearchFiles)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, dispatchPlain, svc.handleGlobFiles)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerFileServiceFindFilesProcedure, dispatchPlain, svc.handleFindFiles)
}

func resolveSearchLimit(requested, defaultLimit, maxLimit int32) (int, error) {
	if requested < 0 {
		return 0, errors.New("limit must not be negative")
	}
	limit := int(requested)
	if limit == 0 {
		limit = int(defaultLimit)
	}
	if limit > int(maxLimit) {
		limit = int(maxLimit)
	}
	return limit, nil
}

// sendSearchContextError reports a local handler timeout to the caller when the
// parent RPC context is still open. It returns true whenever searchCtx has ended.
func sendSearchContextError(parentCtx, searchCtx context.Context, sender channel.ResponseWriter, timeoutMsg string) bool {
	if searchCtx.Err() == nil {
		return false
	}
	if parentCtx.Err() != nil {
		return true
	}
	_ = sender.SendError(int32(codes.DeadlineExceeded), timeoutMsg)
	return true
}

func (svc *Service) handleSearchFiles(parentCtx context.Context, _ channel.Caller, r *leapmuxv1.SearchFilesRequest, sender channel.ResponseWriter) {
	ctx, cancel := context.WithTimeout(parentCtx, fileSearchTimeout)
	defer cancel()
	rootPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	rootPath = pathutil.Canonicalize(rootPath)

	pattern := r.GetPattern()
	if pattern == "" {
		sendInvalidArgument(sender, "pattern is required")
		return
	}
	limit, err := resolveSearchLimit(r.GetLimit(), defaultFileSearchLimit, maxFileSearchLimit)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}

	var matcher codeindex.LineMatcher
	if r.GetRegex() {
		expr := pattern
		if r.GetIgnoreCase() {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			sendInvalidArgument(sender, fmt.Sprintf("invalid regular expression: %v", err))
			return
		}
		matcher = codeindex.RegexMatcher{Re: re}
	} else {
		matcher = codeindex.LiteralMatcher{
			Needle:        pattern,
			CaseSensitive: !r.GetIgnoreCase(),
		}
	}

	var includeGlobs []string
	if glob := strings.TrimSpace(r.GetGlob()); glob != "" {
		if _, err := compileGlobPattern(glob); err != nil {
			sendInvalidArgument(sender, fmt.Sprintf("invalid glob pattern: %v", err))
			return
		}
		includeGlobs = []string{glob}
	}

	if _, err := os.Stat(rootPath); err != nil {
		sendFileError(sender, "failed to stat search path", rootPath, err)
		return
	}

	res, scanErr := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:      rootPath,
		IncludeGlobs:  includeGlobs,
		IncludeHidden: true,
		BinaryNulOnly: true,
		MaxFileBytes:  maxSearchableFileBytes,
		MaxMatches:    limit,
		MaxPerFile:    limit,
		MatchMode:     matcher,
	})
	if scanErr != nil {
		if sendSearchContextError(parentCtx, ctx, sender, "file search timed out") {
			return
		}
		sendInternalError(sender, "failed to search directory")
		return
	}
	if sendSearchContextError(parentCtx, ctx, sender, "file search timed out") {
		return
	}

	matches := make([]*leapmuxv1.FileSearchMatch, 0, len(res.LineMatches))
	for _, m := range res.LineMatches {
		matches = append(matches, &leapmuxv1.FileSearchMatch{
			Path: strings.ToValidUTF8(m.RelPath, "\uFFFD"),
			Line: int32(m.Line),
			Text: truncateRunes(strings.ToValidUTF8(m.LineText, "\uFFFD"), maxSearchLineTextLength),
		})
	}
	sendProtoResponse(sender, &leapmuxv1.SearchFilesResponse{
		Matches:   matches,
		Truncated: res.Truncated,
	})
}

func (svc *Service) handleGlobFiles(parentCtx context.Context, _ channel.Caller, r *leapmuxv1.GlobFilesRequest, sender channel.ResponseWriter) {
	ctx, cancel := context.WithTimeout(parentCtx, fileSearchTimeout)
	defer cancel()
	rootPath, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	rootPath = pathutil.Canonicalize(rootPath)

	pattern := strings.TrimSpace(r.GetPattern())
	if pattern == "" {
		sendInvalidArgument(sender, "pattern is required")
		return
	}
	limit, err := resolveSearchLimit(r.GetLimit(), defaultFileGlobLimit, maxFileGlobLimit)
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	ignoreCase := r.GetIgnoreCase()
	excludeHidden := r.GetExcludeHidden()
	literal := r.GetLiteral()
	hasSlash := strings.Contains(filepath.ToSlash(pattern), "/")
	var matchFn func(string) bool
	if literal {
		needle := pattern
		if ignoreCase {
			needle = strings.ToLower(needle)
		}
		matchFn = func(candidate string) bool {
			if ignoreCase {
				candidate = strings.ToLower(candidate)
			}
			return strings.Contains(candidate, needle)
		}
	} else {
		var compiled func(string) bool
		var compileErr error
		if ignoreCase {
			compiled, compileErr = codeindex.CompileGlobPatternCaseInsensitive(pattern)
		} else {
			compiled, compileErr = compileGlobPattern(pattern)
		}
		if compileErr != nil {
			sendInvalidArgument(sender, fmt.Sprintf("invalid glob pattern: %v", compileErr))
			return
		}
		matchFn = compiled
	}

	info, err := os.Stat(rootPath)
	if err != nil {
		sendFileError(sender, "failed to stat glob path", rootPath, err)
		return
	}
	if !info.IsDir() {
		sendInvalidArgument(sender, "path is not a directory")
		return
	}

	res, scanErr := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:        rootPath,
		IncludeHidden:   !excludeHidden,
		MaxMatches:      limit,
		CollectAllFiles: true,
		PathFilter: func(slashRel string) bool {
			if matchFn(slashRel) {
				return true
			}
			if !hasSlash && !literal {
				base := slashRel
				if _, after, ok := strings.CutLast(slashRel, "/"); ok {
					base = after
				}
				return matchFn(base)
			}
			return false
		},
	})
	if scanErr != nil {
		if sendSearchContextError(parentCtx, ctx, sender, "glob search timed out") {
			return
		}
		sendInternalError(sender, "failed to walk directory")
		return
	}
	if sendSearchContextError(parentCtx, ctx, sender, "glob search timed out") {
		return
	}

	paths := make([]string, 0, len(res.MatchedPaths))
	for _, p := range res.MatchedPaths {
		paths = append(paths, strings.ToValidUTF8(p, "\uFFFD"))
	}
	sendProtoResponse(sender, &leapmuxv1.GlobFilesResponse{
		Paths:     paths,
		Truncated: res.Truncated,
	})
}

// compileGlobPattern compiles a slash-separated glob pattern supporting `*`,
// `?`, character classes `[...]`, and `**` multi-segment wildcards.
func compileGlobPattern(pattern string) (func(string) bool, error) {
	return codeindex.CompileGlobPattern(pattern)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "…"
}
