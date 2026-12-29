package memory

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AnyReference matches every sign "@". It is for a program that reads the path of a file behind it, in
// whatever form.
var AnyReference = regexp.MustCompile(`^@`)

// InertReferences makes the references in a text of the shared memory inert, such as "@notes.txt". Some
// programs replace a reference in a message by the content of the file. The user did not write this
// one into the message, and the program asks nobody before it reads the file and sends it to the model.
// The sign becomes its full-width form, so the agent still reads the words.
//
// The pattern matches a reference from the sign on. A sign behind a letter, a digit, or an underscore
// stays, as in an email address: no program takes it for a reference.
func InertReferences(text string, reference *regexp.Regexp) string {
	if reference == nil {
		return text
	}
	var out strings.Builder
	for i, r := range text {
		if r == '@' && reference.MatchString(text[i:]) {
			before, _ := utf8.DecodeLastRuneInString(text[:i])
			if before != '_' && !unicode.IsLetter(before) && !unicode.IsDigit(before) {
				r = '\uff20'
			}
		}
		out.WriteRune(r)
	}
	return out.String()
}
