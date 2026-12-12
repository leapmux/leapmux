package agenttest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckPDFPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, ".leapmux", "uploads", "pdfs", "abcd1234abcde", "001.pdf")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, PDFAttachment().Data, 0o600))
	path, err := json.Marshal(file)
	require.NoError(t, err)
	const header = "Attached PDF files. Read the files with your tools if needed.\n"
	line := `{"name":"paper.PDF","path":` + string(path) + `}`
	require.NoError(t, CheckPDFPrompt(dir, header+line))
	for _, invalid := range []string{
		"",
		"null",
		line + "\n" + line,
		line + "{}",
		line[:len(line)-1],
		`{"name":"paper.PDF","path":null}`,
		`{"name":"paper.PDF","path":""}`,
		`{"name":"paper.PDF","path":42}`,
		`{"name":"paper.PDF","path":[]}`,
		`{"name":"paper.PDF"}`,
		`{"extra":"field",` + line[1:],
		`{"name":"another.pdf",` + line[1:],
		`{"\u0070ath":"another.pdf",` + line[1:],
	} {
		require.Error(t, CheckPDFPrompt(dir, header+invalid))
	}
	require.NoError(t, os.WriteFile(file, []byte("wrong bytes"), 0o600))
	require.ErrorContains(t, CheckPDFPrompt(dir, header+line), "bytes differ")
	require.NoError(t, os.Remove(file))
	require.ErrorIs(t, CheckPDFPrompt(dir, header+line), os.ErrNotExist)
}
