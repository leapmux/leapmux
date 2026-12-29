package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// fileChangesView is what a call asks to change in files, as the call itself says it. The files on the disk can differ
// from it.
type fileChangesView struct {
	// Changes are empty when the agent does not say which files change.
	Changes []fileChangeView `json:"changes"`
	// Patch states its files itself.
	Patch string `json:"patch,omitempty"`
	// OtherArguments are the arguments of the call that the changes do not show.
	OtherArguments json.RawMessage `json:"other_arguments,omitempty"`
}

// fileChangeView is one operation on one file. At most one form of the text is present. None is present when the agent
// does not send the text.
type fileChangeView struct {
	// Operation is "edit", "write", "add", "delete" or "move", or "unknown" for a tool that LeapMux does not know.
	Operation    string `json:"operation"`
	Path         string `json:"path"`
	PreviousPath string `json:"previous_path,omitempty"`
	// Before and After are the texts of a replacement. Everywhere says that it holds for every place with the text.
	Before     *string `json:"before,omitempty"`
	After      *string `json:"after,omitempty"`
	Everywhere bool    `json:"everywhere,omitempty"`
	WholeFile  bool    `json:"whole_file,omitempty"`
	// Whole is the whole text of a written, a new, or a deleted file.
	Whole *string `json:"whole,omitempty"`
	// Hunks are the hunks of a unified diff.
	Hunks string `json:"hunks,omitempty"`
	// Part is the new text of a part of the file, such as a cell of a notebook.
	Part string `json:"part,omitempty"`
}

func fileChangesViewOf(p *leapmuxv1.RequestedFileChanges) *fileChangesView {
	if p == nil {
		return nil
	}
	view := &fileChangesView{Changes: make([]fileChangeView, 0, len(p.GetChanges())), Patch: p.GetPatch(), OtherArguments: jsonText(p.GetOtherArgumentsJson())}
	for _, change := range p.GetChanges() {
		file := fileChangeView{Operation: enumToken(change.GetOperation()), Path: change.GetPath(), PreviousPath: change.GetPreviousPath()}
		if file.Operation == "" {
			file.Operation = "unknown"
		}
		switch text := change.GetText().(type) {
		case *leapmuxv1.RequestedFileChange_Replacement:
			file.Before, file.After, file.Everywhere, file.WholeFile = &text.Replacement.Before, &text.Replacement.After, text.Replacement.GetEverywhere(), text.Replacement.GetWholeFile()
		case *leapmuxv1.RequestedFileChange_Whole:
			file.Whole = &text.Whole
		case *leapmuxv1.RequestedFileChange_Hunks:
			file.Hunks = text.Hunks
		case *leapmuxv1.RequestedFileChange_Part:
			file.Part = text.Part
		}
		view.Changes = append(view.Changes, file)
	}
	return view
}

// writeText writes each file with its text, as a diff shows it.
func (v *fileChangesView) writeText(w *bytes.Buffer) {
	w.WriteString("  changes:\n")
	if len(v.Changes) == 0 && v.Patch == "" {
		w.WriteString("    The agent does not say which files it changes.\n")
	}
	for _, change := range v.Changes {
		change.writeText(w)
	}
	if v.Patch != "" {
		writeIndented(w, "    ", visiblePatch(v.Patch))
	}
	writeFields(w, "  ", []textField{{"other arguments", visibleCode(string(v.OtherArguments))}})
}

func (c *fileChangeView) writeText(w *bytes.Buffer) {
	path := visiblePath(c.Path)
	if c.PreviousPath != "" {
		path = visiblePath(c.PreviousPath) + " -> " + path
	}
	fmt.Fprintf(w, "    %s %s", c.Operation, path)
	if note := c.note(); note != "" {
		fmt.Fprintf(w, " (%s)", note)
	}
	w.WriteByte('\n')
	marked := func(mark, text string) {
		if text = visibleFileText(c.Path, text); text != "" {
			writeIndented(w, "      ", mark+strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n"+mark))
		}
	}
	switch {
	case c.Before != nil:
		// A line break at the end of only one of the two is a part of the change, and it can join two lines. One at the
		// start prints an empty line.
		isPassage := strings.HasSuffix(*c.Before, "\n") == strings.HasSuffix(*c.After, "\n")
		replaced := func(mark, text string) {
			marked(mark, text)
			if text != "" && !isPassage && !strings.HasSuffix(text, "\n") {
				w.WriteString("      \\ No line break at the end of this text\n")
			}
		}
		replaced("-", *c.Before)
		replaced("+", *c.After)
	case c.Whole != nil && c.Operation == enumToken(leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE):
		marked("-", *c.Whole)
	case c.Whole != nil:
		marked("+", *c.Whole)
	case c.Hunks != "":
		writeIndented(w, "      ", visibleFileText(c.Path, c.Hunks))
	case c.Part != "":
		marked("+", c.Part)
	}
}

// note says what the lines of the change do not show.
func (c *fileChangeView) note() string {
	hasText := c.Before != nil || c.Whole != nil || c.Hunks != "" || c.Part != ""
	switch {
	case c.Everywhere:
		return "every place with this text"
	case c.WholeFile:
		return "replaces the whole file"
	case c.Operation == enumToken(leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE) && hasText:
		return "replaces the whole text of a file that exists"
	case c.Part != "":
		return "the agent does not send the old text"
	case !hasText && c.Operation != enumToken(leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE) && c.Operation != enumToken(leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_MOVE):
		return "the agent does not say what changes"
	default:
		return ""
	}
}
