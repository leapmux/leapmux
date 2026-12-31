package service

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/coder/quartz"
	"golang.org/x/sync/singleflight"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	defaultFindFilesLimit   = 40
	maxFindFilesLimit       = 100
	findFilesCacheMaxRoots  = 16
	findFilesCacheTTL       = 15 * time.Second
	findFilesGitTimeout     = 5 * time.Second
	findFilesWalkTimeout    = 3 * time.Second
	findFilesGitMaxEntries  = 150_000
	findFilesWalkMaxEntries = 50_000
	findFilesMaxBoostPaths  = 64
	findFilesMaxExtraRoots  = 16
)

type indexedFilePath struct {
	relPath     string
	lowerPath   string
	baseStart   int
	depth       int
	isDir       bool
	isUntracked bool
	isHidden    bool
}

type cachedRootIndex struct {
	root      string
	toplevel  string
	entries   []indexedFilePath
	usedGit   bool
	truncated bool
	builtAt   time.Time
	lastUsed  uint64
}

type filePathIndexCache struct {
	clock   quartz.Clock
	mu      sync.Mutex
	clockN  uint64
	roots   map[string]*cachedRootIndex
	group   singleflight.Group
	buildFn func(ctx context.Context, root string) (*cachedRootIndex, error)
}

func newFilePathIndexCache(clock quartz.Clock) *filePathIndexCache {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &filePathIndexCache{
		clock: clock,
		roots: make(map[string]*cachedRootIndex),
	}
}

func (c *filePathIndexCache) now() time.Time {
	if c == nil || c.clock == nil {
		return time.Now()
	}
	return c.clock.Now()
}

// InvalidateToplevel evicts every cached root whose recorded Git toplevel matches
// toplevel (covering both the repository root and any indexed subdirectories).
func (c *filePathIndexCache) InvalidateToplevel(toplevel string) {
	if c == nil {
		return
	}
	top := pathutil.Canonicalize(strings.TrimSpace(toplevel))
	if top == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.roots {
		if entry.toplevel != "" && entry.toplevel == top {
			delete(c.roots, key)
		}
	}
}

func (c *filePathIndexCache) get(root string) (*cachedRootIndex, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.roots[root]
	if !ok {
		return nil, false
	}
	if c.now().Sub(entry.builtAt) > findFilesCacheTTL {
		delete(c.roots, root)
		return nil, false
	}
	c.clockN++
	entry.lastUsed = c.clockN
	return entry, true
}

func (c *filePathIndexCache) put(entry *cachedRootIndex) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clockN++
	entry.lastUsed = c.clockN
	c.roots[entry.root] = entry
	for len(c.roots) > findFilesCacheMaxRoots {
		var oldestKey string
		var oldestSeq uint64
		first := true
		for k, v := range c.roots {
			if first || v.lastUsed < oldestSeq {
				oldestKey = k
				oldestSeq = v.lastUsed
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.roots, oldestKey)
	}
}

func (svc *Service) fileFinderCache() *filePathIndexCache {
	if svc.fileFinder != nil {
		return svc.fileFinder
	}
	svc.fileFinderOnce.Do(func() {
		svc.fileFinder = newFilePathIndexCache(svc.Clock)
	})
	return svc.fileFinder
}

