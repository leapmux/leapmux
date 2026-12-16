package storetest

import (
	"context"
	"testing"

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
}
