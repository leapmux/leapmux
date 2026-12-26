package uploads

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"weak"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadRootReplacement(t *testing.T) {
	t.Parallel()
	outer := t.TempDir()
	dir := filepath.Join(outer, "project")
	require.NoError(t, os.Mkdir(dir, 0o700))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	info, err := root.Stat(".")
	require.NoError(t, err)
	require.NoError(t, verifyUploadRoot(dir, info))
	if err := os.Rename(dir, filepath.Join(outer, "moved")); err != nil {
		require.Equal(t, "windows", runtime.GOOS)
		require.True(t, os.IsPermission(err) || strings.Contains(err.Error(), "another process"))
		require.NoError(t, verifyUploadRoot(dir, info))
		dir = filepath.Join(outer, "other")
	}
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.ErrorContains(t, verifyUploadRoot(dir, info), "root identity")
}

func TestRollbackUploadClosesBatchHandleBeforeRemoval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	require.NoError(t, root.Mkdir("batch", 0o700))
	batchHandle, err := openRealDirectory(root, "batch")
	require.NoError(t, err)
	handle := batchHandle
	require.NoError(t, writeNewFile(batchHandle, File{Leaf: "001.pdf", Data: []byte("%PDF")}))

	require.NoError(t, rollbackUpload(root, &batchHandle, "batch"))
	assert.Nil(t, batchHandle)
	_, statErr := handle.Stat(".")
	require.ErrorIs(t, statErr, os.ErrClosed, "rollbackUpload must close batchHandle before removing the batch directory")
	assert.NoDirExists(t, filepath.Join(dir, "batch"))
}

func TestPlanUploadBatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	batch, err := PlanBatch(dir, []File{{Leaf: "notes.txt", Data: []byte("hello")}})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".leapmux", "uploads"), filepath.Dir(batch.Dir()))
	require.Equal(t, []string{filepath.Join(batch.Dir(), "notes.txt")}, batch.Paths())
	require.NoError(t, batch.Write())
	got, err := os.ReadFile(batch.Paths()[0])
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))

	next, err := PlanBatch(dir, nil)
	require.NoError(t, err)
	assert.NotEqual(t, batch.Dir(), next.Dir(), "each batch gets its own directory")

	_, err = PlanBatch("relative/dir", nil)
	require.ErrorContains(t, err, "absolute working directory")

	_, err = PlanBatch(filepath.Join(dir, "missing"), nil)
	require.Error(t, err)

	emptyDir := t.TempDir()
	emptyBatch, err := PlanBatch(emptyDir, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyBatch.Paths())
	require.NoError(t, emptyBatch.Write())
	assert.NoDirExists(t, filepath.Join(emptyDir, ".leapmux"), "an empty batch writes no directory")
}

func TestUploadBatchRefusesAnInvalidFilename(t *testing.T) {
	t.Parallel()
	for _, leaf := range []string{"", ".", "..", "../escape", "nested/file"} {
		dir := t.TempDir()
		batch, err := PlanBatch(dir, []File{{Leaf: leaf, Data: []byte("x")}})
		require.NoError(t, err)
		require.ErrorContains(t, batch.Write(), "invalid upload filename", "leaf %q", leaf)
		assert.NoDirExists(t, batch.Dir(), "leaf %q", leaf)
	}
}

func TestBeforeUploadReturnsForTestIsScopedToDir(t *testing.T) {
	t.Parallel()
	dirA := t.TempDir()
	dirB := t.TempDir()
	calls := 0
	cleanup := BeforeUploadReturnsForTest(dirA, func() { calls++ })
	t.Cleanup(cleanup)

	batchB, err := PlanBatch(dirB, []File{{Leaf: "b.txt", Data: []byte("b")}})
	require.NoError(t, err)
	require.NoError(t, batchB.Write())
	assert.Zero(t, calls)

	batchA1, err := PlanBatch(dirA, []File{{Leaf: "a1.txt", Data: []byte("a1")}})
	require.NoError(t, err)
	require.NoError(t, batchA1.Write())
	assert.Equal(t, 1, calls)

	cleanup()
	batchA2, err := PlanBatch(dirA, []File{{Leaf: "a2.txt", Data: []byte("a2")}})
	require.NoError(t, err)
	require.NoError(t, batchA2.Write())
	assert.Equal(t, 1, calls)
}

