package codeindex

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/util/pathutil"
)

// SearchRootOptions configures an adaptive search across one or more roots.
type SearchRootOptions struct {
	Roots               []string
	ActiveWorkingDir    string
	QueryText           string
	Expr                *query.Node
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
	LineMatches        []CodeMatchResult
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
	var (
		matcher    LineMatcher
		fileFilter func(string) bool
		literals   []string
		astExpr    *query.Node
		err        error
	)
	if opts.Expr != nil && !opts.Regex {
		astExpr = opts.Expr
		fileFilter, matcher, err = BuildExprMatchers(opts.Expr, opts.CaseSensitive, opts.WholeWord)
		if err != nil {
			return MultiRootResult{}, err
		}
	} else {
		matcher, literals, err = buildMatcherAndLiterals(opts.QueryText, opts.Regex, opts.CaseSensitive, opts.WholeWord)
		if err != nil {
			return MultiRootResult{}, err
		}
		if opts.Regex {
			astExpr = &query.Node{Kind: query.NodeRegex, Value: opts.QueryText}
		}
	}

	filter, err := compilePathFilter(opts.IncludeGlobs, opts.ExcludeGlobs, opts.Languages)
	if err != nil {
		return MultiRootResult{}, err
	}

	// Order active working directory first so duplicate-worktree collapsing prefers it.
	canonActive := ""
	if opts.ActiveWorkingDir != "" {
		canonActive = pathutil.Canonicalize(opts.ActiveWorkingDir)
	}
	roots := deduplicateRoots(opts.Roots, canonActive)

	type rootSearchOutcome struct {
		root      string
		commonDir string
		res       ScanResult
		err       error
	}

	searchOneRoot := func(root string) rootSearchOutcome {
		if ctx.Err() != nil {
			return rootSearchOutcome{root: root, err: ctx.Err()}
		}
		info, statErr := os.Stat(root)
		if statErr != nil {
			return rootSearchOutcome{root: root}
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
			FileFilter:    fileFilter,
		}

		var rootRes ScanResult
		var runErr error
		usedIndex := false
		maxFileOK := opts.MaxFileBytes == 0 || opts.MaxFileBytes <= contracts.SearchMaxIndexedCodeFileBytes
		if info.IsDir() && !opts.NoIgnore && !opts.IncludeHidden && maxFileOK && s.isRootIndexed(ctx, root) {
			if candPaths, ok, idxErr := s.queryIndexedCandidates(ctx, root, astExpr, literals, filter); idxErr == nil && ok {
				usedIndex = true
				s.touchRepoLastUsed(ctx, root)
				rootRes, runErr = VerifyFiles(ctx, root, false, candPaths, scanOpts, false)
				if runErr != nil && !errors.Is(runErr, context.Canceled) {
					return rootSearchOutcome{root: root, err: runErr}
				}
			}
		}

		if !usedIndex {
			started := s.now()
			rootRes, runErr = scanRootWithFilter(ctx, scanOpts, filter)
			if runErr != nil && !errors.Is(runErr, context.Canceled) {
				return rootSearchOutcome{root: root, err: runErr}
			}
			elapsedMs := s.now().Sub(started).Milliseconds()
			if info.IsDir() && !opts.NoIgnore && !opts.IncludeHidden &&
				(elapsedMs > int64(contracts.SearchCodePromoteScanMs) ||
					int(rootRes.ScannedFiles) > contracts.SearchCodePromoteFileCount ||
					rootRes.ScannedBytes > uint64(contracts.SearchCodePromoteBytes)) {
				s.schedulePromotion(root)
			}
		}
		return rootSearchOutcome{root: root, commonDir: commonDir, res: rootRes}
	}

	outcomes := make([]rootSearchOutcome, len(roots))
	if len(roots) <= 1 {
		for i, root := range roots {
			outcomes[i] = searchOneRoot(root)
		}
	} else {
		concurrency := min(len(roots), 4)
		sem := make(chan struct{}, concurrency)
		var wg sync.WaitGroup
		for i, root := range roots {
			wg.Add(1)
			go func(idx int, r string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outcomes[idx] = searchOneRoot(r)
			}(i, root)
		}
		wg.Wait()
	}

	var out MultiRootResult
	// Track (commonGitDir, relPath, contentHash) -> index in out.LineMatches for worktree collapsing.
	type dupKey struct {
		commonDir string
		relPath   string
		line      uint32
		lineHash  uint64
	}
	dupIndex := make(map[dupKey]int)
	dupWorktrees := make(map[int]map[string]struct{})

	for _, oc := range outcomes {
		if oc.err != nil {
			return out, oc.err
		}
		out.ScannedFiles += oc.res.ScannedFiles
		out.SkippedBinaryFiles += oc.res.SkippedBinaryFiles
		out.SkippedLargeFiles += oc.res.SkippedLargeFiles
		if oc.res.Truncated {
			out.Truncated = true
		}

		for _, m := range oc.res.LineMatches {
			if !opts.IncludeAllWorktrees && oc.commonDir != oc.root {
				k := dupKey{
					commonDir: oc.commonDir,
					relPath:   m.RelPath,
					line:      m.Line,
					lineHash:  hashString64(m.LineText),
				}
				if existingIdx, ok := dupIndex[k]; ok {
					if out.LineMatches[existingIdx].RootPath != m.RootPath {
						if dupWorktrees[existingIdx] == nil {
							dupWorktrees[existingIdx] = make(map[string]struct{})
						}
						dupWorktrees[existingIdx][m.RootPath] = struct{}{}
					}
					continue
				}
				dupIndex[k] = len(out.LineMatches)
			}
			out.LineMatches = append(out.LineMatches, CodeMatchResult{
				LineMatch:    m,
				CommonGitDir: oc.commonDir,
			})
		}
	}

	for idx, wtSet := range dupWorktrees {
		n := len(wtSet)
		if n == 1 {
			out.LineMatches[idx].DuplicateSummary = "+1 other worktree"
		} else if n > 1 {
			out.LineMatches[idx].DuplicateSummary = fmt.Sprintf("+%d other worktrees", n)
		}
	}
	return out, nil
}

