package hermes

import (
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayViewerBinding(t *testing.T) {
	t.Parallel()
	g := newFakeGateway(t)
	c := newTestClient(t, g, gatewayHooks{}, time.Second)
	a := &Agent{gateway: c}
	_, ok := a.GatewayBinding()
	assert.False(t, ok)
	require.NoError(t, c.start(t.Context(), t.Context()))
	binding, ok := a.GatewayBinding()
	require.True(t, ok)
	assert.Equal(t, testInstance, binding.InstanceID)
	assert.NotEmpty(t, binding.ProfileID)
	c.giveUp(assert.AnError)
	_, ok = a.GatewayBinding()
	assert.False(t, ok)
	c.close()
	_, ok = a.GatewayBinding()
	assert.False(t, ok)
}

func TestGatewayViewerBindingDuringReconnect(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	initial, ok := r.agent.GatewayBinding()
	require.True(t, ok)
	r.reconnect()
	current, ok := r.agent.GatewayBinding()
	require.True(t, ok)
	assert.Equal(t, initial.InstanceID, current.InstanceID)
	assert.NotEqual(t, initial.ProfileID, current.ProfileID, "the fake allocates a fresh profile on each dial")

	// Hold the failed hook after giveUp wakes the callers and before resume
	// closes the socket. Both identifiers and the connection are still present.
	c := r.agent.gateway
	failed, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	trap := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer trap.Close()
	r.gateway.drop()
	timer := trap.MustWait(t.Context())
	_, ok = r.agent.GatewayBinding()
	assert.False(t, ok)
	c.hooks.failed = func(error) {
		close(failed)
		<-release
	}
	r.gateway.refuse(methodSessionResume, "session no longer exists")
	timer.MustRelease(t.Context())
	r.advance(gatewayFirstBackoff)
	testutil.Receive(t, failed, "the refused resume")
	c.mu.Lock()
	assert.NotNil(t, c.conn)
	assert.True(t, isClosed(c.ready))
	assert.NotEmpty(t, c.instance)
	assert.NotEmpty(t, c.profileID)
	c.mu.Unlock()
	_, ok = r.agent.GatewayBinding()
	assert.False(t, ok)
}
