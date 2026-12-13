package providerkit

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// TextOnlySteer refuses the attachments that remain of a steer after
// PlanSteerImages took its images, for a provider whose native steer route
// carries text alone. Kiro and Dirac share it. The worker keeps the input
// queued with its attachments for the next turn.
func TextOnlySteer(agentName string, attachments []agent.ClassifiedAttachment) error {
	if len(attachments) > 0 {
		return fmt.Errorf("%w: %s cannot steer with %q. The attachment goes in the next turn",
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
	batch UploadBatch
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
	taken := make(map[string]bool, len(images))
	files := make([]UploadFile, 0, len(images))
	for _, image := range images {
		files = append(files, UploadFile{
			Leaf: steerImageFileName(image, taken),
			Data: image.Data,
		})
	}
	batch, err := PlanUploadBatch(workingDir, steerImagesDir, "", files)
	if err != nil {
		return SteerImages{}, nil, fmt.Errorf("%w: plan image upload for %q: %w", agent.ErrSteeringUnsupported, images[0].Filename, err)
	}
	return SteerImages{batch: batch}, rest, nil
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
	if len(s.batch.files) == 0 {
		return content
	}
	var b strings.Builder
	if strings.TrimSpace(content) != "" {
		b.WriteString(content)
		b.WriteString("\n\n")
	}
	if len(s.batch.files) == 1 {
		b.WriteString("Attached image, saved as a file. Read the file to see the image:")
	} else {
		b.WriteString("Attached images, saved as files. Read each file to see its image:")
	}
	for _, file := range s.batch.files {
		b.WriteString("\n- ")
		b.WriteString(filepath.Join(s.batch.dir, file.Leaf))
	}
	return b.String()
}

// Write writes each image file, readable by its owner only, into the new
// directory of the steer, and adds the excluded categories of the LeapMux
// directory to the exclude file of the repository. It does nothing for a
// steer that has no image.
//
// A failure rolls back the batch directory and returns ErrSteeringUnsupported, so
// the worker sends the input, images and all, as the next turn. The files of a
// steer that the agent then refuses, or that finds no running turn, stay in
// the uploads category, as each other upload does.
func (s SteerImages) Write() error {
	if err := s.batch.Write(); err != nil {
		return fmt.Errorf("%w: write the images of the steer to %s: %w", agent.ErrSteeringUnsupported, s.batch.dir, err)
	}
	return nil
}
