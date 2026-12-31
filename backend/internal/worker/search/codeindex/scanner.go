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
	CollectAllFiles bool // when true with nil MatchMode, enumerates matching file paths (for glob)
	// PathFilter optionally filters slash-separated relative paths during scanning
	// (used by GlobFiles for literal and case-folded matching parity).
	PathFilter func(slashRel string) bool
}

// ScanResult holds verified file matches and scan diagnostics.
type ScanResult struct {
	Matches            []LineMatch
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
	if m.Needle == "" {
		return 0, 0, false
	}
	haystack := line
	needle := m.Needle
	if !m.CaseSensitive {
		haystack = strings.ToLower(line)
		needle = strings.ToLower(m.Needle)
	}
	offset := 0
	for offset <= len(haystack)-len(needle) {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return 0, 0, false
		}
		absStart := offset + idx
		absEnd := absStart + len(needle)
		if absEnd > len(line) {
			return 0, 0, false
		}
		if !m.WholeWord || isWordBoundaryMatch(line, absStart, absEnd) {
			return absStart, absEnd, true
		}
		offset = absStart + 1
	}
	return 0, 0, false
}

// RegexMatcher matches lines using a compiled regular expression.
type RegexMatcher struct {
	Re *regexp.Regexp
}

func (m RegexMatcher) FindLineMatch(line string) (int, int, bool) {
	if m.Re == nil {
		return 0, 0, false
	}
	loc := m.Re.FindStringIndex(line)
	if loc == nil {
		return 0, 0, false
	}
	return loc[0], loc[1], true
}

func isWordBoundaryMatch(s string, start, end int) bool {
	isWord := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
	}
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWord(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if isWord(r) {
			return false
		}
	}
	return true
}

// ReadTextFile reads a regular file safely (no symlinks, bounded by maxBytes),
// performs an 8 KiB binary check with UTF-16 LE/BE BOM decoding, and returns
// normalized UTF-8 content.
func ReadTextFile(absPath string, maxBytes uint64) (content []byte, fi os.FileInfo, skippedBinary bool, skippedLarge bool, err error) {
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
	decoded, isBin := DecodeTextOrBinary(raw)
	if isBin {
		return nil, info, true, false, nil
	}
	return decoded, info, false, false, nil
}

// DecodeTextOrBinary checks the first 8 KiB for UTF-16 BOM or binary NUL/invalid
// UTF-8 sequences. UTF-16 LE/BE files with BOM are decoded to UTF-8.
func DecodeTextOrBinary(raw []byte) ([]byte, bool) {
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
		if !noIgnore && parentMatcher.IsIgnored(slashRel, d.IsDir()) {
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

// ScanRoot performs a bounded parallel scan of rootPath (or a single file),
// respecting .gitignore, include/exclude globs, language filters, and symlink
// containment, without silent 16 KiB line truncation.
func ScanRoot(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	canonRoot := pathutil.Canonicalize(opts.RootPath)
	info, err := os.Stat(canonRoot)
	if err != nil {
		return ScanResult{}, err
	}

	incGlobs, err := compileGlobs(opts.IncludeGlobs)
	if err != nil {
		return ScanResult{}, err
	}
	excGlobs, err := compileGlobs(opts.ExcludeGlobs)
	if err != nil {
		return ScanResult{}, err
	}
	langSet := make(map[string]struct{}, len(opts.Languages))
	for _, l := range opts.Languages {
		if trimmed := strings.ToLower(strings.TrimSpace(l)); trimmed != "" {
			langSet[trimmed] = struct{}{}
		}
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
		if !passesPathFilters(rel, incGlobs, excGlobs, langSet) {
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
// bounded concurrency min(8, GOMAXPROCS), verifying every match against the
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
				if !isStrictlyContained(canonRoot, absPath) {
					continue
				}
			}
			content, fi, isBin, isLarge, readErr := ReadTextFile(absPath, maxBytes)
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

			fileMatches := scanContentLines(canonRoot, rel, absPath, content, fi, opts.MatchMode, opts.ContextLines, maxPerFile)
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

	res.Matches = matches
	res.ScannedFiles = scannedFiles.Load()
	res.ScannedBytes = scannedBytes.Load()
	res.SkippedBinaryFiles = skippedBinary.Load()
	res.SkippedLargeFiles = skippedLarge.Load()
	if limitReached.Load() {
		res.Truncated = true
	}
	return res, ctx.Err()
}

func scanContentLines(rootPath, relPath, absPath string, content []byte, fi os.FileInfo, matcher LineMatcher, contextLines, maxPerFile int) []LineMatch {
	if len(content) == 0 {
		return nil
	}
	text := string(content)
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

func isStrictlyContained(canonRoot, candidate string) bool {
	// Reject symlinks on the file itself via Lstat; also check real parent path
	// does not escape canonRoot through an intermediate symlinked directory.
	linfo, err := os.Lstat(candidate)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return false
	}
	resolved = pathutil.Canonicalize(resolved)
	if resolved == canonRoot {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(resolved, strings.TrimRight(canonRoot, sep)+sep)
}

type compiledGlob struct {
	hasSlash bool
	fn       func(string) bool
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
