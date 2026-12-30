package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// ---------------------------------------------------------------------------
// The export
// ---------------------------------------------------------------------------

const memoryExportNote = "The file has the entries, the instructions, the roles, and the linked repositories. It has no earlier versions, no deleted entries, and no workspace titles. Read it back with: leapmux memory import <file>"

// memoryExport is the result of `memory export`.
type memoryExport struct {
	// File is the file that the command wrote. Without it, Markdown is the content.
	File     string `json:"file,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

func (e memoryExport) RenderText(w io.Writer) error {
	if e.File != "" {
		_, err := fmt.Fprintln(w, termsanitize.SingleLine("Saved "+e.File))
		return err
	}
	_, err := io.WriteString(w, e.Markdown)
	return err
}

func runMemoryExport(inv *cli.Invocation) (any, error) {
	stated, err := readMemoryLevels(inv.StringArray("level"))
	if err != nil {
		return nil, err
	}
	output := stringFlag(inv, "output")
	if inv.Changed("output") && strings.TrimSpace(output) == "" {
		return nil, cli.Usagef("--output is empty")
	}
	resp := &leapmuxv1.ExportMemoryResponse{}
	err = withMemory(inv, func(m *memoryCall) error {
		levels, err := m.levels(stated)
		if err != nil {
			return err
		}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, &leapmuxv1.ExportMemoryRequest{Levels: levels}, resp); err != nil {
			return err
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if output == "" || output == "-" {
		_ = inv.Printer.Notice("%s", memoryExportNote)
		return memoryExport{Markdown: resp.GetMarkdown()}, nil
	}
	if err := writePrivateFile(output, []byte(resp.GetMarkdown())); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "write "+output)
	}
	_ = inv.Printer.Notice("%s", memoryExportNote)
	return memoryExport{File: output}, nil
}

// writePrivateFile writes a file that only its owner can read. An existing file keeps its content until
// the new one is complete.
func writePrivateFile(name string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(name), ".leapmux-export-*") // It has the mode 0600.
	if err != nil {
		return err
	}
	_, err = temporary.Write(content)
	if err = errors.Join(err, temporary.Close()); err == nil {
		err = os.Rename(temporary.Name(), name)
	}
	if err != nil {
		_ = os.Remove(temporary.Name())
	}
	return err
}
