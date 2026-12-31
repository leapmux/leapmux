package codeindex

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/util/pathutil"
)

// SearchRootOptions configures an adaptive search across one or more roots.
type SearchRootOptions struct {
	Roots               []string
	ActiveWorkingDir    string
	QueryText           string
	Regex               bool
	CaseSensitive       bool
	WholeWord           bool
	IncludeGlobs        []string
	ExcludeGlobs        []string
	Languages           []string
	IncludeHidden       bool
	NoIgnore            bool
	MaxFileBytes        uint64
	ContextLines        int
	MaxMatches          int
	MaxPerFile          int
	IncludeAllWorktrees bool
}

// CodeMatchResult is one disk-verified code search hit with optional duplicate
// worktree collapsing metadata.
type CodeMatchResult struct {
	LineMatch
	DuplicateSummary string
	CommonGitDir     string
}

// MultiRootResult aggregates verified hits and diagnostics across roots.
type MultiRootResult struct {
	Matches            []CodeMatchResult
	ScannedFiles       uint32
	SkippedBinaryFiles uint32
	SkippedLargeFiles  uint32
	Truncated          bool
}

// SearchRoots searches one or more canonical roots using the adaptive trigram
// index when available (and compatible with flags) or the parallel live scanner
// otherwise, automatically promoting slow/large roots and collapsing identical
// linked-worktree hits when IncludeAllWorktrees is false.
func (s *Store) SearchRoots(ctx context.Context, opts SearchRootOptions) (MultiRootResult, error) {
	matcher, literals, err := buildMatcherAndLiterals(opts.QueryText, opts.Regex, opts.CaseSensitive, opts.WholeWord)
	if err != nil {
		return MultiRootResult{}, err
	}

	incGlobs, err := compileGlobs(opts.IncludeGlobs)
	if err != nil {
		return MultiRootResult{}, err
	}
	excGlobs, err := compileGlobs(opts.ExcludeGlobs)
	if err != nil {
		return MultiRootResult{}, err
	}
	langSet := make(map[string]struct{}, len(opts.Languages))
	for _, l := range opts.Languages {
		if trimmed := strings.ToLower(strings.TrimSpace(l)); trimmed != "" {
			langSet[trimmed] = struct{}{}
		}
	}

	// Order active working directory first so duplicate-worktree collapsing prefers it.
	canonActive := ""
	if opts.ActiveWorkingDir != "" {
		canonActive = pathutil.Canonicalize(opts.ActiveWorkingDir)
	}
	roots := deduplicateRoots(opts.Roots, canonActive)

	var out MultiRootResult
	// Track (commonGitDir, relPath, contentHash) -> index in out.Matches for worktree collapsing.
	type dupKey struct {
		commonDir string
		relPath   string
		line      uint32
		lineHash  uint64
	}
	dupIndex := make(map[dupKey]int)
	dupWorktrees := make(map[int]map[string]struct{})

	for _, root := range roots {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		info, statErr := os.Stat(root)
		if statErr != nil {
			continue
		}

		commonDir := root
		if info.IsDir() {
			if wt, wtErr := gitutil.QueryWorktreePaths(ctx, root); wtErr == nil && wt.CommonDir != "" {
				commonDir = pathutil.Canonicalize(wt.CommonDir)
			}
		}

		scanOpts := ScanOptions{
			RootPath:      root,
			IncludeGlobs:  opts.IncludeGlobs,
			ExcludeGlobs:  opts.ExcludeGlobs,
			Languages:     opts.Languages,
			IncludeHidden: opts.IncludeHidden,
			NoIgnore:      opts.NoIgnore,
			MaxFileBytes:  opts.MaxFileBytes,
			ContextLines:  opts.ContextLines,
			MaxMatches:    opts.MaxMatches,
			MaxPerFile:    opts.MaxPerFile,
			MatchMode:     matcher,
		}

		var rootRes ScanResult
		usedIndex := false
		if info.IsDir() && !opts.NoIgnore && !opts.IncludeHidden && s.isRootIndexed(ctx, root) {
			if candPaths, ok, idxErr := s.queryIndexedCandidates(ctx, root, literals, incGlobs, excGlobs, langSet); idxErr == nil && ok {
				usedIndex = true
				rootRes, err = VerifyFiles(ctx, root, false, candPaths, scanOpts, false)
				if err != nil && !errors.Is(err, context.Canceled) {
					return out, err
				}
			}
		}

		if !usedIndex {
			started := time.Now()
			rootRes, err = ScanRoot(ctx, scanOpts)
			if err != nil && !errors.Is(err, context.Canceled) {
				return out, err
			}
			elapsedMs := time.Since(started).Milliseconds()
			if info.IsDir() && !opts.NoIgnore && !opts.IncludeHidden &&
				(elapsedMs > int64(contracts.SearchCodePromoteScanMs) ||
					int(rootRes.ScannedFiles) > contracts.SearchCodePromoteFileCount ||
					rootRes.ScannedBytes > uint64(contracts.SearchCodePromoteBytes)) {
				s.schedulePromotion(root)
			}
		}

		out.ScannedFiles += rootRes.ScannedFiles
		out.SkippedBinaryFiles += rootRes.SkippedBinaryFiles
		out.SkippedLargeFiles += rootRes.SkippedLargeFiles
		if rootRes.Truncated {
			out.Truncated = true
		}

		for _, m := range rootRes.Matches {
			if !opts.IncludeAllWorktrees && commonDir != root {
				k := dupKey{
					commonDir: commonDir,
					relPath:   m.RelPath,
					line:      m.Line,
					lineHash:  hashString64(m.LineText),
				}
				if existingIdx, ok := dupIndex[k]; ok {
					if out.Matches[existingIdx].RootPath != m.RootPath {
						if dupWorktrees[existingIdx] == nil {
							dupWorktrees[existingIdx] = make(map[string]struct{})
						}
						dupWorktrees[existingIdx][m.RootPath] = struct{}{}
					}
					continue
				}
				dupIndex[k] = len(out.Matches)
			}
			out.Matches = append(out.Matches, CodeMatchResult{
				LineMatch:    m,
				CommonGitDir: commonDir,
			})
		}
	}

	for idx, wtSet := range dupWorktrees {
		n := len(wtSet)
		if n == 1 {
			out.Matches[idx].DuplicateSummary = "+1 other worktree"
		} else if n > 1 {
			out.Matches[idx].DuplicateSummary = fmt.Sprintf("+%d other worktrees", n)
		}
	}
	return out, nil
}

