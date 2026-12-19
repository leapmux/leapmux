package providerkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/repopaths"
)

func steerTestImage(name, mimeType string, data ...byte) agent.ClassifiedAttachment {
	return agent.ClassifiedAttachment{Filename: name, MIMEType: mimeType, Data: data, Kind: contracts.AttachmentMediaKindImage}
}

func steerTestText(name string) agent.ClassifiedAttachment {
	return agent.ClassifiedAttachment{Filename: name, MIMEType: "text/plain", Data: []byte("notes"), Kind: contracts.AttachmentMediaKindText}
}

func TestTextOnlySteer(t *testing.T) {
	t.Parallel()
	assert.NoError(t, TextOnlySteer("Hermes", nil))
	err := TextOnlySteer("Hermes", []agent.ClassifiedAttachment{steerTestText("probe.txt")})
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	assert.Contains(t, err.Error(), "Hermes cannot steer with")
	assert.Contains(t, err.Error(), `"probe.txt"`)
}

// PlanSteerImages takes the images and returns the other attachments in their
// order, and it writes nothing.
func TestPlanSteerImagesSplitsTheImagesFromTheOtherAttachments(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pdf := agent.ClassifiedAttachment{Filename: "spec.pdf", MIMEType: contracts.AttachmentMediaDocumentMIMEPdf, Data: []byte("%PDF"), Kind: contracts.AttachmentMediaKindPdf}
	images, others, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{
		steerTestText("a.txt"),
		steerTestImage("shot.png", contracts.AttachmentMediaImageMIMEPng, 1),
		pdf,
		steerTestImage("photo.jpg", contracts.AttachmentMediaImageMIMEJpeg, 2),
	})
	require.NoError(t, err)
	assert.Equal(t, []agent.ClassifiedAttachment{steerTestText("a.txt"), pdf}, others)
	require.Len(t, images.batch.files, 2)
	assert.Equal(t, "shot.png", images.batch.files[0].Leaf)
	assert.Equal(t, "photo.jpg", images.batch.files[1].Leaf)
	assert.Contains(t, images.Text(""), filepath.Join(images.batch.dir, "shot.png"))
	assert.Equal(t, filepath.Join(dir, ".leapmux", "uploads", "steer-images"), filepath.Dir(images.batch.dir))
	_, statErr := os.Stat(filepath.Join(dir, ".leapmux"))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "planning writes nothing")
}

// A steer without an image keeps its text, writes nothing, and needs no
// working directory.
func TestPlanSteerImagesWithoutAnImage(t *testing.T) {
	t.Parallel()
	for _, attachments := range [][]agent.ClassifiedAttachment{nil, {}, {steerTestText("a.txt")}} {
		images, others, err := PlanSteerImages("", attachments)
		require.NoError(t, err)
		if len(attachments) == 0 {
			assert.Empty(t, others)
		} else {
			assert.Equal(t, attachments, others, "every attachment that is not an image comes back unchanged")
		}
		assert.Equal(t, "Keep going.", images.Text("Keep going."))
		assert.Empty(t, images.Text(""))
		require.NoError(t, images.Write())
	}
}

// An image needs an absolute working directory to hold its file; without one
// the steer is unsupported, so the input goes in the next turn.
func TestPlanSteerImagesRefusesAWorkingDirectoryThatIsNotAbsolute(t *testing.T) {
	t.Parallel()
	for _, workingDir := range []string{"", "relative/dir"} {
		_, _, err := PlanSteerImages(workingDir, []agent.ClassifiedAttachment{steerTestImage("shot.png", contracts.AttachmentMediaImageMIMEPng, 1)})
		require.ErrorIs(t, err, agent.ErrSteeringUnsupported, "working directory %q", workingDir)
		assert.Contains(t, err.Error(), `"shot.png"`)
	}
}

