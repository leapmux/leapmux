package memory

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
)

const textLimit = contracts.MemoryLimitsEntryTextMaxBytes

func TestSplitNote(t *testing.T) {
	t.Parallel()
	long := func(letter string, size int) string { return strings.Repeat(letter, size) }
	split := func(t *testing.T, text string) []string {
		t.Helper()
		parts, err := SplitNote("Title", text)
		require.NoError(t, err)
		texts := make([]string, len(parts))
		for i, part := range parts {
			assert.LessOrEqual(t, len(part.Text), textLimit)
			texts[i] = part.Text
		}
		return texts
	}

	t.Run("a text that fits stays one entry with its title", func(t *testing.T) {
		t.Parallel()
		parts, err := SplitNote("Title", long("a", textLimit)+"\r\n")
		require.NoError(t, err)
		assert.Equal(t, []NotePart{{Title: "Title", Text: long("a", textLimit)}}, parts)
	})
	t.Run("at a heading", func(t *testing.T) {
		t.Parallel()
		first, second := "# One\n\n"+long("a", 2500), "## Two\n"+long("b", 2500)
		assert.Equal(t, []string{first, second}, split(t, first+"\n\n"+second))
		assert.Equal(t, []string{first, second}, split(t, first+"\n"+second), "a heading needs no empty line before it")
	})
	t.Run("short sections stay together", func(t *testing.T) {
		t.Parallel()
		short, last := "# One\n\na\n\n# Two\n\nb", "# Three\n\n"+long("c", textLimit-20)
		assert.Equal(t, []string{short, last}, split(t, short+"\n\n"+last))
	})
	t.Run("at an empty line inside a long section", func(t *testing.T) {
		t.Parallel()
		a, b, c := "# One\n"+long("a", 2000), long("b", 2000), long("c", 2000)
		assert.Equal(t, []string{a + "\n\n" + b, c}, split(t, a+"\n\n"+b+"\n\n\n"+c))
	})
	t.Run("a long section starts an entry of its own", func(t *testing.T) {
		t.Parallel()
		a, b, c := "# One\nshort", "# Two\n"+long("b", 3000), long("c", 3000)
		assert.Equal(t, []string{a, b, c}, split(t, a+"\n\n"+b+"\n\n"+c))
	})
	t.Run("never inside a code block", func(t *testing.T) {
		t.Parallel()
		code := "```sh\n# a comment\n\n" + long("x", 2500) + "\n```"
		assert.Equal(t, []string{long("a", 2500), code}, split(t, long("a", 2500)+"\n\n"+code))
		_, err := SplitNote("Title", "```\n"+long("x", 2500)+"\n\n"+long("y", 2500)+"\n```")
		assert.ErrorIs(t, err, ErrParagraphTooLong)
	})
	t.Run("Windows line ends", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{long("a", 2500), long("b", 2500)}, split(t, long("a", 2500)+"\r\n\r\n"+long("b", 2500)+"\r\n"))
	})
	t.Run("a paragraph above the limit", func(t *testing.T) {
		t.Parallel()
		_, err := SplitNote("Title", "short\n\n"+long("a", textLimit+1))
		assert.ErrorIs(t, err, ErrParagraphTooLong)
	})
	t.Run("the titles have numbers and fit", func(t *testing.T) {
		t.Parallel()
		parts, err := SplitNote(long("é", 100), long("a", 4000)+"\n\n"+long("b", 4000))
		require.NoError(t, err)
		require.Len(t, parts, 2)
		assert.True(t, strings.HasSuffix(parts[0].Title, "… (1 of 2)"), parts[0].Title)
		assert.LessOrEqual(t, len(parts[1].Title), contracts.MemoryLimitsEntryTitleMaxBytes)
		assert.True(t, strings.HasPrefix(parts[1].Title, long("é", 90)))
		parts, err = SplitNote("Ports", long("a", 4000)+"\n\n"+long("b", 4000))
		require.NoError(t, err)
		assert.Equal(t, "Ports (2 of 2)", parts[1].Title)
	})
	t.Run("nothing gets lost", func(t *testing.T) {
		t.Parallel()
		text := strings.TrimSpace(strings.Repeat("# Heading\n\nA paragraph with some words.\n\n- one\n- two\n\n", 200))
		assert.Equal(t, text, strings.Join(split(t, text), "\n\n"))
	})
}