// PromoteRoot indexes (or reconciles) a canonical root into search-code.db
// with Git-blob deduplication across linked worktrees and Git smudge attribute
// guards.
func (s *Store) PromoteRoot(ctx context.Context, rootPath string) error {
	canonRoot := pathutil.Canonicalize(rootPath)
	s.mu.RLock()
	w := s.writer
	owner := s.ownerUserID
	paused := s.paused
	quota := s.codeQuota
	s.mu.RUnlock()
	if w == nil || owner == "" || paused {
		return nil
	}

	commonDir := canonRoot
	gitDir := ""
	isGit := 0
	var gitBlobOIDs map[string]string
	var smudgePaths map[string]struct{}

	if wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot); err == nil && wt.CommonDir != "" {
		commonDir = pathutil.Canonicalize(wt.CommonDir)
		gitDir = pathutil.Canonicalize(wt.GitDir)
		isGit = 1
		gitBlobOIDs = queryGitBlobOIDs(ctx, canonRoot)
		if len(gitBlobOIDs) > 0 {
			smudgePaths = queryGitSmudgeAttrPaths(ctx, canonRoot, gitBlobOIDs)
		}
	}

	files, _, err := EnumerateFiles(ctx, canonRoot, false, false)
	if err != nil {
		return err
	}

	// Detect dirty/modified tracked paths in one git status call so clean
	// tracked blobs without smudge attrs can safely share "git:<oid>".
	dirtyPaths := make(map[string]struct{})
	if isGit == 1 {
		dirtyPaths = queryGitDirtyPaths(ctx, canonRoot)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w = s.writer
	s.mu.RUnlock()
	if w == nil {
		return nil
	}

	nowMs := time.Now().UnixMilli()
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Upsert code_repos row.
	var repoID int64
	err = tx.QueryRowContext(ctx, `SELECT repo_id FROM code_repos WHERE common_git_dir = ?`, commonDir).Scan(&repoID)
	if errors.Is(err, sql.ErrNoRows) {
		res, insErr := tx.ExecContext(ctx, `
			INSERT INTO code_repos (common_git_dir, is_git, last_used_ms, approx_bytes)
			VALUES (?, ?, ?, 0)`, commonDir, isGit, nowMs)
		if insErr != nil {
			return insErr
		}
		repoID, err = res.LastInsertId()
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		_, _ = tx.ExecContext(ctx, `UPDATE code_repos SET last_used_ms = ? WHERE repo_id = ?`, nowMs, repoID)
	}

	// Load existing entries for this worktree so unchanged files skip re-reading.
	type existingEntry struct {
		entryID   int64
		blobID    int64
		mtimeNs   int64
		sizeBytes int64
	}
	existing := make(map[string]existingEntry)
	eRows, err := tx.QueryContext(ctx, `SELECT entry_id, rel_path, blob_id, mtime_ns, size_bytes FROM code_entries WHERE worktree = ?`, canonRoot)
	if err != nil {
		return err
	}
	for eRows.Next() {
		var rel string
		var e existingEntry
		if eRows.Scan(&e.entryID, &rel, &e.blobID, &e.mtimeNs, &e.sizeBytes) == nil {
			existing[rel] = e
		}
	}
	if err := eRows.Err(); err != nil {
		_ = eRows.Close()
		return err
	}
	_ = eRows.Close()

	seenRel := make(map[string]struct{}, len(files))
	var approxBytes int64
	for _, rel := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		absPath := filepath.Join(canonRoot, filepath.FromSlash(rel))
		if !isStrictlyContained(canonRoot, absPath) {
			continue
		}
		linfo, lerr := os.Lstat(absPath)
		if lerr != nil || !linfo.Mode().IsRegular() || uint64(linfo.Size()) > contracts.SearchMaxIndexedCodeFileBytes {
			continue
		}
		seenRel[rel] = struct{}{}
		mtimeNs := linfo.ModTime().UnixNano()
		sizeBytes := linfo.Size()
		approxBytes += sizeBytes

		if prev, ok := existing[rel]; ok && prev.mtimeNs == mtimeNs && prev.sizeBytes == sizeBytes {
			continue
		}

		// Determine content_key: share "git:<oid>" ONLY when file is clean tracked
		// AND has NO Git smudge/ident/working-tree-encoding attribute set.
		oid := gitBlobOIDs[rel]
		_, isDirty := dirtyPaths[rel]
		_, hasSmudge := smudgePaths[rel]
		canShareGitBlob := oid != "" && !isDirty && !hasSmudge

		var contentKey string
		var blobID int64
		var needIndexBlob bool
		var decoded []byte

		if canShareGitBlob {
			contentKey = "git:" + oid
			if err := tx.QueryRowContext(ctx, `SELECT blob_id FROM code_blobs WHERE repo_id = ? AND content_key = ?`, repoID, contentKey).Scan(&blobID); err == nil {
				// Reuse existing indexed blob from another linked worktree!
				needIndexBlob = false
			} else {
				var isBin, isLarge bool
				decoded, _, isBin, isLarge, err = ReadTextFile(absPath, contracts.SearchMaxIndexedCodeFileBytes)
				if err != nil || isBin || isLarge {
					delete(seenRel, rel)
					continue
				}
				needIndexBlob = true
			}
		} else {
			var isBin, isLarge bool
			decoded, _, isBin, isLarge, err = ReadTextFile(absPath, contracts.SearchMaxIndexedCodeFileBytes)
			if err != nil || isBin || isLarge {
				delete(seenRel, rel)
				continue
			}
			contentKey = fmt.Sprintf("disk:%016x:%d", hashBytes64(decoded), len(decoded))
			if err := tx.QueryRowContext(ctx, `SELECT blob_id FROM code_blobs WHERE repo_id = ? AND content_key = ?`, repoID, contentKey).Scan(&blobID); err == nil {
				needIndexBlob = false
			} else {
				needIndexBlob = true
			}
		}

		if needIndexBlob {
			text := string(decoded)
			cjkBigrams := analyze.CJKBigramTokens(text)
			hasCJK := 0
			if len(cjkBigrams) > 0 {
				hasCJK = 1
			}
			ins, err := tx.ExecContext(ctx, `
				INSERT INTO code_blobs (repo_id, content_key, byte_len, has_cjk, ref_count)
				VALUES (?, ?, ?, ?, 0)`, repoID, contentKey, len(decoded), hasCJK)
			if err != nil {
				return err
			}
			blobID, err = ins.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO file_trigrams (rowid, text) VALUES (?, ?)`, blobID, text); err != nil {
				return err
			}
			if hasCJK == 1 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO file_cjk_bigrams (rowid, bigrams) VALUES (?, ?)`, blobID, strings.Join(cjkBigrams, " ")); err != nil {
					return err
				}
			}
		}

		dirtyFlag := 0
		if isDirty {
			dirtyFlag = 1
		}
		if prev, ok := existing[rel]; ok {
			if prev.blobID != blobID {
				_, _ = tx.ExecContext(ctx, `UPDATE code_blobs SET ref_count = ref_count - 1 WHERE blob_id = ?`, prev.blobID)
				_, _ = tx.ExecContext(ctx, `UPDATE code_blobs SET ref_count = ref_count + 1 WHERE blob_id = ?`, blobID)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE code_entries SET blob_id = ?, mtime_ns = ?, size_bytes = ?, is_dirty = ?
				WHERE entry_id = ?`, blobID, mtimeNs, sizeBytes, dirtyFlag, prev.entryID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE code_blobs SET ref_count = ref_count + 1 WHERE blob_id = ?`, blobID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO code_entries (repo_id, worktree, rel_path, blob_id, mtime_ns, size_bytes, is_dirty)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, repoID, canonRoot, rel, blobID, mtimeNs, sizeBytes, dirtyFlag); err != nil {
				return err
			}
		}
	}

	// Remove entries that no longer exist on disk.
	for rel, prev := range existing {
		if _, ok := seenRel[rel]; ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM code_entries WHERE entry_id = ?`, prev.entryID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE code_blobs SET ref_count = ref_count - 1 WHERE blob_id = ?`, prev.blobID); err != nil {
			return err
		}
	}
	if err := gcUnreferencedBlobsTx(ctx, tx); err != nil {
		return err
	}
	_, _ = tx.ExecContext(ctx, `UPDATE code_repos SET approx_bytes = ?, last_used_ms = ? WHERE repo_id = ?`, approxBytes, nowMs, repoID)
	_ = writeCodeMeta(ctx, tx, "last_reconciled_ms", strconv.FormatInt(nowMs, 10))
	if err := tx.Commit(); err != nil {
		return err
	}

	if isGit == 1 && gitDir != "" {
		s.watchGitMetadata(canonRoot, gitDir, commonDir)
	}
	s.clearWorktreeDirty(canonRoot)
	return s.evictToQuotaLocked(ctx, w, quota)
}

