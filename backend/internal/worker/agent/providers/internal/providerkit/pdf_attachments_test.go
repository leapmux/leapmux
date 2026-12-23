package providerkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pdfFile(name string, data ...byte) *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: name, MimeType: "application/pdf", Data: data}
}

func pdfPlan(t *testing.T, dir string) PDFInput {
	t.Helper()
	plan, err := PlanPDFInput(dir, "", []*leapmuxv1.Attachment{pdfFile("a.pdf", 0, 255), pdfFile("a.pdf", 1)})
	require.NoError(t, err)
	return plan
}

func pdfEntries(t *testing.T, text, prefix string, names ...string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimPrefix(text, prefix), "\n")
	require.Len(t, lines, len(names)+1)
	require.Equal(t, "Attached PDF files. Read the files with your tools if needed.", lines[0])
	var paths []string
	for i, name := range names {
		path, err := agenttest.PDFMappingPath(lines[i+1], name)
		require.NoError(t, err)
		require.True(t, filepath.IsAbs(path))
		require.Equal(t, fmt.Sprintf("%03d.pdf", i+1), filepath.Base(path))
		require.Regexp(t, "^[a-z0-9]{13}$", filepath.Base(filepath.Dir(path)))
		paths = append(paths, path)
	}
	return paths
}

func TestPlanPDFInput(t *testing.T) {
	t.Parallel()
	text := &leapmuxv1.Attachment{Filename: "a.txt", Data: []byte("a")}
	image := &leapmuxv1.Attachment{Filename: "a.png", Data: []byte{0}}
	audio := &leapmuxv1.Attachment{Filename: "a.wav", Data: []byte{1}}
	for _, files := range [][]*leapmuxv1.Attachment{nil, {}, {nil}, {text}, {image}, {audio}} {
		p, err := PlanPDFInput("", "  exact  ", files)
		require.NoError(t, err)
		assert.Equal(t, "  exact  ", p.Content)
		assert.Equal(t, agent.ClassifyAttachments(files), p.Attachments)
		require.NoError(t, p.Write())
	}
	dir := t.TempDir()
	one, two := pdfFile("a.pdf", 0, 255), pdfFile("a.pdf", 255, 0)
	input := []*leapmuxv1.Attachment{nil, text, one, nil, image, two, audio}
	plan, err := PlanPDFInput(dir, "/review now", input)
	require.NoError(t, err)
	paths := pdfEntries(t, plan.Content, "/review now\n\n", "a.pdf", "a.pdf")
	assert.Equal(t, agent.ClassifyAttachments([]*leapmuxv1.Attachment{text, image, audio}), plan.Attachments)
	assert.Equal(t, []*leapmuxv1.Attachment{nil, text, one, nil, image, two, audio}, input)
	require.NoDirExists(t, filepath.Join(dir, ".leapmux"))
	require.NoError(t, plan.Write())
	for i, att := range []*leapmuxv1.Attachment{one, two} {
		data, err := os.ReadFile(paths[i])
		require.NoError(t, err)
		assert.Equal(t, att.Data, data)
	}
	blank, err := PlanPDFInput(dir, " \n", []*leapmuxv1.Attachment{one})
	require.NoError(t, err)
	pdfEntries(t, blank.Content, "", "a.pdf")
}

func TestPDFInputValidatesRemaining(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	text := &leapmuxv1.Attachment{Filename: "note.txt", Data: []byte("text")}
	image := &leapmuxv1.Attachment{Filename: "image.png", Data: []byte{1}}
	var checked []string
	validate := func(att agent.ClassifiedAttachment) error {
		checked = append(checked, att.Filename)
		return ValidateTextAndImageAttachment("probe", att)
	}
	ordinary, err := PlanPDFInput("", "", []*leapmuxv1.Attachment{nil, text})
	require.NoError(t, err)
	require.NoError(t, ordinary.ValidateRemaining(validate))
	assert.Equal(t, []string{"note.txt"}, checked)

	checked = nil
	binary := &leapmuxv1.Attachment{Filename: "bad.bin", Data: []byte{255, 0}}
	nonPDFRefused, err := PlanPDFInput("", "", []*leapmuxv1.Attachment{text, binary})
	require.NoError(t, err)
	require.ErrorContains(t, nonPDFRefused.ValidateRemaining(validate), "bad.bin")
	assert.Equal(t, []string{"note.txt", "bad.bin"}, checked)

	checked = nil
	pdf := pdfFile("report.pdf", 0, 255)
	mixed, err := PlanPDFInput(dir, "", []*leapmuxv1.Attachment{text, nil, pdf, image})
	require.NoError(t, err)
	require.NoError(t, mixed.ValidateRemaining(validate))
	assert.Equal(t, []string{"note.txt", "image.png"}, checked)

	checked = nil
	refused, err := PlanPDFInput(dir, "", []*leapmuxv1.Attachment{pdf, text, binary, image})
	require.NoError(t, err)
	require.ErrorContains(t, refused.ValidateRemaining(validate), "bad.bin")
	assert.Equal(t, []string{"note.txt", "bad.bin"}, checked)
	assert.NoDirExists(t, filepath.Join(dir, ".leapmux"))
}

