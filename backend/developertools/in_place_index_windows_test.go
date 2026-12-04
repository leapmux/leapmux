package developertools

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsRecoverySkipsHistoricalJournalsWithoutPendingWrites(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	h, account := windowsSameFileHost(home)
	require.NoError(t, h.RecoverInterruptedFiles(t.Context()))
	assert.NoDirExists(t, account.stateRoot())

	store, err := h.journalStore(t.Context(), account.destinationID())
	require.NoError(t, err)
	op := uuid.NewString()
	require.NoError(t, savePrivateBytes(store.path(op), []byte("not a journal"), true))
	require.NoError(t, h.RecoverInterruptedFiles(t.Context()))
	assert.NoDirExists(t, filepath.Join(account.stateRoot(), windowsPendingDirectory))
}

func TestWindowsRecoveryRejectsDamagedPendingWrite(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	h := New(Config{Account: func(_ context.Context) (Account, error) { return store.account, nil }})
	marker := store.pendingWindowsWrite(journal)
	require.NoError(t, savePrivateBytes(marker.path(store.account), []byte("damaged record"), true))
	require.ErrorIs(t, h.RecoverInterruptedFiles(t.Context()), ErrResultUnavailable)
	assertFileBytes(t, step.Path, "original profile\n")
	assertFileBytes(t, marker.path(store.account), "damaged record")
}
