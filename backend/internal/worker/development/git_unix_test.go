//go:build unix

package development

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestTheAttributesOfARepositoryDoNotHoldTheWorker(t *testing.T) {
	t.Parallel()
	source := t.TempDir()
	attributes := filepath.Join(source, "info", "attributes")
	require.NoError(t, os.Mkdir(filepath.Dir(attributes), 0o700))
	g := gitSpace{dir: t.TempDir(), objects: filepath.Join(source, "objects"), format: "sha1"}
	var err error
	testutil.RequireNoFIFOWait(t, attributes, func() { err = g.init(t.Context()) })
	require.ErrorIs(t, err, regularfile.ErrNotRegular)
}