func TestPDFInputNames(t *testing.T) {
	t.Parallel()
	names := []string{"a.pdf", "A.PDF", "..", "../dir/b.pdf", `dir\c.pdf`, "CON.pdf", "/", "x\n\"你好.txt", strings.Repeat("a", 1024), "a\u2028b.pdf"}
	files := make([]*leapmuxv1.Attachment, 0, len(names))
	for _, name := range names {
		files = append(files, pdfFile(name, 1))
	}
	files[0].MimeType = ""
	files[1].MimeType = "application/octet-stream"
	other := &leapmuxv1.Attachment{Filename: "file.pdf", MimeType: "text/plain", Data: []byte("text")}
	plan, err := PlanPDFInput(t.TempDir(), "", append(files, other))
	require.NoError(t, err)
	require.Equal(t, agent.ClassifyAttachments([]*leapmuxv1.Attachment{other}), plan.Attachments)
	require.NoError(t, plan.Write())
	assert.NotContains(t, plan.Content, "\u2028")
	paths := pdfEntries(t, plan.Content, "", "a.pdf", "A.PDF", "attachment.pdf", "b.pdf", "c.pdf", "_CON.pdf", "attachment.pdf", "x__你好.txt", names[8], names[9])
	for _, path := range paths {
		assert.FileExists(t, path)
	}
}

func TestPDFInputLimits(t *testing.T) {
	t.Parallel()
	const limit = contracts.MaxAgentInputItemBytes
	data := make([]byte, limit+1)
	count := make([]*leapmuxv1.Attachment, 101)
	for i := range count {
		count[i] = pdfFile("tiny.pdf", 1)
	}
	text := &leapmuxv1.Attachment{Filename: "one.txt", Data: []byte("1")}
	for _, files := range [][]*leapmuxv1.Attachment{{pdfFile("empty.pdf")}, {pdfFile("large.pdf", data...)}, {text, pdfFile("full.pdf", data[:limit]...)}, count} {
		dir := t.TempDir()
		_, err := PlanPDFInput(dir, "", files)
		require.Error(t, err)
		assert.NoDirExists(t, filepath.Join(dir, ".leapmux"))
	}
	for _, files := range [][]*leapmuxv1.Attachment{{pdfFile("full.pdf", data[:limit]...)}, {text, pdfFile("mixed.pdf", data[:limit-1]...)}, count[:100]} {
		p, err := PlanPDFInput(t.TempDir(), "expanded text", files)
		require.NoError(t, err)
		require.NoError(t, p.Write())
		last := p.batch.files[len(p.batch.files)-1]
		b, err := os.ReadFile(filepath.Join(p.batch.dir, last.Leaf))
		require.NoError(t, err)
		assert.Equal(t, files[len(files)-1].Data, b)
		if len(files) == 100 {
			assert.Equal(t, "100.pdf", last.Leaf)
		}
	}
}

