package devin

import (
	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// prepareTextAttachments puts the content of each text file into a text block (Hooks.PreparePrompt).
//
// Devin joins the text of the prompt blocks with nothing between them, and it drops the URI of a `resource` block. The
// model would then read the file as the end of the last word of the message, and without the file name. The text block
// states the name and starts with a blank line when another block comes before it.
func prepareTextAttachments(_ string, _ []agent.ClassifiedAttachment, prompt []map[string]any) error {
	for i, block := range prompt {
		resource, _ := block["resource"].(map[string]any)
		content, isText := resource["text"].(string)
		if !isText {
			continue
		}
		filename, _ := resource["uri"].(string)
		mimeType, _ := resource["mimeType"].(string)
		text := providerkit.BuildInlineTextAttachmentBlock(agent.ClassifiedAttachment{
			Filename: filename, MIMEType: mimeType, Data: []byte(content), Kind: contracts.AttachmentMediaKindText,
		})
		if i > 0 {
			text = "\n\n" + text
		}
		prompt[i] = map[string]any{"type": "text", "text": text}
	}
	return nil
}
