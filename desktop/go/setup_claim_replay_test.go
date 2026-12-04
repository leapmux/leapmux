package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupInvitationReplayWaitsForTheFirstClaim(t *testing.T) {
	var replay setupClaimReplay
	var calls atomic.Int32
	key := setupClaimKey{binding: "fixture-binding", requestID: "fixture-request"}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	execute := func(context.Context) (bool, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return true, nil
	}
	finished := make(chan setupClaimOutcome, 1)
	go func() {
		claimed, err := replay.claim(t.Context(), key, execute)
		finished <- setupClaimOutcome{claimed: claimed, err: err}
	}()
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal("the first claim did not enter")
	}
	waiter, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := replay.claim(waiter, key, execute)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, calls.Load())
	unblock()
	first := <-finished
	require.NoError(t, first.err)
	require.True(t, first.claimed)
	claimed, err := replay.claim(t.Context(), key, execute)
	require.NoError(t, err)
	assert.Equal(t, first.claimed, claimed)
	assert.EqualValues(t, 1, calls.Load())
}
