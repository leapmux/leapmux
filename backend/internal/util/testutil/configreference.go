package testutil

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ConfigReferenceTable returns the first table below a heading of the
// configuration reference, such as "### Worker options". Each row maps the
// text of a column heading to the Markdown of its cell. The table must have the
// given columns, so that a renamed column does not read as empty cells.
//
// The package that defines a group of options compares its definitions with the
// table of that group, in both directions. A new option without a row, a
// removed option that still has one, and a changed default then fail the tests
// of that package.
func ConfigReferenceTable(t testing.TB, heading string, columns ...string) []map[string]string {
	t.Helper()
	path := RepoPath(t, "site", "content", "docs", "self-hosting", "configuration-reference.md")
	page, err := os.ReadFile(path)
	require.NoError(t, err)
	rows := markdownTableBelow(strings.ReplaceAll(string(page), "\r\n", "\n"), heading)
	require.NotEmpty(t, rows, "%s has no table below %q", path, heading)
	for _, column := range columns {
		require.Contains(t, rows[0], column, "the table below %q", heading)
	}
	return rows
}

// FirstCodeSpan returns the text of the first code span of a table cell, or ""
// when the cell has none.
func FirstCodeSpan(cell string) string {
	if match := codeSpan.FindStringSubmatch(cell); match != nil {
		return match[1]
	}
	return ""
}

var codeSpan = regexp.MustCompile("`([^`]+)`")

// markdownTableBelow returns the rows of the first table between a heading and
// the next heading. No table of the page has a pipe inside a cell, so a row is
// split at each pipe.
func markdownTableBelow(page, heading string) []map[string]string {
	var columns []string
	var rows []map[string]string
	below := false
	for line := range strings.SplitSeq(page, "\n") {
		if strings.HasPrefix(line, "#") {
			if below {
				break
			}
			below = line == heading
			continue
		}
		if !below {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			if columns != nil {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		switch {
		case columns == nil:
			columns = cells
		case strings.HasPrefix(cells[0], "---"):
		default:
			row := make(map[string]string, len(columns))
			for i, column := range columns {
				if i < len(cells) {
					row[column] = cells[i]
				}
			}
			rows = append(rows, row)
		}
	}
	return rows
}