func (s *Store) isRootIndexed(ctx context.Context, canonRoot string) bool {
	s.mu.RLock()
	r := s.reader
	s.mu.RUnlock()
	if r == nil {
		return false
	}
	var cnt int
	return r.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_entries WHERE worktree = ? LIMIT 1`, canonRoot).Scan(&cnt) == nil && cnt > 0
}

// queryIndexedCandidates narrows candidate relative paths in canonRoot using
// file_trigrams (AND-joined distinct 3-rune trigrams, never phrases on detail=none)
// or file_cjk_bigrams (for 2-rune CJK/Hangul queries), after reconciling if the
// 3-fd Git metadata watcher flagged the worktree dirty and running concurrent
// session reconciliation (git status for Git repos, parallel Lstat/dir-walk for
// non-Git roots).
func (s *Store) queryIndexedCandidates(
	ctx context.Context,
	canonRoot string,
	literals []string,
	incGlobs, excGlobs []compiledGlob,
	langSet map[string]struct{},
) ([]string, bool, error) {
	s.mu.RLock()
	r := s.reader
	paused := s.paused
	s.mu.RUnlock()
	if r == nil {
		return nil, false, nil
	}

	var isGit int
	if err := r.QueryRowContext(ctx, `
		SELECT r.is_git
		FROM code_entries e
		JOIN code_repos r ON r.repo_id = e.repo_id
		WHERE e.worktree = ? LIMIT 1`, canonRoot).Scan(&isGit); err != nil {
		return nil, false, nil
	}

	if isGit == 1 {
		s.ensureGitWatch(ctx, r, canonRoot)
		if s.isWorktreeDirty(canonRoot) {
			if paused {
				return nil, false, nil
			}
			if err := s.PromoteRoot(ctx, canonRoot); err != nil {
				return nil, false, nil
			}
		}
	}

	// Build trigram or CJK-bigram SQL filter from required literals.
	triExpr := buildTrigramANDQuery(literals)
	cjkExpr := buildCJKBigramANDQuery(literals)
	if triExpr == "" && cjkExpr == "" {
		// Query has no required 3-rune trigram or 2-rune CJK bigram (e.g. 2-char ASCII "io" or ".*");
		// fall back to full live parallel scan so recall stays 100%.
		return nil, false, nil
	}

	// Run search-session reconciliation concurrently with the FTS5 candidate lookup.
	type sessionDiff struct {
		addedOrModified []string
		deleted         map[string]struct{}
		needPromote     bool
	}
	diffCh := make(chan sessionDiff, 1)
	go func() {
		if isGit == 1 {
			var dirty []string
			for dirtyRel := range queryGitDirtyPaths(ctx, canonRoot) {
				if hasHiddenSegment(dirtyRel) {
					continue
				}
				dirty = append(dirty, dirtyRel)
			}
			diffCh <- sessionDiff{addedOrModified: dirty}
			return
		}
		addedOrMod, deleted, needPromote := reconcileNonGitRoot(ctx, r, canonRoot)
		diffCh <- sessionDiff{
			addedOrModified: addedOrMod,
			deleted:         deleted,
			needPromote:     needPromote,
		}
	}()

	var rows *sql.Rows
	var err error
	if triExpr != "" && cjkExpr != "" {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.rel_path
			FROM code_entries e
			JOIN file_trigrams t ON t.rowid = e.blob_id
			JOIN file_cjk_bigrams c ON c.rowid = e.blob_id
			WHERE e.worktree = ? AND file_trigrams MATCH ? AND file_cjk_bigrams MATCH ?`,
			canonRoot, triExpr, cjkExpr)
	} else if triExpr != "" {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.rel_path
			FROM code_entries e
			JOIN file_trigrams t ON t.rowid = e.blob_id
			WHERE e.worktree = ? AND file_trigrams MATCH ?`,
			canonRoot, triExpr)
	} else {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.rel_path
			FROM code_entries e
			JOIN file_cjk_bigrams c ON c.rowid = e.blob_id
			WHERE e.worktree = ? AND file_cjk_bigrams MATCH ?`,
			canonRoot, cjkExpr)
	}
	if err != nil {
		<-diffCh
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()

	var cands []string
	seen := make(map[string]struct{})
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			<-diffCh
			return nil, false, err
		}
		if passesPathFilters(rel, incGlobs, excGlobs, langSet) {
			cands = append(cands, rel)
			seen[rel] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		<-diffCh
		return nil, false, err
	}

	diff := <-diffCh
	if len(diff.deleted) > 0 && len(cands) > 0 {
		filtered := cands[:0]
		for _, rel := range cands {
			if _, gone := diff.deleted[rel]; !gone {
				filtered = append(filtered, rel)
			}
		}
		cands = filtered
	}
	for _, rel := range diff.addedOrModified {
		if _, exists := seen[rel]; exists {
			continue
		}
		if passesPathFilters(rel, incGlobs, excGlobs, langSet) {
			seen[rel] = struct{}{}
			cands = append(cands, rel)
		}
	}
	if diff.needPromote && !paused {
		s.schedulePromotion(canonRoot)
	}
	return cands, true, nil
}

