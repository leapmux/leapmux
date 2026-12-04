package developertools

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// BenchmarkWindowsInPlaceCLIWrite measures publication after preparation.
// It uses the real native access and ancestry checks and durable journal saves.
func BenchmarkWindowsInPlaceCLIWrite(b *testing.B) {
	const size = 166431650
	var writes, saves int
	var quantum uint32
	b.SetBytes(size)
	for b.Loop() {
		b.StopTimer()
		func() {
			home, err := filepath.EvalSymlinks(b.TempDir())
			require.NoError(b, err)
			host, account := windowsSameFileHost(home)
			store, err := host.journalStore(b.Context(), account.destinationID())
			require.NoError(b, err)
			journal := store.newJournal(uuid.NewString(), 1)
			step := &pb.SetupJournalStep{ChangeId: "cli", Path: filepath.Join(home, "leapmux.exe")}
			targetPath := filepath.Join(home, "reviewed.exe")
			for _, path := range []string{step.Path, targetPath} {
				require.NoError(b, os.WriteFile(path, nil, 0o600))
				require.NoError(b, os.Truncate(path, size))
			}
			target, err := os.OpenFile(targetPath, os.O_RDWR, 0)
			require.NoError(b, err)
			defer func() { _ = target.Close() }()
			// Use a visibly different artifact throughout the file.
			data := bytes.Repeat([]byte{'n'}, 1<<20)
			for offset := int64(0); offset < size; offset += int64(len(data)) {
				_, err = target.WriteAt(data[:min(int64(len(data)), size-offset)], offset)
				require.NoError(b, err)
			}
			require.NoError(b, target.Sync())

			live, err := observeRegular(b.Context(), step.Path, false)
			require.NoError(b, err)
			step.ParentIdentity, step.BeforeObjectId = live.ancestor, live.identity.object
			step.WindowsInPlace = &pb.SetupWindowsInPlace{
				AccessFingerprint: live.protection,
				Current:           &pb.SetupWindowsWriteCheckpoint{FileSize: size},
			}
			journal.Steps = append(journal.Steps, step)
			require.NoError(b, store.save(journal, true))
			dst, err := parentForStep(step, journal, nil, nil)
			require.NoError(b, err)
			defer dst.parent.close()
			recovery, err := privateParent(store.recoveryPath(journal, step), true)
			require.NoError(b, err)
			defer recovery.parent.close()
			file, err := setupfs.OpenExclusiveRegular(dst.parent.dir, filepath.Base(step.Path), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_OPEN)
			require.NoError(b, err)
			defer func() { _ = file.Close() }()
			quantum = windowsInPlaceQuantum(file)
			writer := fileWriter{
				store: store, journal: journal,
				persist: func() error {
					saves++
					return store.save(journal, false)
				},
				afterInPlaceWrite: func(int64) { writes++ },
			}

			b.StartTimer()
			err = withAccountLock(b.Context(), account, func() error {
				lock, held, err := store.operationLock(journal.Receipt.OperationId)
				if err != nil {
					return err
				}
				require.True(b, held)
				defer releaseOperation(lock)
				if err := store.retainPendingWindowsWrite(journal); err != nil {
					return err
				}
				return writer.writeInPlaceCheckpoints(b.Context(), file, step, dst, recovery, target, size)
			})
			b.StopTimer()
			require.NoError(b, err)
			require.EqualValues(b, size, step.WindowsInPlace.Current.DataOffset)
		}()
		b.StartTimer()
	}
	b.ReportMetric(float64(writes)/float64(b.N), "native-writes/op")
	b.ReportMetric(float64(saves)/float64(b.N), "journal-saves/op")
	b.ReportMetric(float64(quantum), "sector-bytes")
}
