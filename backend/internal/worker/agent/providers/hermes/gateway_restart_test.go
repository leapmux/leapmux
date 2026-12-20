package hermes

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayReview(t *testing.T) {
	t.Parallel()
	original, err := readGatewayIdentity([]byte(gatewayIdentityFixture), controlPeer{pid: 123}, "/account/.hermes")
	require.NoError(t, err)
	target := gatewayTarget{instance: original, binding: serviceBinding{sharedCleanup: true}}
	other := target
	assert.True(t, target.SameTarget(other))
	other.binding.sharedCleanup = false
	assert.False(t, target.SameTarget(other))
	other = target
	other.instance.epoch++
	assert.False(t, target.SameTarget(other))
}

func TestGatewayRestart(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"busy", "stale", "cancel", "success", "unknown", "added", "lost", "new work", "changed service", "changed profile"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			o, fixture := newOperatorFixture(t)
			opts := agent.Options{HomeDir: "/account"}
			if mode == "lost" {
				fixture.mode = mode
			}
			review, err := o.Review(t.Context(), opts)
			require.NoError(t, err)
			assert.True(t, review.SharedCleanup)
			assert.Zero(t, fixture.signals)
			fixture.mode = mode
			err = o.Restart(t.Context(), opts, review, func() error {
				if mode == "cancel" {
					return agent.ErrGatewayStale
				}
				return nil
			})
			switch mode {
			case "success", "added", "new work":
				require.NoError(t, err)
				assert.Equal(t, 1, fixture.signals)
			case "unknown", "lost", "changed service":
				require.ErrorIs(t, err, agent.ErrGatewayUnconfirmed)
				assert.Equal(t, 1, fixture.signals)
			default:
				require.Error(t, err)
				assert.Zero(t, fixture.signals)
			}
		})
	}
}

type operatorFixture struct {
	signals int
	mode    string
}

func (f *operatorFixture) signalRestart() error {
	f.signals++
	if f.mode == "unknown" {
		return assert.AnError
	}
	return nil
}
func (f *operatorFixture) exited() (bool, error) { return f.signals > 0 && f.mode != "draining", nil }
func (f *operatorFixture) close()                {}

func newOperatorFixture(t *testing.T) (gatewayOperator, *operatorFixture) {
	t.Helper()
	f := &operatorFixture{}
	return gatewayOperator{
		clock: testutil.NewQuartzMock(t),
		open:  func(controlPeer) (signalTarget, error) { return f, nil },
		service: func(_ context.Context, home string, _ controlPeer) (serviceBinding, error) {
			changed := f.mode == "stale" || f.mode == "changed service" && f.signals > 0
			return serviceBinding{service: systemdUser, home: home, sharedCleanup: !changed}, nil
		},
		dial: func(context.Context, string) (net.Conn, controlPeer, error) {
			client, server := net.Pipe()
			identity := gatewayIdentityFixture
			if f.signals > 0 && f.mode != "recycle" {
				identity = strings.Replace(identity, "1234567890abcdef", "abcdef1234567890", 1)
			}
			if f.mode == "lost" && f.signals == 0 || f.mode == "added" && f.signals > 0 || f.mode == "changed profile" {
				identity = strings.Replace(identity, "]}", `,{"profile_id":"/account/.hermes/profiles/work","home":"/account/.hermes/profiles/work"}]}`, 1)
			}
			busy := f.mode == "busy" || f.mode == "new work" && f.signals > 0
			go func() {
				defer func() { _ = server.Close() }()
				var request struct {
					Verb string `json:"verb"`
				}
				if json.NewDecoder(server).Decode(&request) != nil {
					return
				}
				response := identity
				if request.Verb == "active-work" {
					count := 0
					if busy {
						count++
					}
					response = fmt.Sprintf(`{"pid":123,"active_agents":%d,"active_work":[]}`, count)
				}
				_, _ = fmt.Fprintf(server, "{\"id\":1,\"protocol\":1,\"ok\":true,\"result\":%s}\n", response)
			}()
			return client, controlPeer{pid: 123}, nil
		},
	}, f
}

func TestGatewayRestartUnconfirmed(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"recycle", "draining"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			op, fixture := newOperatorFixture(t)
			fixture.mode = mode
			opts := agent.Options{HomeDir: "/account"}
			review, err := op.Review(t.Context(), opts)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			trap := op.clock.(*quartz.Mock).Trap().NewTimer("Hermes gateway replacement")
			defer trap.Close()
			done := make(chan error, 1)
			go func() { done <- op.Restart(ctx, opts, review, func() error { return nil }) }()
			pause := trap.MustWait(t.Context())
			cancel()
			pause.MustRelease(t.Context())
			require.ErrorIs(t, testutil.Receive(t, done, "verification"), agent.ErrGatewayUnconfirmed)
			assert.Equal(t, 1, fixture.signals)
		})
	}
}
