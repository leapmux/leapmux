package codeindex

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	binaryProbeBytes = 8192
	maxWalkedEntries = 200_000
)

// LineMatch is one verified match inside a source file on disk.
type LineMatch struct {
	RootPath      string
	RelPath       string
	AbsPath       string
	Language      string
	FileSizeBytes uint64
	MtimeMs       int64
	Line          uint32
	Column        uint32
	StartByte     uint64
	EndByte       uint64
	LineText      string
	MatchStart    int // byte offset within LineText
	MatchEnd      int // byte offset within LineText
	ContextBefore []string
	ContextAfter  []string
	TotalInFile   uint32
}

// ScanOptions configures live parallel scanning or disk verification of a root.
type ScanOptions struct {
	RootPath        string
	IncludeGlobs    []string
	ExcludeGlobs    []string
	Languages       []string
	IncludeHidden   bool
	NoIgnore        bool
	MaxFileBytes    uint64
	ContextLines    int
	MaxMatches      int
	MaxPerFile      int
	MatchMode       LineMatcher
	FileFilter      func(content string) bool
	CollectAllFiles bool // when true with nil MatchMode, enumerates matching file paths (for glob)
	// BinaryNulOnly restricts binary detection to NUL bytes (for legacy SearchFiles compatibility with non-UTF-8 text files).
	BinaryNulOnly bool
	// PathFilter optionally filters slash-separated relative paths during scanning
	// (used by GlobFiles for literal and case-folded matching parity).
	PathFilter func(slashRel string) bool
}

// ScanResult holds verified file matches and scan diagnostics.
type ScanResult struct {
	LineMatches        []LineMatch
	MatchedPaths       []string
	ScannedFiles       uint32
	ScannedBytes       uint64
	SkippedBinaryFiles uint32
	SkippedLargeFiles  uint32
	Truncated          bool
}

// LineMatcher tests a single line (UTF-8) and returns the first match byte span
// [start, end) within the line plus ok=true if matched.
type LineMatcher interface {
	FindLineMatch(line string) (start, end int, ok bool)
}

// LiteralMatcher performs literal substring matching (case-sensitive or folded,
// optional whole-word boundaries).
type LiteralMatcher struct {
	Needle        string
	CaseSensitive bool
	WholeWord     bool
}

func (m LiteralMatcher) FindLineMatch(line string) (int, int, bool) {
	start, end := analyze.FindLiteralSpan(line, m.Needle, m.CaseSensitive, m.WholeWord)
	if start < 0 {
		return 0, 0, false
	}
	return start, end, true
}

// RegexMatcher matches lines using a compiled regular expression with optional Unicode whole-word boundaries.
type RegexMatcher struct {
	Re        *regexp.Regexp
	WholeWord bool
}

func (m RegexMatcher) FindLineMatch(line string) (int, int, bool) {
	if m.Re == nil {
		return 0, 0, false
	}
	if !m.WholeWord {
		loc := m.Re.FindStringIndex(line)
		if loc == nil {
			return 0, 0, false
		}
		return loc[0], loc[1], true
	}
	for _, loc := range m.Re.FindAllStringIndex(line, -1) {
		if analyze.IsWordBoundary(line, loc[0], loc[1]) {
			return loc[0], loc[1], true
		}
	}
	return 0, 0, false
}

// MultiMatcher matches the earliest positive literal or regex match span on a line.
type MultiMatcher struct {
	Literals []LiteralMatcher
	Regexes  []RegexMatcher
}

// FindLineMatch returns the earliest match span among all positive sub-matchers.
func (m MultiMatcher) FindLineMatch(line string) (int, int, bool) {
	bestStart, bestEnd := -1, -1
	for _, lit := range m.Literals {
		if s, e, ok := lit.FindLineMatch(line); ok {
			if bestStart < 0 || s < bestStart {
				bestStart, bestEnd = s, e
			}
		}
	}
	for _, rx := range m.Regexes {
		if s, e, ok := rx.FindLineMatch(line); ok {
			if bestStart < 0 || s < bestStart {
				bestStart, bestEnd = s, e
			}
		}
	}
	if bestStart < 0 {
		return 0, 0, false
	}
	return bestStart, bestEnd, true
}