func (s *Store) touchRepoLastUsed(ctx context.Context, canonRoot string) {
	nowMs := s.now().UnixMilli()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	w := s.writer
	s.mu.RUnlock()
	if w == nil {
		return
	}
	_, _ = w.ExecContext(ctx, `
		UPDATE code_repos
		SET last_used_ms = ?
		WHERE repo_id IN (SELECT DISTINCT repo_id FROM code_entries WHERE worktree = ?)`,
		nowMs, canonRoot)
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
	topLevel := ""
	isGit := 0
	var gitBlobOIDs map[string]string
	var smudgePaths map[string]struct{}

	startGen := s.worktreeDirtyGen(canonRoot)
	if wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot); err == nil && wt.CommonDir != "" {
		commonDir = pathutil.Canonicalize(wt.CommonDir)
		gitDir = pathutil.Canonicalize(wt.GitDir)
		topLevel = wt.TopLevel
		isGit = 1
		// Ensure metadata watches are active and capture dirtyGen BEFORE reading
		// Git state so any commit arriving during PromoteRoot preserves dirty status.
		s.watchGitMetadata(canonRoot, gitDir, commonDir)
		startGen = s.worktreeDirtyGen(canonRoot)
		gitBlobOIDs = queryGitBlobOIDs(ctx, canonRoot)
		if len(gitBlobOIDs) > 0 {
			smudgePaths = queryGitSmudgeAttrPaths(ctx, canonRoot, gitBlobOIDs)
		}
	}

	var files []string
	var err error
	if isGit == 1 {
		var ok bool
		files, ok = enumerateViaGitKnownRepo(ctx, canonRoot, false, false)
		if !ok {
			files, _, err = enumerateViaWalk(ctx, canonRoot, false, false)
		}
	} else {
		files, _, err = enumerateViaWalk(ctx, canonRoot, false, false)
	}
	if err != nil {
		return err
	}

	// Detect dirty/modified tracked paths in one git status call so clean
	// tracked blobs without smudge attrs can safely share "git:<oid>".
	dirtyPaths := make(map[string]struct{})
	if isGit == 1 {
		dirtyPaths = queryGitDirtyPathsWithTopLevel(ctx, canonRoot, topLevel)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.RLock()
	w = s.writer
	paused = s.paused
	closed := s.closed
	s.mu.RUnlock()
	if w == nil || paused || closed {
		return nil
	}

	nowMs := s.now().UnixMilli()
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

	selBlobStmt, err := tx.PrepareContext(ctx, `SELECT blob_id FROM code_blobs WHERE repo_id = ? AND content_key = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = selBlobStmt.Close() }()
	insBlobStmt, err := tx.PrepareContext(ctx, `INSERT INTO code_blobs (repo_id, content_key, byte_len, has_cjk, ref_count) VALUES (?, ?, ?, ?, 0)`)
	if err != nil {
		return err
	}
	defer func() { _ = insBlobStmt.Close() }()
	insTriStmt, err := tx.PrepareContext(ctx, `INSERT INTO file_trigrams (rowid, text) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insTriStmt.Close() }()
	insCJKStmt, err := tx.PrepareContext(ctx, `INSERT INTO file_cjk_bigrams (rowid, bigrams) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insCJKStmt.Close() }()
	updRefStmt, err := tx.PrepareContext(ctx, `UPDATE code_blobs SET ref_count = ref_count + ? WHERE blob_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = updRefStmt.Close() }()
	updEntryStmt, err := tx.PrepareContext(ctx, `UPDATE code_entries SET blob_id = ?, mtime_ns = ?, size_bytes = ?, is_dirty = ? WHERE entry_id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = updEntryStmt.Close() }()
	insEntryStmt, err := tx.PrepareContext(ctx, `INSERT INTO code_entries (repo_id, worktree, rel_path, blob_id, mtime_ns, size_bytes, is_dirty) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = insEntryStmt.Close() }()

	dirCache := newDirContainmentCache(canonRoot)
	seenRel := make(map[string]struct{}, len(files))
	var approxBytes int64
	for _, rel := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		absPath := filepath.Join(canonRoot, filepath.FromSlash(rel))
		linfo, ok := lstatContainedRegularFile(canonRoot, absPath, dirCache)
		if !ok || uint64(linfo.Size()) > contracts.SearchMaxIndexedCodeFileBytes {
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
			if err := selBlobStmt.QueryRowContext(ctx, repoID, contentKey).Scan(&blobID); err == nil {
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
			if err := selBlobStmt.QueryRowContext(ctx, repoID, contentKey).Scan(&blobID); err == nil {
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
			ins, err := insBlobStmt.ExecContext(ctx, repoID, contentKey, len(decoded), hasCJK)
			if err != nil {
				return err
			}
			blobID, err = ins.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := insTriStmt.ExecContext(ctx, blobID, text); err != nil {
				return err
			}
			if hasCJK == 1 {
				if _, err := insCJKStmt.ExecContext(ctx, blobID, strings.Join(cjkBigrams, " ")); err != nil {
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
				_, _ = updRefStmt.ExecContext(ctx, -1, prev.blobID)
				_, _ = updRefStmt.ExecContext(ctx, 1, blobID)
			}
			if _, err := updEntryStmt.ExecContext(ctx, blobID, mtimeNs, sizeBytes, dirtyFlag, prev.entryID); err != nil {
				return err
			}
		} else {
			if _, err := updRefStmt.ExecContext(ctx, 1, blobID); err != nil {
				return err
			}
			if _, err := insEntryStmt.ExecContext(ctx, repoID, canonRoot, rel, blobID, mtimeNs, sizeBytes, dirtyFlag); err != nil {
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
		if _, err := updRefStmt.ExecContext(ctx, -1, prev.blobID); err != nil {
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
	s.clearWorktreeDirtyIfUnchanged(canonRoot, startGen)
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
	expr *query.Node,
	literals []string,
	filter compiledPathFilter,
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
			// Avoid blocking the search hot path with a synchronous full-repo
			// PromoteRoot; schedule async reconciliation and fall back to a
			// live parallel scan for exact results right now.
			if !paused {
				s.schedulePromotion(canonRoot)
			}
			return nil, false, nil
		}
	}

	// Quick pre-check before launching concurrent reconciliation when using flat literals.
	var triExpr, cjkExpr string
	if expr == nil {
		triExpr = buildTrigramANDQuery(literals)
		cjkExpr = buildCJKBigramANDQuery(literals)
		if triExpr == "" && cjkExpr == "" {
			// Query has no required 3-rune trigram or 2-rune CJK bigram (e.g. 2-char ASCII "io" or ".*");
			// fall back to full live parallel scan so recall stays 100%.
			return nil, false, nil
		}
	} else if !exprIsIndexNarrowable(expr) {
		return nil, false, nil
	}

	// Read the candidates and the stored file stats from one snapshot. A promotion that commits between two separate
	// reads would hide a new file: the older candidates lack it, and the newer stats call it unchanged. The snapshot
	// starts after the dirty check above, so it has each promotion that cleared the dirty flag.
	snapshot, err := r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = snapshot.Rollback() }()
	var indexed bool
	if err := snapshot.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM code_entries WHERE worktree = ?)`, canonRoot).Scan(&indexed); err != nil || !indexed {
		return nil, false, err // An eviction can remove the root after the checks above.
	}
	var stored map[string]storedFileStat
	if isGit == 0 {
		if stored, err = readStoredFileStats(ctx, snapshot, canonRoot); err != nil {
			return nil, false, err
		}
	}

	// Run search-session reconciliation concurrently with the FTS5 candidate lookup.
	type sessionDiff struct {
		addedOrModified []string
		deleted         map[string]struct{}
		needPromote     bool
		err             error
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
		addedOrMod, deleted, err := reconcileNonGitRoot(ctx, stored, canonRoot)
		diffCh <- sessionDiff{
			addedOrModified: addedOrMod,
			deleted:         deleted,
			needPromote:     len(addedOrMod) > 0 || len(deleted) > 0,
			err:             err,
		}
	}()

	var cands []string
	seen := make(map[string]struct{})
	if expr != nil {
		blobSet, constrained, err := evalASTCandidateBlobs(ctx, snapshot, canonRoot, expr)
		if err != nil {
			<-diffCh
			return nil, false, err
		}
		if !constrained {
			<-diffCh
			return nil, false, nil
		}
		if len(blobSet) > 0 {
			blobIDs := make([]int64, 0, len(blobSet))
			for id := range blobSet {
				blobIDs = append(blobIDs, id)
			}
			for start := 0; start < len(blobIDs); start += 500 {
				end := min(start+500, len(blobIDs))
				chunk := blobIDs[start:end]
				ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
				args := make([]any, 0, len(chunk)+1)
				args = append(args, canonRoot)
				for _, id := range chunk {
					args = append(args, id)
				}
				rows, err := snapshot.QueryContext(ctx, `
					SELECT DISTINCT rel_path FROM code_entries
					WHERE worktree = ? AND blob_id IN (`+ph+`)`, args...)
				if err != nil {
					<-diffCh
					return nil, false, err
				}
				for rows.Next() {
					var rel string
					if scanErr := rows.Scan(&rel); scanErr != nil {
						_ = rows.Close()
						<-diffCh
						return nil, false, scanErr
					}
					if _, dup := seen[rel]; !dup && filter.matches(rel) {
						cands = append(cands, rel)
						seen[rel] = struct{}{}
					}
				}
				if rowsErr := rows.Err(); rowsErr != nil {
					_ = rows.Close()
					<-diffCh
					return nil, false, rowsErr
				}
				_ = rows.Close()
			}
		}
	} else {
		var rows *sql.Rows
		var err error
		if triExpr != "" && cjkExpr != "" {
			rows, err = snapshot.QueryContext(ctx, `
				SELECT DISTINCT e.rel_path
				FROM code_entries e
				JOIN file_trigrams t ON t.rowid = e.blob_id
				JOIN file_cjk_bigrams c ON c.rowid = e.blob_id
				WHERE e.worktree = ? AND file_trigrams MATCH ? AND file_cjk_bigrams MATCH ?`,
				canonRoot, triExpr, cjkExpr)
		} else if triExpr != "" {
			rows, err = snapshot.QueryContext(ctx, `
				SELECT DISTINCT e.rel_path
				FROM code_entries e
				JOIN file_trigrams t ON t.rowid = e.blob_id
				WHERE e.worktree = ? AND file_trigrams MATCH ?`,
				canonRoot, triExpr)
		} else {
			rows, err = snapshot.QueryContext(ctx, `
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

		for rows.Next() {
			var rel string
			if err := rows.Scan(&rel); err != nil {
				<-diffCh
				return nil, false, err
			}
			if filter.matches(rel) {
				cands = append(cands, rel)
				seen[rel] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			<-diffCh
			return nil, false, err
		}
	}

	diff := <-diffCh
	if diff.err != nil {
		return nil, false, diff.err // The caller scans the disk instead.
	}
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
		if filter.matches(rel) {
			seen[rel] = struct{}{}
			cands = append(cands, rel)
		}
	}
	if diff.needPromote && !paused {
		s.schedulePromotion(canonRoot)
	}
	return cands, true, nil
}

func exprIsIndexNarrowable(node *query.Node) bool {
	if node == nil {
		return false
	}
	switch node.Kind {
	case query.NodeTerm, query.NodePhrase:
		return buildTrigramANDQuery([]string{node.Value}) != "" || buildCJKBigramANDQuery([]string{node.Value}) != ""
	case query.NodeRegex:
		re, err := syntax.Parse(node.Value, syntax.Perl)
		if err != nil {
			return false
		}
		return syntaxExprIsIndexNarrowable(re.Simplify())
	case query.NodeAnd:
		return slices.ContainsFunc(node.Children, exprIsIndexNarrowable)
	case query.NodeOr:
		if len(node.Children) == 0 {
			return false
		}
		for _, ch := range node.Children {
			if !exprIsIndexNarrowable(ch) {
				return false
			}
		}
		return true
	case query.NodeNot:
		return false
	default:
		return false
	}
}

func syntaxExprIsIndexNarrowable(re *syntax.Regexp) bool {
	if re == nil {
		return false
	}
	if re.Op == syntax.OpAlternate {
		if len(re.Sub) == 0 {
			return false
		}
		for _, sub := range re.Sub {
			if !syntaxExprIsIndexNarrowable(sub) {
				return false
			}
		}
		return true
	}
	lits := collectRequiredLiterals(re)
	return buildTrigramANDQuery(lits) != "" || buildCJKBigramANDQuery(lits) != ""
}

func queryCandidateBlobsForLiterals(ctx context.Context, r *sql.Tx, canonRoot string, lits []string) (map[int64]struct{}, bool, error) {
	triExpr := buildTrigramANDQuery(lits)
	cjkExpr := buildCJKBigramANDQuery(lits)
	if triExpr == "" && cjkExpr == "" {
		return nil, false, nil
	}
	var rows *sql.Rows
	var err error
	if triExpr != "" && cjkExpr != "" {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.blob_id
			FROM code_entries e
			JOIN file_trigrams t ON t.rowid = e.blob_id
			JOIN file_cjk_bigrams c ON c.rowid = e.blob_id
			WHERE e.worktree = ? AND file_trigrams MATCH ? AND file_cjk_bigrams MATCH ?`,
			canonRoot, triExpr, cjkExpr)
	} else if triExpr != "" {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.blob_id
			FROM code_entries e
			JOIN file_trigrams t ON t.rowid = e.blob_id
			WHERE e.worktree = ? AND file_trigrams MATCH ?`,
			canonRoot, triExpr)
	} else {
		rows, err = r.QueryContext(ctx, `
			SELECT DISTINCT e.blob_id
			FROM code_entries e
			JOIN file_cjk_bigrams c ON c.rowid = e.blob_id
			WHERE e.worktree = ? AND file_cjk_bigrams MATCH ?`,
			canonRoot, cjkExpr)
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]struct{})
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		out[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, true, nil
}