// This test runs alone on purpose. A hook of a parallel test raises the shared
// counter, and that hides a counter that is too low.
func TestBeforeUploadReturnsForTestCleanupRunsOnce(t *testing.T) {
	cleanup := BeforeUploadReturnsForTest(t.TempDir(), func() {})
	cleanup()
	cleanup()

	dir := t.TempDir()
	calls := 0
	t.Cleanup(BeforeUploadReturnsForTest(dir, func() { calls++ }))
	batch, err := PlanBatch(dir, []File{{Leaf: "a.txt", Data: []byte("a")}})
	require.NoError(t, err)
	require.NoError(t, batch.Write())
	assert.Equal(t, 1, calls, "a second call of a cleanup function must not hide the hook of another directory")
}

// An answer keeps its batch until the delivery ends, because a failed delivery
// removes the files. The contents, up to 10 MiB, must not stay with it.
func TestBatchWriteReleasesTheContents(t *testing.T) {
	t.Parallel()
	data := make([]byte, 1<<20)
	contents := weak.Make(&data[0])
	batch, err := PlanBatch(t.TempDir(), []File{{Leaf: "a.bin", Data: data}})
	require.NoError(t, err)
	held := batch
	require.NoError(t, batch.Write())
	data = nil

	runtime.GC()
	assert.Nil(t, contents.Value(), "a written batch must not hold the contents of its files")
	require.NoError(t, held.Remove(), "a copy of the batch still removes the files")
	assert.NoDirExists(t, held.Dir())
}

func TestMixedAttachmentBatchWriteAndRemove(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	taken := map[string]bool{}
	files := []File{
		{Leaf: FileNameForAttachment("screenshot", contracts.AttachmentMediaImageMIMEPng, contracts.AttachmentMediaKindImage, taken), Data: []byte{0x89, 'P', 'N', 'G'}},
		{Leaf: FileNameForAttachment("spec", contracts.AttachmentMediaDocumentMIMEPdf, contracts.AttachmentMediaKindPdf, taken), Data: []byte("%PDF-1.7")},
		{Leaf: FileNameForAttachment("Notes.txt", "text/plain", contracts.AttachmentMediaKindText, taken), Data: []byte("first")},
		{Leaf: FileNameForAttachment("notes.txt", "text/plain", contracts.AttachmentMediaKindText, taken), Data: []byte("second")},
		{Leaf: FileNameForAttachment(`dir\CON:bad?.bin`, "application/octet-stream", contracts.AttachmentMediaKindBinary, taken), Data: []byte{0x00, 0x01, 0x02}},
		{Leaf: FileNameForAttachment("CON.pdf", contracts.AttachmentMediaDocumentMIMEPdf, contracts.AttachmentMediaKindPdf, taken), Data: []byte("%PDF-2")},
		{Leaf: FileNameForAttachment(".pdf", contracts.AttachmentMediaDocumentMIMEPdf, contracts.AttachmentMediaKindPdf, taken), Data: []byte("%PDF-3")},
	}
	assert.Equal(t, []string{
		"screenshot.png",
		"spec.pdf",
		"Notes.txt",
		"notes-2.txt",
		"CON_bad_.bin",
		"_CON.pdf",
		"attachment.pdf",
	}, []string{files[0].Leaf, files[1].Leaf, files[2].Leaf, files[3].Leaf, files[4].Leaf, files[5].Leaf, files[6].Leaf})

	batch1, err := PlanBatch(repo, files)
	require.NoError(t, err)
	batch2, err := PlanBatch(repo, []File{{Leaf: "sibling.bin", Data: []byte{9}}})
	require.NoError(t, err)

	require.NoError(t, batch1.Write())
	require.NoError(t, batch2.Write())

	assert.Equal(t, filepath.Join(repo, ".leapmux", "uploads"), filepath.Dir(batch1.Dir()))
	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(batch1.Dir())
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
		fileInfo, err := os.Stat(batch1.Paths()[0])
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())
	}

	rel, err := filepath.Rel(repo, batch1.Paths()[0])
	require.NoError(t, err)
	assert.NoError(t, exec.Command("git", "-C", repo, "check-ignore", "-q", filepath.ToSlash(rel)).Run())

	require.NoError(t, batch1.Remove())
	assert.NoDirExists(t, batch1.Dir())
	assert.FileExists(t, batch2.Paths()[0], "removing one batch must not touch sibling batches")
	require.NoError(t, batch1.Remove(), "removing an already-absent batch returns nil")
}

