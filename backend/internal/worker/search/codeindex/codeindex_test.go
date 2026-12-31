package codeindex_test

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
	"github.com/leapmux/leapmux/util/pathutil"
)

func runGit(t *testing.T, ctx context.Context, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	cmd := gitutil.NewGitCmd(ctx, full...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func encodeUTF16WithBOM(s string, order binary.ByteOrder) []byte {
	u16 := utf16.Encode([]rune(s))
	buf := make([]byte, 2+len(u16)*2)
	if order == binary.LittleEndian {
		buf[0], buf[1] = 0xFF, 0xFE
	} else {
		buf[0], buf[1] = 0xFE, 0xFF
	}
	for i, v := range u16 {
		order.PutUint16(buf[2+i*2:], v)
	}
	return buf
}

func TestGitIgnoreLayeredRulesAndNonSkippedBuildDir(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\n!keep.log\ncache/\n/rootonly.txt\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "build"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "cache"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o700))

	require.NoError(t, os.WriteFile(filepath.Join(root, "debug.log"), []byte("needle_token"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "keep.log"), []byte("needle_token"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "cache", "a.txt"), []byte("needle_token"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "rootonly.txt"), []byte("needle_token"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "rootonly.txt"), []byte("needle_token"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "build", "Makefile.go"), []byte("needle_token"), 0o600))

	res, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "needle_token"},
	})
	require.NoError(t, err)

	var gotPaths []string
	for _, m := range res.LineMatches {
		gotPaths = append(gotPaths, m.RelPath)
	}
	assert.Contains(t, gotPaths, "keep.log", "negated !keep.log must be scanned")
	assert.Contains(t, gotPaths, "sub/rootonly.txt", "anchored /rootonly.txt must not ignore sub/rootonly.txt")
	assert.Contains(t, gotPaths, "build/Makefile.go", "non-ignored build/ directory must not be hard-skipped")
	assert.NotContains(t, gotPaths, "debug.log")
	assert.NotContains(t, gotPaths, "cache/a.txt")
	assert.NotContains(t, gotPaths, "rootonly.txt")

	// With NoIgnore=true, ignored files become searchable.
	resAll, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		NoIgnore:  true,
		MatchMode: codeindex.LiteralMatcher{Needle: "needle_token"},
	})
	require.NoError(t, err)
	var allPaths []string
	for _, m := range resAll.LineMatches {
		allPaths = append(allPaths, m.RelPath)
	}
	assert.Contains(t, allPaths, "debug.log")
	assert.Contains(t, allPaths, "cache/a.txt")
}

func TestScannerBinaryUTF16LongLinesAndSymlinkContainment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	outside := t.TempDir()
	root := t.TempDir()

	// Secret outside root referenced via symlink must NEVER be read.
	outsideFile := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("escaped_secret_token"), 0o600))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(root, "link.txt")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "linkdir")))

	// Binary file with NUL bytes.
	require.NoError(t, os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x00, 0x01, 't', 'o', 'k', 'e', 'n'}, 0o600))

	// Oversized file (> 1024 bytes when MaxFileBytes=1024).
	require.NoError(t, os.WriteFile(filepath.Join(root, "huge.txt"), []byte(strings.Repeat("a", 2048)+"long_match_token"), 0o600))

	// UTF-16 LE & BE BOM files.
	require.NoError(t, os.WriteFile(filepath.Join(root, "u16le.txt"), encodeUTF16WithBOM("line1\nutf16_target_le\n", binary.LittleEndian), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "u16be.txt"), encodeUTF16WithBOM("line1\nutf16_target_be\n", binary.BigEndian), 0o600))

	// Line longer than 16 KiB (match at byte ~20,000 must NOT be silently truncated).
	longLine := strings.Repeat("x", 20*1024) + "past_16k_marker"
	require.NoError(t, os.WriteFile(filepath.Join(root, "long.js"), []byte(longLine), 0o600))

	// 1. Symlink escape rejected.
	res, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "escaped_secret_token"},
	})
	require.NoError(t, err)
	assert.Empty(t, res.LineMatches)

	// 2. UTF-16 LE and BE matched + binary counted.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "utf16_target_"},
	})
	require.NoError(t, err)
	require.Len(t, res.LineMatches, 2)
	assert.Equal(t, uint32(1), res.SkippedBinaryFiles)

	// 3. Long line beyond 16 KiB matched.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "past_16k_marker"},
	})
	require.NoError(t, err)
	require.Len(t, res.LineMatches, 1)
	assert.Equal(t, "long.js", res.LineMatches[0].RelPath)
	assert.Equal(t, uint32(1), res.LineMatches[0].Line)

	// 4. MaxFileBytes skips huge.txt and counts SkippedLargeFiles.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:     root,
		MaxFileBytes: 1024,
		MatchMode:    codeindex.LiteralMatcher{Needle: "long_match_token"},
	})
	require.NoError(t, err)
	assert.Empty(t, res.LineMatches)
	assert.GreaterOrEqual(t, res.SkippedLargeFiles, uint32(1))
}

func TestCodeIndexOwnerIsolationAndCorruptionRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n// unique_owner_code\n"), 0o600))

	store := codeindex.NewStore(dataDir)
	defer func() { _ = store.Close() }()

	// Idle while owner is empty.
	require.NoError(t, store.ApplyOwner(ctx, ""))
	_, statErr := os.Stat(store.DBPath())
	assert.True(t, os.IsNotExist(statErr))

	// Apply owner user-a, set custom quota, promote root.
	require.NoError(t, store.ApplyOwner(ctx, "user-a"))
	require.NoError(t, store.SetQuotaBytes(ctx, 4*1024*1024))
	require.NoError(t, store.PromoteRoot(ctx, root))
	assert.Equal(t, uint64(1), store.Status(ctx).DocCount)
	require.NoError(t, store.Close())

	// Same owner reopen preserves indexed root and custom quota.
	store2 := codeindex.NewStore(dataDir)
	require.NoError(t, store2.ApplyOwner(ctx, "user-a"))
	snap := store2.Status(ctx)
	assert.Equal(t, uint64(1), snap.DocCount)
	assert.Equal(t, uint64(4*1024*1024), snap.CodeQuotaBytes)

	// Different owner unlinks and rebuilds cleanly.
	require.NoError(t, store2.ApplyOwner(ctx, "user-b"))
	assert.Equal(t, uint64(0), store2.Status(ctx).DocCount)
	require.NoError(t, store2.Close())

	// Corrupt DB auto-rebuilds.
	require.NoError(t, os.WriteFile(store2.DBPath(), []byte("corrupted bytes"), 0o600))
	store3 := codeindex.NewStore(dataDir)
	defer func() { _ = store3.Close() }()
	require.NoError(t, store3.ApplyOwner(ctx, "user-b"))
	require.NoError(t, store3.PromoteRoot(ctx, root))
	assert.Equal(t, uint64(1), store3.Status(ctx).DocCount)
}

