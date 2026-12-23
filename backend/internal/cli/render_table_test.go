package cli

import (
	"bytes"
	"go/ast"
	"go/token"
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestShortColumnShortensEachItemOfAList(t *testing.T) {
	t.Parallel()
	type row struct {
		ID      string   `json:"id" table:"ID,short"`
		Workers []string `json:"workers" table:"WORKERS,short,dim"`
	}
	workers := []string{"wrk-one-0123456789", "wrk-two-0123456789"}
	var out bytes.Buffer
	require.NoError(t, WriteTableWithOptions(&out, []row{{ID: "0123456789", Workers: workers}, {ID: "b"}}, TableOptions{}))
	assert.Regexp(t, `01234567\s+wrk-one-, wrk-two-\n`, out.String())
	assert.Regexp(t, `b\s+-\n`, out.String())
	assert.Equal(t, []string{"wrk-one-0123456789", "wrk-two-0123456789"}, workers, "the table changes no result")
}

// The text form of a result comes from the fields that JSON encodes. A field with json:"-" therefore has no column, and
// its table tag would do nothing, without any message.
func TestNoTableColumnOnAFieldThatJSONOmits(t *testing.T) {
	t.Parallel()
	columns := 0
	testutil.ForEachRepoSourceFile(t, testutil.RepoPath(t, "backend"), func(fset *token.FileSet, _ string, file *ast.File) {
		ast.Inspect(file, func(n ast.Node) bool {
			field, ok := n.(*ast.Field)
			if !ok || field.Tag == nil {
				return true
			}
			raw, err := strconv.Unquote(field.Tag.Value)
			require.NoError(t, err)
			tag := reflect.StructTag(raw)
			if _, isColumn := tag.Lookup("table"); isColumn {
				columns++
				assert.NotEqual(t, "-", tag.Get("json"), "%s: give the field a JSON name, or remove its table tag", fset.Position(field.Pos()))
			}
			return true
		})
	})
	assert.Greater(t, columns, 50, "the scan must find the columns of the commands")
}