func (svc *Service) handleFindFiles(ctx context.Context, _ channel.Caller, r *leapmuxv1.FindFilesRequest, sender channel.ResponseWriter) {
	rawRoot := strings.TrimSpace(r.GetRootPath())
	if rawRoot == "" {
		sendInvalidArgument(sender, "root_path is required")
		return
	}
	primaryRoot, err := validate.ResolveLiteralPath(rawRoot, svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	primaryRoot = pathutil.Canonicalize(primaryRoot)
	if info, statErr := os.Stat(primaryRoot); statErr != nil || !info.IsDir() {
		sendInvalidArgument(sender, "root_path must be an existing directory")
		return
	}

	type rootSpec struct {
		rootIndex uint32
		path      string
	}
	roots := []rootSpec{{rootIndex: 0, path: primaryRoot}}
	rootPaths := []string{primaryRoot}
	seenRoots := map[string]struct{}{primaryRoot: {}}
	for idx, extra := range r.GetAdditionalRoots() {
		if len(roots)-1 >= findFilesMaxExtraRoots {
			break
		}
		trimmed := strings.TrimSpace(extra)
		if trimmed == "" {
			continue
		}
		resolved, resErr := validate.ResolveLiteralPath(trimmed, svc.HomeDir)
		if resErr != nil {
			sendPermissionDenied(sender, "access denied")
			return
		}
		resolved = pathutil.Canonicalize(resolved)
		if _, dup := seenRoots[resolved]; dup {
			continue
		}
		if info, statErr := os.Stat(resolved); statErr != nil || !info.IsDir() {
			continue
		}
		seenRoots[resolved] = struct{}{}
		roots = append(roots, rootSpec{rootIndex: uint32(idx + 1), path: resolved})
		rootPaths = append(rootPaths, resolved)
	}

	limit := int(r.GetLimit())
	if limit <= 0 {
		limit = defaultFindFilesLimit
	}
	if limit > maxFindFilesLimit {
		limit = maxFindFilesLimit
	}

	openSet := normalizeBoostPathSet(r.GetOpenPaths(), rootPaths)
	changedSet := normalizeBoostPathSet(r.GetChangedPaths(), rootPaths)

	query := strings.TrimSpace(r.GetQuery())
	includeDirs := r.GetIncludeDirs()
	includeHidden := r.GetIncludeHidden() || queryTargetsHidden(query)

	cache := svc.fileFinderCache()
	type rootResult struct {
		rootIndex uint32
		index     *cachedRootIndex
	}
	indexedRoots := make([]rootResult, 0, len(roots))
	var (
		totalIndexed uint32
		anyTruncated bool
		usedGitAny   bool
	)
	for _, spec := range roots {
		idx, idxErr := svc.loadRootFileIndex(ctx, cache, spec.path)
		if idxErr != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		indexedRoots = append(indexedRoots, rootResult{rootIndex: spec.rootIndex, index: idx})
		totalIndexed += uint32(len(idx.entries))
		if idx.truncated {
			anyTruncated = true
		}
		if idx.usedGit {
			usedGitAny = true
		}
	}

	type scoredEntry struct {
		entry     indexedFilePath
		rootIndex uint32
		score     int32
		indices   []uint32
		isOpen    bool
		isChanged bool
	}

	smartCaseSensitive := hasUpperRune(query)
	queryRunes := []rune(query)
	if !smartCaseSensitive {
		queryRunes = []rune(strings.ToLower(query))
	}

	var matches []scoredEntry
	for _, rr := range indexedRoots {
		for _, item := range rr.index.entries {
			if item.isDir && !includeDirs {
				continue
			}
			if item.isHidden && !includeHidden {
				continue
			}
			isOpen := openSet[item.relPath]
			isChanged := changedSet[item.relPath]
			if len(queryRunes) == 0 {
				score := int32(100 - item.depth*4)
				if isOpen {
					score += 400
				}
				if isChanged {
					score += 250
				}
				if !item.isDir {
					score += 20
				}
				matches = append(matches, scoredEntry{
					entry:     item,
					rootIndex: rr.rootIndex,
					score:     score,
					isOpen:    isOpen,
					isChanged: isChanged,
				})
				continue
			}
			score, indices, ok := scoreFilePathMatch(item, queryRunes, smartCaseSensitive)
			if !ok {
				continue
			}
			if isOpen {
				score += 180
			}
			if isChanged {
				score += 120
			}
			score -= int32(item.depth * 3)
			if rr.rootIndex == 0 {
				score += 10
			}
			matches = append(matches, scoredEntry{
				entry:     item,
				rootIndex: rr.rootIndex,
				score:     score,
				indices:   indices,
				isOpen:    isOpen,
				isChanged: isChanged,
			})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		if matches[i].entry.depth != matches[j].entry.depth {
			return matches[i].entry.depth < matches[j].entry.depth
		}
		if matches[i].rootIndex != matches[j].rootIndex {
			return matches[i].rootIndex < matches[j].rootIndex
		}
		return matches[i].entry.relPath < matches[j].entry.relPath
	})

	if len(matches) > limit {
		matches = matches[:limit]
	}

	out := make([]*leapmuxv1.FoundFileEntry, len(matches))
	for i, m := range matches {
		out[i] = &leapmuxv1.FoundFileEntry{
			Path:         m.entry.relPath,
			IsDir:        m.entry.isDir,
			Score:        m.score,
			MatchIndices: m.indices,
			IsChanged:    m.isChanged,
			IsOpen:       m.isOpen,
			IsUntracked:  m.entry.isUntracked,
			RootIndex:    m.rootIndex,
		}
	}

	sendProtoResponse(sender, &leapmuxv1.FindFilesResponse{
		Entries:      out,
		TotalIndexed: totalIndexed,
		Truncated:    anyTruncated,
		UsedGitIndex: usedGitAny,
	})
}

func (svc *Service) loadRootFileIndex(ctx context.Context, cache *filePathIndexCache, root string) (*cachedRootIndex, error) {
	if cached, ok := cache.get(root); ok {
		return cached, nil
	}

	// Build with a detached context inside singleflight.DoChan so cancelling one
	// caller's keystroke never aborts the shared index build for concurrent callers.
	ch := cache.group.DoChan(root, func() (any, error) {
		if cached, ok := cache.get(root); ok {
			return cached, nil
		}
		detached := context.WithoutCancel(ctx)
		var (
			built *cachedRootIndex
			err   error
		)
		if cache.buildFn != nil {
			built, err = cache.buildFn(detached, root)
		} else {
			built, err = svc.buildRootFileIndex(detached, cache, root)
		}
		if err != nil {
			return nil, err
		}
		cache.put(built)
		return built, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*cachedRootIndex), nil
	}
}

func (svc *Service) buildRootFileIndex(ctx context.Context, cache *filePathIndexCache, root string) (*cachedRootIndex, error) {
	toplevel := ""
	if svc.GitRepos != nil {
		toplevel = strings.TrimSpace(svc.GitRepos.ToplevelForDir(root))
	}
	if toplevel == "" {
		if top, ok := repopaths.GitToplevel(root); ok {
			toplevel = top
		}
	}
	if toplevel != "" {
		toplevel = pathutil.Canonicalize(toplevel)
		gitCtx, cancel := context.WithTimeout(ctx, findFilesGitTimeout)
		entries, truncated, err := buildGitFileIndex(gitCtx, root)
		cancel()
		if err == nil {
			return &cachedRootIndex{
				root:      root,
				toplevel:  toplevel,
				entries:   entries,
				usedGit:   true,
				truncated: truncated,
				builtAt:   cache.now(),
			}, nil
		}
	}

	walkCtx, cancel := context.WithTimeout(ctx, findFilesWalkTimeout)
	entries, truncated, err := buildWalkFileIndex(walkCtx, root)
	cancel()
	if err != nil && len(entries) == 0 {
		return nil, err
	}
	return &cachedRootIndex{
		root:      root,
		toplevel:  toplevel,
		entries:   entries,
		usedGit:   false,
		truncated: truncated,
		builtAt:   cache.now(),
	}, nil
}

func buildGitFileIndex(ctx context.Context, root string) ([]indexedFilePath, bool, error) {
	cachedOut, err := runGitLsFiles(ctx, root, "--cached", "--recurse-submodules", "-z")
	if err != nil {
		// Uninitialized submodules or older git versions can fail with --recurse-submodules;
		// retry without submodule recursion before falling back to WalkDir.
		cachedOut, err = runGitLsFiles(ctx, root, "--cached", "-z")
		if err != nil {
			return nil, false, err
		}
	}
	deletedOut, _ := runGitLsFiles(ctx, root, "--deleted", "-z")
	othersOut, _ := runGitLsFiles(ctx, root, "--others", "--exclude-standard", "-z")

	deleted := make(map[string]struct{})
	for _, raw := range splitNullTerminated(deletedOut) {
		norm := normalizeSlashRel(raw)
		if norm != "" {
			deleted[norm] = struct{}{}
		}
	}

	seenFiles := make(map[string]struct{})
	seenDirs := make(map[string]struct{})
	entries := make([]indexedFilePath, 0, 256)
	truncated := false

	addPath := func(rel string, untracked bool) bool {
		if rel == "" || rel == "." {
			return true
		}
		if _, dup := seenFiles[rel]; dup {
			return true
		}
		if len(entries) >= findFilesGitMaxEntries {
			truncated = true
			return false
		}
		seenFiles[rel] = struct{}{}
		entries = append(entries, makeIndexedFilePath(rel, false, untracked))
		// Derive unique parent directories in memory.
		for dir := path.Dir(rel); dir != "." && dir != "" && dir != "/"; dir = path.Dir(dir) {
			if _, exists := seenDirs[dir]; exists {
				break
			}
			if len(entries) >= findFilesGitMaxEntries {
				truncated = true
				return false
			}
			seenDirs[dir] = struct{}{}
			entries = append(entries, makeIndexedFilePath(dir, true, untracked))
		}
		return true
	}

	for _, raw := range splitNullTerminated(cachedOut) {
		norm := normalizeSlashRel(raw)
		if norm == "" {
			continue
		}
		if _, gone := deleted[norm]; gone {
			continue
		}
		if !addPath(norm, false) {
			break
		}
	}
	if !truncated {
		for _, raw := range splitNullTerminated(othersOut) {
			norm := normalizeSlashRel(raw)
			if norm == "" {
				continue
			}
			if !addPath(norm, true) {
				break
			}
		}
	}
	return entries, truncated, nil
}

func runGitLsFiles(ctx context.Context, root string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"-C", root, "ls-files"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	return cmd.Output()
}

func splitNullTerminated(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

func shouldSkipFindDir(name string) bool {
	if shouldSkipSearchDir(name) {
		return true
	}
	switch name {
	case ".venv", "__pycache__", ".git":
		return true
	default:
		return false
	}
}

func buildWalkFileIndex(ctx context.Context, root string) ([]indexedFilePath, bool, error) {
	entries := make([]indexedFilePath, 0, 256)
	truncated := false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			truncated = true
			return ctx.Err()
		}
		if walkErr != nil {
			return nil
		}
		if p == root {
			return nil
		}
		if d.IsDir() && shouldSkipFindDir(d.Name()) {
			return filepath.SkipDir
		}
		if len(entries) >= findFilesWalkMaxEntries {
			truncated = true
			return errSearchLimitReached
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		norm := normalizeSlashRel(rel)
		if norm == "" {
			return nil
		}
		entries = append(entries, makeIndexedFilePath(norm, d.IsDir(), false))
		return nil
	})
	if errors.Is(err, errSearchLimitReached) || errors.Is(err, context.DeadlineExceeded) {
		err = nil
	}
	return entries, truncated, err
}