func TestCodeIndexGitWorktreeSharingSmudgeGuardCJKAndForgetRoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	base := t.TempDir()
	wt1 := filepath.Join(base, "main-wt")
	wt2 := filepath.Join(base, "linked-wt")
	require.NoError(t, os.MkdirAll(wt1, 0o700))

	runGit(t, ctx, wt1, "init", "-b", "main")
	runGit(t, ctx, wt1, "config", "user.email", "test@leapmux.dev")
	runGit(t, ctx, wt1, "config", "user.name", "LeapMux Test")

	require.NoError(t, os.MkdirAll(filepath.Join(wt1, "src"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(wt1, ".gitattributes"), []byte("src/ident.txt ident\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(wt1, "src", "app.go"), []byte("package app\n// uniqueTrigramToken err_code_42 인증토큰\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(wt1, "src", "ident.txt"), []byte("smudge_guarded_token $Id$\n"), 0o600))
	runGit(t, ctx, wt1, "add", ".")
	runGit(t, ctx, wt1, "commit", "-m", "init")
	runGit(t, ctx, wt1, "worktree", "add", "-b", "feature", wt2)

	store := codeindex.NewStore(dataDir)
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	require.NoError(t, store.PromoteRoot(ctx, wt1))
	require.NoError(t, store.PromoteRoot(ctx, wt2))

	// Inspect search-code.db directly to verify blob deduplication and smudge guard.
	db, err := sql.Open("sqlite", store.DBPath())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var appKey string
	var appRefs int
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT b.content_key, b.ref_count
		FROM code_entries e JOIN code_blobs b ON b.blob_id = e.blob_id
		WHERE e.rel_path = 'src/app.go' LIMIT 1`).Scan(&appKey, &appRefs))
	assert.True(t, strings.HasPrefix(appKey, "git:"), "clean non-smudge tracked file must share git:<oid>, got %s", appKey)
	assert.Equal(t, 2, appRefs, "both linked worktrees must share one code_blobs row for src/app.go")

	var identKey string
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT b.content_key
		FROM code_entries e JOIN code_blobs b ON b.blob_id = e.blob_id
		WHERE e.rel_path = 'src/ident.txt' LIMIT 1`).Scan(&identKey))
	assert.True(t, strings.HasPrefix(identKey, "disk:"), "file with git ident attr must NOT share git:<oid>, got %s", identKey)

	// Literal search with worktree collapsing collapses identical hit across wt1 and wt2.
	canonWT1 := pathutil.Canonicalize(wt1)
	canonWT2 := pathutil.Canonicalize(wt2)
	res, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:            []string{wt1, wt2},
		ActiveWorkingDir: wt1,
		QueryText:        "uniqueTrigramToken",
	})
	require.NoError(t, err)
	require.Len(t, res.LineMatches, 1)
	assert.Equal(t, canonWT1, res.LineMatches[0].RootPath)
	assert.Equal(t, "+1 other worktree", res.LineMatches[0].DuplicateSummary)

	// With IncludeAllWorktrees=true, both worktrees return hits.
	resAll, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:               []string{wt1, wt2},
		QueryText:           "uniqueTrigramToken",
		IncludeAllWorktrees: true,
	})
	require.NoError(t, err)
	assert.Len(t, resAll.LineMatches, 2)

	// Regex search using regexp/syntax required literals.
	resRegex, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt1},
		QueryText: `err_code_\d+`,
		Regex:     true,
	})
	require.NoError(t, err)
	require.Len(t, resRegex.LineMatches, 1)
	assert.Equal(t, "src/app.go", resRegex.LineMatches[0].RelPath)

	// 2-rune CJK/Hangul query via file_cjk_bigrams companion table.
	resCJK, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt1},
		QueryText: "토큰",
	})
	require.NoError(t, err)
	require.Len(t, resCJK.LineMatches, 1)

	// Live working-tree edit in wt2 is found immediately without manual PromoteRoot.
	require.NoError(t, os.WriteFile(filepath.Join(wt2, "src", "app.go"), []byte("package app\n// freshly_edited_in_wt2\n"), 0o600))
	resDirty, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt2},
		QueryText: "freshly_edited_in_wt2",
	})
	require.NoError(t, err)
	require.Len(t, resDirty.LineMatches, 1)
	assert.Equal(t, canonWT2, resDirty.LineMatches[0].RootPath)

	// Forget both worktrees and verify zero entries/blobs/repos + zero orphans in FTS5 tables + code_paths integrity-check.
	require.NoError(t, store.ForgetRoot(ctx, wt1))
	require.NoError(t, store.ForgetRoot(ctx, wt2))
	var entries, blobs, repos, triOrphans, cjkOrphans int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_entries`).Scan(&entries))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_blobs`).Scan(&blobs))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_repos`).Scan(&repos))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_trigrams WHERE file_trigrams MATCH '"uni" AND "que"'`).Scan(&triOrphans))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_cjk_bigrams WHERE file_cjk_bigrams MATCH '"토큰"'`).Scan(&cjkOrphans))
	assert.Zero(t, entries)
	assert.Zero(t, blobs)
	assert.Zero(t, repos)
	assert.Zero(t, triOrphans, "ForgetRoot must leave zero orphaned rows in file_trigrams")
	assert.Zero(t, cjkOrphans, "ForgetRoot must leave zero orphaned rows in file_cjk_bigrams")
	_, err = db.ExecContext(ctx, `INSERT INTO code_paths(code_paths) VALUES('integrity-check')`)
	require.NoError(t, err)
}

func TestDecodeTextOrBinary_LegacyTextVsBinary(t *testing.T) {
	t.Parallel()

	// NUL byte is always binary.
	_, isBin := codeindex.DecodeTextOrBinary([]byte("hello\x00world"))
	assert.True(t, isBin)

	// High-ratio non-UTF-8 without NULs is binary.
	_, isBin = codeindex.DecodeTextOrBinary([]byte{0xFF, 0xFE, 0x01, 0x02, 0x03, 0x04})
	assert.False(t, isBin, "UTF-16 LE BOM is decoded rather than treated as binary")
	_, isBin = codeindex.DecodeTextOrBinary([]byte{0x80, 0x81, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87})
	assert.True(t, isBin)

	// Text file with isolated Latin-1 bytes and no NULs is sanitized to valid UTF-8.
	mixed := []byte("prefix \xff\xfe NEEDLE_LATIN\n" + strings.Repeat("x", 100) + "\n")
	decoded, isBin := codeindex.DecodeTextOrBinary(mixed)
	assert.False(t, isBin)
	assert.Contains(t, string(decoded), "NEEDLE_LATIN")
}

// A promotion that commits during a search must not hide a file: the candidate lookup and the stored file stats must
// come from the same snapshot of the index.
func TestCodeIndex_NonGitSearchFindsNewFilesWhileAPromotionCommits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "seed.go"), []byte("package p\n"), 0o600))

	store := codeindex.NewStore(t.TempDir())
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))
	require.NoError(t, store.PromoteRoot(ctx, root))

	for i := range 10 {
		name := fmt.Sprintf("added_%03d.go", i)
		token := fmt.Sprintf("snapshot_token_%03d", i)
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("package p\n// "+token+"\n"), 0o600))

		promoted := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			defer close(promoted)
			assert.NoError(t, store.PromoteRoot(ctx, root))
		})
		for range 4 {
			wg.Go(func() {
				for running := true; running; {
					select {
					case <-promoted:
						running = false // One more search sees the finished promotion.
					default:
					}
					res, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{Roots: []string{root}, QueryText: token})
					if !assert.NoError(t, err) || !assert.Len(t, res.LineMatches, 1, "%s is on the disk", name) {
						return
					}
					assert.Equal(t, name, res.LineMatches[0].RelPath)
				}
			})
		}
		wg.Wait()
		if t.Failed() {
			return
		}
	}
}

func TestCodeIndex_VC1_ReopenWatchesRenameLinkedWorktreesAndNonGitReconcile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("non-git indexed root reconciles edits additions and deletions during search", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\n// initial_nongit_token\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "c.go"), []byte("package p\n// deleted_nongit_token\n"), 0o600))

		store := codeindex.NewStore(dataDir)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, root))

		// Modify a.go, add b.go, remove c.go without calling PromoteRoot again.
		future := time.Now().Add(2 * time.Second)
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\n// edited_nongit_token\n"), 0o600))
		require.NoError(t, os.Chtimes(filepath.Join(root, "a.go"), future, future))
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.go"), []byte("package p\n// added_nongit_token\n"), 0o600))
		require.NoError(t, os.Remove(filepath.Join(root, "c.go")))

		resEdited, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{root},
			QueryText: "edited_nongit_token",
		})
		require.NoError(t, err)
		require.Len(t, resEdited.LineMatches, 1)
		assert.Equal(t, "a.go", resEdited.LineMatches[0].RelPath)

		resAdded, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{root},
			QueryText: "added_nongit_token",
		})
		require.NoError(t, err)
		require.Len(t, resAdded.LineMatches, 1)
		assert.Equal(t, "b.go", resAdded.LineMatches[0].RelPath)

		resDeleted, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{root},
			QueryText: "deleted_nongit_token",
		})
		require.NoError(t, err)
		assert.Empty(t, resDeleted.LineMatches)
	})

	t.Run("reopen reattaches git metadata watches detects offline commits and survives atomic renames across linked worktrees", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		base := t.TempDir()
		wt1 := filepath.Join(base, "wt1")
		wt2 := filepath.Join(base, "wt2")
		require.NoError(t, os.MkdirAll(wt1, 0o700))

		runGit(t, ctx, wt1, "init", "-b", "main")
		runGit(t, ctx, wt1, "config", "user.email", "test@leapmux.dev")
		runGit(t, ctx, wt1, "config", "user.name", "LeapMux Test")
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "seed.go"), []byte("package p\n// seed_token\n"), 0o600))
		runGit(t, ctx, wt1, "add", ".")
		runGit(t, ctx, wt1, "commit", "-m", "seed")
		runGit(t, ctx, wt1, "worktree", "add", "-b", "feat", wt2)

		store := codeindex.NewStore(dataDir)
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, wt1))
		require.NoError(t, store.PromoteRoot(ctx, wt2))
		require.NoError(t, store.Close())

		// Commit a new file while the store is closed (index/HEAD mtime advances past last_reconciled_ms).
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "offline.go"), []byte("package p\n// offline_commit_token\n"), 0o600))
		runGit(t, ctx, wt1, "add", "offline.go")
		runGit(t, ctx, wt1, "commit", "-m", "offline commit")
		future := time.Now().Add(2 * time.Second)
		require.NoError(t, os.Chtimes(filepath.Join(wt1, ".git", "index"), future, future))

		store2 := codeindex.NewStore(dataDir)
		defer func() { _ = store2.Close() }()
		require.NoError(t, store2.ApplyOwner(ctx, "user-1"))

		// 1. Offline commit must be detected on first search after reopen.
		resOffline, err := store2.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{wt1},
			QueryText: "offline_commit_token",
		})
		require.NoError(t, err)
		require.Len(t, resOffline.LineMatches, 1)
		assert.Equal(t, "offline.go", resOffline.LineMatches[0].RelPath)

		// 2. Two sequential commits on wt1 (each atomically renames .git/index) must both be observed via watches.
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "c1.go"), []byte("package p\n// commit_one_watch_token\n"), 0o600))
		runGit(t, ctx, wt1, "add", "c1.go")
		runGit(t, ctx, wt1, "commit", "-m", "c1")
		require.Eventually(t, func() bool {
			r, err := store2.SearchRoots(ctx, codeindex.SearchRootOptions{Roots: []string{wt1}, QueryText: "commit_one_watch_token"})
			return err == nil && len(r.LineMatches) == 1
		}, 5*time.Second, 50*time.Millisecond, "first commit after reopen must be observed")

		require.NoError(t, os.WriteFile(filepath.Join(wt1, "c2.go"), []byte("package p\n// commit_two_watch_token\n"), 0o600))
		runGit(t, ctx, wt1, "add", "c2.go")
		runGit(t, ctx, wt1, "commit", "-m", "c2")
		require.Eventually(t, func() bool {
			r, err := store2.SearchRoots(ctx, codeindex.SearchRootOptions{Roots: []string{wt1}, QueryText: "commit_two_watch_token"})
			return err == nil && len(r.LineMatches) == 1
		}, 5*time.Second, 50*time.Millisecond, "second commit after atomic index rename must still be observed")

		// 3. Commit in linked worktree wt2 (updating shared commonDir/refs/heads) must also be observed.
		require.NoError(t, os.WriteFile(filepath.Join(wt2, "wt2_commit.go"), []byte("package p\n// linked_wt2_commit_token\n"), 0o600))
		runGit(t, ctx, wt2, "add", "wt2_commit.go")
		runGit(t, ctx, wt2, "commit", "-m", "wt2 commit")
		require.Eventually(t, func() bool {
			r, err := store2.SearchRoots(ctx, codeindex.SearchRootOptions{Roots: []string{wt2}, QueryText: "linked_wt2_commit_token"})
			return err == nil && len(r.LineMatches) == 1
		}, 5*time.Second, 50*time.Millisecond, "commit in linked worktree wt2 must be observed")
	})
}

func TestCodeIndex_VC2_UntrackedHiddenFileExcludedWhenIncludeHiddenFalse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	repo := t.TempDir()

	runGit(t, ctx, repo, "init", "-b", "main")
	runGit(t, ctx, repo, "config", "user.email", "test@leapmux.dev")
	runGit(t, ctx, repo, "config", "user.name", "LeapMux Test")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "visible.go"), []byte("package p\n// hidden_check_token\n"), 0o600))
	runGit(t, ctx, repo, "add", ".")
	runGit(t, ctx, repo, "commit", "-m", "init")

	store := codeindex.NewStore(dataDir)
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))
	require.NoError(t, store.PromoteRoot(ctx, repo))

	// Add untracked hidden files after PromoteRoot.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=hidden_check_token\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".secret"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".secret", "key.txt"), []byte("hidden_check_token\n"), 0o600))

	res, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:         []string{repo},
		QueryText:     "hidden_check_token",
		IncludeHidden: false,
	})
	require.NoError(t, err)
	require.Len(t, res.LineMatches, 1)
	assert.Equal(t, "visible.go", res.LineMatches[0].RelPath)
}

func TestCodeIndex_VC3_LRUEvictionShrinksDiskAndPreservesNewerRepo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	repoOld := t.TempDir()
	repoNew := t.TempDir()

	// Build two repos with multiple files of distinct trigrams so each repo's FTS5 trigram
	// postings take ~700 KiB in the main DB file and both together exceed 1 MiB even after WAL checkpoint.
	writeBulkRepo := func(dir, prefix, marker, cjkMarker string) {
		for f := range 45 {
			var sb strings.Builder
			sb.WriteString("package bulk\n")
			if f == 0 {
				sb.WriteString("// " + marker + " " + cjkMarker + "\n")
			}
			for i := range 900 {
				v := f*900 + i
				a := byte('a' + (v % 26))
				b := byte('a' + ((v / 26) % 26))
				c := byte('a' + ((v / 676) % 26))
				d := byte('a' + ((v / 17576) % 26))
				sb.WriteString("var ")
				sb.WriteString(prefix)
				sb.WriteByte(d)
				sb.WriteByte(c)
				sb.WriteByte(b)
				sb.WriteByte(a)
				sb.WriteByte('_')
				sb.WriteByte(byte('0' + (v % 10)))
				sb.WriteByte(byte('0' + ((v / 10) % 10)))
				sb.WriteByte(byte('0' + ((v / 100) % 10)))
				sb.WriteByte(byte('0' + ((v / 1000) % 10)))
				sb.WriteString(" = \"")
				sb.WriteByte(a)
				sb.WriteByte(c)
				sb.WriteByte(b)
				sb.WriteByte(d)
				sb.WriteString("\"\n")
			}
			name := filepath.Join(dir, "f_"+string(rune('a'+(f/26)))+string(rune('a'+(f%26)))+".go")
			require.NoError(t, os.WriteFile(name, []byte(sb.String()), 0o600))
		}
	}

	writeBulkRepo(repoOld, "oldrep", "old_repo_evict_marker", "古い検索")
	writeBulkRepo(repoNew, "newrep", "new_repo_keep_marker", "新規検索")

	mockClock := quartz.NewMock(t)
	store := codeindex.NewStore(dataDir)
	store.SetClock(mockClock)
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))

	require.NoError(t, store.PromoteRoot(ctx, repoOld))
	mockClock.Advance(time.Second)
	require.NoError(t, store.PromoteRoot(ctx, repoNew))

	// Checkpoint WAL first so the main search-code.db file itself exceeds 1 MiB.
	chkDB, err := sql.Open("sqlite", store.DBPath())
	require.NoError(t, err)
	_, _ = chkDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_ = chkDB.Close()

	mainInfo, err := os.Stat(store.DBPath())
	require.NoError(t, err)
	require.Greater(t, mainInfo.Size(), int64(1048576), "main search-code.db file must exceed 1 MiB before eviction (got %d bytes)", mainInfo.Size())

	// Enforce 1 MiB quota: must evict repoOld, shrink disk bytes <= 1 MiB, and preserve repoNew.
	require.NoError(t, store.SetQuotaBytes(ctx, 1048576))

	afterSnap := store.Status(ctx)
	assert.LessOrEqual(t, afterSnap.DiskBytes, uint64(1048576), "search-code.db must shrink to <= quota on disk")
	canonOld := pathutil.Canonicalize(repoOld)
	canonNew := pathutil.Canonicalize(repoNew)
	assert.NotContains(t, afterSnap.IndexedRoots, canonOld, "LRU older repo must be evicted")
	assert.Contains(t, afterSnap.IndexedRoots, canonNew, "newer repo must be preserved once disk drops under quota")

	// Direct SQL verification: zero orphaned postings in file_trigrams and file_cjk_bigrams for evicted repoOld.
	db, err := sql.Open("sqlite", store.DBPath())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var oldTriHits, oldCJKHits int
	// Check exact distinct trigrams from old_repo_evict_marker.
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_trigrams WHERE file_trigrams MATCH '"old" AND "evi" AND "ict"'`).Scan(&oldTriHits))
	assert.Zero(t, oldTriHits, "evicted repo must leave zero matching rows in file_trigrams")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_cjk_bigrams WHERE file_cjk_bigrams MATCH '"古い"'`).Scan(&oldCJKHits))
	assert.Zero(t, oldCJKHits, "evicted repo must leave zero matching rows in file_cjk_bigrams")
	_, err = db.ExecContext(ctx, `INSERT INTO code_paths(code_paths) VALUES('integrity-check')`)
	require.NoError(t, err)
}

func TestCodeIndex_VC4_DifferentialParityNestedGitIgnoreTrackedBuildCJKFilterSmudgeAndRegexNoLiteral(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("nested gitignore in non-git root", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "sub", "deep"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.tmp\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "sub", ".gitignore"), []byte("*.gen.go\n!keep.gen.go\ndeep/\n"), 0o600))

		require.NoError(t, os.WriteFile(filepath.Join(root, "root.tmp"), []byte("nested_gi_needle\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "skip.gen.go"), []byte("nested_gi_needle\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "keep.gen.go"), []byte("nested_gi_needle\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "deep", "skip.go"), []byte("nested_gi_needle\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "ok.go"), []byte("nested_gi_needle\n"), 0o600))

		res, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
			RootPath:  root,
			MatchMode: codeindex.LiteralMatcher{Needle: "nested_gi_needle"},
		})
		require.NoError(t, err)
		var paths []string
		for _, m := range res.LineMatches {
			paths = append(paths, m.RelPath)
		}
		assert.ElementsMatch(t, []string{"sub/keep.gen.go", "sub/ok.go"}, paths)
	})

	t.Run("differential parity with tracked build/config.go, 2-char Han/Hangul, filter smudge attr, and regex without literal", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		base := t.TempDir()
		wt1 := filepath.Join(base, "wt1")
		wt2 := filepath.Join(base, "wt2")
		require.NoError(t, os.MkdirAll(wt1, 0o700))

		runGit(t, ctx, wt1, "init", "-b", "main")
		runGit(t, ctx, wt1, "config", "user.email", "test@leapmux.dev")
		runGit(t, ctx, wt1, "config", "user.name", "LeapMux Test")

		require.NoError(t, os.MkdirAll(filepath.Join(wt1, "build"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(wt1, "pkg", "nested"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, ".gitignore"), []byte("build/\n*.ignored\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "pkg", ".gitignore"), []byte("nested/drop.txt\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, ".gitattributes"), []byte("pkg/filtered.txt filter=customsmudge\n"), 0o600))

		require.NoError(t, os.WriteFile(filepath.Join(wt1, "build", "config.go"), []byte("package build\nconst Mode = \"tracked_build_config\"\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "pkg", "shared.go"), []byte("package pkg\n// 検索エンジン 오류코드 abc_123 fooBar alphaToken\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "pkg", "filtered.txt"), []byte("filtered_smudge_content xyz_987\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "pkg", "nested", "keep.ts"), []byte("export const label = '検索と오류';\n"), 0o600))

		// Force-add build/config.go even though .gitignore ignores build/.
		runGit(t, ctx, wt1, "add", ".gitignore", ".gitattributes", "pkg")
		runGit(t, ctx, wt1, "add", "-f", "build/config.go")
		runGit(t, ctx, wt1, "commit", "-m", "init corpus")
		runGit(t, ctx, wt1, "worktree", "add", "-b", "branch2", wt2)

		// Ignored untracked files must be skipped by both live scan and indexed search.
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "build", "untracked.go"), []byte("tracked_build_config\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wt1, "pkg", "nested", "drop.txt"), []byte("alphaToken\n"), 0o600))

		store := codeindex.NewStore(dataDir)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, wt1))
		require.NoError(t, store.PromoteRoot(ctx, wt2))

		// Verify filter smudge attribute prevents git:<oid> sharing while shared.go shares git:<oid>.
		db, err := sql.Open("sqlite", store.DBPath())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		var filteredKey, sharedKey string
		var sharedRefs int
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT b.content_key FROM code_entries e JOIN code_blobs b ON b.blob_id = e.blob_id
			WHERE e.rel_path = 'pkg/filtered.txt' LIMIT 1`).Scan(&filteredKey))
		assert.True(t, strings.HasPrefix(filteredKey, "disk:"), "file with filter smudge attr must use disk: key, got %s", filteredKey)

		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT b.content_key, b.ref_count FROM code_entries e JOIN code_blobs b ON b.blob_id = e.blob_id
			WHERE e.rel_path = 'pkg/shared.go' LIMIT 1`).Scan(&sharedKey, &sharedRefs))
		assert.True(t, strings.HasPrefix(sharedKey, "git:"), "clean tracked file must share git: key, got %s", sharedKey)
		assert.Equal(t, 2, sharedRefs)

		// Differential parity: compare indexed SearchRoots vs unindexed reference ScanRoot across diverse queries.
		type queryCase struct {
			name      string
			queryText string
			regex     bool
			caseSens  bool
			wholeWord bool
			langs     []string
			wantFiles []string
		}
		cases := []queryCase{
			{
				name:      "git-tracked build/config.go",
				queryText: "tracked_build_config",
				wantFiles: []string{"build/config.go"},
			},
			{
				name:      "2-char Han query via file_cjk_bigrams",
				queryText: "検索",
				wantFiles: []string{"pkg/nested/keep.ts", "pkg/shared.go"},
			},
			{
				name:      "2-char Hangul query via file_cjk_bigrams",
				queryText: "오류",
				wantFiles: []string{"pkg/nested/keep.ts", "pkg/shared.go"},
			},
			{
				name:      "regex without required literal falls back to live scan",
				queryText: `[a-z]{3}_[0-9]{3}`,
				regex:     true,
				wantFiles: []string{"pkg/filtered.txt", "pkg/shared.go"},
			},
			{
				name:      "regex alternation without common literal",
				queryText: `tracked_build_config|filtered_smudge_content`,
				regex:     true,
				wantFiles: []string{"build/config.go", "pkg/filtered.txt"},
			},
			{
				name:      "case-sensitive whole-word with language filter",
				queryText: "alphaToken",
				caseSens:  true,
				wholeWord: true,
				langs:     []string{"go"},
				wantFiles: []string{"pkg/shared.go"},
			},
		}

		// Use an idle store (unindexed) to run reference live scan via SearchRoots for exact parity.
		refStore := codeindex.NewStore(t.TempDir())
		defer func() { _ = refStore.Close() }()

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				opts := codeindex.SearchRootOptions{
					Roots:         []string{wt1},
					QueryText:     tc.queryText,
					Regex:         tc.regex,
					CaseSensitive: tc.caseSens,
					WholeWord:     tc.wholeWord,
					Languages:     tc.langs,
				}
				indexedRes, err := store.SearchRoots(ctx, opts)
				require.NoError(t, err)
				refRes, err := refStore.SearchRoots(ctx, opts)
				require.NoError(t, err)

				// Indexed and reference scans must produce 100% identical (RelPath, Line, Column, LineText) hits.
				type sig struct {
					rel  string
					line uint32
					col  uint32
					text string
				}
				toSigs := func(ms []codeindex.CodeMatchResult) []sig {
					out := make([]sig, len(ms))
					for i, m := range ms {
						out[i] = sig{m.RelPath, m.Line, m.Column, m.LineText}
					}
					return out
				}
				assert.Equal(t, toSigs(refRes.LineMatches), toSigs(indexedRes.LineMatches), "indexed results must match live reference scan 100%%")

				var gotFiles []string
				for _, m := range indexedRes.LineMatches {
					gotFiles = append(gotFiles, m.RelPath)
				}
				assert.Equal(t, tc.wantFiles, gotFiles)
			})
		}
	})
}

func TestCodeIndex_SC1_GitSubdirectoryDirtyAndUntrackedReconciliation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataDir := t.TempDir()
	repo := t.TempDir()
	subDir := filepath.Join(repo, "sub")
	otherDir := filepath.Join(repo, "other")
	require.NoError(t, os.MkdirAll(subDir, 0o700))
	require.NoError(t, os.MkdirAll(otherDir, 0o700))

	runGit(t, ctx, repo, "init", "-b", "main")
	runGit(t, ctx, repo, "config", "user.email", "test@leapmux.dev")
	runGit(t, ctx, repo, "config", "user.name", "LeapMux Test")

	require.NoError(t, os.WriteFile(filepath.Join(subDir, "tracked.go"), []byte("package sub\n// committed_sub_token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "outside.go"), []byte("package other\n// committed_outside_token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "rename_src.go"), []byte("package other\n// rename_src_token\n"), 0o600))
	runGit(t, ctx, repo, "add", ".")
	runGit(t, ctx, repo, "commit", "-m", "init")

	// Dirty tracked file inside subDir, dirty file outside subDir, and staged rename outside subDir.
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "tracked.go"), []byte("package sub\n// dirty_before_promote_token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "outside.go"), []byte("package other\n// dirty_outside_token\n"), 0o600))
	runGit(t, ctx, repo, "mv", "other/rename_src.go", "other/rename_dst.go")

	store := codeindex.NewStore(dataDir)
	defer func() { _ = store.Close() }()
	require.NoError(t, store.ApplyOwner(ctx, "user-1"))
	require.NoError(t, store.PromoteRoot(ctx, subDir))

	// Dirty tracked file in promoted subdirectory must NOT reuse git:<oid> and must record is_dirty=1.
	db, err := sql.Open("sqlite", store.DBPath())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var contentKey string
	var isDirty int
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT b.content_key, e.is_dirty
		FROM code_entries e JOIN code_blobs b ON b.blob_id = e.blob_id
		WHERE e.rel_path = 'tracked.go' LIMIT 1`).Scan(&contentKey, &isDirty))
	assert.True(t, strings.HasPrefix(contentKey, "disk:"), "dirty tracked file in Git subdir must use disk: key, got %s", contentKey)
	assert.Equal(t, 1, isDirty, "dirty tracked file in Git subdir must set is_dirty=1")

	// Live edit to tracked file and brand-new untracked file after PromoteRoot must be found immediately.
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "tracked.go"), []byte("package sub\n// live_edited_sub_token\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "untracked.go"), []byte("package sub\n// live_untracked_sub_token\n"), 0o600))

	resEdited, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{subDir},
		QueryText: "live_edited_sub_token",
	})
	require.NoError(t, err)
	require.Len(t, resEdited.LineMatches, 1)
	assert.Equal(t, "tracked.go", resEdited.LineMatches[0].RelPath)

	resUntracked, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{subDir},
		QueryText: "live_untracked_sub_token",
	})
	require.NoError(t, err)
	require.Len(t, resUntracked.LineMatches, 1)
	assert.Equal(t, "untracked.go", resUntracked.LineMatches[0].RelPath)

	resOutside, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{subDir},
		QueryText: "dirty_outside_token",
	})
	require.NoError(t, err)
	assert.Empty(t, resOutside.LineMatches)
}