// BuildExprMatchers compiles a parsed boolean query AST into a file-level
// predicate and a line-level positive matcher using literal/regex semantics
// (never docindex Snowball stemming) respecting caseSensitive and wholeWord.
func BuildExprMatchers(expr *query.Node, caseSensitive, wholeWord bool) (func(string) bool, LineMatcher, error) {
	if expr == nil {
		return nil, nil, errors.New("query is required")
	}
	compiledRegexes := make(map[*query.Node]RegexMatcher)
	var positives MultiMatcher
	seenLit := make(map[string]struct{})
	var walk func(n *query.Node, negated bool) error
	walk = func(n *query.Node, negated bool) error {
		if n == nil {
			return nil
		}
		switch n.Kind {
		case query.NodeNot:
			if len(n.Children) > 0 {
				return walk(n.Children[0], !negated)
			}
			return nil
		case query.NodeTerm, query.NodePhrase:
			if !negated && n.Value != "" {
				if _, dup := seenLit[n.Value]; !dup {
					seenLit[n.Value] = struct{}{}
					positives.Literals = append(positives.Literals, LiteralMatcher{
						Needle:        n.Value,
						CaseSensitive: caseSensitive,
						WholeWord:     wholeWord,
					})
				}
			}
			return nil
		case query.NodeRegex:
			if _, err := regexp.Compile(n.Value); err != nil {
				return err
			}
			pat := n.Value
			if !caseSensitive {
				pat = "(?i)" + pat
			}
			re, err := regexp.Compile(pat)
			if err != nil {
				return err
			}
			rm := RegexMatcher{Re: re, WholeWord: wholeWord}
			compiledRegexes[n] = rm
			if !negated {
				positives.Regexes = append(positives.Regexes, rm)
			}
			return nil
		default:
			for _, ch := range n.Children {
				if err := walk(ch, negated); err != nil {
					return err
				}
			}
			return nil
		}
	}
	if err := walk(expr, false); err != nil {
		return nil, nil, err
	}
	if len(positives.Literals) == 0 && len(positives.Regexes) == 0 {
		return nil, nil, errors.New("query requires at least one positive search term or regex")
	}

	var evalFile func(content string, n *query.Node) bool
	evalFile = func(content string, n *query.Node) bool {
		if n == nil {
			return true
		}
		switch n.Kind {
		case query.NodeAnd:
			for _, ch := range n.Children {
				if !evalFile(content, ch) {
					return false
				}
			}
			return true
		case query.NodeOr:
			for _, ch := range n.Children {
				if evalFile(content, ch) {
					return true
				}
			}
			return false
		case query.NodeNot:
			if len(n.Children) == 0 {
				return true
			}
			return !evalFile(content, n.Children[0])
		case query.NodeTerm, query.NodePhrase:
			if n.Value == "" {
				return true
			}
			s, _ := analyze.FindLiteralSpan(content, n.Value, caseSensitive, wholeWord)
			return s >= 0
		case query.NodeRegex:
			rm, ok := compiledRegexes[n]
			if !ok {
				return false
			}
			_, _, matched := rm.FindLineMatch(content)
			return matched
		default:
			return true
		}
	}

	// Single leaf term/phrase/regex needs no separate whole-file pass.
	if expr.Kind == query.NodeTerm || expr.Kind == query.NodePhrase {
		return nil, positives.Literals[0], nil
	}
	if expr.Kind == query.NodeRegex {
		return nil, positives.Regexes[0], nil
	}
	return func(content string) bool { return evalFile(content, expr) }, positives, nil
}

// ReadTextFile reads a regular file safely (no symlinks, capped at maxBytes),
// performs an 8 KiB binary check with UTF-16 LE/BE BOM decoding, and returns
// normalized UTF-8 content.
func ReadTextFile(absPath string, maxBytes uint64) (content []byte, fi os.FileInfo, skippedBinary bool, skippedLarge bool, err error) {
	return readTextFileWithMode(absPath, maxBytes, false)
}

