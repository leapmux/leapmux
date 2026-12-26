package hermes

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// referenceStart is where a reference of Hermes begins, such as "@file:notes.txt" or "@diff".
var referenceStart = regexp.MustCompile(`^@(?:(?:diff|staged)\b|[A-Za-z][A-Za-z0-9_-]*:)`)

// inertReferences makes the references in a text of the shared memory inert. Hermes replaces a
// reference by the content of a file or of a web page, and it refuses the whole message when the
// content is too long. The user did not write these references into the message. Hermes itself uses
// the same sign for a text that it adds: the agent still reads the words.
func inertReferences(text string) string {
	var out strings.Builder
	for i, r := range text {
		if r == '@' && referenceStart.MatchString(text[i:]) {
			before, _ := utf8.DecodeLastRuneInString(text[:i])
			if i == 0 || (before != '/' && before != '_' && !unicode.IsLetter(before) && !unicode.IsDigit(before)) {
				r = '\uff20'
			}
		}
		out.WriteRune(r)
	}
	return out.String()
}