func TestPDFInputWritesPrivateFiles(t *testing.T) {
	t.Parallel()
	for _, layout := range []string{"plain", "git", "nested", "linked", "spaces", "blocked exclude"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			git := layout != "plain" && layout != "spaces"
			if git {
				root = testutil.NewGitRepo(t)
			}
			switch layout {
			case "linked":
				linked := filepath.Join(t.TempDir(), "linked")
				require.NoError(t, exec.Command("git", "-C", root, "worktree", "add", "--detach", linked, "HEAD").Run())
				root = linked
			case "spaces":
				root = filepath.Join(root, "space here")
				require.NoError(t, os.Mkdir(root, 0o700))
			case "blocked exclude":
				exclude := filepath.Join(root, ".git", "info", "exclude")
				require.NoError(t, os.RemoveAll(exclude))
				require.NoError(t, os.MkdirAll(exclude, 0o700))
			}
			wd := root
			if layout == "nested" {
				wd = filepath.Join(root, "nested")
				require.NoError(t, os.Mkdir(wd, 0o700))
			}
			p := pdfPlan(t, wd)
			paths := pdfEntries(t, p.Content, "", "a.pdf", "a.pdf")
			require.NoError(t, p.Write())
			resolved, err := filepath.EvalSymlinks(root)
			require.NoError(t, err)
			actual, err := filepath.EvalSymlinks(filepath.Dir(p.batch.dir))
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(resolved, ".leapmux", "uploads"), actual)
			b, err := os.ReadFile(paths[0])
			require.NoError(t, err)
			assert.Equal(t, []byte{0, 255}, b)
			if runtime.GOOS != "windows" {
				for name, perm := range map[string]os.FileMode{paths[0]: 0o600, p.batch.dir: 0o700, filepath.Dir(p.batch.dir): 0o700} {
					info, err := os.Stat(name)
					require.NoError(t, err)
					assert.Equal(t, perm, info.Mode().Perm())
				}
			}
			if layout == "blocked exclude" {
				require.Error(t, repopaths.EnsureExcludedIfInside(p.batch.dir))
			} else if git {
				require.NoError(t, exec.Command("git", "-C", root, "check-ignore", "-q", "--", paths[0]).Run())
				status, err := exec.Command("git", "-C", root, "status", "--porcelain").Output()
				require.NoError(t, err)
				assert.Empty(t, status)
			}
		})
	}
}

func TestPDFInputWriteFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	for _, wd := range []string{"", ".", file, filepath.Join(dir, "missing")} {
		_, err := PlanPDFInput(wd, "", []*leapmuxv1.Attachment{pdfFile("doc.pdf", 1)})
		require.Error(t, err)
	}
	for _, change := range []string{"delete", "delete checkout", "replace", "blocked", "duplicate", "existing", "link", "internal link"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if change == "delete checkout" {
				root = testutil.NewGitRepo(t)
			}
			p := pdfPlan(t, root)
			target := t.TempDir()
			switch change {
			case "delete", "delete checkout":
				require.NoError(t, os.RemoveAll(root))
			case "replace":
				require.NoError(t, os.Rename(root, filepath.Join(target, "original")))
				require.NoError(t, os.Mkdir(root, 0o700))
			case "blocked":
				require.NoError(t, os.WriteFile(filepath.Join(root, ".leapmux"), nil, 0o600))
			case "duplicate":
				p.batch.files[1].Leaf = p.batch.files[0].Leaf
			case "existing":
				require.NoError(t, os.MkdirAll(p.batch.dir, 0o700))
			case "link", "internal link":
				if change == "internal link" {
					target = filepath.Join(root, "tracked")
					require.NoError(t, os.Mkdir(target, 0o700))
				}
				if err := os.Symlink(target, filepath.Join(root, ".leapmux")); err != nil {
					if runtime.GOOS == "windows" || os.IsPermission(err) {
						t.Skipf("directory links unavailable: %v", err)
					}
					require.NoError(t, err)
				}
			}
			require.Error(t, p.Write())
			if change == "existing" {
				assert.DirExists(t, p.batch.dir)
			} else {
				assert.NoDirExists(t, p.batch.dir)
			}
			switch change {
			case "delete", "delete checkout":
				assert.NoDirExists(t, root)
			case "replace":
				assert.NoDirExists(t, filepath.Join(root, ".leapmux"))
			case "link", "internal link":
				assert.NoDirExists(t, filepath.Join(target, "uploads"))
			}
		})
	}
}

func TestPDFInputSurvivesNewDispatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var wg sync.WaitGroup
	start := make(chan struct{})
	plans := make([]PDFInput, 16)
	errs := make([]error, len(plans))
	for i := range plans {
		plan, err := PlanPDFInput(dir, "", []*leapmuxv1.Attachment{pdfFile("same.pdf", byte(i))})
		require.NoError(t, err)
		plans[i] = plan
		wg.Go(func() { <-start; errs[i] = plans[i].Write() })
	}
	close(start)
	wg.Wait()
	require.NoError(t, pdfPlan(t, dir).Write())
	seen := map[string]bool{}
	for i, p := range plans {
		require.NoError(t, errs[i])
		assert.False(t, seen[p.batch.dir])
		seen[p.batch.dir] = true
		require.Error(t, p.Write())
		b, err := os.ReadFile(filepath.Join(p.batch.dir, "001.pdf"))
		require.NoError(t, err)
		assert.Equal(t, []byte{byte(i)}, b)
	}
}

