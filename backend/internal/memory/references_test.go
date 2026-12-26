package memory

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInertReferences(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"@/etc/hosts": "＠/etc/hosts",
		"See @~/notes.md, @\"a b.txt\" and @'c'.":   "See ＠~/notes.md, ＠\"a b.txt\" and ＠'c'.",
		"(@a) [@b] `@c` x/@d x:@e x-@f @@g @ h\n@i": "(＠a) [＠b] `＠c` x/＠d x:＠e x-＠f ＠＠g ＠ h\n＠i",
		"me@example.com 1@a _@b é@c 한@d":            "me@example.com 1@a _@b é@c 한@d",
		"@":                                         "＠",
		"":                                          "",
	} {
		assert.Equal(t, want, InertReferences(text, AnyReference), text)
		assert.Equal(t, text, InertReferences(text, nil), text)
	}
	assert.Equal(t, "＠file:a @b me@file:c", InertReferences("@file:a @b me@file:c", regexp.MustCompile(`^@file:`)))
}

// A byte that is no text stands for the replacement character, and no sign disappears behind it.
func TestInertReferences_AfterAnInvalidByte(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "\uFFFD＠a", InertReferences("\xff@a", AnyReference))
}