func evalSyntaxCandidateBlobs(ctx context.Context, r *sql.Tx, canonRoot string, re *syntax.Regexp) (map[int64]struct{}, bool, error) {
	if re == nil {
		return nil, false, nil
	}
	if re.Op == syntax.OpAlternate {
		if len(re.Sub) == 0 {
			return nil, false, nil
		}
		union := make(map[int64]struct{})
		for _, sub := range re.Sub {
			blobs, ok, err := evalSyntaxCandidateBlobs(ctx, r, canonRoot, sub)
			if err != nil || !ok {
				return nil, false, err
			}
			for id := range blobs {
				union[id] = struct{}{}
			}
		}
		return union, true, nil
	}
	return queryCandidateBlobsForLiterals(ctx, r, canonRoot, collectRequiredLiterals(re))
}

func evalASTCandidateBlobs(ctx context.Context, r *sql.Tx, canonRoot string, node *query.Node) (map[int64]struct{}, bool, error) {
	if node == nil {
		return nil, false, nil
	}
	switch node.Kind {
	case query.NodeTerm, query.NodePhrase:
		return queryCandidateBlobsForLiterals(ctx, r, canonRoot, []string{node.Value})
	case query.NodeRegex:
		re, err := syntax.Parse(node.Value, syntax.Perl)
		if err != nil {
			return nil, false, nil
		}
		return evalSyntaxCandidateBlobs(ctx, r, canonRoot, re.Simplify())
	case query.NodeNot:
		return nil, false, nil
	case query.NodeAnd:
		var acc map[int64]struct{}
		constrained := false
		for _, ch := range node.Children {
			blobs, ok, err := evalASTCandidateBlobs(ctx, r, canonRoot, ch)
			if err != nil {
				return nil, false, err
			}
			if !ok {
				continue
			}
			if !constrained {
				acc = blobs
				constrained = true
			} else {
				for id := range acc {
					if _, keep := blobs[id]; !keep {
						delete(acc, id)
					}
				}
			}
			if len(acc) == 0 {
				return acc, true, nil
			}
		}
		return acc, constrained, nil
	case query.NodeOr:
		if len(node.Children) == 0 {
			return nil, false, nil
		}
		union := make(map[int64]struct{})
		for _, ch := range node.Children {
			blobs, ok, err := evalASTCandidateBlobs(ctx, r, canonRoot, ch)
			if err != nil || !ok {
				return nil, false, err
			}
			for id := range blobs {
				union[id] = struct{}{}
			}
		}
		return union, true, nil
	default:
		return nil, false, nil
	}
}