func TestPDFInputConcurrentBatchCollision(t *testing.T) {
	t.Parallel()
	plan := pdfPlan(t, t.TempDir())
	paths := pdfEntries(t, plan.Content, "", "a.pdf", "a.pdf")
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- plan.Write()
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, os.ErrExist)
	for i, want := range [][]byte{{0, 255}, {1}} {
		got, err := os.ReadFile(paths[i])
		require.NoError(t, err)
		assert.Equal(t, want, got, "the losing writer must leave the complete batch intact")
	}
}

func TestPDFInputRootReplacement(t *testing.T) {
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
	batchHandle, err := createUploadDirectory(root, "batch", true)
	require.NoError(t, err)
	handle := batchHandle
	require.NoError(t, writeNewFile(batchHandle, UploadFile{Leaf: "001.pdf", Data: []byte("%PDF")}))

	require.NoError(t, rollbackUpload(root, &batchHandle, "batch"))
	assert.Nil(t, batchHandle)
	_, statErr := handle.Stat(".")
	require.ErrorIs(t, statErr, os.ErrClosed, "rollbackUpload must close batchHandle before removing the batch directory")
	assert.NoDirExists(t, filepath.Join(dir, "batch"))
}

func TestPlanUploadBatchCustomNameAndValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	batch, err := PlanUploadBatch(dir, "agent-1", "20261213T000000Z-abc", []UploadFile{{Leaf: "notes.txt", Data: []byte("hello")}})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".leapmux", "uploads", "agent-1", "20261213T000000Z-abc"), batch.Dir())
	require.Equal(t, []string{filepath.Join(batch.Dir(), "notes.txt")}, batch.Paths())
	require.NoError(t, batch.Write())
	got, err := os.ReadFile(batch.Paths()[0])
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))

	_, err = PlanUploadBatch(dir, "../escape", "ok", nil)
	require.ErrorContains(t, err, "invalid upload category")
	_, err = PlanUploadBatch(dir, ".", "ok", nil)
	require.ErrorContains(t, err, "invalid upload category")
	_, err = PlanUploadBatch(dir, "agent-1", "../escape", nil)
	require.ErrorContains(t, err, "invalid upload batch name")
	_, err = PlanUploadBatch(dir, "agent-1", ".", nil)
	require.ErrorContains(t, err, "invalid upload batch name")
	_, err = PlanUploadBatch("relative/dir", "agent-1", "ok", nil)
	require.ErrorContains(t, err, "absolute working directory")

	direct, err := PlanUploadBatch(dir, "", "ok", nil)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".leapmux", "uploads", "ok"), direct.Dir(), "an empty category adds no directory level")
	_, err = PlanUploadBatch(dir, "", "../escape", nil)
	require.ErrorContains(t, err, "invalid upload batch name")

	emptyDir := t.TempDir()
	emptyBatch, err := PlanUploadBatch(emptyDir, "agent-1", "", nil)
	require.NoError(t, err)
	assert.Empty(t, emptyBatch.Paths())
	require.NoError(t, emptyBatch.Write())
	assert.NoDirExists(t, filepath.Join(emptyDir, ".leapmux"), "an empty batch writes no directory")
}

func TestBeforeUploadReturnsForTestIsScopedToDir(t *testing.T) {
	t.Parallel()
	dirA := t.TempDir()
	dirB := t.TempDir()
	calls := 0
	cleanup := BeforeUploadReturnsForTest(dirA, func() { calls++ })
	t.Cleanup(cleanup)

	require.NoError(t, pdfPlan(t, dirB).Write())
	assert.Zero(t, calls)
	require.NoError(t, pdfPlan(t, dirA).Write())
	assert.Equal(t, 1, calls)
	cleanup()
	require.NoError(t, pdfPlan(t, dirA).Write())
	assert.Equal(t, 1, calls)
}

func TestPDFInputValidateRemainingRunsWithoutPDFs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	plan, err := PlanPDFInput(dir, "Check binary.", []*leapmuxv1.Attachment{
		{Filename: "archive.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0xfe, 0x00}},
	})
	require.NoError(t, err)
	require.False(t, plan.HasPDFs())
	err = plan.ValidateRemaining(func(att agent.ClassifiedAttachment) error {
		return ValidateTextImageAndPDFAttachment("test-provider", att)
	})
	require.ErrorContains(t, err, "archive.bin")
}
