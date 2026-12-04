//go:build darwin || linux

package developertools

import (
	"errors"
	"os"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCaptureSlotResumesAcrossIdentityPublication(t *testing.T) {
	for _, saved := range []bool{false, true} {
		label := "before recording identity"
		if saved {
			label = "after recording identity"
		}
		t.Run(label, func(t *testing.T) {
			store, j, step := newFileWriterFixture(t)
			stopped := errors.New("interrupted while preparing recovery")
			writer := fileWriter{store: store, journal: j, persist: func() error {
				if step.CapturePlaceholderIdentity != "" && step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
					if saved {
						require.NoError(t, store.save(j, false))
					}
					return stopped
				}
				return store.save(j, false)
			}}
			require.ErrorIs(t, writer.write(t.Context(), step), stopped)
			assertFileBytes(t, step.Path, "original profile\n")
			durable, err := store.load(j.Receipt.OperationId)
			require.NoError(t, err)
			resumed := fileWriter{store: store, journal: durable, persist: func() error { return store.save(durable, false) }}
			require.NoError(t, store.checkPendingFile(t.Context(), durable, durable.Steps[0]))
			require.NoError(t, resumed.write(t.Context(), durable.Steps[0]))
			assertFileBytes(t, step.Path, "updated profile\n")
			assertFileBytes(t, durable.Steps[0].CapturePath, "original profile\n")
		})
	}
}

func TestPublishedFileKeepsReviewedPermissions(t *testing.T) {
	store, j, step := newFileWriterFixture(t)
	w := fileWriter{store: store, journal: j, persist: func() error { return store.save(j, false) }, afterPublication: func(path string) {
		require.NoError(t, os.Chmod(path, 0o640))
	}}
	err := w.write(t.Context(), step)
	require.ErrorIs(t, err, ErrReviewChanged)
	evidence, err := store.fileEvidence(t.Context(), j, step)
	assert.False(t, evidence.published)
	assert.ErrorIs(t, err, ErrReviewChanged)
	assertFileBytes(t, step.Path, "updated profile\n")
	assertFileBytes(t, step.BackupPath, "original profile\n")
}
