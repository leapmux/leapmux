package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testTabReplacements(t *testing.T) {
	st := s.NewStore(t)
	ctx := t.Context()
	owner := userid.MustNew(SeedUser(t, st, "replacement-owner").ID)
	other := userid.MustNew(SeedUser(t, st, "other-owner").ID)
	worker := SeedWorker(t, st, owner.String())
	otherWorker := SeedWorker(t, st, other.String())

	ls := st.Layout()
	require.NoError(t, ls.InsertTabReplacement(ctx, owner, "previous", "current", worker.ID))
	_, err := ls.GetTabReplacement(ctx, other, "previous")
	require.ErrorIs(t, err, store.ErrNotFound)
	require.NoError(t, ls.InsertTabReplacement(ctx, other, "previous", "other-current", otherWorker.ID))
	require.Error(t, ls.InsertTabReplacement(ctx, owner, "previous", "ignored", worker.ID))

	got, err := ls.GetTabReplacement(ctx, owner, "previous")
	require.NoError(t, err)
	assert.Equal(t, store.TabReplacement{NewTabID: "current", WorkerID: worker.ID}, got)
	got, err = ls.GetTabReplacement(ctx, other, "previous")
	require.NoError(t, err)
	assert.Equal(t, store.TabReplacement{NewTabID: "other-current", WorkerID: otherWorker.ID}, got)

	require.NoError(t, ls.InsertTabReplacement(ctx, owner, "second-old", "second-new", worker.ID))
	batch, err := ls.ListTabReplacementsByOldIDs(ctx, owner, []string{"previous", "second-old", "missing"})
	require.NoError(t, err)
	assert.Equal(t, map[string]store.TabReplacement{
		"previous":   {NewTabID: "current", WorkerID: worker.ID},
		"second-old": {NewTabID: "second-new", WorkerID: worker.ID},
	}, batch)

	now := time.Now().UTC()
	deleted, err := ls.DeleteExpiredTabReplacements(ctx, now.Add(-30*24*time.Hour), 256)
	require.NoError(t, err)
	assert.Zero(t, deleted)
	deleted, err = ls.DeleteExpiredTabReplacements(ctx, now.Add(time.Hour), 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	deleted, err = ls.DeleteExpiredTabReplacements(ctx, now.Add(time.Hour), 256)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)
	_, err = ls.GetTabReplacement(ctx, owner, "previous")
	require.ErrorIs(t, err, store.ErrNotFound)
}
