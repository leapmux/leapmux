package cmd

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/util/hiddenchars"
)

// visibleText gives each hidden character a form such as \u{202e}, because the reader approves this text. A line end of
// Windows prints as \r before the new line, because a shell takes the return as a part of the last word.
func visibleText(text string) string {
	return hiddenchars.Replace(strings.ReplaceAll(text, "\r\n", "\\r\n"), hiddenchars.Sign)
}

// visibleCode is visibleText for a command, a path, an argument, and the text of a file with code. There, a space of
// another kind, such as a no-break space, gets a sign also: a shell takes it for a part of a word. A text that has its
// signs stays the same, so the reader of the whole output can still use visibleText.
func visibleCode(text string) string {
	var out strings.Builder
	for _, r := range visibleText(text) {
		if hiddenchars.IsWordSpace(r) {
			out.WriteString(hiddenchars.Sign(r))
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// proseExtensions are the formats of a file with prose. No program runs such a file, and its text has other spaces for a
// reason. Any other file counts as code, because a sign too much does less harm than a missing one.
var proseExtensions = []string{".md", ".markdown", ".rst", ".adoc", ".asciidoc"}

func isProseFile(file string) bool {
	return slices.Contains(proseExtensions, strings.ToLower(path.Ext(strings.ReplaceAll(file, `\`, "/"))))
}

// visibleFileText is the text of a file, or a part of it.
func visibleFileText(file, text string) string {
	if isProseFile(file) {
		return visibleText(text)
	}
	return visibleCode(text)
}

var (
	patchFileStart = regexp.MustCompile(`^\*\*\* (?:Add|Delete|Update) File: `)
	patchPathLine  = regexp.MustCompile(`^\*\*\* (?:(?:Add|Delete|Update) File|Move to): (.*)\r?$`)
)

// visiblePatch is a patch that states its files itself. Each section has the rule of its file, and a path is always
// code. Only a line feed ends a line of a patch, matching signPatch in frontend/src/components/workspace/requestedFiles.ts.
func visiblePatch(patch string) string {
	sections := [][]string{{}}
	for line := range strings.SplitSeq(patch, "\n") {
		if patchFileStart.MatchString(line) {
			sections = append(sections, nil)
		}
		sections[len(sections)-1] = append(sections[len(sections)-1], line)
	}
	var out strings.Builder
	for i, lines := range sections {
		file := ""
		signed := make([]string, len(lines))
		for j, line := range lines {
			if match := patchPathLine.FindStringSubmatch(line); match != nil {
				file = strings.TrimSuffix(match[1], "\r")
			}
			if strings.HasPrefix(line, "*** ") {
				base, isWindows := strings.CutSuffix(line, "\r")
				line = visibleCode(base)
				if isWindows {
					line += "\r" // visibleFileText needs the whole line end.
				}
			}
			signed[j] = line
		}
		text := strings.Join(signed, "\n")
		if i < len(sections)-1 {
			text += "\n"
		}
		out.WriteString(visibleFileText(file, text))
	}
	return out.String()
}

// visiblePath is a path on one line. Its spaces and its tabs stay as they are, and a line break gets a sign.
func visiblePath(path string) string {
	return strings.ReplaceAll(visibleCode(path), "\n", `\u{a}`)
}

// visibleLine is a text on one line, for a heading or for a cell of a row. The sign comes first, because oneLine takes
// some hidden characters as spaces.
func visibleLine(text string) string {
	return oneLine(visibleText(text))
}