// storedFileStat is the state of a file when the index last read it.
type storedFileStat struct {
	mtimeNs   int64
	sizeBytes int64
}

func readStoredFileStats(ctx context.Context, r *sql.Tx, canonRoot string) (map[string]storedFileStat, error) {
	rows, err := r.QueryContext(ctx, `SELECT rel_path, mtime_ns, size_bytes FROM code_entries WHERE worktree = ?`, canonRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	stored := make(map[string]storedFileStat)
	for rows.Next() {
		var rel string
		var st storedFileStat
		if err := rows.Scan(&rel, &st.mtimeNs, &st.sizeBytes); err != nil {
			return nil, err
		}
		stored[rel] = st
	}
	return stored, rows.Err()
}

// reconcileNonGitRoot walks an indexed non-Git root and runs capped parallel
// Lstat checks against the stored stats to detect added, modified, or deleted
// files without recursive fsnotify watches.
func reconcileNonGitRoot(ctx context.Context, stored map[string]storedFileStat, canonRoot string) (addedOrModified []string, deleted map[string]struct{}, err error) {
	diskPaths, _, err := enumerateViaWalk(ctx, canonRoot, false, false)
	if err != nil {
		return nil, nil, err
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
					prev, existed := stored[rel]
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
	for rel := range stored {
		if _, ok := seen[rel]; !ok {
			deleted[rel] = struct{}{}
		}
	}
	return addedOrModified, deleted, nil
}

func buildDistinctFTSANDQuery(literals []string, emit func(lit string, add func(tok string))) string {
	seen := make(map[string]struct{})
	var quoted []string
	add := func(tok string) {
		if tok == "" {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		quoted = append(quoted, `"`+strings.ReplaceAll(tok, `"`, `""`)+`"`)
	}
	for _, lit := range literals {
		emit(lit, add)
	}
	return strings.Join(quoted, " AND ")
}

// buildTrigramANDQuery splits each required literal (>= 3 runes) into distinct
// 3-rune trigrams joined with AND (never FTS5 phrase queries against detail='none').
func buildTrigramANDQuery(literals []string) string {
	return buildDistinctFTSANDQuery(literals, func(lit string, add func(string)) {
		runes := []rune(strings.ToLower(lit))
		for i := 0; i+3 <= len(runes); i++ {
			add(string(runes[i : i+3]))
		}
	})
}

func buildCJKBigramANDQuery(literals []string) string {
	return buildDistinctFTSANDQuery(literals, func(lit string, add func(string)) {
		for _, bg := range analyze.CJKBigramTokens(lit) {
			add(bg)
		}
	})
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
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid regular expression: %w", err)
	}
	return RegexMatcher{Re: re, WholeWord: wholeWord}, lits, nil
}

func (s *Store) schedulePromotion(canonRoot string) {
	s.mu.RLock()
	closedOrPaused := s.closed || s.paused || s.writer == nil
	s.mu.RUnlock()
	if closedOrPaused {
		return
	}
	s.promoteMu.Lock()
	if _, exists := s.promoteCancels[canonRoot]; exists {
		s.promoteMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	done := make(chan struct{})
	s.promoteCancels[canonRoot] = cancel
	s.promoteDone[canonRoot] = done
	s.promoteWG.Add(1)
	s.promoteMu.Unlock()

	go func() {
		defer func() {
			cancel()
			s.promoteMu.Lock()
			if s.promoteDone[canonRoot] == done {
				delete(s.promoteCancels, canonRoot)
				delete(s.promoteDone, canonRoot)
			}
			s.promoteMu.Unlock()
			close(done)
			s.promoteWG.Done()
		}()
		select {
		case s.promoteSem <- struct{}{}:
			defer func() { <-s.promoteSem }()
		case <-ctx.Done():
			return
		default:
			return
		}
		if ctx.Err() != nil {
			return
		}
		_ = s.PromoteRoot(ctx, canonRoot)
	}()
}

func (s *Store) cancelAndWaitPromotion(canonRoot string) {
	s.promoteMu.Lock()
	cancel := s.promoteCancels[canonRoot]
	done := s.promoteDone[canonRoot]
	s.promoteMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *Store) cancelAndWaitAllPromotions() {
	s.promoteMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.promoteCancels))
	for _, cancel := range s.promoteCancels {
		cancels = append(cancels, cancel)
	}
	s.promoteMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	s.promoteWG.Wait()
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
		filepath.Join(commonDir, "packed-refs"),
		filepath.Join(commonDir, "refs", "heads"),
	} {
		if info, err := os.Stat(p); err == nil && info.ModTime().UnixMilli() >= lastRecMs {
			return true
		}
	}
	refsHeads := filepath.Join(commonDir, "refs", "heads")
	modified := false
	_ = filepath.WalkDir(refsHeads, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().UnixMilli() >= lastRecMs {
			modified = true
			return filepath.SkipAll
		}
		return nil
	})
	return modified
}

