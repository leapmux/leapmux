//go:build unix

package sessionstore

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestNoSessionReaderWaitsForAFIFO(t *testing.T) {
	t.Parallel()
	for name, read := range map[string]func(path string) error{
		"JSONLHead": func(path string) error { _, _, err := JSONLHead(path, JSONLProbeBytes); return err },
		"JSONLTail": func(path string) error { _, err := JSONLTail(path, JSONLProbeBytes); return err },
		"ReadSidecarFile": func(path string) error {
			return ReadSidecarFile(path, MaxSidecarBytes, func([]byte) error { return nil })
		},
		// ReadRegularFile checks the path before the open. A FIFO that replaces the file
		// between the two reaches this open.
		"an archive root": func(path string) error {
			root, err := OpenArchiveRoot(filepath.Dir(path))
			if err != nil {
				return err
			}
			defer func() { _ = root.Close() }()
			file, err := root.Open(filepath.Base(path))
			if err == nil {
				_ = file.Close()
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "session.jsonl")
			var err error
			testutil.RequireNoFIFOWait(t, path, func() { err = read(path) })
			require.Error(t, err)
			assert.ErrorIs(t, err, regularfile.ErrNotRegular)
		})
	}
}
