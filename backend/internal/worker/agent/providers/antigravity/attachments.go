package antigravity

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const antigravityMaxAttachmentBytes = 20 * 1024 * 1024

type antigravityMedia struct {
	MIMEType    string `json:"mimeType"`
	InlineData  []byte `json:"inlineData"`
	DisplayName string `json:"displayName"`
}

// buildMessageItems builds the input items of a message. command is the info
// object of the slash command that the message runs, or nil for none. When a
// slash command is present alongside non-empty memory, memory is always
// appended after the slash command so the command remains leading while the
// model still receives the shared memory block. The caller holds a.Mu.
func (a *Agent) buildMessageItems(content, memory string, attachments []*leapmuxv1.Attachment, command json.RawMessage) ([]map[string]any, []antigravityMedia, error) {
	variant, _, err := a.catalog.resolveModel(a.model, a.effort)
	if err != nil {
		return nil, nil, err
	}
	blocks := []string{}
	if len(command) == 0 {
		joined := providerkit.JoinMemory(agent.Input{Text: content, Memory: memory})
		if joined != "" {
			blocks = append(blocks, joined)
		}
	} else {
		if content != "" {
			blocks = append(blocks, content)
		}
	}
	media := []antigravityMedia{}
	total := 0
	for _, attachment := range agent.ClassifyAttachments(attachments) {
		total += len(attachment.Data)
		if total > antigravityMaxAttachmentBytes {
			return nil, nil, fmt.Errorf("attachments for Antigravity CLI exceed %d bytes in one message", antigravityMaxAttachmentBytes)
		}
		if attachment.Kind == contracts.AttachmentMediaKindText {
			blocks = append(blocks, providerkit.BuildInlineTextAttachmentBlock(attachment))
			continue
		}
		if !variant.mimeTypes[attachment.MIMEType] {
			label := a.model
			if agent.UsesAccountDefaultModel(label) {
				label = "the default Antigravity model"
			}
			return nil, nil, fmt.Errorf("%s cannot read %s. Choose another model or remove the attachment", label, attachment.MIMEType)
		}
		media = append(media, antigravityMedia{MIMEType: attachment.MIMEType, InlineData: attachment.Data, DisplayName: attachment.Filename})
	}
	if len(command) > 0 && memory != "" {
		blocks = append(blocks, memory)
	}
	if len(command) == 0 && a.mode == contracts.AntigravityModePlan {
		command = a.systemSlashCommandInfoLocked(antigravityPlanCommand)
	}
	items := []map[string]any{}
	text := strings.Join(blocks, "\n\n")
	if len(command) > 0 {
		items = append(items, slashCommandItem(command))
		// The language server renders the request as "/", the name, and the
		// text item with nothing between them, so a text that starts with no
		// whitespace takes a space: "/plan design it", not "/plandesign it".
		if first, _ := utf8.DecodeRuneInString(text); text != "" && !unicode.IsSpace(first) {
			text = " " + text
		}
	}
	if text != "" {
		items = append(items, map[string]any{"text": text})
	}
	if len(items) == 0 {
		items = append(items, map[string]any{"text": ""})
	}
	return items, media, nil
}

// slashCommand matches a typed slash command: a "/" and the name of a command
// that GetSlashCommands listed, up to the first whitespace. It returns the
// command's info object and the rest of the text, which keeps that whitespace,
// so the model reads the separator that the user typed (buildMessageItems
// adds a space only to a text that starts with none). A rest of whitespace
// only is empty. An unlisted name matches nothing, and the text stays as it
// stands. The caller holds a.Mu.
func (a *Agent) slashCommand(content string) (info json.RawMessage, rest string, matched bool) {
	if !strings.HasPrefix(content, "/") {
		return nil, content, false
	}
	name, rest := content[1:], ""
	if end := strings.IndexFunc(name, unicode.IsSpace); end >= 0 {
		name, rest = name[:end], name[end:]
	}
	info, listed := a.listedSlashCommandLocked(name, "")
	if !listed {
		return nil, content, false
	}
	if strings.TrimSpace(rest) == "" {
		rest = ""
	}
	return info, rest, true
}
