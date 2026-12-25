package unifieddiff

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestUnifiedDiff_EdgeCases(t *testing.T) {
	t.Parallel()

	// Identical texts yield empty string.
	assert.Empty(t, UnifiedDiff("a/x", "b/x", "hello\n", "hello\n"))

	// Trailing newline change is detected and annotated.
	d := UnifiedDiff("a/x", "b/x", "line1\nline2", "line1\nline2\n")
	assert.Contains(t, d, "-line2\n\\ No newline at end of file\n+line2\n")

	// Multi-hunk file splits distant edits into two hunks.
	oldLines := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"}
	newLines := []string{"1-edit", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12-edit"}
	multi := UnifiedDiff("a/f", "b/f", strings.Join(oldLines, "\n")+"\n", strings.Join(newLines, "\n")+"\n")
	assert.Equal(t, 2, strings.Count(multi, "@@ -"), "distant edits should emit two separate hunks:\n%s", multi)
	assert.Contains(t, multi, "-1\n+1-edit\n")
	assert.Contains(t, multi, "-12\n+12-edit\n")
}

func TestUnifiedDiff_LargeDivergedFileUsesCappedFallbackFast(t *testing.T) {
	t.Parallel()

	const changedLines = 5000
	var oldBuf, newBuf strings.Builder
	oldBuf.WriteString("common-header\n")
	newBuf.WriteString("common-header\n")
	for i := range changedLines {
		fmt.Fprintf(&oldBuf, "old-line-%d\n", i)
		fmt.Fprintf(&newBuf, "new-line-%d\n", i)
	}
	oldBuf.WriteString("common-footer\n")
	newBuf.WriteString("common-footer\n")

	start := time.Now()
	got := UnifiedDiff("a/big.md", "b/big.md", oldBuf.String(), newBuf.String())
	elapsed := time.Since(start)

	assert.Less(t, elapsed, 5*time.Second, "large diverged diff must complete quickly via fallback")
	assert.Contains(t, got, "--- a/big.md\n+++ b/big.md\n")
	assert.Contains(t, got, " common-header\n")
	assert.Contains(t, got, "-old-line-0\n")
	assert.Contains(t, got, "+new-line-0\n")
	assert.Contains(t, got, " common-footer\n")
}

func TestReviewUnifiedDiffLimitsWorkAndDisplay(t *testing.T) {
	old := strings.Repeat("older local instructions with no common lines\n", 2000)
	current := strings.Repeat("bundled instructions\n", 54)
	diff, truncated := ReviewUnifiedDiff("old", "new", old, current)
	assert.True(t, truncated)
	assert.LessOrEqual(t, len(diff), maxReviewDiffBytes)
	assert.Contains(t, diff, "-older local instructions")
	result := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			ReviewUnifiedDiff("old", "new", old, current)
		}
	})
	assert.Less(t, result.AllocedBytesPerOp(), int64(5<<20))
}