// reconcileNonGitRoot walks an indexed non-Git root and runs bounded parallel
// Lstat checks against stored (mtime_ns, size_bytes) metadata to detect added,
// modified, or deleted files without recursive fsnotify watches.
func reconcileNonGitRoot(ctx context.Context, r *sql.DB, canonRoot string) (addedOrModified []string, deleted map[string]struct{}, anyDiff bool) {
	type indexedStat struct {
		mtimeNs   int64
		sizeBytes int64
	}
	indexed := make(map[string]indexedStat)
	rows, err := r.QueryContext(ctx, `SELECT rel_path, mtime_ns, size_bytes FROM code_entries WHERE worktree = ?`, canonRoot)
	if err != nil {
		return nil, nil, false
	}
	for rows.Next() {
		var rel string
		var st indexedStat
		if rows.Scan(&rel, &st.mtimeNs, &st.sizeBytes) == nil {
			indexed[rel] = st
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, false
	}
	_ = rows.Close()

	diskPaths, _, walkErr := enumerateViaWalk(ctx, canonRoot, false, false)
	if walkErr != nil {
		return nil, nil, false
	}

	seen := make(map[string]struct{}, len(diskPaths))
	for _, rel := range diskPaths {
		seen[rel] = struct{}{}
	}

	workers := min(len(diskPaths), min(8, max(1, runtime.GOMAXPROCS(0))))
	if workers > 0 {
		var (
			mu    sync.Mutex
			idxCh = make(chan int, min(len(diskPaths), workers*4))
			wg    sync.WaitGroup
		)
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range idxCh {
					if ctx.Err() != nil {
						continue
					}
					rel := diskPaths[i]
					absPath := filepath.Join(canonRoot, filepath.FromSlash(rel))
					linfo, lerr := os.Lstat(absPath)
					if lerr != nil || !linfo.Mode().IsRegular() || uint64(linfo.Size()) > contracts.SearchMaxIndexedCodeFileBytes {
						continue
					}
					prev, existed := indexed[rel]
					if !existed || prev.mtimeNs != linfo.ModTime().UnixNano() || prev.sizeBytes != linfo.Size() {
						mu.Lock()
						addedOrModified = append(addedOrModified, rel)
						mu.Unlock()
					}
				}
			}()
		}
		for i := range diskPaths {
			if ctx.Err() != nil {
				break
			}
			idxCh <- i
		}
		close(idxCh)
		wg.Wait()
	}

	deleted = make(map[string]struct{})
	for rel := range indexed {
		if _, ok := seen[rel]; !ok {
			deleted[rel] = struct{}{}
		}
	}
	anyDiff = len(addedOrModified) > 0 || len(deleted) > 0
	return addedOrModified, deleted, anyDiff
}

