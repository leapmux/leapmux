package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testPing(t *testing.T) {
	t.Run("healthy store responds to ping", func(t *testing.T) {
		st := s.NewStore(t)
		require.NoError(t, st.Ping(ctx))
	})

	t.Run("canceled context fails ping", func(t *testing.T) {
		st := s.NewStore(t)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		require.Error(t, st.Ping(canceled))
	})

	t.Run("ping inside transaction does not deadlock", func(t *testing.T) {
		st := s.NewStore(t)
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := st.RunInTransaction(pingCtx, func(tx store.Store) error {
			return tx.Ping(pingCtx)
		})
		require.NoError(t, err)
	})
}