func readTextFileWithMode(absPath string, maxBytes uint64, binaryNulOnly bool) (content []byte, fi os.FileInfo, skippedBinary bool, skippedLarge bool, err error) {
	if maxBytes == 0 {
		maxBytes = contracts.SearchMaxIndexedCodeFileBytes
	}
	f, info, openErr := regularfile.Open(absPath)
	if openErr != nil {
		return nil, nil, false, false, openErr
	}
	defer func() { _ = f.Close() }()

	if uint64(info.Size()) > maxBytes {
		return nil, info, false, true, nil
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if readErr != nil {
		return nil, info, false, false, readErr
	}
	if uint64(len(raw)) > maxBytes {
		return nil, info, false, true, nil
	}
	decoded, isBin := decodeTextOrBinaryWithMode(raw, binaryNulOnly)
	if isBin {
		return nil, info, true, false, nil
	}
	return decoded, info, false, false, nil
}

// DecodeTextOrBinary checks the first 8 KiB for UTF-16 BOM or binary NUL/invalid
// UTF-8 sequences. UTF-16 LE/BE files with BOM are decoded to UTF-8.
func DecodeTextOrBinary(raw []byte) ([]byte, bool) {
	return decodeTextOrBinaryWithMode(raw, false)
}

func decodeTextOrBinaryWithMode(raw []byte, nulOnly bool) ([]byte, bool) {
	if len(raw) == 0 {
		return raw, false
	}
	// Check UTF-16 LE / BE BOM before NUL byte test because UTF-16 text contains NULs.
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16(raw[2:], binary.LittleEndian), false
	}
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		return decodeUTF16(raw[2:], binary.BigEndian), false
	}
	// Strip UTF-8 BOM if present.
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	probe := raw
	if len(probe) > binaryProbeBytes {
		probe = probe[:binaryProbeBytes]
		// Back off any truncated multi-byte rune at the 8 KiB slice boundary.
		for len(probe) > 0 && !utf8.RuneStart(probe[len(probe)-1]) {
			probe = probe[:len(probe)-1]
		}
		if len(probe) > 0 && !utf8.Valid(probe) {
			// Trim the last potentially incomplete rune start byte.
			r, _ := utf8.DecodeLastRune(probe)
			if r == utf8.RuneError {
				probe = probe[:len(probe)-1]
			}
		}
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return nil, true
	}
	if utf8.Valid(probe) {
		return raw, false
	}
	if nulOnly {
		return []byte(strings.ToValidUTF8(string(raw), "\ufffd")), false
	}
	// Non-UTF-8 files without NUL bytes may be legacy Latin-1/ISO-8859-1 source
	// files or binary data without NULs. Reject when control bytes exceed 5% or
	// invalid UTF-8 bytes exceed 15% of the probe; otherwise sanitize invalid
	// sequences to U+FFFD so line search and indexing remain UTF-8 safe.
	controlBytes := 0
	invalidBytes := 0
	for i := 0; i < len(probe); {
		b := probe[i]
		if b < 0x09 || (b >= 0x0E && b <= 0x1F) {
			controlBytes++
		}
		if b < utf8.RuneSelf {
			i++
			continue
		}
		r, sz := utf8.DecodeRune(probe[i:])
		if r == utf8.RuneError && sz == 1 {
			invalidBytes++
			i++
			continue
		}
		i += sz
	}
	if controlBytes*20 > len(probe) || invalidBytes*100 > len(probe)*15 {
		return nil, true
	}
	return []byte(strings.ToValidUTF8(string(raw), "\ufffd")), false
}

func decodeUTF16(b []byte, order binary.ByteOrder) []byte {
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := range n {
		u16[i] = order.Uint16(b[i*2:])
	}
	runes := utf16.Decode(u16)
	var out bytes.Buffer
	out.Grow(len(runes))
	for _, r := range runes {
		out.WriteRune(r)
	}
	return out.Bytes()
}

// EnumerateFiles lists all eligible relative file paths under rootPath, using
// git ls-files for Git checkouts (respecting .gitignore unless noIgnore=true)
// and a pure-Go layered .gitignore walker for non-Git roots.
// Never follows directory symlinks or escapes rootPath.
func EnumerateFiles(ctx context.Context, rootPath string, includeHidden, noIgnore bool) ([]string, bool, error) {
	canonRoot := pathutil.Canonicalize(rootPath)
	info, err := os.Stat(canonRoot)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		return []string{filepath.Base(canonRoot)}, false, nil
	}

	// Prefer Git ls-files when inside a Git worktree (handles nested .gitignore,
	// global gitignore, .git/info/exclude, and tracked files inside ignored dirs).
	if paths, ok := enumerateViaGit(ctx, canonRoot, includeHidden, noIgnore); ok {
		return paths, false, nil
	}
	return enumerateViaWalk(ctx, canonRoot, includeHidden, noIgnore)
}