func normalizeSlashRel(raw string) string {
	s := filepath.ToSlash(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "./")
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return ""
	}
	return s
}

func makeIndexedFilePath(rel string, isDir, isUntracked bool) indexedFilePath {
	lastSlash := strings.LastIndexByte(rel, '/')
	baseStart := 0
	if lastSlash >= 0 {
		baseStart = lastSlash + 1
	}
	hidden := false
	for seg := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(seg, ".") && len(seg) > 1 {
			hidden = true
			break
		}
	}
	return indexedFilePath{
		relPath:     rel,
		lowerPath:   strings.ToLower(rel),
		baseStart:   baseStart,
		depth:       strings.Count(rel, "/"),
		isDir:       isDir,
		isUntracked: isUntracked,
		isHidden:    hidden,
	}
}

func normalizeBoostPathSet(paths []string, roots []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	limit := min(len(paths), findFilesMaxBoostPaths)
	out := make(map[string]bool, limit)
	for _, raw := range paths[:limit] {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if filepath.IsAbs(trimmed) {
			canon := pathutil.Canonicalize(trimmed)
			for _, root := range roots {
				if rel, err := filepath.Rel(root, canon); err == nil && !strings.HasPrefix(rel, "..") {
					if norm := normalizeSlashRel(rel); norm != "" {
						out[norm] = true
					}
					break
				}
			}
			continue
		}
		if norm := normalizeSlashRel(trimmed); norm != "" {
			out[norm] = true
		}
	}
	return out
}