// A working directory that no longer exists holds no image file, and planning
// does not create it again: the steer is unsupported, so the input goes in the
// next turn.
func TestPlanSteerImagesRefusesAMissingWorkingDirectory(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	workingDir := filepath.Join(parent, "deleted")
	_, _, err := PlanSteerImages(workingDir, []agent.ClassifiedAttachment{steerTestImage("shot.png", contracts.AttachmentMediaImageMIMEPng, 1)})
	require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
	assert.Contains(t, err.Error(), `"shot.png"`)
	assert.NoDirExists(t, workingDir, "planning does not create the working directory")
}

// Each file takes the base name of its image, unique within the steer, with
// the extension of its image type when the name has none of them.
func TestPlanSteerImagesNamesEachFile(t *testing.T) {
	t.Parallel()
	images, _, err := PlanSteerImages(t.TempDir(), []agent.ClassifiedAttachment{
		steerTestImage("pick-e12.png", contracts.AttachmentMediaImageMIMEPng),
		steerTestImage("pick-e12.png", contracts.AttachmentMediaImageMIMEPng),
		steerTestImage("../../etc/shot.png", contracts.AttachmentMediaImageMIMEPng),
		steerTestImage("screenshot", contracts.AttachmentMediaImageMIMEPng),
		steerTestImage("photo.JPEG", contracts.AttachmentMediaImageMIMEJpeg),
		steerTestImage("photo.png", contracts.AttachmentMediaImageMIMEJpeg),
		steerTestImage("", contracts.AttachmentMediaImageMIMEGif),
		steerTestImage(".webp", contracts.AttachmentMediaImageMIMEWebp),
		steerTestImage("C:\\Users\\me\\a:b.png", contracts.AttachmentMediaImageMIMEPng),
	})
	require.NoError(t, err)
	var names []string
	for _, file := range images.batch.files {
		names = append(names, file.Leaf)
	}
	assert.Equal(t, []string{
		"pick-e12.png",
		"pick-e12-2.png",
		"shot.png",
		"screenshot.png",
		"photo.JPEG",
		"photo.png.jpg",
		"image.gif",
		"image.webp",
		"a_b.png",
	}, names)
}

// The text states each path after the content, so a slash command at the
// start of the content stays there, and an image alone still makes a text.
func TestSteerImagesText(t *testing.T) {
	t.Parallel()
	one := SteerImages{batch: UploadBatch{dir: filepath.FromSlash("/repo/.leapmux/uploads/steer-images/x"), files: []UploadFile{{Leaf: "a.png"}}}}
	assert.Equal(t, "/review this\n\nAttached image, saved as a file. Read the file to see the image:\n- "+filepath.FromSlash("/repo/.leapmux/uploads/steer-images/x/a.png"),
		one.Text("/review this"))
	assert.Equal(t, "Attached image, saved as a file. Read the file to see the image:\n- "+filepath.FromSlash("/repo/.leapmux/uploads/steer-images/x/a.png"),
		one.Text(" \n"), "content of white space alone is no content")
	two := SteerImages{batch: UploadBatch{dir: filepath.FromSlash("/r"), files: []UploadFile{{Leaf: "a.png"}, {Leaf: "b.png"}}}}
	assert.Equal(t, "Look.\n\nAttached images, saved as files. Read each file to see its image:\n- "+filepath.FromSlash("/r/a.png")+"\n- "+filepath.FromSlash("/r/b.png"),
		two.Text("Look."))
}

// Write puts each image under .leapmux/uploads of the repository's top level,
// readable by its owner only, and Git ignores the files.
func TestSteerImagesWriteWritesEachFileUnderTheRepositoryUploadsDirectory(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "web")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	images, _, err := PlanSteerImages(sub, []agent.ClassifiedAttachment{
		steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 0x89, 'P', 'N', 'G'),
		steerTestImage("b.gif", contracts.AttachmentMediaImageMIMEGif, 'G', 'I', 'F'),
	})
	require.NoError(t, err)
	require.NoError(t, images.Write())

	steerDir := filepath.Join(repo, ".leapmux", "uploads", "steer-images")
	for _, want := range []struct {
		name string
		data string
	}{{"a.png", "\x89PNG"}, {"b.gif", "GIF"}} {
		path := filepath.Join(images.batch.dir, want.name)
		assert.Equal(t, steerDir, filepath.Dir(filepath.Dir(path)))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want.data, string(data))
		assert.Contains(t, images.Text(""), "\n- "+path)
		if runtime.GOOS != "windows" {
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
		rel, err := filepath.Rel(repo, path)
		require.NoError(t, err)
		check := exec.Command("git", "-C", repo, "check-ignore", "-q", filepath.ToSlash(rel))
		assert.NoError(t, check.Run(), "git ignores %s", rel)
	}
}

