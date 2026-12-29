package service

import (
	"testing"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/require"
)

func TestLayoutCheckpointLimits(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t)
	cache := layoutCheckpoints{clock: clock}
	scope := layoutScope{user: userid.MustNew(id.Generate())}
	add := func(size int) *layoutBaseline {
		b := &layoutBaseline{id: id.Generate(), snapshot: &leapmuxv1.LayoutStateSnapshot{UserId: scope.user.String(), Rev: 2}, size: size}
		cache.remember(scope, b)
		return b
	}
	original := add(1)
	for range maxLayoutEntries {
		add(1)
	}
	require.Nil(t, cache.lookup(scope, original.id, 2))
	a := add(maxLayoutBytes / 2)
	b := add(maxLayoutBytes / 2)
	require.Nil(t, cache.lookup(scope, a.id, 1))
	require.Same(t, a, cache.lookup(scope, a.id, 2))
	extra := add(1)
	require.Nil(t, cache.lookup(scope, b.id, 2))
	require.Nil(t, cache.lookup(scope, add(maxLayoutBytes+1).id, 2))
	clock.Advance(layoutIdleTime - time.Second).MustWait(t.Context())
	require.Same(t, a, cache.lookup(scope, a.id, 2))
	clock.Advance(time.Second).MustWait(t.Context())
	require.Nil(t, cache.lookup(scope, extra.id, 2))
	require.Same(t, a, cache.lookup(scope, a.id, 2))
	clock.Advance(layoutIdleTime).MustWait(t.Context())
	require.Nil(t, cache.lookup(scope, a.id, 2))
	require.Zero(t, cache.bytes)
}
