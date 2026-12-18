package opencode

import (
	"fmt"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func validateOpenCodeAttachment(attachment agent.ClassifiedAttachment) error {
	if attachment.Kind == contracts.AttachmentMediaKindAudio {
		// OpenCode 2.5.1 reads the media type of a file from its bytes (packages/core/src/session/prompt.ts), and its
		// session converter sends only the types of Mime.audioVideo to a model as media
		// (packages/core/src/session/runner/to-llm-message.ts). The subset leaves out the formats that OpenCode can
		// read as video. buildOpenCodePrompt also requires the selected model to list audio input.
		return providerkit.ValidateAudioAttachment(attachment, "the OpenCode audio attachment", contracts.OpenCodeNativeAudioMIMEMembers)
	}
	if attachment.Kind == contracts.AttachmentMediaKindBinary && !isOpenCodeVideo(attachment) {
		// The session converter leaves any other binary file out of the model request.
		return fmt.Errorf("OpenCode does not support this binary attachment: %s", attachment.Filename)
	}
	return (agent.ProviderDefaults{}).ValidateAttachment(attachment)
}

// isOpenCodeVideo reports whether a binary attachment is a video that OpenCode
// 2.5.1 sends to a model as video: a type of Mime.audioVideo
// (packages/core/src/mime.ts). Its model must list video input.
func isOpenCodeVideo(attachment agent.ClassifiedAttachment) bool {
	return attachment.Kind == contracts.AttachmentMediaKindBinary &&
		slices.Contains(contracts.OpenCodeNativeVideoMIMEMembers, attachment.MIMEType)
}

// openCodeInputModality is the catalog input that a model must list to take
// the attachment. LeapMux reads a video as a binary file, and the catalog
// calls its input video.
func openCodeInputModality(attachment agent.ClassifiedAttachment) string {
	if isOpenCodeVideo(attachment) {
		return "video"
	}
	return string(attachment.Kind)
}

// buildOpenCodePrompt validates the complete input before it encodes media.
// Text files use the shared inline representation. Media keeps its original bytes.
func buildOpenCodePrompt(content string, attachments []*leapmuxv1.Attachment, model *openCodeModelInfo) (openCodePrompt, error) {
	classified := agent.ClassifyAttachments(attachments)
	remaining := contracts.MaxMessageSize - len(content)
	if remaining < 0 {
		return openCodePrompt{}, fmt.Errorf("OpenCode input exceeds %d bytes", contracts.MaxMessageSize)
	}
	for _, attachment := range classified {
		if err := validateOpenCodeAttachment(attachment); err != nil {
			return openCodePrompt{}, err
		}
		if len(attachment.Data) > remaining {
			return openCodePrompt{}, fmt.Errorf("OpenCode input exceeds %d bytes", contracts.MaxMessageSize)
		}
		remaining -= len(attachment.Data)
		if attachment.Kind == contracts.AttachmentMediaKindText {
			continue
		}
		if len(attachment.Data) == 0 {
			return openCodePrompt{}, fmt.Errorf("media attachment %q is empty", attachment.Filename)
		}
		if model == nil {
			return openCodePrompt{}, fmt.Errorf("cannot verify attachment %q because the selected OpenCode model is unknown", attachment.Filename)
		}
		modality := openCodeInputModality(attachment)
		if !slices.Contains(model.Capabilities.Input, modality) {
			return openCodePrompt{}, fmt.Errorf("OpenCode model %q does not accept %s attachments; choose a model that accepts %s input",
				model.Name, modality, modality)
		}
	}
	var blocks []string
	if content != "" {
		blocks = append(blocks, content)
	}
	request := openCodePrompt{}
	for _, attachment := range classified {
		if attachment.Kind == contracts.AttachmentMediaKindText {
			blocks = append(blocks, providerkit.BuildInlineTextAttachmentBlock(attachment))
			continue
		}
		request.Files = append(request.Files, openCodePromptFile{
			URI: providerkit.EncodeDataURI(attachment.MIMEType, attachment.Data), Name: attachment.Filename,
		})
	}
	request.Text = strings.Join(blocks, "\n\n")
	return request, nil
}