// Outside a Git repository the files go under the working directory itself.
func TestSteerImagesWriteOutsideARepository(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 1)})
	require.NoError(t, err)
	require.NoError(t, images.Write())
	data, err := os.ReadFile(filepath.Join(images.batch.dir, "a.png"))
	require.NoError(t, err)
	assert.Equal(t, []byte{1}, data)
	assert.True(t, strings.HasPrefix(images.batch.dir, filepath.Join(dir, ".leapmux", "uploads", "steer-images")+string(filepath.Separator)))
}

// The files exist once they are written, so a repository whose exclude file
// cannot take the .leapmux entries still takes the steer: Git may then list
// the files, and nothing else differs.
func TestSteerImagesWriteKeepsTheFilesWhenTheExcludeFileCannotBeWritten(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.RemoveAll(exclude))
	// A directory where the exclude file must be, which repopaths refuses to
	// write.
	require.NoError(t, os.MkdirAll(exclude, 0o755))

	images, _, err := PlanSteerImages(repo, []agent.ClassifiedAttachment{steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 1)})
	require.NoError(t, err)
	require.NoError(t, images.Write(), "a failed exclude entry does not fail the steer")

	data, err := os.ReadFile(filepath.Join(images.batch.dir, "a.png"))
	require.NoError(t, err)
	assert.Equal(t, []byte{1}, data)
	info, err := os.Stat(exclude)
	require.NoError(t, err)
	assert.True(t, info.IsDir(), "the exclude path stays as it was")
	require.Error(t, repopaths.EnsureExcludedIfInside(images.batch.dir), "precondition: the exclude entry cannot be written")
}

// An agent's file reader decides by the extension whether a file is an image.
// So each type that the Worker classifies as an image has an extension in
// steerImageExtensions, and each of those extensions reads back as that type.
// A new image type without an extension would give a nameless image a file
// that no agent reads as an image.
func TestSteerImageExtensionsCoverEveryImageType(t *testing.T) {
	t.Parallel()
	candidates := []string{
		contracts.AttachmentMediaImageMIMEPng,
		contracts.AttachmentMediaImageMIMEJpeg,
		contracts.AttachmentMediaImageMIMEGif,
		contracts.AttachmentMediaImageMIMEWebp,
		"image/avif",
		"image/bmp",
		"image/heic",
		"image/heif",
		"image/apng",
		"image/tiff",
		"image/x-icon",
		"image/svg+xml",
	}
	imageTypes := 0
	for _, mimeType := range candidates {
		classified := agent.ClassifyAttachments([]*leapmuxv1.Attachment{{Filename: "shot", MimeType: mimeType, Data: []byte{0x89}}})
		require.Len(t, classified, 1)
		if classified[0].Kind != contracts.AttachmentMediaKindImage {
			assert.NotContains(t, steerImageExtensions, mimeType, "%s is no image type, so it needs no extension", mimeType)
			continue
		}
		imageTypes++
		extensions := steerImageExtensions[mimeType]
		require.NotEmpty(t, extensions, "the image type %s has no file extension", mimeType)

		images, _, err := PlanSteerImages(t.TempDir(), classified)
		require.NoError(t, err)
		require.Len(t, images.batch.files, 1)
		assert.Equal(t, "shot"+extensions[0], images.batch.files[0].Leaf, "a name without an extension takes the first one of %s", mimeType)

		for _, extension := range extensions {
			byName := agent.ClassifyAttachments([]*leapmuxv1.Attachment{{Filename: "shot" + extension, Data: []byte{0x89}}})
			require.Len(t, byName, 1)
			assert.Equal(t, mimeType, byName[0].MIMEType, "the extension %s reads back as %s", extension, mimeType)
		}
	}
	assert.Len(t, steerImageExtensions, imageTypes, "steerImageExtensions holds exactly the image types")
}