// buildTrigramANDQuery splits each required literal (>= 3 runes) into distinct
// 3-rune trigrams joined with AND (never FTS5 phrase queries against detail='none').
func buildTrigramANDQuery(literals []string) string {
	seen := make(map[string]struct{})
	var tris []string
	for _, lit := range literals {
		runes := []rune(strings.ToLower(lit))
		if len(runes) < 3 {
			continue
		}
		for i := 0; i+3 <= len(runes); i++ {
			tri := string(runes[i : i+3])
			if _, ok := seen[tri]; ok {
				continue
			}
			seen[tri] = struct{}{}
			tris = append(tris, `"`+strings.ReplaceAll(tri, `"`, `""`)+`"`)
		}
	}
	return strings.Join(tris, " AND ")
}

func buildCJKBigramANDQuery(literals []string) string {
	seen := make(map[string]struct{})
	var bgs []string
	for _, lit := range literals {
		for _, bg := range analyze.CJKBigramTokens(lit) {
			if _, ok := seen[bg]; ok {
				continue
			}
			seen[bg] = struct{}{}
			bgs = append(bgs, `"`+strings.ReplaceAll(bg, `"`, `""`)+`"`)
		}
	}
	return strings.Join(bgs, " AND ")
}

// ExtractRequiredLiterals uses regexp/syntax to extract mandatory literal
// substrings that every string matching pattern must contain.
func ExtractRequiredLiterals(pattern string, isRegex bool) ([]string, error) {
	if !isRegex {
		if pattern == "" {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	re = re.Simplify()
	return collectRequiredLiterals(re), nil
}

func collectRequiredLiterals(re *syntax.Regexp) []string {
	if re == nil {
		return nil
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) > 0 {
			return []string{string(re.Rune)}
		}
		return nil
	case syntax.OpCapture:
		if len(re.Sub) == 1 {
			return collectRequiredLiterals(re.Sub[0])
		}
	case syntax.OpConcat:
		// Merge adjacent OpLiteral nodes so e.g. a+b literals concatenate where contiguous.
		var out []string
		var cur strings.Builder
		flush := func() {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		}
		for _, sub := range re.Sub {
			if sub.Op == syntax.OpLiteral && len(sub.Rune) > 0 {
				cur.WriteString(string(sub.Rune))
				continue
			}
			flush()
			out = append(out, collectRequiredLiterals(sub)...)
		}
		flush()
		return out
	case syntax.OpPlus:
		if len(re.Sub) == 1 {
			return collectRequiredLiterals(re.Sub[0])
		}
	case syntax.OpRepeat:
		if re.Min >= 1 && len(re.Sub) == 1 {
			return collectRequiredLiterals(re.Sub[0])
		}
	default:
	}
	return nil
}

func buildMatcherAndLiterals(queryText string, isRegex, caseSensitive, wholeWord bool) (LineMatcher, []string, error) {
	if queryText == "" {
		return nil, nil, errors.New("query is required")
	}
	if !isRegex {
		return LiteralMatcher{
			Needle:        queryText,
			CaseSensitive: caseSensitive,
			WholeWord:     wholeWord,
		}, []string{queryText}, nil
	}
	lits, err := ExtractRequiredLiterals(queryText, true)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid regular expression: %w", err)
	}
	expr := queryText
	if !caseSensitive {
		expr = "(?i)" + expr
	}
	if wholeWord {
		expr = `\b(?:` + expr + `)\b`
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid regular expression: %w", err)
	}
	return RegexMatcher{Re: re}, lits, nil
}

