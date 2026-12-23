//go:build unix

package ohmypi

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestPictureDoesNotWaitForAPipeWriter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var err error
	testutil.RequireNoFIFOWait(t, filepath.Join(dir, "pipe"), func() { _, err = newAskPictureLoader(dir).read("pipe") })
	require.EqualError(t, err, "the picture is no regular file")
}
