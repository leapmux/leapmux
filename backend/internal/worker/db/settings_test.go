package db

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestSaveAndClearDisplayName(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "worker.db")
	require.NoError(t, ClearDisplayName(t.Context(), missingPath))
	assert.NoFileExists(t, missingPath)

	require.NoError(t, SaveDisplayName(t.Context(), missingPath, "Studio Mac"))
	assert.FileExists(t, missingPath)

	sqlDB, err := Open(missingPath, sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	got, err := workerdbqueries.New(sqlDB).GetWorkerDisplayName(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Studio Mac", got)

	require.NoError(t, ClearDisplayName(t.Context(), missingPath))
	_, err = workerdbqueries.New(sqlDB).GetWorkerDisplayName(t.Context())
	require.Error(t, err)
}