// watchGitMetadata watches the Git metadata directories (gitDir, commonDir, and
// refs/heads directories including slash-named branch subdirectories) for a
// promoted worktree — never watching source code trees. Watching the parent
// metadata directories rather than individual files ensures atomic renames
// (such as index.lock -> index or HEAD.lock -> HEAD) never drop watches on
// Linux inotify or macOS kqueue.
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
	addDirWatch := func(table map[string]map[string]struct{}, dir string) {
		if dir == "" {
			return
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return
		}
		wts, exists := table[dir]
		if !exists {
			if err := s.watcher.Add(dir); err != nil {
				return
			}
			wts = make(map[string]struct{})
			table[dir] = wts
		}
		wts[canonRoot] = struct{}{}
	}
	addDirWatch(s.watchedGitDirs, gitDir)
	if commonDir != gitDir {
		addDirWatch(s.watchedGitDirs, commonDir)
	}
	refsHeads := filepath.Join(commonDir, "refs", "heads")
	_ = filepath.WalkDir(refsHeads, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && d.IsDir() {
			addDirWatch(s.watchedRefsDirs, p)
		}
		return nil
	})
	s.worktreeWatched[canonRoot] = true
}

func isWatchedGitMetaFile(base string) bool {
	return base == "HEAD" || base == "index" || base == "packed-refs"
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
			parentDir := filepath.Dir(ev.Name)
			base := filepath.Base(ev.Name)
			s.watchMu.Lock()
			if isWatchedGitMetaFile(base) {
				if wts, found := s.watchedGitDirs[parentDir]; found {
					for wt := range wts {
						s.dirtyWorktree[wt] = true
						s.dirtyGen[wt]++
					}
				}
			}
			if wts, found := s.watchedRefsDirs[parentDir]; found {
				if !strings.HasSuffix(base, ".lock") {
					for wt := range wts {
						s.dirtyWorktree[wt] = true
						s.dirtyGen[wt]++
					}
				}
				// Watch newly created slash-named branch subdirectories under refs/heads.
				if ev.Has(fsnotify.Create) {
					if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
						if _, already := s.watchedRefsDirs[ev.Name]; !already {
							if addErr := w.Add(ev.Name); addErr == nil {
								copied := make(map[string]struct{}, len(wts))
								for wt := range wts {
									copied[wt] = struct{}{}
								}
								s.watchedRefsDirs[ev.Name] = copied
							}
						}
					}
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
	delete(s.dirtyGen, canonRoot)
	delete(s.worktreeWatched, canonRoot)
	removeFromTable := func(table map[string]map[string]struct{}) {
		for target, wts := range table {
			delete(wts, canonRoot)
			if len(wts) == 0 {
				if s.watcher != nil {
					_ = s.watcher.Remove(target)
				}
				delete(table, target)
			}
		}
	}
	removeFromTable(s.watchedGitDirs)
	removeFromTable(s.watchedRefsDirs)
}

func (s *Store) stopWatcher() {
	s.watchMu.Lock()
	w := s.watcher
	stopCh := s.watchStop
	doneCh := s.watchDone
	s.watcher = nil
	s.watchStop = nil
	s.watchDone = nil
	clear(s.watchedGitDirs)
	clear(s.watchedRefsDirs)
	clear(s.worktreeWatched)
	clear(s.dirtyWorktree)
	clear(s.dirtyGen)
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
	s.dirtyGen[canonRoot]++
}

func (s *Store) worktreeDirtyGen(canonRoot string) uint64 {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.dirtyGen[canonRoot]
}

func (s *Store) isWorktreeDirty(canonRoot string) bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.dirtyWorktree[canonRoot]
}

func (s *Store) clearWorktreeDirtyIfUnchanged(canonRoot string, expectedGen uint64) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.dirtyGen[canonRoot] == expectedGen {
		delete(s.dirtyWorktree, canonRoot)
	}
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
	topLevel := ""
	if wt, err := gitutil.QueryWorktreePaths(ctx, canonRoot); err == nil {
		topLevel = wt.TopLevel
	}
	return queryGitDirtyPathsWithTopLevel(ctx, canonRoot, topLevel)
}

func queryGitDirtyPathsWithTopLevel(ctx context.Context, canonRoot, topLevel string) map[string]struct{} {
	var prefix string
	if topLevel != "" {
		canonTop := pathutil.Canonicalize(topLevel)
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
