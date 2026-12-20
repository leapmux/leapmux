package hermes

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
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

func TestGatewayViewerBindingWaitsForHandshake(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"complete", "cancelled", "missing instance", "missing profile"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			g := newFakeGateway(t)
			c := newTestClient(t, g, gatewayHooks{}, time.Second)
			const profile = "/fixture/profile"
			c.dial = func(ctx context.Context) (*websocket.Conn, attachment, error) {
				conn, result, err := g.dial(ctx)
				result.Endpoint.InstanceID = testInstance
				result.Endpoint.ProfileID = profile
				switch mode {
				case "missing instance":
					result.Endpoint.InstanceID = ""
				case "missing profile":
					result.Endpoint.ProfileID = ""
				}
				return conn, result, err
			}
			entered, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			g.handle(methodCapabilities, func(map[string]any) any {
				close(entered)
				<-release
				return object{}
			})
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- c.start(parent, parent) }()
			testutil.Receive(t, entered, "adopted connection waiting for capabilities")
			c.mu.Lock()
			assert.NotNil(t, c.conn)
			assert.False(t, isClosed(c.ready))
			c.mu.Unlock()
			binding, ok := c.binding()
			assert.False(t, ok)
			assert.Empty(t, binding)
			if mode == "cancelled" {
				cancel()
			}
			finish()
			err := testutil.Receive(t, done, "handshake resolution")
			if mode != "cancelled" {
				require.NoError(t, err)
			}
			binding, ok = c.binding()
			if mode == "complete" {
				require.True(t, ok)
				assert.Equal(t, agent.GatewayBinding{InstanceID: testInstance, ProfileID: profile}, binding)
				cancel()
				binding, ok = c.binding()
			}
			assert.False(t, ok)
			assert.Empty(t, binding)
		})
	}
}

func TestGatewayViewerBindingKeepsReconnectedPairTogether(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	before, ok := r.agent.GatewayBinding()
	require.True(t, ok)
	after := agent.GatewayBinding{InstanceID: "abcdef1234567890abcdef1234567890", ProfileID: "/fixture/different"}
	c := r.agent.gateway
	var selected atomic.Pointer[agent.GatewayBinding]
	selected.Store(&before)
	c.dial = func(ctx context.Context) (*websocket.Conn, attachment, error) {
		conn, result, err := r.gateway.dial(ctx)
		pair := selected.Load()
		result.Endpoint.InstanceID, result.Endpoint.ProfileID = pair.InstanceID, pair.ProfileID
		return conn, result, err
	}
	r.reconnect()
	same, ok := c.binding()
	require.True(t, ok)
	assert.Equal(t, before, same)
	started, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(stop) })
	defer finish()
	go func() {
		defer close(done)
		close(started)
		for {
			select {
			case <-stop:
				return
			default:
			}
			pair, ok := c.binding()
			if ok && pair != before && pair != after {
				t.Errorf("gateway binding spliced two connections: %+v", pair)
				return
			}
		}
	}()
	testutil.Receive(t, started, "concurrent binding reader")
	selected.Store(&after)
	r.reconnect()
	changed, ok := c.binding()
	require.True(t, ok)
	assert.Equal(t, after, changed)
	finish()
	testutil.Receive(t, done, "concurrent binding reader exit")
}
