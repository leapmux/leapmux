package service

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/coder/quartz"
	"golang.org/x/sync/errgroup"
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
	findFilesCacheMaxRoots  = 1 + findFilesMaxExtraRoots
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
	clock      quartz.Clock
	mu         sync.Mutex
	clockN     uint64
	generation uint64
	slots      chan struct{}
	roots      map[string]*cachedRootIndex
	group      singleflight.Group
	buildFn    func(ctx context.Context, root string) (*cachedRootIndex, error)
}

func newFilePathIndexCache(clock quartz.Clock) *filePathIndexCache {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &filePathIndexCache{
		clock: clock,
		slots: make(chan struct{}, 4),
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
	c.generation++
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

func (c *filePathIndexCache) put(entry *cachedRootIndex, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != generation {
		return
	}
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
	}

	limit := int(r.GetLimit())
	if limit <= 0 {
		limit = defaultFindFilesLimit
	}
	if limit > maxFindFilesLimit {
		limit = maxFindFilesLimit
	}

	openSet := normalizeBoostPathSet(r.GetOpenPaths(), primaryRoot)
	changedSet := normalizeBoostPathSet(r.GetChangedPaths(), primaryRoot)

	query := strings.TrimSpace(r.GetQuery())
	includeDirs := r.GetIncludeDirs() || r.GetDirectoriesOnly()
	includeHidden := r.GetIncludeHidden() || queryTargetsHidden(query)

	cache := svc.fileFinder
	type rootResult struct {
		rootIndex uint32
		index     *cachedRootIndex
	}
	indexedRoots := make([]rootResult, len(roots))
	var group errgroup.Group
	for i, spec := range roots {
		group.Go(func() error {
			idx, err := svc.loadRootFileIndex(ctx, cache, spec.path)
			if err == nil {
				indexedRoots[i] = rootResult{rootIndex: spec.rootIndex, index: idx}
			}
			return err
		})
	}
	anyTruncated := group.Wait() != nil
	if ctx.Err() != nil {
		return
	}
	var totalIndexed uint32
	var usedGitAny bool

	type scoredEntry struct {
		entry     indexedFilePath
		absolute  string
		rootIndex uint32
		score     int32
		isOpen    bool
		isChanged bool
	}

	smartCaseSensitive := hasUpperRune(query)
	queryRunes := []rune(query)
	if !smartCaseSensitive {
		queryRunes = []rune(strings.ToLower(query))
	}

	compare := func(a, b scoredEntry) int {
		if n := cmp.Compare(b.score, a.score); n != 0 {
			return n
		}
		if n := cmp.Compare(a.entry.depth, b.entry.depth); n != 0 {
			return n
		}
		if n := cmp.Compare(a.rootIndex, b.rootIndex); n != 0 {
			return n
		}
		return strings.Compare(a.entry.relPath, b.entry.relPath)
	}
	// Keep a sorted list of at most 100 hits. Most candidates cost one comparison.
	matches := make([]scoredEntry, 0, limit)
	// A parent index can omit a nested root's files, for example when the
	// parent hides dot directories. Only suppress hits we actually kept.
	retained := make(map[string]bool)
	for _, rr := range indexedRoots {
		if rr.index == nil {
			continue
		}
		totalIndexed += uint32(len(rr.index.entries))
		anyTruncated = anyTruncated || rr.index.truncated
		usedGitAny = usedGitAny || rr.index.usedGit
		root := rr.index.root
		for _, item := range rr.index.entries {
			if item.isDir && !includeDirs || !item.isDir && r.GetDirectoriesOnly() || item.isHidden && !includeHidden {
				continue
			}
			var score int32
			if len(queryRunes) == 0 {
				score = int32(100 - item.depth*4)
				if !item.isDir {
					score += 20
				}
			} else {
				var ok bool
				score, _, ok = scoreFilePathMatch(item, queryRunes, smartCaseSensitive, false)
				if !ok {
					continue
				}
				score -= int32(item.depth * 3)
				if rr.rootIndex == 0 {
					score += 10
				}
			}
			var isOpen, isChanged bool
			var absolute string
			if len(openSet)+len(changedSet) > 0 {
				absolute = filepath.Join(root, filepath.FromSlash(item.relPath))
				isOpen, isChanged = openSet[absolute], changedSet[absolute]
			}
			if isOpen {
				if len(queryRunes) == 0 {
					score += 400
				} else {
					score += 180
				}
			}
			if isChanged {
				if len(queryRunes) == 0 {
					score += 250
				} else {
					score += 120
				}
			}
			hit := scoredEntry{entry: item, rootIndex: rr.rootIndex, score: score, isOpen: isOpen, isChanged: isChanged}
			if len(matches) == limit && compare(hit, matches[limit-1]) >= 0 {
				continue
			}
			if len(roots) > 1 {
				if absolute == "" {
					absolute = filepath.Join(root, filepath.FromSlash(item.relPath))
				}
				if retained[absolute] {
					continue
				}
				hit.absolute = absolute
				retained[absolute] = true
				if len(matches) == limit {
					delete(retained, matches[limit-1].absolute)
				}
			}
			pos, _ := slices.BinarySearchFunc(matches, hit, compare)
			if len(matches) == limit {
				matches = matches[:limit-1]
			}
			matches = slices.Insert(matches, pos, hit)
		}
	}
	out := make([]*leapmuxv1.FoundFileEntry, len(matches))
	for i, m := range matches {
		var indices []uint32
		if len(queryRunes) > 0 {
			_, indices, _ = scoreFilePathMatch(m.entry, queryRunes, smartCaseSensitive, true)
		}
		out[i] = &leapmuxv1.FoundFileEntry{
			Path:         m.entry.relPath,
			IsDir:        m.entry.isDir,
			Score:        m.score,
			MatchIndices: indices,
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
	cache.mu.Lock()
	generation := cache.generation
	cache.mu.Unlock()
	ch := cache.group.DoChan(strconv.FormatUint(generation, 10)+":"+root, func() (any, error) {
		if cached, ok := cache.get(root); ok {
			return cached, nil
		}
		cache.slots <- struct{}{}
		defer func() { <-cache.slots }()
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
		cache.put(built, generation)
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

	// Git only supports --recurse-submodules for tracked files. Visit
	// initialized gitlinks explicitly so all three lists cover the same tree.
	var visit func(string, string) error
	visit = func(dir, prefix string) error {
		var tracked, others, deleted []string
		var cutTracked, cutOthers, cutDeleted bool
		g, readCtx := errgroup.WithContext(ctx)
		remaining := findFilesGitMaxEntries - len(entries)
		g.Go(func() error {
			var err error
			tracked, cutTracked, err = readGitPaths(readCtx, dir, remaining, "--stage")
			return err
		})
		g.Go(func() error {
			var err error
			others, cutOthers, err = readGitPaths(readCtx, dir, remaining, "--others", "--exclude-standard")
			return err
		})
		g.Go(func() error {
			var err error
			deleted, cutDeleted, err = readGitPaths(readCtx, dir, remaining, "--deleted")
			return err
		})
		if err := g.Wait(); err != nil {
			return err
		}
		truncated = truncated || cutTracked || cutDeleted || cutOthers
		gone := make(map[string]bool, len(deleted))
		for _, rel := range deleted {
			gone[rel] = true
		}
		for _, row := range tracked {
			header, rel, ok := strings.Cut(row, "\t")
			if !ok {
				return errors.New("missing path in the Git index")
			}
			if gone[rel] {
				continue
			}
			if strings.HasPrefix(header, "160000 ") {
				child := filepath.Join(dir, filepath.FromSlash(rel))
				if _, err := os.Lstat(filepath.Join(child, ".git")); err == nil {
					if err := visit(child, prefix+rel+"/"); err != nil {
						return err
					}
				}
			} else if !addPath(prefix+rel, false) {
				return nil
			}
		}
		for _, rel := range others {
			if !addPath(prefix+rel, true) {
				return nil
			}
		}
		return nil
	}
	err := visit(root, "")
	return entries, truncated, err
}

func readGitPaths(ctx context.Context, root string, limit int, args ...string) ([]string, bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "ls-files", "-z"}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err = cmd.Start(); err != nil {
		return nil, false, err
	}
	reader := bufio.NewReader(stdout)
	var paths []string
	for {
		raw, readErr := reader.ReadString(0)
		if errors.Is(readErr, io.EOF) && raw == "" {
			return paths, false, cmd.Wait()
		}
		if readErr != nil {
			cancel()
			return nil, false, errors.Join(readErr, cmd.Wait())
		}
		if len(paths) >= limit {
			cancel()
			_ = cmd.Wait()
			return paths, true, nil
		}
		paths = append(paths, raw[:len(raw)-1])
	}
}

// shouldSkipFindDir reports the directories of tools and build outputs. Only the
// walk of a folder without Git needs the list, because Git leaves out the ignored files.
func shouldSkipFindDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", "dist", "build", "target", ".venv", "__pycache__":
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
			return fs.SkipAll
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
	if errors.Is(err, context.DeadlineExceeded) {
		err = nil
	}
	return entries, truncated, err
}

func normalizeSlashRel(raw string) string {
	s := filepath.ToSlash(raw)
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

// normalizeBoostPathSet returns the absolute paths in the spelling that the
// index gives its entries: a resolved root, then the names below it. It
// resolves only the parent directory. The index lists a symlinked file under the
// name of the link, so the target of the link would match no entry.
func normalizeBoostPathSet(paths []string, primary string) map[string]bool {
	out := make(map[string]bool)
	for _, raw := range paths[:min(len(paths), findFilesMaxBoostPaths)] {
		if raw == "" {
			continue
		}
		if !filepath.IsAbs(raw) {
			raw = filepath.Join(primary, raw)
		}
		dir, name := filepath.Split(filepath.Clean(raw))
		out[filepath.Join(pathutil.CanonicalizeAbsent(dir), name)] = true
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
func scoreFilePathMatch(item indexedFilePath, queryRunes []rune, caseSensitive, highlight bool) (int32, []uint32, bool) {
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
	var utf16Offsets []uint32
	if highlight {
		utf16Offsets = make([]uint32, len(origRunes))
		var u16 uint32
		for i, r := range origRunes {
			utf16Offsets[i] = u16
			u16 += uint32(utf16.RuneLen(r))
		}

	}
	baseRuneStart := len([]rune(item.relPath[:item.baseStart]))
	baseTarget := targetRunes[baseRuneStart:]

	// Exact basename match.
	if slices.Equal(baseTarget, queryRunes) {
		var indices []uint32
		if highlight {
			indices = make([]uint32, len(queryRunes))
		}
		for i := range indices {
			indices[i] = utf16Offsets[baseRuneStart+i]
		}
		return 10_000, indices, true
	}

	// Basename prefix match.
	if len(queryRunes) < len(baseTarget) && slices.Equal(baseTarget[:len(queryRunes)], queryRunes) {
		var indices []uint32
		if highlight {
			indices = make([]uint32, len(queryRunes))
		}
		for i := range indices {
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
	// The earliest match always leaves the longest suffix for later
	// characters. Reward boundaries in the score without skipping matches.
	var indices []uint32
	if utf16Offsets != nil {
		indices = make([]uint32, len(queryRunes))
	}
	score := int32(2000)
	ti, prev := startIdx, -2
	for k, qr := range queryRunes {
		for ti < len(targetRunes) && targetRunes[ti] != qr {
			ti++
		}
		if ti == len(targetRunes) {
			return 0, nil, false
		}
		pos := ti
		ti++
		if indices != nil {
			indices[k] = utf16Offsets[pos]
		}
		if k == 0 && pos == baseRuneStart {
			score += 120
		}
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
