package hermes

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// nativeAttachment is one image or recording of a prompt. Hermes sends it to the
// model in the model's own format when the model takes that kind.
type nativeAttachment struct {
	Path string `json:"path"`
	MIME string `json:"mime"`
}

// ValidateAttachment accepts every kind of file. Hermes gives a recording to a model
// that takes one, and tells any other model where the stored file is.
func (hermesProvider) ValidateAttachment(attachment agent.ClassifiedAttachment) error {
	if attachment.Kind != contracts.AttachmentMediaKindAudio {
		return (agent.ProviderDefaults{}).ValidateAttachment(attachment)
	}
	if len(attachment.Data) == 0 {
		return fmt.Errorf("audio attachment %q is empty", attachment.Filename)
	}
	return nil
}

// preparePrompt uploads the attachments. The gateway stores each file in the home
// of the profile and returns its path.
//
// An image and a recording go into `attachments` of the prompt, because the
// gateway attaches no upload by itself for a client that described the runtime.
// Any other file becomes a reference in the text: Hermes reads a text file into
// the prompt, and it tells the model to open a PDF or another file with its tools.
func (a *Agent) preparePrompt(sessionID, content string, attachments []*leapmuxv1.Attachment) (promptInput, error) {
	prompt := promptInput{text: content}
	for _, attachment := range attachments {
		if attachment == nil {
			return promptInput{}, errors.New("an attachment is absent")
		}
	}
	var references []string
	for _, file := range agent.ClassifyAttachments(attachments) {
		switch file.Kind {
		case contracts.AttachmentMediaKindImage, contracts.AttachmentMediaKindAudio:
			native, err := a.uploadMedia(sessionID, file)
			if err != nil {
				return promptInput{}, err
			}
			prompt.attachments = append(prompt.attachments, native)
		default:
			reference, err := a.uploadFile(sessionID, file)
			if err != nil {
				return promptInput{}, err
			}
			references = append(references, reference)
		}
	}
	if len(references) > 0 {
		prompt.text = strings.TrimSpace(strings.Join(references, "\n") + "\n\n" + content)
	}
	return prompt, nil
}

func (a *Agent) uploadMedia(sessionID string, file agent.ClassifiedAttachment) (nativeAttachment, error) {
	method := methodImageAttach
	if file.Kind == contracts.AttachmentMediaKindAudio {
		method = methodMediaAttach
	}
	var stored struct {
		Attached bool   `json:"attached"`
		Path     string `json:"path"`
		MIME     string `json:"mime"`
		Message  string `json:"message"`
	}
	if err := a.gateway.call(a.ctx, method, map[string]any{
		"session_id": sessionID, "filename": file.Filename, "content_base64": base64.StdEncoding.EncodeToString(file.Data),
	}, &stored); err != nil {
		return nativeAttachment{}, fmt.Errorf("attach %s: %w", file.Filename, err)
	}
	if !stored.Attached || stored.Path == "" || stored.MIME == "" {
		return nativeAttachment{}, fmt.Errorf("could not attach %s: %s", file.Filename, stored.Message)
	}
	return nativeAttachment{Path: stored.Path, MIME: stored.MIME}, nil
}

func (a *Agent) uploadFile(sessionID string, file agent.ClassifiedAttachment) (string, error) {
	mimeType := file.MIMEType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	var stored struct {
		Attached  bool   `json:"attached"`
		Reference string `json:"ref_text"`
	}
	if err := a.gateway.call(a.ctx, methodFileAttach, map[string]any{
		"session_id": sessionID, "name": file.Filename,
		"data_url": "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(file.Data),
	}, &stored); err != nil {
		return "", fmt.Errorf("attach %s: %w", file.Filename, err)
	}
	if !stored.Attached || stored.Reference == "" {
		return "", fmt.Errorf("could not attach %s", file.Filename)
	}
	return stored.Reference, nil
}

// sentSteer is a message to a running turn, with the text that Hermes got for it.
type sentSteer struct {
	agent.SteerRequest
	text string
}

// prepareSteer converts a message to a running turn or to a subagent. Such a
// message carries text only. So a text file goes into the text, and an image goes
// to a file whose path the text states.
func (a *Agent) prepareSteer(request agent.SteerRequest) (sentSteer, error) {
	attachments := agent.ClassifyAttachments(request.Attachments)
	if err := checkSteerAttachments(attachments); err != nil {
		return sentSteer{}, err
	}
	images, texts, err := providerkit.PlanSteerImages(a.workingDir, attachments)
	if err != nil {
		return sentSteer{}, err
	}
	parts := make([]string, 0, len(texts)+1)
	request.Memory = inertReferences(request.Memory)
	if text := images.Text(providerkit.JoinMemory(request.Input())); text != "" {
		parts = append(parts, text)
	}
	for _, file := range texts {
		parts = append(parts, providerkit.BuildInlineTextAttachmentBlock(file))
	}
	if err := images.Write(); err != nil {
		return sentSteer{}, err
	}
	return sentSteer{SteerRequest: request, text: strings.Join(parts, "\n\n")}, nil
}

// checkSteerAttachments refuses a file that a message to a running turn cannot
// carry. The next prompt can carry it.
func checkSteerAttachments(attachments []agent.ClassifiedAttachment) error {
	for _, file := range attachments {
		if file.Kind != contracts.AttachmentMediaKindText && file.Kind != contracts.AttachmentMediaKindImage {
			return fmt.Errorf("%w: a message to a running Hermes turn carries text and images only, so %q goes in the next turn",
				agent.ErrSteeringUnsupported, file.Filename)
		}
	}
	return nil
}
