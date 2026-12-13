package agenttest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// PDFAttachment includes bytes that cannot survive a UTF-8 conversion.
func PDFAttachment() *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: "paper.PDF", Data: []byte{'%', 'P', 'D', 'F', 0, 0xff}}
}

func BinaryAttachment() *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: "archive.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0}}
}

// CheckPDFPolicy exercises the concrete validator without a working directory.
func CheckPDFPolicy(t *testing.T, validate func(agent.ClassifiedAttachment) error) {
	t.Helper()
	pdf := PDFAttachment()
	empty := &leapmuxv1.Attachment{Filename: "empty.pdf", MimeType: "application/pdf"}
	classified := agent.ClassifyAttachments([]*leapmuxv1.Attachment{pdf, empty, BinaryAttachment()})
	require.NoError(t, validate(classified[0]))
	for _, file := range classified[1:] {
		require.ErrorContains(t, validate(file), file.Filename)
	}
}

var pdfDirectory = regexp.MustCompile("^[a-z0-9]{13}$")

// PDFMappingPath requires exactly one name and one path. Decoding directly
// into a map would silently keep the last occurrence of a repeated key.
func PDFMappingPath(line, name string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return "", fmt.Errorf("expected a PDF mapping object")
	}
	fields := make(map[string]string, 2)
	for dec.More() {
		key, err := dec.Token()
		if err != nil || (key != "name" && key != "path") {
			return "", fmt.Errorf("unexpected PDF mapping key")
		}
		field := key.(string)
		if _, exists := fields[field]; exists {
			return "", fmt.Errorf("duplicate PDF mapping key %q", field)
		}
		value, err := dec.Token()
		text, ok := value.(string)
		if err != nil || !ok {
			return "", fmt.Errorf("expected a string for PDF mapping key %q", field)
		}
		fields[field] = text
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || strings.TrimSpace(line[dec.InputOffset():]) != "" ||
		len(fields) != 2 || fields["name"] != name || fields["path"] == "" {
		return "", fmt.Errorf("invalid PDF mapping for %q", name)
	}
	return fields["path"], nil
}

// CheckPDFPrompt checks the mapping and bytes independently of the provider builder.
func CheckPDFPrompt(dir, text string) error {
	const header = "Attached PDF files. Read the files with your tools if needed.\n"
	_, rest, ok := strings.Cut(text, header)
	if !ok || strings.Count(text, header) != 1 {
		return fmt.Errorf("expected one PDF paragraph")
	}
	// Other attachment types can follow the PDF paragraph.
	line, _, _ := strings.Cut(rest, "\n\n")
	path, err := PDFMappingPath(line, PDFAttachment().Filename)
	if err != nil {
		return err
	}
	batch := filepath.Dir(path)
	if filepath.Base(path) != "001.pdf" || !pdfDirectory.MatchString(filepath.Base(batch)) || filepath.Dir(batch) != filepath.Join(dir, ".leapmux", "uploads", "pdfs") {
		return fmt.Errorf("unexpected PDF path %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, PDFAttachment().Data) {
		return fmt.Errorf("the uploaded PDF bytes differ")
	}
	return nil
}

// PDFDispatch runs both direct refusal cases and the disk failure before one valid submission.
// The caller checks the actual transport, including the number of submitted frames.
func PDFDispatch(t *testing.T, dir string, mixed bool, send func(string, []*leapmuxv1.Attachment) error) {
	t.Helper()
	pdf := PDFAttachment()
	require.ErrorContains(t, send("", []*leapmuxv1.Attachment{pdf, BinaryAttachment()}), "archive.bin")
	require.ErrorContains(t, send("", []*leapmuxv1.Attachment{{Filename: "empty.pdf"}}), "empty.pdf")
	root := filepath.Join(dir, ".leapmux")
	require.NoDirExists(t, root)
	require.NoError(t, os.WriteFile(root, nil, 0o600))
	err := send("", []*leapmuxv1.Attachment{pdf})
	require.Error(t, err)
	require.NotErrorIs(t, err, agent.ErrSteeringUnsupported)
	require.NoError(t, os.Remove(root))
	if mixed {
		require.NoError(t, send("Read.", []*leapmuxv1.Attachment{pdf, {Filename: "notes.txt", MimeType: "text/plain", Data: []byte("KEEP_TEXT")}}))
	} else {
		require.NoError(t, send("", []*leapmuxv1.Attachment{pdf}))
	}
}