func enumerateViaGit(ctx context.Context, canonRoot string, includeHidden, noIgnore bool) ([]string, bool) {
	wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot)
	if err != nil || wt.TopLevel == "" {
		return nil, false
	}
	return enumerateViaGitKnownRepo(ctx, canonRoot, includeHidden, noIgnore)
}

func enumerateViaGitKnownRepo(ctx context.Context, canonRoot string, includeHidden, noIgnore bool) ([]string, bool) {
	args := []string{"-C", canonRoot, "ls-files", "--cached", "--others", "-z"}
	if !noIgnore {
		args = append(args, "--exclude-standard")
	}
	cmd := gitutil.NewGitCmd(ctx, args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	parts := bytes.Split(out, []byte{0})
	paths := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	dirCache := newDirContainmentCache(canonRoot)
	for _, raw := range parts {
		if len(raw) == 0 {
			continue
		}
		rel := filepath.ToSlash(string(raw))
		if rel == "" || strings.HasPrefix(rel, "../") {
			continue
		}
		if !includeHidden && hasHiddenSegment(rel) {
			continue
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		// Filter out unstaged-deleted tracked files, symlinks, and gitlinks.
		absPath := filepath.Join(canonRoot, filepath.FromSlash(rel))
		if _, ok := lstatContainedRegularFile(canonRoot, absPath, dirCache); !ok {
			continue
		}
		seen[rel] = struct{}{}
		paths = append(paths, rel)
	}
	return paths, true
}

func enumerateViaWalk(ctx context.Context, canonRoot string, includeHidden, noIgnore bool) ([]string, bool, error) {
	baseMatcher := &GitIgnoreMatcher{}
	if !noIgnore {
		baseMatcher.LoadIgnoreFile(filepath.Join(canonRoot, ".git", "info", "exclude"), "")
		baseMatcher.LoadIgnoreFile(filepath.Join(canonRoot, ".gitignore"), "")
	}
	dirMatchers := map[string]*GitIgnoreMatcher{
		canonRoot: baseMatcher,
	}

	var paths []string
	walked := 0
	truncated := false
	err := filepath.WalkDir(canonRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return nil
		}
		walked++
		if walked > maxWalkedEntries {
			truncated = true
			return filepath.SkipAll
		}
		if p == canonRoot {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == ".hg" || name == ".svn" || (!noIgnore && name == "node_modules") {
				return filepath.SkipDir
			}
			if !includeHidden && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
		}
		// Never follow symlinks (neither directory symlinks nor file symlinks).
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(canonRoot, p)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		parentDir := filepath.Dir(p)
		parentMatcher := dirMatchers[parentDir]
		if parentMatcher == nil {
			parentMatcher = baseMatcher
		}
		if !noIgnore && parentMatcher.isIgnoredWalked(slashRel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			m := parentMatcher
			if !noIgnore {
				giPath := filepath.Join(p, ".gitignore")
				if _, statErr := os.Stat(giPath); statErr == nil {
					m = parentMatcher.Clone()
					m.LoadIgnoreFile(giPath, slashRel)
				}
			}
			dirMatchers[p] = m
			return nil
		}
		if !includeHidden && strings.HasPrefix(name, ".") {
			return nil
		}
		paths = append(paths, slashRel)
		return nil
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return nil, truncated, err
	}
	return paths, truncated, nil
}

func hasHiddenSegment(slashRel string) bool {
	for seg := range strings.SplitSeq(slashRel, "/") {
		if strings.HasPrefix(seg, ".") && seg != "." && seg != ".." {
			return true
		}
	}
	return false
}

// ScanRoot performs a capped parallel scan of rootPath (or a single file),
// respecting .gitignore, include/exclude globs, language filters, and symlink
// containment, without silent 16 KiB line truncation.
func ScanRoot(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	filter, err := compilePathFilter(opts.IncludeGlobs, opts.ExcludeGlobs, opts.Languages)
	if err != nil {
		return ScanResult{}, err
	}
	return scanRootWithFilter(ctx, opts, filter)
}

func scanRootWithFilter(ctx context.Context, opts ScanOptions, filter compiledPathFilter) (ScanResult, error) {
	canonRoot := pathutil.Canonicalize(opts.RootPath)
	info, err := os.Stat(canonRoot)
	if err != nil {
		return ScanResult{}, err
	}

	var relFiles []string
	var truncated bool
	singleFile := !info.IsDir()
	if singleFile {
		relFiles = []string{filepath.Base(canonRoot)}
	} else {
		relFiles, truncated, err = EnumerateFiles(ctx, canonRoot, opts.IncludeHidden, opts.NoIgnore)
		if err != nil {
			return ScanResult{}, err
		}
	}

	// Filter paths by include/exclude globs, custom path filter, and language.
	filtered := make([]string, 0, len(relFiles))
	for _, rel := range relFiles {
		if !filter.matches(rel) {
			continue
		}
		if opts.PathFilter != nil && !opts.PathFilter(rel) {
			continue
		}
		filtered = append(filtered, rel)
	}

	if opts.CollectAllFiles && opts.MatchMode == nil {
		res := ScanResult{Truncated: truncated}
		maxM := opts.MaxMatches
		if maxM > 0 && len(filtered) > maxM {
			res.MatchedPaths = filtered[:maxM]
			res.Truncated = true
		} else {
			res.MatchedPaths = filtered
		}
		res.ScannedFiles = uint32(len(filtered))
		return res, nil
	}

	return VerifyFiles(ctx, canonRoot, singleFile, filtered, opts, truncated)
}

// VerifyFiles scans a candidate list of relative paths in parallel with
// capped concurrency min(8, GOMAXPROCS), verifying every match against the
// current bytes on disk.
func VerifyFiles(ctx context.Context, canonRoot string, singleFile bool, relFiles []string, opts ScanOptions, preTruncated bool) (ScanResult, error) {
	res := ScanResult{Truncated: preTruncated}
	if len(relFiles) == 0 || opts.MatchMode == nil {
		return res, nil
	}

	workers := min(len(relFiles), min(8, max(1, runtime.GOMAXPROCS(0))))

	maxMatches := opts.MaxMatches
	maxPerFile := opts.MaxPerFile
	if maxPerFile <= 0 {
		maxPerFile = 50
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes == 0 {
		maxBytes = contracts.SearchMaxIndexedCodeFileBytes
	}

	var (
		mu            sync.Mutex
		matches       []LineMatch
		scannedFiles  atomic.Uint32
		scannedBytes  atomic.Uint64
		skippedBinary atomic.Uint32
		skippedLarge  atomic.Uint32
		limitReached  atomic.Bool
		idxCh         = make(chan int, min(len(relFiles), workers*4))
		wg            sync.WaitGroup
	)

	dirCache := newDirContainmentCache(canonRoot)

	workerFn := func() {
		defer wg.Done()
		for idx := range idxCh {
			if ctx.Err() != nil || limitReached.Load() {
				continue
			}
			rel := relFiles[idx]
			absPath := canonRoot
			if !singleFile {
				absPath = filepath.Join(canonRoot, filepath.FromSlash(rel))
				// Enforce strict containment inside canonRoot (reject symlink escape).
				if _, ok := lstatContainedRegularFile(canonRoot, absPath, dirCache); !ok {
					continue
				}
			}
			content, fi, isBin, isLarge, readErr := readTextFileWithMode(absPath, maxBytes, opts.BinaryNulOnly)
			if readErr != nil {
				continue
			}
			if isBin {
				skippedBinary.Add(1)
				continue
			}
			if isLarge {
				skippedLarge.Add(1)
				continue
			}
			scannedFiles.Add(1)
			scannedBytes.Add(uint64(len(content)))

			fileMatches := scanContentLines(canonRoot, rel, absPath, content, fi, opts.FileFilter, opts.MatchMode, opts.ContextLines, maxPerFile)
			if len(fileMatches) == 0 {
				continue
			}
			mu.Lock()
			for _, m := range fileMatches {
				if maxMatches > 0 && len(matches) >= maxMatches {
					limitReached.Store(true)
					break
				}
				matches = append(matches, m)
			}
			mu.Unlock()
		}
	}

	wg.Add(workers)
	for range workers {
		go workerFn()
	}
	for i := range relFiles {
		if ctx.Err() != nil || limitReached.Load() {
			break
		}
		idxCh <- i
	}
	close(idxCh)
	wg.Wait()

	// Deterministic ordering by relative path then line number.
	slices.SortFunc(matches, func(a, b LineMatch) int {
		if c := strings.Compare(a.RelPath, b.RelPath); c != 0 {
			return c
		}
		if a.Line != b.Line {
			if a.Line < b.Line {
				return -1
			}
			return 1
		}
		return int(a.Column) - int(b.Column)
	})

	res.LineMatches = matches
	res.ScannedFiles = scannedFiles.Load()
	res.ScannedBytes = scannedBytes.Load()
	res.SkippedBinaryFiles = skippedBinary.Load()
	res.SkippedLargeFiles = skippedLarge.Load()
	if limitReached.Load() {
		res.Truncated = true
	}
	return res, ctx.Err()
}

func scanContentLines(rootPath, relPath, absPath string, content []byte, fi os.FileInfo, fileFilter func(string) bool, matcher LineMatcher, contextLines, maxPerFile int) []LineMatch {
	if len(content) == 0 {
		return nil
	}
	text := string(content)
	if fileFilter != nil && !fileFilter(text) {
		return nil
	}
	rawLines := strings.Split(text, "\n")
	lang := DetectLanguage(relPath)
	var fileSize uint64
	var mtimeMs int64
	if fi != nil {
		fileSize = uint64(fi.Size())
		mtimeMs = fi.ModTime().UnixMilli()
	}

	var out []LineMatch
	var totalInFile uint32
	byteOffset := uint64(0)
	for i, rawLine := range rawLines {
		lineLenWithNL := uint64(len(rawLine) + 1)
		cleanLine := strings.TrimSuffix(rawLine, "\r")
		if s, e, ok := matcher.FindLineMatch(cleanLine); ok {
			totalInFile++
			if len(out) < maxPerFile {
				var before, after []string
				if contextLines > 0 {
					startCtx := max(0, i-contextLines)
					for j := startCtx; j < i; j++ {
						before = append(before, strings.TrimSuffix(rawLines[j], "\r"))
					}
					endCtx := min(len(rawLines)-1, i+contextLines)
					for j := i + 1; j <= endCtx; j++ {
						after = append(after, strings.TrimSuffix(rawLines[j], "\r"))
					}
				}
				col := uint32(utf8.RuneCountInString(cleanLine[:s])) + 1
				out = append(out, LineMatch{
					RootPath:      rootPath,
					RelPath:       relPath,
					AbsPath:       absPath,
					Language:      lang,
					FileSizeBytes: fileSize,
					MtimeMs:       mtimeMs,
					Line:          uint32(i + 1),
					Column:        col,
					StartByte:     byteOffset + uint64(s),
					EndByte:       byteOffset + uint64(e),
					LineText:      cleanLine,
					MatchStart:    s,
					MatchEnd:      e,
					ContextBefore: before,
					ContextAfter:  after,
				})
			}
		}
		byteOffset += lineLenWithNL
	}
	for i := range out {
		out[i].TotalInFile = totalInFile
	}
	return out
}

type dirContainmentCache struct {
	canonRoot string
	prefix    string
	mu        sync.RWMutex
	dirs      map[string]bool
}

func newDirContainmentCache(canonRoot string) *dirContainmentCache {
	sep := string(filepath.Separator)
	return &dirContainmentCache{
		canonRoot: canonRoot,
		prefix:    strings.TrimRight(canonRoot, sep) + sep,
		dirs:      map[string]bool{canonRoot: true},
	}
}

func (c *dirContainmentCache) isDirContained(dir string) bool {
	c.mu.RLock()
	ok, cached := c.dirs[dir]
	c.mu.RUnlock()
	if cached {
		return ok
	}
	resolved, err := filepath.EvalSymlinks(dir)
	contained := false
	if err == nil {
		resolved = filepath.Clean(resolved)
		contained = resolved == c.canonRoot || strings.HasPrefix(resolved, c.prefix)
	}
	c.mu.Lock()
	c.dirs[dir] = contained
	c.mu.Unlock()
	return contained
}

func lstatContainedRegularFile(canonRoot, candidate string, cache *dirContainmentCache) (os.FileInfo, bool) {
	linfo, err := os.Lstat(candidate)
	if err != nil || !linfo.Mode().IsRegular() {
		return nil, false
	}
	parentDir := filepath.Dir(candidate)
	if cache != nil {
		if !cache.isDirContained(parentDir) {
			return nil, false
		}
		return linfo, true
	}
	resolved, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return nil, false
	}
	resolved = filepath.Clean(resolved)
	sep := string(filepath.Separator)
	if resolved != canonRoot && !strings.HasPrefix(resolved, strings.TrimRight(canonRoot, sep)+sep) {
		return nil, false
	}
	return linfo, true
}

type compiledGlob struct {
	hasSlash bool
	fn       func(string) bool
}

type compiledPathFilter struct {
	incGlobs []compiledGlob
	excGlobs []compiledGlob
	langSet  map[string]struct{}
}

func compilePathFilter(includeGlobs, excludeGlobs, languages []string) (compiledPathFilter, error) {
	incGlobs, err := compileGlobs(includeGlobs)
	if err != nil {
		return compiledPathFilter{}, err
	}
	excGlobs, err := compileGlobs(excludeGlobs)
	if err != nil {
		return compiledPathFilter{}, err
	}
	var langSet map[string]struct{}
	if len(languages) > 0 {
		langSet = make(map[string]struct{}, len(languages))
		for _, l := range languages {
			if trimmed := strings.ToLower(strings.TrimSpace(l)); trimmed != "" {
				langSet[trimmed] = struct{}{}
			}
		}
	}
	return compiledPathFilter{
		incGlobs: incGlobs,
		excGlobs: excGlobs,
		langSet:  langSet,
	}, nil
}

func (f compiledPathFilter) matches(slashRel string) bool {
	return passesPathFilters(slashRel, f.incGlobs, f.excGlobs, f.langSet)
}

func compileGlobs(patterns []string) ([]compiledGlob, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	out := make([]compiledGlob, 0, len(patterns))
	for _, raw := range patterns {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		fn, err := CompileGlobPattern(trimmed)
		if err != nil {
			return nil, err
		}
		out = append(out, compiledGlob{
			hasSlash: strings.Contains(filepath.ToSlash(trimmed), "/"),
			fn:       fn,
		})
	}
	return out, nil
}

func passesPathFilters(slashRel string, incGlobs, excGlobs []compiledGlob, langSet map[string]struct{}) bool {
	base := slashRel
	if _, after, ok := strings.CutLast(slashRel, "/"); ok {
		base = after
	}
	if len(incGlobs) > 0 {
		matched := false
		for _, g := range incGlobs {
			if g.fn(slashRel) || (!g.hasSlash && g.fn(base)) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, g := range excGlobs {
		if g.fn(slashRel) || (!g.hasSlash && g.fn(base)) {
			return false
		}
	}
	if len(langSet) > 0 {
		lang := DetectLanguage(slashRel)
		if _, ok := langSet[lang]; !ok {
			return false
		}
	}
	return true
}

// DetectLanguage maps common source file extensions/basenames to canonical lowercase language tokens.
func DetectLanguage(relPath string) string {
	base := strings.ToLower(filepath.Base(relPath))
	switch base {
	case "dockerfile":
		return "dockerfile"
	case "makefile", "gnumakefile":
		return "makefile"
	case "cmakelists.txt":
		return "cmake"
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "ts"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "js"
	case ".jsx":
		return "jsx"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".rb":
		return "ruby"
	case ".php":
		return "php"
	case ".swift":
		return "swift"
	case ".sh", ".bash", ".zsh":
		return "shell"
	case ".sql":
		return "sql"
	case ".proto":
		return "proto"
	case ".md", ".mdx":
		return "markdown"
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".xml", ".svg":
		return "xml"
	case ".html", ".htm":
		return "html"
	case ".css", ".scss", ".less":
		return "css"
	default:
		return strings.TrimPrefix(ext, ".")
	}
}
