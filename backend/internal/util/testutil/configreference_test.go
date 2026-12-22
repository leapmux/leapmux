package testutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMarkdownTableBelow(t *testing.T) {
	t.Parallel()
	page := "## A\n\nText.\n\n| Key | Default |\n| --- | --- |\n| `a` | `1` |\n| `b` | |\n\nMore.\n\n| Key |\n| --- |\n| `other` |\n\n## B\n\nNo table.\n\n## C\n\n| Key |\n| --- |\n| `c` |\n"
	assert.Equal(t, []map[string]string{{"Key": "`a`", "Default": "`1`"}, {"Key": "`b`", "Default": ""}}, markdownTableBelow(page, "## A"))
	assert.Empty(t, markdownTableBelow(page, "## B"), "the table of the next section does not count")
	assert.Len(t, markdownTableBelow(page, "## C"), 1)
	assert.Empty(t, markdownTableBelow(page, "## Absent"))
}

func TestFirstCodeSpan(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ":4327", FirstCodeSpan("`:4327`, or `127.0.0.1:4327` in `solo`"))
	assert.Empty(t, FirstCodeSpan("*(empty)*"))
}
