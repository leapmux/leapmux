package worker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestResolveWorkerDisplayNamePrecedence(t *testing.T) {
	t.Parallel()

	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()
	require.NoError(t, workerdb.Migrate(t.Context(), sqlDB))

	// Without a persisted DB name: cfgName > envName > hostname.
	got, err := resolveWorkerDisplayName(t.Context(), sqlDB, "", "", "host-a")
	require.NoError(t, err)
	assert.Equal(t, "host-a", got)

	got, err = resolveWorkerDisplayName(t.Context(), sqlDB, "", "env-box", "host-a")
	require.NoError(t, err)
	assert.Equal(t, "env-box", got)

	got, err = resolveWorkerDisplayName(t.Context(), sqlDB, "flag-box", "env-box", "host-a")
	require.NoError(t, err)
	assert.Equal(t, "flag-box", got)

	// Once persisted in worker.db, the stored name wins over flag, env, and hostname.
	require.NoError(t, workerdbqueries.New(sqlDB).SetWorkerDisplayName(t.Context(), "Persisted Box"))
	got, err = resolveWorkerDisplayName(t.Context(), sqlDB, "flag-box", "env-box", "host-a")
	require.NoError(t, err)
	assert.Equal(t, "Persisted Box", got)
}
