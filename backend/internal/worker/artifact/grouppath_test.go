package artifact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/generated/contracts"
)

func TestValidateGroupPath(t *testing.T) {
	t.Parallel()
	limit := contracts.MaxArtifactGroupPathChars
	for _, path := range []string{
		"summary.md", "desktop/step-1.png", "a/b/c", "...", ".config", "with space/f", "보고서/요약.md",
		strings.Repeat("é", limit),
	} {
		assert.NoError(t, ValidateGroupPath(path), path)
	}
	for _, path := range []string{
		"", "/abs", "dir/", "a//b", ".", "..", "../secret", "a/../b", "a/./b", `a\b`, "a\x00b", "\xff",
		"C:/temp", "c:notes", "dir/D:x", strings.Repeat("é", limit+1),
	} {
		assert.Error(t, ValidateGroupPath(path), "%q", path)
	}
	assert.NoError(t, ValidateGroupSegment("step-1.png"))
	assert.Error(t, ValidateGroupSegment("desktop/step-1.png"))
}

func TestGroupSegmentFromNameAlwaysYieldsAValidSegment(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"screenshot.png": "screenshot.png", " Auth / Login: v1 ": "Auth - Login: v1", `a\b`: "a-b",
		"C:notes": "C-notes", "..": "artifact", "": "artifact", "\x00": "artifact",
	} {
		assert.Equal(t, want, GroupSegmentFromName(name), "%q", name)
	}
	assert.NoError(t, ValidateGroupSegment(GroupSegmentFromName(strings.Repeat("é", 600))))
}

func TestGroupPathContainsStopsAtTheSegment(t *testing.T) {
	t.Parallel()
	assert.True(t, GroupPathContains("", "summary.md"))
	assert.True(t, GroupPathContains("app", "app/step-1.png"))
	assert.False(t, GroupPathContains("app", "app"))
	assert.False(t, GroupPathContains("app", "app-v2/step-1.png"))
	assert.False(t, GroupPathContains("", ""))
}
