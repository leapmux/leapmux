package browser

import (
	"bytes"
	"io"
	"os"
	"strings"
)

const (
	// maxSourceCheckBytes caps the read of a source file; a larger file keeps
	// the reported line, which then is approximate.
	maxSourceCheckBytes = 2 << 20
	// sourceTagWindow is how many lines after the reported one may open the
	// element's tag.
	sourceTagWindow = 3
	// sourceTextWindow is how many lines from an opening tag may hold the
	// element's text.
	sourceTextWindow = 5
	// maxSourceText caps the element's text that the search looks for.
	maxSourceText = 40
)

// sourceCheck is what the check needs to know of the element.
type sourceCheck struct {
	// tag is the element's tag name, such as "button".
	tag string
	// component is the component's name, such as "SaveBar"; a line that opens
	// it counts as well.
	component string
	// text is the element's own trimmed text.
	text string
}

// checkSourceLine checks a reported line against the file on disk, because
// React 19's metadata can be stale with no sign:
//   - A line that opens the element's tag (or the component) within the next
//     three lines is kept.
//   - Otherwise an opening tag whose next five lines hold the element's text
//     is searched for, and the match nearest to the reported line is taken.
//   - When neither holds, or the file is larger than 2 MiB, the line stays
//     and is approximate.
//
// It reads a file that the caller already checked (resolveSourcePath).
func checkSourceLine(path string, line int, el sourceCheck) (int, bool) {
	lines, ok := readSourceLines(path)
	if !ok {
		return line, true
	}
	if line >= 1 && line <= len(lines) && opensTagNear(lines, line-1, sourceTagWindow, el) {
		return line, false
	}
	text := strings.TrimSpace(el.text)
	if len([]rune(text)) > maxSourceText {
		text = string([]rune(text)[:maxSourceText])
	}
	if text == "" {
		return line, true
	}
	best, bestDistance := 0, -1
	for i := range lines {
		if !opensTag(lines[i], el) {
			continue
		}
		end := min(len(lines), i+sourceTextWindow)
		found := false
		for j := i; j < end; j++ {
			if strings.Contains(lines[j], text) {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		distance := i + 1 - line
		if distance < 0 {
			distance = -distance
		}
		if bestDistance < 0 || distance < bestDistance {
			best, bestDistance = i+1, distance
		}
	}
	if bestDistance < 0 {
		return line, true
	}
	return best, false
}

// confirmsSourceLine reports whether a file opens the element's tag at the
// reported line or within the next three lines, without a search.
func confirmsSourceLine(path string, line int, el sourceCheck) bool {
	lines, ok := readSourceLines(path)
	return ok && line >= 1 && line <= len(lines) && opensTagNear(lines, line-1, sourceTagWindow, el)
}

// readSourceLines reads a source file of at most 2 MiB into lines.
func readSourceLines(path string) ([]string, bool) {
	f, err := os.Open(path) // #nosec G304 -- a path that resolveSourcePath checked
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSourceCheckBytes+1))
	if err != nil || len(data) > maxSourceCheckBytes {
		return nil, false
	}
	return strings.Split(string(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), "\n"), true
}

func opensTagNear(lines []string, from, window int, el sourceCheck) bool {
	for i := from; i <= from+window && i < len(lines); i++ {
		if i >= 0 && opensTag(lines[i], el) {
			return true
		}
	}
	return false
}

// opensTag reports whether a line holds "<" followed by the element's tag
// name or the component's name, as a whole name.
func opensTag(line string, el sourceCheck) bool {
	for _, name := range []string{el.tag, el.component} {
		if name == "" {
			continue
		}
		lower := strings.ToLower(line)
		needle := "<" + strings.ToLower(name)
		for from := 0; ; {
			i := strings.Index(lower[from:], needle)
			if i < 0 {
				break
			}
			end := from + i + len(needle)
			if end == len(lower) || !isNameByte(lower[end]) {
				return true
			}
			from = end
		}
	}
	return false
}

func isNameByte(b byte) bool {
	return b == '-' || b == '_' || b == '.' || b == ':' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z')
}
