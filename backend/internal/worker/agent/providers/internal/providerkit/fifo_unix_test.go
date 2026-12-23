//go:build unix

package providerkit

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Each of these reads a path that an agent states, or a file that an agent can replace.
func TestNoSharedReaderWaitsForAFIFO(t *testing.T) {
	t.Parallel()
	for name, read := range map[string]func(path string) error{
		"ReadPlanFile":  func(path string) error { _, err := ReadPlanFile(path); return err },
		"FileGuardHash": func(path string) error { _, err := FileGuardHash(path); return err },
		"StreamForkJSONL": func(path string) error {
			return StreamForkJSONL(path, path+".fork", 0o600, func(*JSONLLineReader) ([][]byte, error) { return nil, nil })
		},
		"StreamCopyRegularFile": func(path string) error { return StreamCopyRegularFile(path, path+".copy", 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "file")
			var err error
			testutil.RequireNoFIFOWait(t, path, func() { err = read(path) })
			assert.ErrorContains(t, err, "not a regular file")
			assert.NoFileExists(t, path+".fork")
			assert.NoFileExists(t, path+".copy")
		})
	}
}