func TestBatchWriteRollsBackOnRootIdentityChange(t *testing.T) {
	t.Parallel()
	outer := t.TempDir()
	root := filepath.Join(outer, "workspace")
	require.NoError(t, os.Mkdir(root, 0o700))

	batch, err := PlanBatch(root, []File{{Leaf: "a.txt", Data: []byte("hello")}})
	require.NoError(t, err)
	moved := filepath.Join(outer, "moved")
	cleanup := BeforeUploadReturnsForTest(root, func() {
		if renameErr := os.Rename(root, moved); renameErr == nil {
			_ = os.Mkdir(root, 0o700)
		}
	})
	t.Cleanup(cleanup)

	err = batch.Write()
	if runtime.GOOS == "windows" && err == nil {
		t.Skip("Windows keeps the open root handle from being renamed during Write")
	}
	require.ErrorContains(t, err, "root identity")
	assert.NoDirExists(t, filepath.Join(moved, ".leapmux", "uploads", filepath.Base(batch.Dir())))
}

func TestBatchRemoveSecurityAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("zero value returns nil", func(t *testing.T) {
		t.Parallel()
		var zero Batch
		assert.NoError(t, zero.Remove())
	})

	t.Run("already absent batch returns nil", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		batch, err := PlanBatch(dir, []File{{Leaf: "a.txt", Data: []byte("x")}})
		require.NoError(t, err)
		assert.NoError(t, batch.Remove())
	})

	t.Run("replaced root refuses and deletes nothing in replacement", func(t *testing.T) {
		t.Parallel()
		outer := t.TempDir()
		root := filepath.Join(outer, "workspace")
		require.NoError(t, os.Mkdir(root, 0o700))
		batch, err := PlanBatch(root, []File{{Leaf: "a.txt", Data: []byte("x")}})
		require.NoError(t, err)
		require.NoError(t, batch.Write())

		require.NoError(t, os.Rename(root, filepath.Join(outer, "original")))
		require.NoError(t, os.MkdirAll(batch.Dir(), 0o700))
		victim := filepath.Join(batch.Dir(), "keep.txt")
		require.NoError(t, os.WriteFile(victim, []byte("precious"), 0o600))

		require.ErrorContains(t, batch.Remove(), "root identity")
		assert.FileExists(t, victim)
	})

	t.Run("symlink uploads category refuses and deletes nothing outside", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outside := t.TempDir()
		batch, err := PlanBatch(root, []File{{Leaf: "a.txt", Data: []byte("x")}})
		require.NoError(t, err)
		leaf := filepath.Base(batch.Dir())
		victimDir := filepath.Join(outside, leaf)
		require.NoError(t, os.Mkdir(victimDir, 0o700))
		victim := filepath.Join(victimDir, "keep.txt")
		require.NoError(t, os.WriteFile(victim, []byte("precious"), 0o600))

		require.NoError(t, os.MkdirAll(filepath.Join(root, ".leapmux"), 0o700))
		if err := os.Symlink(outside, filepath.Join(root, ".leapmux", "uploads")); err != nil {
			if runtime.GOOS == "windows" || os.IsPermission(err) {
				t.Skipf("directory links unavailable: %v", err)
			}
			require.NoError(t, err)
		}

		require.ErrorContains(t, batch.Remove(), "symbolic link")
		assert.FileExists(t, victim)
	})

	t.Run("symlink batch leaf refuses and deletes nothing outside", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outside := t.TempDir()
		victim := filepath.Join(outside, "keep.txt")
		require.NoError(t, os.WriteFile(victim, []byte("precious"), 0o600))

		batch, err := PlanBatch(root, []File{{Leaf: "a.txt", Data: []byte("x")}})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(batch.Dir()), 0o700))
		if err := os.Symlink(outside, batch.Dir()); err != nil {
			if runtime.GOOS == "windows" || os.IsPermission(err) {
				t.Skipf("directory links unavailable: %v", err)
			}
			require.NoError(t, err)
		}

		require.ErrorContains(t, batch.Remove(), "symbolic link")
		assert.FileExists(t, victim)
	})
}

func TestAppendPathList(t *testing.T) {
	t.Parallel()
	const one, many = "One file:", "Many files:"
	assert.Equal(t, " text ", AppendPathList(" text ", one, many, nil), "no path leaves the content unchanged")
	assert.Equal(t, "One file:\n- /a", AppendPathList("", one, many, []string{"/a"}))
	assert.Equal(t, "One file:\n- /a", AppendPathList(" \n\t", one, many, []string{"/a"}), "blank content adds no paragraph")
	assert.Equal(t, "/compact now \n\nMany files:\n- /a\n- /b", AppendPathList("/compact now ", one, many, []string{"/a", "/b"}),
		"the content stays byte for byte before the list")
}