// A failed write leaves no directory behind and makes the steer unsupported,
// so the input goes in the next turn with its images.
func TestSteerImagesWriteFailure(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"linked category", "deleted working directory", "replaced checkout"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if change == "replaced checkout" {
				dir = testutil.NewGitRepo(t)
			}
			images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{steerTestImage("a.png", "image/png", 1)})
			require.NoError(t, err)
			target := t.TempDir()
			switch change {
			case "linked category":
				category := filepath.Dir(images.batch.dir)
				require.NoError(t, os.MkdirAll(filepath.Dir(category), 0o700))
				if err := os.Symlink(target, category); err != nil {
					if os.IsPermission(err) || runtime.GOOS == "windows" {
						t.Skipf("cannot create a directory link: %v", err)
					}
					require.NoError(t, err)
				}
			case "deleted working directory":
				require.NoError(t, os.Remove(dir))
			case "replaced checkout":
				require.NoError(t, os.Rename(dir, filepath.Join(target, "old")))
				require.NoError(t, os.Mkdir(dir, 0o700))
			}
			assert.ErrorIs(t, images.Write(), agent.ErrSteeringUnsupported)
			switch change {
			case "linked category":
				entries, err := os.ReadDir(target)
				require.NoError(t, err)
				assert.Empty(t, entries)
			case "deleted working directory":
				assert.NoDirExists(t, dir)
			case "replaced checkout":
				assert.NoDirExists(t, filepath.Join(dir, ".leapmux"))
			}
		})
	}
	t.Run("the directory cannot be made", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		// A file where .leapmux must be a directory.
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".leapmux"), nil, 0o600))
		images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 1)})
		require.NoError(t, err)
		err = images.Write()
		require.ErrorIs(t, err, agent.ErrSteeringUnsupported)
		assert.Contains(t, err.Error(), images.batch.dir)
	})
	t.Run("a file cannot be written", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{
			steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 1),
			steerTestImage("b.png", contracts.AttachmentMediaImageMIMEPng, 2),
		})
		require.NoError(t, err)
		// Two files of one path: the second create finds the first.
		images.batch.files[1].Leaf = images.batch.files[0].Leaf
		require.ErrorIs(t, images.Write(), agent.ErrSteeringUnsupported)
		_, statErr := os.Stat(images.batch.dir)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "the failed steer leaves no directory")
	})
	t.Run("the directory of the steer exists", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, 1)})
		require.NoError(t, err)
		require.NoError(t, images.Write())
		require.ErrorIs(t, images.Write(), agent.ErrSteeringUnsupported, "a steer never writes into the directory of another")
		saved, err := os.ReadFile(filepath.Join(images.batch.dir, "a.png"))
		require.NoError(t, err, "the rejected write keeps the existing image")
		assert.Equal(t, images.batch.files[0].Data, saved)
	})
}

// Steers that write at once each get a directory of their own.
func TestSteerImagesWriteConcurrently(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const steers = 16
	plans := make([]SteerImages, steers)
	for i := range plans {
		images, _, err := PlanSteerImages(dir, []agent.ClassifiedAttachment{steerTestImage("a.png", contracts.AttachmentMediaImageMIMEPng, byte(i))})
		require.NoError(t, err)
		plans[i] = images
	}
	var wg sync.WaitGroup
	errs := make([]error, steers)
	for i := range plans {
		wg.Go(func() { errs[i] = plans[i].Write() })
	}
	wg.Wait()
	dirs := map[string]bool{}
	for i, images := range plans {
		require.NoError(t, errs[i])
		dirs[images.batch.dir] = true
		data, err := os.ReadFile(filepath.Join(images.batch.dir, "a.png"))
		require.NoError(t, err)
		assert.Equal(t, []byte{byte(i)}, data)
	}
	assert.Len(t, dirs, steers)
}
