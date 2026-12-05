package developertools

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInterruptedParentCreationCanResume(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		label := "before recording directory"
		if recorded {
			label = "after recording directory"
		}
		t.Run(label, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			dir := filepath.Join(store.account.Home, "missing directory")
			step.Path = filepath.Join(dir, "completion")
			absence, err := observeRegular(t.Context(), step.Path, false)
			require.NoError(t, err)
			step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = absence.revision(), "", ""
			step.ParentIdentity = absence.ancestor
			step.MissingParentComponents = []string{filepath.Base(dir)}
			require.NoError(t, store.save(journal, false))
			stop := errors.New("interrupted parent creation")
			w := fileWriter{store: store, journal: journal, persist: func() error {
				if len(journal.CreatedDirectories) > 0 {
					if recorded {
						require.NoError(t, store.save(journal, false))
					}
					return stop
				}
				return store.save(journal, false)
			}}
			require.ErrorIs(t, w.write(t.Context(), step), stop)
			assert.NoFileExists(t, step.Path)
			durable, err := store.load(journal.Receipt.OperationId)
			require.NoError(t, err)
			resumed := fileWriter{store: store, journal: durable, persist: func() error { return store.save(durable, false) }}
			require.NoError(t, resumed.write(t.Context(), durable.Steps[0]))
			assertFileBytes(t, step.Path, "updated profile\n")
			require.Len(t, durable.CreatedDirectories, 1)
			assert.Equal(t, dir, durable.CreatedDirectories[0].Path)
		})
	}
}
