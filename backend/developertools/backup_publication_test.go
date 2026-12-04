package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackupResumesAfterPublishingOnlyMetadata(t *testing.T) {
	for _, state := range []string{"verified metadata", "changed metadata", "bytes without metadata"} {
		t.Run(state, func(t *testing.T) {
			store, journal, step := newFileWriterFixture(t)
			recovery, err := privateParent(store.recoveryPath(journal, step), true)
			require.NoError(t, err)
			defer recovery.parent.close()
			dst, err := openReviewedDirectory(step.Path, step.ParentIdentity)
			require.NoError(t, err)
			defer dst.parent.close()
			original, err := os.Open(step.Path)
			require.NoError(t, err)
			metadata, err := readMetadata(original)
			require.NoError(t, err)
			require.NoError(t, original.Close())
			final := filepath.Join(filepath.Dir(recovery.path), "backup")
			if state == "bytes without metadata" {
				require.NoError(t, os.WriteFile(final, []byte("incomplete"), 0o600))
			} else {
				if state == "changed metadata" {
					metadata.ModifiedNanos++
				}
				require.NoError(t, privateBackupMetadata(recovery.parent.dir, "backup.metadata", metadata))
				saved, err := readBackupMetadata(recovery)
				require.NoError(t, err)
				assert.True(t, sameAccessMetadata(metadata, saved))
				assert.Equal(t, metadata.ModifiedNanos, saved.ModifiedNanos)
			}
			err = backupExisting(t.Context(), recovery, dst, step)
			if state != "verified metadata" {
				require.ErrorIs(t, err, ErrReviewChanged)
				assert.Empty(t, step.BackupPath)
				if state == "bytes without metadata" {
					assertFileBytes(t, final, "incomplete")
				} else {
					assert.NoFileExists(t, final)
				}
			} else {
				require.NoError(t, err)
				verified, err := verifiedBackup(t.Context(), recovery, step)
				require.NoError(t, err)
				assert.Equal(t, verified, step.BackupPath)
				assertFileBytes(t, verified, "original profile\n")
			}
			assertFileBytes(t, step.Path, "original profile\n")
		})
	}
}
