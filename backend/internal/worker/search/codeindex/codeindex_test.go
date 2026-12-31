package codeindex_test

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/search/codeindex"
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
	for _, m := range res.Matches {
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
	for _, m := range resAll.Matches {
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
	assert.Empty(t, res.Matches)

	// 2. UTF-16 LE and BE matched + binary counted.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "utf16_target_"},
	})
	require.NoError(t, err)
	require.Len(t, res.Matches, 2)
	assert.Equal(t, uint32(1), res.SkippedBinaryFiles)

	// 3. Long line beyond 16 KiB matched.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:  root,
		MatchMode: codeindex.LiteralMatcher{Needle: "past_16k_marker"},
	})
	require.NoError(t, err)
	require.Len(t, res.Matches, 1)
	assert.Equal(t, "long.js", res.Matches[0].RelPath)
	assert.Equal(t, uint32(1), res.Matches[0].Line)

	// 4. MaxFileBytes skips huge.txt and counts SkippedLargeFiles.
	res, err = codeindex.ScanRoot(ctx, codeindex.ScanOptions{
		RootPath:     root,
		MaxFileBytes: 1024,
		MatchMode:    codeindex.LiteralMatcher{Needle: "long_match_token"},
	})
	require.NoError(t, err)
	assert.Empty(t, res.Matches)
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
	require.Len(t, res.Matches, 1)
	assert.Equal(t, canonWT1, res.Matches[0].RootPath)
	assert.Equal(t, "+1 other worktree", res.Matches[0].DuplicateSummary)

	// With IncludeAllWorktrees=true, both worktrees return hits.
	resAll, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:               []string{wt1, wt2},
		QueryText:           "uniqueTrigramToken",
		IncludeAllWorktrees: true,
	})
	require.NoError(t, err)
	assert.Len(t, resAll.Matches, 2)

	// Regex search using regexp/syntax required literals.
	resRegex, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt1},
		QueryText: `err_code_\d+`,
		Regex:     true,
	})
	require.NoError(t, err)
	require.Len(t, resRegex.Matches, 1)
	assert.Equal(t, "src/app.go", resRegex.Matches[0].RelPath)

	// 2-rune CJK/Hangul query via file_cjk_bigrams companion table.
	resCJK, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt1},
		QueryText: "토큰",
	})
	require.NoError(t, err)
	require.Len(t, resCJK.Matches, 1)

	// Live working-tree edit in wt2 is found immediately without manual PromoteRoot.
	require.NoError(t, os.WriteFile(filepath.Join(wt2, "src", "app.go"), []byte("package app\n// freshly_edited_in_wt2\n"), 0o600))
	resDirty, err := store.SearchRoots(ctx, codeindex.SearchRootOptions{
		Roots:     []string{wt2},
		QueryText: "freshly_edited_in_wt2",
	})
	require.NoError(t, err)
	require.Len(t, resDirty.Matches, 1)
	assert.Equal(t, canonWT2, resDirty.Matches[0].RootPath)

	// Forget both worktrees and verify zero entries/blobs/repos + code_paths integrity-check.
	require.NoError(t, store.ForgetRoot(ctx, wt1))
	require.NoError(t, store.ForgetRoot(ctx, wt2))
	var entries, blobs, repos int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_entries`).Scan(&entries))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_blobs`).Scan(&blobs))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM code_repos`).Scan(&repos))
	assert.Zero(t, entries)
	assert.Zero(t, blobs)
	assert.Zero(t, repos)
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
