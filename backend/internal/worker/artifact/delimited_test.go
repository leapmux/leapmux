package artifact

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestParseDelimitedTablePreservesText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind leapmuxv1.ArtifactKind
		sep  string
	}{
		{leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, ","},
		{leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV, "\t"},
	} {
		t.Run(tc.kind.String(), func(t *testing.T) {
			input := "\xef\xbb\xbfLabel" + tc.sep + "Label" + tc.sep + "\r\n\r\n"
			input += "0001" + tc.sep + "\"one" + tc.sep + "two\r\n\"\"three\"\"\"" + tc.sep + "=1+2\r\n"
			table, err := ParseDelimitedTable(tc.kind, []byte(input))
			require.NoError(t, err)
			assert.Equal(t, "col-1", table.Columns[0].Id)
			assert.Equal(t, "Label", table.Columns[1].Label)
			assert.Empty(t, table.Columns[2].Label)
			require.Len(t, table.Rows, 1)
			assert.Equal(t, "row-1", table.Rows[0].Id)
			assert.Equal(t, "0001", table.Rows[0].Cells[0].GetText())
			assert.Equal(t, "one"+tc.sep+"two\n\"three\"", table.Rows[0].Cells[1].GetText())
			assert.Equal(t, "=1+2", table.Rows[0].Cells[2].GetText())
		})
	}
}

func TestParseDelimitedTableRejectsInvalidRecords(t *testing.T) {
	t.Parallel()
	csv := leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV
	for _, tc := range []struct{ input, reason string }{
		{"\n", "header"},
		{"a,b\n1", "record 2"},
		{"a,b\n1,\"unterminated", "line 2"},
		{"\xff", "UTF-8"},
		{strings.Repeat("c,", contracts.MaxArtifactDelimitedColumns), "columns"},
		{"c\n" + strings.Repeat("x\n", contracts.MaxArtifactRows+1), "data rows"},
		{strings.Repeat(strings.Repeat("c,", 127)+"c\n", 160), "cells"},
		{strings.Repeat("a", contracts.MaxArtifactMarkupBytes+1), "markup"},
	} {
		table, err := ParseDelimitedTable(csv, []byte(tc.input))
		require.ErrorContains(t, err, tc.reason)
		assert.Nil(t, table)
	}
	table, err := ParseDelimitedTable(csv, []byte("one,two\n"))
	require.NoError(t, err)
	assert.Len(t, table.GetColumns(), 2)
	assert.Empty(t, table.GetRows())
}

func TestParseDelimitedTableReportsFirstMismatchedField(t *testing.T) {
	t.Parallel()
	for name, format := range map[string]struct {
		kind      leapmuxv1.ArtifactKind
		delimiter string
	}{
		"csv": {leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, ","},
		"tsv": {leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV, "\t"},
	} {
		t.Run(name, func(t *testing.T) {
			header := strings.Join([]string{"name", "time", "unit"}, format.delimiter)
			for _, test := range []struct {
				name  string
				cells []string
				want  string
			}{
				{name: "missing", cells: []string{"item", "10"}, want: "record 2, field 3"},
				{name: "extra", cells: []string{"item", "10", "ms", "extra"}, want: "record 2, field 4"},
			} {
				t.Run(test.name, func(t *testing.T) {
					source := header + "\r\n\r\n" + strings.Join(test.cells, format.delimiter)
					_, err := ParseDelimitedTable(format.kind, []byte(source))
					require.ErrorContains(t, err, test.want)
				})
			}
		})
	}
}

func TestParseDelimitedTableReportsTheFirstFieldBeyondCapacity(t *testing.T) {
	t.Parallel()
	columns := contracts.MaxArtifactDelimitedColumns
	maxCells := contracts.MaxArtifactDelimitedCells
	csv := leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV
	for _, test := range []struct {
		name, input, coordinate string
	}{
		{"header", strings.Repeat("c,", columns), fmt.Sprintf("record 1, field %d", columns+1)},
		{"row", "c\n" + strings.Repeat("x\n", contracts.MaxArtifactRows+1), fmt.Sprintf("record %d, field 1", contracts.MaxArtifactRows+2)},
		{"cell", strings.Repeat(strings.Repeat("c,", columns-1)+"c\n", maxCells/columns+2),
			fmt.Sprintf("record %d, field %d", maxCells/columns+2, maxCells%columns+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseDelimitedTable(csv, []byte(test.input))
			require.ErrorContains(t, err, test.coordinate)
		})
	}
}
