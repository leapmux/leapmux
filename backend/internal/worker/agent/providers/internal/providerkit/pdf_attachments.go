package providerkit

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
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

// PDFInput keeps non-PDF attachments in native order. Call Write after the provider accepts the complete payload.
type PDFInput struct {
	Content     string
	Attachments []*leapmuxv1.Attachment
	uploadBatch
}

// HasPDFs reports whether this plan needs a new batch of files.
func (p PDFInput) HasPDFs() bool { return len(p.files) > 0 }

// ValidateRemaining checks a mixed PDF input before a native builder can omit unsupported files.
func (p PDFInput) ValidateRemaining(validate func(agent.ClassifiedAttachment) error) error {
	if p.HasPDFs() {
		for _, att := range agent.ClassifyAttachments(p.Attachments) {
			if err := validate(att); err != nil {
				return err
			}
		}
	}
	return nil
}

func PlanPDFInput(workingDir, content string, attachments []*leapmuxv1.Attachment) (PDFInput, error) {
	classified := agent.ClassifyAttachments(attachments)
	var files []uploadFile
	var labels []string
	var residual []*leapmuxv1.Attachment
	n := 0
	remaining := contracts.MaxAgentInputItemBytes
	for _, original := range attachments {
		if original == nil {
			continue
		}
		att := classified[n]
		n++
		remaining -= len(att.Data)
		if att.Kind != contracts.AttachmentMediaKindPdf {
			residual = append(residual, original)
			continue
		}
		if err := ValidatePDFFile(att); err != nil {
			return PDFInput{}, err
		}
		files = append(files, uploadFile{leaf: fmt.Sprintf("%03d.pdf", len(files)+1), data: att.Data})
		labels = append(labels, attachmentBaseName(att.Filename, "attachment.pdf"))
	}
	if len(files) == 0 {
		return PDFInput{Content: content, Attachments: attachments}, nil
	}
	// The queue counted the original text. Service expansion is not user input.
	if n > contracts.MaxAgentInputAttachmentsPerItem || remaining < 0 {
		return PDFInput{}, fmt.Errorf("attachments including %q exceed the input limit", labels[0])
	}
	batch, err := planUploadBatch(workingDir, "pdfs", files)
	if err != nil {
		return PDFInput{}, fmt.Errorf("plan PDF upload for %q: %w", labels[0], err)
	}
	return PDFInput{Content: pdfPromptText(content, batch, labels), Attachments: residual, uploadBatch: batch}, nil
}

func pdfPromptText(content string, batch uploadBatch, labels []string) string {
	var text strings.Builder
	if strings.TrimSpace(content) != "" {
		text.WriteString(content)
		text.WriteString("\n\n")
	}
	text.WriteString("Attached PDF files. Read the files with your tools if needed.")
	for i, file := range batch.files {
		// A pair of strings always has a JSON representation.
		line, _ := json.Marshal(struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}{labels[i], filepath.Join(batch.dir, file.leaf)})
		text.WriteByte('\n')
		text.Write(line)
	}
	return text.String()
}

// Write saves one batch. Completed uploads remain available for later turns.
func (p PDFInput) Write() error {
	if err := p.writeUploadFiles(); err != nil {
		return fmt.Errorf("save PDF attachments in %q: %w", p.dir, err)
	}
	return nil
}