func TestDeepReviewClusterBRegressions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("TRAPS-1 LiteralMatcher handles Unicode case-fold byte-length drift", func(t *testing.T) {
		t.Parallel()
		line := "İ K target_word suffix"
		m := codeindex.LiteralMatcher{Needle: "target_word", CaseSensitive: false, WholeWord: true}
		start, end, ok := m.FindLineMatch(line)
		require.True(t, ok)
		assert.Equal(t, "target_word", line[start:end])
		assert.Equal(t, strings.Index(line, "target_word"), start)
	})

	t.Run("TRAPS-4 codeindex SQLite URI escaping for ? and # paths", func(t *testing.T) {
		t.Parallel()
		dirName := "code#dir?with%special"
		if runtime.GOOS == "windows" {
			dirName = "code#dir%20with%special"
		}
		specialDir := filepath.Join(t.TempDir(), dirName)
		store := codeindex.NewStore(specialDir)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		_, statErr := os.Stat(store.DBPath())
		require.NoError(t, statErr)
	})

	t.Run("SCAN-9 codeindex failed Rebuild transitions to ERROR", func(t *testing.T) {
		t.Parallel()
		roDir := t.TempDir()
		store := codeindex.NewStore(roDir)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))

		// Cancel context so OpenWriterReader fails deterministically on every platform (including Windows and root).
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		err := store.Rebuild(canceledCtx)
		require.Error(t, err)
		snap := store.Status(ctx)
		assert.Equal(t, leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_ERROR, snap.State)
		assert.NotEmpty(t, snap.LastError)
	})

	t.Run("SCAN-11 gitignore escaped leading exclamation marks", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("\\!secret.txt\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "!secret.txt"), []byte("hidden_bang\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "keep.txt"), []byte("keep_bang\n"), 0o600))

		res, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
			RootPath:        root,
			CollectAllFiles: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"keep.txt"}, res.MatchedPaths)
	})

	t.Run("SCAN-12 git CollectAllFiles excludes unstaged-deleted tracked files and symlinks", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		runGit(t, ctx, repo, "init", "-b", "main")
		runGit(t, ctx, repo, "config", "user.email", "test@leapmux.dev")
		runGit(t, ctx, repo, "config", "user.name", "LeapMux Test")
		require.NoError(t, os.WriteFile(filepath.Join(repo, "alive.go"), []byte("package a\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(repo, "deleted.go"), []byte("package d\n"), 0o600))
		require.NoError(t, os.Symlink(filepath.Join(repo, "alive.go"), filepath.Join(repo, "link.go")))
		runGit(t, ctx, repo, "add", ".")
		runGit(t, ctx, repo, "commit", "-m", "init")
		require.NoError(t, os.Remove(filepath.Join(repo, "deleted.go")))

		res, err := codeindex.ScanRoot(ctx, codeindex.ScanOptions{
			RootPath:        repo,
			CollectAllFiles: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"alive.go"}, res.MatchedPaths)
	})

	t.Run("HANDOFF-7 ForgetRoot removes already-deleted worktree under symlinked parent", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		realParent := filepath.Join(t.TempDir(), "real")
		linkParent := filepath.Join(t.TempDir(), "link")
		wtDir := filepath.Join(realParent, "wt")
		require.NoError(t, os.MkdirAll(wtDir, 0o700))
		require.NoError(t, os.Symlink(realParent, linkParent))
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "a.go"), []byte("package a\n// forget_symlink_token\n"), 0o600))

		store := codeindex.NewStore(dataDir)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, filepath.Join(linkParent, "wt")))
		require.Len(t, store.ListIndexedWorktrees(ctx), 1)

		// Delete worktree before ForgetRoot via the symlinked parent path.
		require.NoError(t, os.RemoveAll(wtDir))
		require.NoError(t, store.ForgetRoot(ctx, filepath.Join(linkParent, "wt")))
		assert.Empty(t, store.ListIndexedWorktrees(ctx))
	})

	t.Run("HANDOFF-41 MaxFileBytes above 2 MiB bypasses index and indexed search bumps last_used_ms", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "small.go"), []byte("package s\n// small_lru_token\n"), 0o600))
		bigContent := strings.Repeat("a", 2*1024*1024+1024) + "\nlarge_file_needle_token\n"
		require.NoError(t, os.WriteFile(filepath.Join(root, "big.txt"), []byte(bigContent), 0o600))

		mockClock := quartz.NewMock(t)
		store := codeindex.NewStore(dataDir)
		store.SetClock(mockClock)
		defer func() { _ = store.Close() }()
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, root))

		db, err := sql.Open("sqlite", store.DBPath())
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		var beforeMs int64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT last_used_ms FROM code_repos LIMIT 1`).Scan(&beforeMs))

		mockClock.Advance(5 * time.Second)
		resSmall, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{root},
			QueryText: "small_lru_token",
		})
		require.NoError(t, err)
		require.Len(t, resSmall.LineMatches, 1)
		var afterMs int64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT last_used_ms FROM code_repos LIMIT 1`).Scan(&afterMs))
		assert.Greater(t, afterMs, beforeMs, "indexed search must update code_repos.last_used_ms")

		resBig, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:        []string{root},
			QueryText:    "large_file_needle_token",
			MaxFileBytes: 4 * 1024 * 1024,
		})
		require.NoError(t, err)
		require.Len(t, resBig.LineMatches, 1, "MaxFileBytes > 2 MiB must bypass 2 MiB indexed fast path")
		assert.Equal(t, "big.txt", resBig.LineMatches[0].RelPath)
	})

	t.Run("SCAN-14 slash-named branch ref updates detected after reopen", func(t *testing.T) {
		t.Parallel()
		dataDir := t.TempDir()
		repo := t.TempDir()
		runGit(t, ctx, repo, "init", "-b", "feat/nested")
		runGit(t, ctx, repo, "config", "user.email", "test@leapmux.dev")
		runGit(t, ctx, repo, "config", "user.name", "LeapMux Test")
		require.NoError(t, os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n// initial_slash_token\n"), 0o600))
		runGit(t, ctx, repo, "add", ".")
		runGit(t, ctx, repo, "commit", "-m", "init")

		store := codeindex.NewStore(dataDir)
		require.NoError(t, store.ApplyOwner(ctx, "user-1"))
		require.NoError(t, store.PromoteRoot(ctx, repo))
		require.NoError(t, store.Close())

		// Make an offline commit on feat/nested, then backdate HEAD/index so ONLY refs/heads/feat/nested is newer.
		require.NoError(t, os.WriteFile(filepath.Join(repo, "b.go"), []byte("package b\n// slash_branch_offline_token\n"), 0o600))
		runGit(t, ctx, repo, "add", ".")
		runGit(t, ctx, repo, "commit", "-m", "nested commit")
		old := time.Now().Add(-1 * time.Hour)
		future := time.Now().Add(2 * time.Second)
		require.NoError(t, os.Chtimes(filepath.Join(repo, ".git", "HEAD"), old, old))
		require.NoError(t, os.Chtimes(filepath.Join(repo, ".git", "index"), old, old))
		require.NoError(t, os.Chtimes(filepath.Join(repo, ".git", "refs", "heads"), old, old))
		require.NoError(t, os.Chtimes(filepath.Join(repo, ".git", "refs", "heads", "feat"), old, old))
		require.NoError(t, os.Chtimes(filepath.Join(repo, ".git", "refs", "heads", "feat", "nested"), future, future))

		store2 := codeindex.NewStore(dataDir)
		defer func() { _ = store2.Close() }()
		require.NoError(t, store2.ApplyOwner(ctx, "user-1"))
		res, err := store2.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:     []string{repo},
			QueryText: "slash_branch_offline_token",
		})
		require.NoError(t, err)
		require.Len(t, res.LineMatches, 1, "nested refs/heads/feat/nested update must invalidate stale index")
	})
}

