package store

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSectionTypeUniquePerUser(t *testing.T) {
	t.Parallel()
	for _, rel := range enumColumnMigrations {
		sql := strings.Join(strings.Fields(statementsOf(t, rel)), " ")
		assert.Contains(t, sql, "CREATE UNIQUE INDEX idx_workspace_sections_user_default_type ON workspace_sections(user_id, section_type);", rel)
	}
}

// One migration's SQL with every `--` comment line removed.
//
// The assertions below search for statement text, and a comment that merely
// DISCUSSES the constraint satisfies a whole-file substring search just as well
// as the constraint itself -- which would let a dropped index pass.
func statementsOf(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(rel)
	require.NoError(t, err, "read %s", rel)
	var b strings.Builder
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}