func hasUpperRune(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

func queryTargetsHidden(query string) bool {
	if strings.HasPrefix(query, ".") {
		return true
	}
	return strings.Contains(query, "/.")
}

// scoreFilePathMatch applies smart-case FZF-style ranking:
// exact basename > basename prefix > segment/camelCase boundary > subsequence,
// returning UTF-16 code-unit match indices for frontend highlight rendering.
func scoreFilePathMatch(item indexedFilePath, queryRunes []rune, caseSensitive bool) (int32, []uint32, bool) {
	targetStr := item.lowerPath
	if caseSensitive {
		targetStr = item.relPath
	}
	origRunes := []rune(item.relPath)
	targetRunes := []rune(targetStr)
	if len(queryRunes) > len(targetRunes) {
		return 0, nil, false
	}

	// Map each rune index to its UTF-16 code-unit offset in item.relPath.
	utf16Offsets := make([]uint32, len(origRunes))
	var u16 uint32
	for i, r := range origRunes {
		utf16Offsets[i] = u16
		u16 += uint32(utf16.RuneLen(r))
	}

	baseRuneStart := len([]rune(item.relPath[:item.baseStart]))
	baseTarget := targetRunes[baseRuneStart:]

	// Exact basename match.
	if slices.Equal(baseTarget, queryRunes) {
		indices := make([]uint32, len(queryRunes))
		for i := range queryRunes {
			indices[i] = utf16Offsets[baseRuneStart+i]
		}
		return 10_000, indices, true
	}

	// Basename prefix match.
	if len(queryRunes) < len(baseTarget) && slices.Equal(baseTarget[:len(queryRunes)], queryRunes) {
		indices := make([]uint32, len(queryRunes))
		for i := range queryRunes {
			indices[i] = utf16Offsets[baseRuneStart+i]
		}
		return 8_000 - int32(len(baseTarget)-len(queryRunes)), indices, true
	}

	// Try matching strictly inside the basename first; if that fails, match full path.
	if score, indices, ok := matchSubsequence(origRunes, targetRunes, utf16Offsets, queryRunes, baseRuneStart, baseRuneStart); ok {
		return score + 1_200, indices, true
	}
	return matchSubsequence(origRunes, targetRunes, utf16Offsets, queryRunes, 0, baseRuneStart)
}

func matchSubsequence(origRunes, targetRunes []rune, utf16Offsets []uint32, queryRunes []rune, startIdx, baseRuneStart int) (int32, []uint32, bool) {
	// Greedy forward pass preferring boundary matches.
	matchedPos := make([]int, 0, len(queryRunes))
	ti := startIdx
	for _, qr := range queryRunes {
		found := -1
		firstAny := -1
		for j := ti; j < len(targetRunes); j++ {
			if targetRunes[j] != qr {
				continue
			}
			if firstAny == -1 {
				firstAny = j
			}
			if isWordBoundary(origRunes, j) || (len(matchedPos) > 0 && j == matchedPos[len(matchedPos)-1]+1) {
				found = j
				break
			}
		}
		if found == -1 {
			found = firstAny
		}
		if found == -1 {
			return 0, nil, false
		}
		matchedPos = append(matchedPos, found)
		ti = found + 1
	}

	var score int32 = 2_000
	indices := make([]uint32, len(matchedPos))
	prev := -2
	for k, pos := range matchedPos {
		indices[k] = utf16Offsets[pos]
		if pos == prev+1 {
			score += 45 // consecutive match bonus
		} else if prev >= 0 {
			score -= int32(min(pos-prev-1, 30)) // gap penalty
		}
		if isWordBoundary(origRunes, pos) {
			score += 80
		}
		if pos >= baseRuneStart {
			score += 35
		}
		prev = pos
	}
	if matchedPos[0] == baseRuneStart {
		score += 120
	}
	score -= int32(len(targetRunes) / 4)
	return score, indices, true
}

func isWordBoundary(runes []rune, idx int) bool {
	if idx <= 0 {
		return true
	}
	prev := runes[idx-1]
	cur := runes[idx]
	if prev == '/' || prev == '_' || prev == '-' || prev == '.' || prev == ' ' {
		return true
	}
	return unicode.IsLower(prev) && unicode.IsUpper(cur)
}