func TestSearchRoots_BooleanFileLevelAndIndexParity_Altitude1(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()

	// Cross-line AND: foo on line 1, bar on line 5.
	require.NoError(t, os.WriteFile(filepath.Join(root, "cross_line.go"), []byte("package p\n// foo here\n// middle\n// middle\n// bar here\n"), 0o600))
	// File with oauth AND mock on different lines: oauth -mock must exclude the whole file.
	require.NoError(t, os.WriteFile(filepath.Join(root, "oauth_mock.go"), []byte("package p\n// mock helper\n// oauth token\n"), 0o600))
	// File with only oauth: oauth -mock must keep this file.
	require.NoError(t, os.WriteFile(filepath.Join(root, "oauth_real.go"), []byte("package p\n// oauth live client\n"), 0o600))
	// Regex + CJK + stemming check files.
	require.NoError(t, os.WriteFile(filepath.Join(root, "regex_ok.go"), []byte("package p\n// foo err_404\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "cjk_only.go"), []byte("package p\n// 인증 서비스\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "stem_check.go"), []byte("package p\n// foo running\n"), 0o600))
	// >50 foo-only lines followed by bar on line 60: MaxPerFile must not hide the file.
	var manyFoo strings.Builder
	manyFoo.WriteString("package p\n")
	for range 55 {
		manyFoo.WriteString("// foo line\n")
	}
	manyFoo.WriteString("// bar tail\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "many_foo.go"), []byte(manyFoo.String()), 0o600))

	unindexed := codeindex.NewStore("")
	indexed := codeindex.NewStore(t.TempDir())
	defer func() { _ = indexed.Close() }()
	require.NoError(t, indexed.ApplyOwner(ctx, "user-1"))
	require.NoError(t, indexed.PromoteRoot(ctx, root))

	matchedFiles := func(store *codeindex.Store, rawQuery string) []string {
		parsed := query.Parse(rawQuery)
		require.Empty(t, parsed.Error, "query %q", rawQuery)
		res, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
			Roots:      []string{root},
			Expr:       parsed.Expr,
			MaxMatches: 500,
			MaxPerFile: 50,
		})
		require.NoError(t, err, "query %q", rawQuery)
		seen := make(map[string]struct{})
		var files []string
		for _, m := range res.LineMatches {
			if _, ok := seen[m.RelPath]; !ok {
				seen[m.RelPath] = struct{}{}
				files = append(files, m.RelPath)
			}
		}
		return files
	}

	cases := []struct {
		name      string
		query     string
		wantFiles []string
	}{
		{"cross-line AND and >50 foo lines", "foo bar", []string{"cross_line.go", "many_foo.go"}},
		{"file-level NOT across lines", "oauth -mock", []string{"oauth_real.go"}},
		{"OR union", "oauth_real OR 인증", []string{"cjk_only.go"}},
		{"AND with regex", `foo /err_\d+/`, []string{"regex_ok.go"}},
		{"OR with CJK", "oauth OR 인증", []string{"oauth_mock.go", "oauth_real.go", "cjk_only.go"}},
		{"no accidental stemming", "foo runs", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotUnindexed := matchedFiles(unindexed, tc.query)
			gotIndexed := matchedFiles(indexed, tc.query)
			assert.ElementsMatch(t, tc.wantFiles, gotUnindexed, "unindexed %q", tc.query)
			assert.ElementsMatch(t, tc.wantFiles, gotIndexed, "indexed %q", tc.query)
		})
	}
}