func (s *Store) schedulePromotion(canonRoot string) {
	if _, loaded := s.promoting.LoadOrStore(canonRoot, struct{}{}); loaded {
		return
	}
	go func() {
		defer s.promoting.Delete(canonRoot)
		select {
		case s.promoteSem <- struct{}{}:
			defer func() { <-s.promoteSem }()
		default:
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = s.PromoteRoot(ctx, canonRoot)
	}()
}

// reattachIndexedWatches restores 3-fd Git metadata watches for every indexed
// Git worktree when adopting an existing search-code.db across restarts, and
// marks any worktree dirty whose HEAD, index, or refs/heads changed since
// last_reconciled_ms.
func (s *Store) reattachIndexedWatches(ctx context.Context, db *sql.DB) {
	var lastRecMs int64
	if msStr := readCodeMeta(ctx, db, "last_reconciled_ms"); msStr != "" {
		if parsed, err := strconv.ParseInt(msStr, 10, 64); err == nil {
			lastRecMs = parsed
		}
	}
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT e.worktree
		FROM code_entries e
		JOIN code_repos r ON r.repo_id = e.repo_id
		WHERE r.is_git = 1`)
	if err != nil {
		return
	}
	var worktrees []string
	for rows.Next() {
		var wt string
		if rows.Scan(&wt) == nil && wt != "" {
			worktrees = append(worktrees, wt)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return
	}
	_ = rows.Close()
	for _, wt := range worktrees {
		s.attachGitWatchAndCheckStale(ctx, wt, lastRecMs)
	}
}

func (s *Store) ensureGitWatch(ctx context.Context, r *sql.DB, canonRoot string) {
	s.watchMu.Lock()
	watched := s.worktreeWatched[canonRoot]
	s.watchMu.Unlock()
	if watched {
		return
	}
	var lastRecMs int64
	if msStr := readCodeMeta(ctx, r, "last_reconciled_ms"); msStr != "" {
		if parsed, err := strconv.ParseInt(msStr, 10, 64); err == nil {
			lastRecMs = parsed
		}
	}
	s.attachGitWatchAndCheckStale(ctx, canonRoot, lastRecMs)
}

func (s *Store) attachGitWatchAndCheckStale(ctx context.Context, canonRoot string, lastRecMs int64) {
	wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot)
	if err != nil || wt.CommonDir == "" || wt.GitDir == "" {
		return
	}
	gitDir := pathutil.Canonicalize(wt.GitDir)
	commonDir := pathutil.Canonicalize(wt.CommonDir)
	s.watchGitMetadata(canonRoot, gitDir, commonDir)
	if gitMetadataModifiedSince(gitDir, commonDir, lastRecMs) {
		s.markWorktreeDirty(canonRoot)
	}
}

func gitMetadataModifiedSince(gitDir, commonDir string, lastRecMs int64) bool {
	if lastRecMs <= 0 {
		return true
	}
	for _, p := range []string{
		filepath.Join(gitDir, "HEAD"),
		filepath.Join(gitDir, "index"),
		filepath.Join(commonDir, "refs", "heads"),
	} {
		if info, err := os.Stat(p); err == nil && info.ModTime().UnixMilli() >= lastRecMs {
			return true
		}
	}
	if entries, err := os.ReadDir(filepath.Join(commonDir, "refs", "heads")); err == nil {
		for _, entry := range entries {
			if info, err := entry.Info(); err == nil && info.ModTime().UnixMilli() >= lastRecMs {
				return true
			}
		}
	}
	return false
}

// watchGitMetadata watches ONLY the 3 Git metadata paths (HEAD, index, refs/heads)
// for a promoted worktree — never recursive directory trees.
func (s *Store) watchGitMetadata(canonRoot, gitDir, commonDir string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watcher == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			return
		}
		s.watcher = w
		s.watchStop = make(chan struct{})
		s.watchDone = make(chan struct{})
		go s.runWatchLoop(w, s.watchStop, s.watchDone)
	}
	targets := []string{
		filepath.Join(gitDir, "HEAD"),
		filepath.Join(gitDir, "index"),
		filepath.Join(commonDir, "refs", "heads"),
	}
	for _, target := range targets {
		info, err := os.Stat(target)
		if err != nil {
			continue
		}
		wts, exists := s.watchedPaths[target]
		if !exists {
			if err := s.watcher.Add(target); err != nil {
				continue
			}
			wts = make(map[string]struct{})
			s.watchedPaths[target] = wts
		} else if !info.IsDir() {
			// Re-bind file targets (HEAD, index) to the current inode after atomic renames.
			_ = s.watcher.Remove(target)
			if err := s.watcher.Add(target); err != nil {
				delete(s.watchedPaths, target)
				continue
			}
		}
		wts[canonRoot] = struct{}{}
	}
	s.worktreeWatched[canonRoot] = true
}

func (s *Store) runWatchLoop(w *fsnotify.Watcher, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	for {
		select {
		case <-stopCh:
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			s.watchMu.Lock()
			if wts, found := s.watchedPaths[ev.Name]; found {
				for wt := range wts {
					s.dirtyWorktree[wt] = true
				}
				// kqueue/inotify drop watches on atomic rename/remove (e.g. git index.lock -> index).
				// Re-attach immediately if the replacement file exists, or clear watchedPaths so
				// the next watchGitMetadata call re-registers it.
				if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
					_ = w.Remove(ev.Name)
					if err := w.Add(ev.Name); err != nil {
						for wt := range wts {
							delete(s.worktreeWatched, wt)
						}
						delete(s.watchedPaths, ev.Name)
					}
				}
			}
			if wts, found := s.watchedPaths[filepath.Dir(ev.Name)]; found {
				for wt := range wts {
					s.dirtyWorktree[wt] = true
				}
			}
			s.watchMu.Unlock()
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
		}
	}
}

func (s *Store) unwatchWorktree(canonRoot string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	delete(s.dirtyWorktree, canonRoot)
	delete(s.worktreeWatched, canonRoot)
	for target, wts := range s.watchedPaths {
		delete(wts, canonRoot)
		if len(wts) == 0 {
			if s.watcher != nil {
				_ = s.watcher.Remove(target)
			}
			delete(s.watchedPaths, target)
		}
	}
}

func (s *Store) stopWatcher() {
	s.watchMu.Lock()
	w := s.watcher
	stopCh := s.watchStop
	doneCh := s.watchDone
	s.watcher = nil
	s.watchStop = nil
	s.watchDone = nil
	clear(s.watchedPaths)
	clear(s.worktreeWatched)
	clear(s.dirtyWorktree)
	s.watchMu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	if w != nil {
		_ = w.Close()
	}
	if doneCh != nil {
		<-doneCh
	}
}

func (s *Store) markWorktreeDirty(canonRoot string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	s.dirtyWorktree[canonRoot] = true
}

func (s *Store) isWorktreeDirty(canonRoot string) bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.dirtyWorktree[canonRoot]
}

func (s *Store) clearWorktreeDirty(canonRoot string) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	delete(s.dirtyWorktree, canonRoot)
}

// queryGitBlobOIDs returns map[slashRel]blobOID for tracked files via git ls-files -s -z.
func queryGitBlobOIDs(ctx context.Context, canonRoot string) map[string]string {
	cmd := gitutil.NewGitCmd(ctx, "-C", canonRoot, "ls-files", "-s", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	res := make(map[string]string)
	for rec := range bytes.SplitSeq(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tab := bytes.IndexByte(rec, '\t')
		if tab <= 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tab]))
		if len(meta) < 2 {
			continue
		}
		rel := filepath.ToSlash(string(rec[tab+1:]))
		res[rel] = meta[1]
	}
	return res
}

// queryGitSmudgeAttrPaths runs `git check-attr filter ident working-tree-encoding --stdin -z`
// so paths with smudge/encoding transforms never share raw Git blob OIDs.
func queryGitSmudgeAttrPaths(ctx context.Context, canonRoot string, blobOIDs map[string]string) map[string]struct{} {
	if len(blobOIDs) == 0 {
		return nil
	}
	var stdin bytes.Buffer
	for rel := range blobOIDs {
		stdin.WriteString(rel)
		stdin.WriteByte(0)
	}
	cmd := gitutil.NewGitCmd(ctx, "-C", canonRoot, "check-attr", "filter", "ident", "working-tree-encoding", "--stdin", "-z")
	cmd.Stdin = &stdin
	out, err := cmd.Output()
	if err != nil {
		// Fail safe: if check-attr fails, treat all paths as non-shareable so we hash disk bytes.
		all := make(map[string]struct{}, len(blobOIDs))
		for rel := range blobOIDs {
			all[rel] = struct{}{}
		}
		return all
	}
	// Format with -z is triples: <path>\0<attr>\0<info>\0
	fields := bytes.Split(out, []byte{0})
	smudge := make(map[string]struct{})
	for i := 0; i+2 < len(fields); i += 3 {
		rel := filepath.ToSlash(string(fields[i]))
		info := string(fields[i+2])
		if info != "unspecified" && info != "unset" && info != "" {
			smudge[rel] = struct{}{}
		}
	}
	return smudge
}

func queryGitDirtyPaths(ctx context.Context, canonRoot string) map[string]struct{} {
	var prefix string
	if wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot); err == nil && wt.TopLevel != "" {
		canonTop := pathutil.Canonicalize(wt.TopLevel)
		if relPrefix, relErr := filepath.Rel(canonTop, pathutil.Canonicalize(canonRoot)); relErr == nil {
			relPrefix = filepath.ToSlash(relPrefix)
			if relPrefix != "" && relPrefix != "." && !strings.HasPrefix(relPrefix, "..") {
				prefix = relPrefix + "/"
			}
		}
	}

	cmd := gitutil.NewGitCmd(ctx, "-C", canonRoot, "status", "--porcelain", "-z", "--untracked-files=all")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	dirty := make(map[string]struct{})
	entries := bytes.Split(out, []byte{0})
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		status := string(e[:2])
		rel := filepath.ToSlash(string(e[3:]))
		// Rename/copy entries have an extra NUL-terminated original path right after.
		if strings.ContainsAny(status, "RC") {
			i++
		}
		if prefix != "" {
			trimmed, ok := strings.CutPrefix(rel, prefix)
			if !ok {
				continue
			}
			rel = trimmed
		}
		if rel != "" {
			dirty[rel] = struct{}{}
		}
	}
	return dirty
}

func deduplicateRoots(roots []string, active string) []string {
	seen := make(map[string]struct{}, len(roots))
	var out []string
	if active != "" {
		for _, r := range roots {
			c := pathutil.Canonicalize(r)
			if c == active {
				seen[c] = struct{}{}
				out = append(out, c)
				break
			}
		}
	}
	for _, r := range roots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		c := pathutil.Canonicalize(r)
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}

func hashBytes64(b []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

func hashString64(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}
