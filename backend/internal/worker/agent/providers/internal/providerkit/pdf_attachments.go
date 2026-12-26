package providerkit

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/uploads"
)

// ValidatePDFFile checks one classified PDF without touching the filesystem.
func ValidatePDFFile(attachment agent.ClassifiedAttachment) error {
	switch {
	case len(attachment.Data) == 0:
		return fmt.Errorf("PDF attachment %q is empty", attachment.Filename)
	case len(attachment.Data) > contracts.MaxAgentInputItemBytes:
		return fmt.Errorf("PDF attachment %q exceeds the %d-byte input limit", attachment.Filename, contracts.MaxAgentInputItemBytes)
	}
	return nil
}

// PDFInput keeps classified non-PDF attachments in native order. Call Write after the provider accepts the complete payload.
type PDFInput struct {
	Content     string
	Attachments []agent.ClassifiedAttachment
	batch       uploads.Batch
}

// HasPDFs reports whether this plan needs a new batch of files.
func (p PDFInput) HasPDFs() bool { return len(p.batch.Paths()) > 0 }

// ValidateRemaining checks every remaining classified attachment against the provider validator.
func (p PDFInput) ValidateRemaining(validate func(agent.ClassifiedAttachment) error) error {
	for _, att := range p.Attachments {
		if err := validate(att); err != nil {
			return err
		}
	}
	return nil
}

func PlanPDFInput(workingDir, content string, attachments []*leapmuxv1.Attachment) (PDFInput, error) {
	return PlanClassifiedPDFInput(workingDir, content, agent.ClassifyAttachments(attachments))
}

func PlanClassifiedPDFInput(workingDir, content string, classified []agent.ClassifiedAttachment) (PDFInput, error) {
	var files []uploads.File
	var labels []string
	var residual []agent.ClassifiedAttachment
	remaining := contracts.MaxAgentInputItemBytes
	for _, att := range classified {
		remaining -= len(att.Data)
		if att.Kind != contracts.AttachmentMediaKindPdf {
			residual = append(residual, att)
			continue
		}
		if err := ValidatePDFFile(att); err != nil {
			return PDFInput{}, err
		}
		files = append(files, uploads.File{Leaf: fmt.Sprintf("%03d.pdf", len(files)+1), Data: att.Data})
		labels = append(labels, uploads.SanitizeBaseName(att.Filename, "attachment.pdf"))
	}
	if len(files) == 0 {
		return PDFInput{Content: content, Attachments: classified}, nil
	}
	// The queue counted the original text. Service expansion is not user input.
	if len(classified) > contracts.MaxAgentInputAttachmentsPerItem || remaining < 0 {
		return PDFInput{}, fmt.Errorf("attachments including %q exceed the input limit", labels[0])
	}
	batch, err := uploads.PlanBatch(workingDir, files)
	if err != nil {
		return PDFInput{}, fmt.Errorf("plan PDF upload for %q: %w", labels[0], err)
	}
	return PDFInput{Content: pdfPromptText(content, batch, labels), Attachments: residual, batch: batch}, nil
}

func pdfPromptText(content string, batch uploads.Batch, labels []string) string {
	var text strings.Builder
	if strings.TrimSpace(content) != "" {
		text.WriteString(content)
		text.WriteString("\n\n")
	}
	text.WriteString("Attached PDF files. Read the files with your tools if needed.")
	for i, path := range batch.Paths() {
		// A pair of strings always has a JSON representation.
		line, _ := json.Marshal(struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}{labels[i], path})
		text.WriteByte('\n')
		text.Write(line)
	}
	return text.String()
}

// Write saves one batch. Completed uploads remain available for later turns.
func (p PDFInput) Write() error {
	if err := p.batch.Write(); err != nil {
		return fmt.Errorf("save PDF attachments in %q: %w", p.batch.Dir(), err)
	}
	return nil
}
