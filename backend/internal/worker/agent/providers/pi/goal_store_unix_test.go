//go:build unix

package pi

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Pi states the path of its session, and an agent can replace a goal file.
func TestNoGoalReaderWaitsForAFIFO(t *testing.T) {
	t.Parallel()
	for name, read := range map[string]func(directory, file string) error{
		"the session": func(directory, file string) error {
			var reader piGoalSessionReader
			_, err := reader.read(t.Context(), filepath.Join(directory, file), directory, "session")
			return err
		},
		"a goal": func(directory, file string) error {
			var reader piGoalFileReader
			_, err := reader.load(directory, file)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			directory := t.TempDir()
			var err error
			testutil.RequireNoFIFOWait(t, filepath.Join(directory, "file"), func() { err = read(directory, "file") })
			assert.ErrorIs(t, err, regularfile.ErrNotRegular)
		})
	}
}
