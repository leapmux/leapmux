package providerkit

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/repopaths"
)

// TextOnlySteer refuses the attachments that remain of a steer after
// PlanSteerImages took its images, for a provider whose native steer route
// carries text alone. Kiro and Dirac share it. The worker keeps the input
// queued with its attachments for the next turn.
func TextOnlySteer(agentName string, attachments []agent.ClassifiedAttachment) error {
	if len(attachments) > 0 {
		return fmt.Errorf("%w: %s steers a running turn with text and images alone, so %q goes in the next turn",
			agent.ErrSteeringUnsupported, agentName, attachments[0].Filename)
	}
	return nil
}

// A provider whose native steer route takes no image writes each image of a
// steer to a new file under uploads/steer-images/ in the LeapMux directory,
// and the steer text states the path of each file. The agent then reads the
// image from the file with its own tools.

// steerImagesDir is the directory under the uploads category of the LeapMux
// directory that holds the image files of steers.
const steerImagesDir = "steer-images"

// steerImageExtensions are the file extensions of each image type that a steer
// carries. A file whose name has none of them gets the first one, because an
// agent's file reader decides by the extension whether a file is an image.
var steerImageExtensions = map[string][]string{
	contracts.AttachmentMediaImageMIMEPng:  {".png"},
	contracts.AttachmentMediaImageMIMEJpeg: {".jpg", ".jpeg"},
	contracts.AttachmentMediaImageMIMEGif:  {".gif"},
	contracts.AttachmentMediaImageMIMEWebp: {".webp"},
}

// SteerImages are the image files of one steer. PlanSteerImages chooses their
// paths, Text states the paths in the steer text, and Write writes the files.
// The zero value holds no image.
type SteerImages struct {
	// dir is the new directory that holds the files of this steer alone.
	dir   string
	files []steerImageFile
}

type steerImageFile struct {
	path string
	data []byte
}

// PlanSteerImages chooses a new file for each image attachment of a steer and
// returns the other attachments in their order. It writes nothing, so a
// provider can still refuse the steer for its input alone, with no file left
// behind.
//
// The files go in a new directory under uploads/steer-images/ of the LeapMux
// directory of workingDir (repopaths.Dir), each under the base name of its
// attachment. They are uploads, so a cleanup of the scratch files leaves the
// files that the conversation refers to. With an image, a workingDir that is
// not absolute, or that no longer exists, fails with ErrSteeringUnsupported,
// so the worker sends the input, images and all, as the next turn.
func PlanSteerImages(workingDir string, attachments []agent.ClassifiedAttachment) (SteerImages, []agent.ClassifiedAttachment, error) {
	var images, rest []agent.ClassifiedAttachment
	for _, attachment := range attachments {
		if attachment.Kind == contracts.AttachmentMediaKindImage {
			images = append(images, attachment)
		} else {
			rest = append(rest, attachment)
		}
	}
	if len(images) == 0 {
		return SteerImages{}, rest, nil
	}
	if !filepath.IsAbs(workingDir) {
		return SteerImages{}, nil, fmt.Errorf("%w: the agent has no absolute working directory to hold the images of a steer, so %q goes in the next turn",
			agent.ErrSteeringUnsupported, images[0].Filename)
	}
	root, ok := repopaths.Dir(workingDir)
	if !ok {
		return SteerImages{}, nil, fmt.Errorf("%w: the working directory %q of the agent does not exist to hold the images of a steer, so %q goes in the next turn",
			agent.ErrSteeringUnsupported, workingDir, images[0].Filename)
	}
	dir := filepath.Join(root, repopaths.CategoryUploads, steerImagesDir, id.Short())
	taken := make(map[string]bool, len(images))
	files := make([]steerImageFile, 0, len(images))
	for _, image := range images {
		files = append(files, steerImageFile{
			path: filepath.Join(dir, steerImageFileName(image, taken)),
			data: image.Data,
		})
	}
	return SteerImages{dir: dir, files: files}, rest, nil
}

// steerImageFileName returns the name of an image's file: the base name of the
// attachment, with the extension of its image type when the name has none of
// them, and unique within the steer. A name with no stem, such as ".png",
// becomes "image".
func steerImageFileName(image agent.ClassifiedAttachment, taken map[string]bool) string {
	base := attachmentBaseName(image.Filename, "image")
	if strings.TrimSuffix(base, filepath.Ext(base)) == "" {
		base = "image"
	}
	if extensions := steerImageExtensions[image.MIMEType]; len(extensions) > 0 &&
		!slices.Contains(extensions, strings.ToLower(filepath.Ext(base))) {
		base += extensions[0]
	}
	return uniqueAttachmentName(base, taken)
}

// Text returns content, then a paragraph that states the path of each image
// file. It returns content unchanged for a steer that has no image. The
// paragraph comes after content, so a slash command at the start of content
// stays at the start.
func (s SteerImages) Text(content string) string {
	if len(s.files) == 0 {
		return content
	}
	var b strings.Builder
	if strings.TrimSpace(content) != "" {
		b.WriteString(content)
		b.WriteString("\n\n")
	}
	if len(s.files) == 1 {
		b.WriteString("Attached image, saved as a file. Read the file to see the image:")
	} else {
		b.WriteString("Attached images, saved as files. Read each file to see its image:")
	}
	for _, file := range s.files {
		b.WriteString("\n- ")
		b.WriteString(file.path)
	}
	return b.String()
}

// Write writes each image file, readable by its owner only, into the new
// directory of the steer, and adds the excluded categories of the LeapMux
// directory to the exclude file of the repository. It does nothing for a
// steer that has no image.
//
// A failure removes a directory this call created and returns ErrSteeringUnsupported, so
// the worker sends the input, images and all, as the next turn. The files of a
// steer that the agent then refuses, or that finds no running turn, stay in
// the uploads category, as each other upload does.
func (s SteerImages) Write() error {
	if len(s.files) == 0 {
		return nil
	}
	if err := s.write(); err != nil {
		return fmt.Errorf("%w: write the images of the steer to %s: %w", agent.ErrSteeringUnsupported, s.dir, err)
	}
	if err := repopaths.EnsureExcludedIfInside(s.dir); err != nil {
		// The files exist, so the steer can carry them; only Git may list them.
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "dir", s.dir, "error", err)
	}
	return nil
}

func (s SteerImages) write() (err error) {
	if err := os.MkdirAll(filepath.Dir(s.dir), 0o700); err != nil {
		return err
	}
	// Mkdir refuses an existing directory, so no steer writes into the files
	// of another one.
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if removeErr := os.RemoveAll(s.dir); removeErr != nil {
				slog.Warn("remove the image files of a failed steer", "dir", s.dir, "error", removeErr)
			}
		}
	}()
	for _, file := range s.files {
		if err := writeNewFile(file.path, file.data); err != nil {
			return err
		}
	}
	return nil
}

// writeNewFile writes data to a file that must not exist yet.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- PlanSteerImages builds the path
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
