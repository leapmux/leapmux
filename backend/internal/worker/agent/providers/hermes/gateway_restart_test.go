package hermes

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestGatewayReviewRequiresUnixHome(t *testing.T) {
	t.Parallel()
	for _, home := range []string{"", "account", `C:\Users\account`} {
		op, fixture := newOperatorFixture(t)
		_, err := op.Review(t.Context(), agent.Options{HomeDir: home})
		require.ErrorIs(t, err, agent.ErrGatewayUnsupported, home)
		assert.Zero(t, fixture.dials, home)
	}
}

func TestGatewayRestart(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"busy", "stale", "stale and busy", "cancel", "success", "unknown", "added", "lost", "new work", "changed service", "changed profile", "swapped peer", "unsupported reload"} {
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
			case "stale and busy", "unsupported reload":
				require.ErrorIs(t, err, agent.ErrGatewayStale)
				assert.Zero(t, fixture.signals)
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
	signals          int
	mode             string
	home, supervisor string
	uid              uint32
	dials            int
	ready            atomic.Bool
	beforeActivity   func()
	callsMu          sync.Mutex
	calls            []string
}

func (f *operatorFixture) observedCalls() []string {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	return append([]string(nil), f.calls...)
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
	f := &operatorFixture{home: "/account/.hermes", supervisor: "systemd"}
	return gatewayOperator{
		clock: testutil.NewQuartzMock(t),
		open:  func(controlPeer) (signalTarget, error) { return f, nil },
		service: func(_ context.Context, home string, _ controlPeer) (serviceBinding, error) {
			changed := f.mode == "stale" || f.mode == "stale and busy" || f.mode == "changed service" && f.signals > 0
			binding := serviceBinding{service: systemdUser, home: home, sharedCleanup: !changed, definition: "/fixture"}
			if f.mode == "unsupported reload" {
				binding.definition = "/replacement"
				return binding, agent.ErrGatewayUnsupported
			}
			return binding, nil
		},
		dial: func(context.Context, string) (net.Conn, controlPeer, error) {
			client, server := net.Pipe()
			f.dials++
			pid := 123
			if f.signals > 0 {
				pid = 124
			}
			if f.mode == "swapped peer" && f.dials == 5 {
				pid = 125
			}
			identity := strings.ReplaceAll(gatewayIdentityFixture, "systemd", f.supervisor)
			identity = strings.ReplaceAll(identity, "/account/.hermes", f.home)
			identity = strings.Replace(identity, `"pid":123`, fmt.Sprintf(`"pid":%d`, pid), 1)
			if f.signals > 0 && f.mode == "late ready" && !f.ready.Load() {
				identity = strings.Replace(identity, "ready", "starting", 1)
			}
			if f.signals > 0 && f.mode != "recycle" {
				identity = strings.Replace(identity, "1234567890abcdef", "abcdef1234567890", 1)
			}
			if f.mode == "lost" && f.signals == 0 || f.mode == "added" && f.signals > 0 || f.mode == "changed profile" {
				identity = strings.Replace(identity, "]}", `,{"profile_id":"/account/.hermes/profiles/work","home":"/account/.hermes/profiles/work"}]}`, 1)
			}
			beforeActivity := f.beforeActivity
			busy := f.mode == "busy" || f.mode == "stale and busy" || f.mode == "new work" && f.signals > 0
			go func() {
				defer func() { _ = server.Close() }()
				var request struct {
					Verb string `json:"verb"`
				}
				if json.NewDecoder(server).Decode(&request) != nil {
					return
				}
				f.callsMu.Lock()
				f.calls = append(f.calls, fmt.Sprintf("%s/%d", request.Verb, pid))
				f.callsMu.Unlock()
				response := identity
				if request.Verb == "active-work" {
					if beforeActivity != nil {
						beforeActivity()
					}
					count := 0
					if busy {
						count++
					}
					response = fmt.Sprintf(`{"pid":%d,"active_agents":%d,"active_work":[]}`, pid, count)
				}
				_, _ = fmt.Fprintf(server, "{\"id\":1,\"protocol\":1,\"ok\":true,\"result\":%s}\n", response)
			}()
			return client, controlPeer{pid: pid, uid: f.uid}, nil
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

func TestGatewayRestartWaitsForSuccessor(t *testing.T) {
	t.Parallel()
	op, fixture := newOperatorFixture(t)
	opts := agent.Options{HomeDir: "/account"}
	review, err := op.Review(t.Context(), opts)
	require.NoError(t, err)
	fixture.mode = "late ready"
	clock := op.clock.(*quartz.Mock)
	trap := clock.Trap().NewTimer("Hermes gateway replacement")
	defer trap.Close()
	done := make(chan error, 1)
	go func() { done <- op.Restart(t.Context(), opts, review, func() error { return nil }) }()
	delay := trap.MustWait(t.Context())
	assert.Equal(t, 1, fixture.signals)
	assert.Equal(t, []string{"identify/123", "active-work/123", "identify/123", "identify/123", "active-work/123", "identify/123", "identify/124"}, fixture.observedCalls())
	fixture.ready.Store(true)
	delay.MustRelease(t.Context())
	clock.Advance(250 * time.Millisecond).MustWait(t.Context())
	require.NoError(t, testutil.Receive(t, done, "verified successor"))
	assert.Equal(t, 1, fixture.signals)
	assert.Equal(t, []string{"identify/123", "active-work/123", "identify/123", "identify/123", "active-work/123", "identify/123", "identify/124", "identify/124", "active-work/124", "identify/124"}, fixture.observedCalls())
}

type updatingGatewayFixture struct {
	*operatorFixture
	pendingPlan  string
	planOnSignal string
}

func (f *updatingGatewayFixture) signalRestart() error {
	f.planOnSignal = f.pendingPlan
	return f.operatorFixture.signalRestart()
}

func TestGatewayRestartCompetingUpdaterCancels(t *testing.T) {
	t.Parallel()
	op, fixture := newOperatorFixture(t)
	fixture.mode = "draining"
	peer := &updatingGatewayFixture{operatorFixture: fixture}
	op.open = func(controlPeer) (signalTarget, error) { return peer, nil }
	opts := agent.Options{HomeDir: "/account"}
	review, err := op.Review(t.Context(), opts)
	require.NoError(t, err)

	clock := op.clock.(*quartz.Mock)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const budget = 625 * time.Millisecond
	deadline := clock.AfterFunc(budget, cancel)
	defer deadline.Stop()
	trap := clock.Trap().NewTimer("Hermes gateway replacement")
	defer trap.Close()
	done := make(chan error, 1)
	admission, release := make(chan struct{}), make(chan struct{})
	releaseAdmission := sync.OnceFunc(func() { close(release) })
	defer releaseAdmission()
	go func() {
		done <- op.Restart(ctx, opts, review, func() error {
			close(admission)
			<-release
			return nil
		})
	}()
	testutil.Receive(t, admission, "restart admission")
	const plan = "fixture-updater: preparing"
	peer.pendingPlan = plan
	releaseAdmission()

	wait := trap.MustWait(t.Context())
	assert.Equal(t, 1, fixture.signals)
	assert.Equal(t, plan, peer.planOnSignal)
	assert.Equal(t, plan, peer.pendingPlan)

	// The updater cancels its own plan and the original gateway keeps running.
	peer.pendingPlan = ""
	wait.MustRelease(t.Context())
	for range 2 {
		clock.Advance(250 * time.Millisecond).MustWait(t.Context())
		trap.MustWait(t.Context()).MustRelease(t.Context())
	}
	clock.Advance(125 * time.Millisecond).MustWait(t.Context())

	require.ErrorIs(t, testutil.Receive(t, done, "verification deadline"), agent.ErrGatewayUnconfirmed)
	assert.Equal(t, 1, fixture.signals)
	assert.Empty(t, peer.pendingPlan)
	assert.Equal(t, []string{"identify/123", "active-work/123", "identify/123", "identify/123", "active-work/123", "identify/123"}, fixture.observedCalls())
}

func TestGatewayRestartServiceReloadDuringActivity(t *testing.T) {
	t.Parallel()
	op, fixture := newOperatorFixture(t)
	opts := agent.Options{HomeDir: "/account"}
	review, err := op.Review(t.Context(), opts)
	require.NoError(t, err)

	var changed atomic.Bool
	service := op.service
	op.service = func(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
		binding, err := service(ctx, home, peer)
		if changed.Load() {
			binding.sharedCleanup = false
		}
		return binding, err
	}
	entered, release := make(chan struct{}), make(chan struct{})
	finishActivity := sync.OnceFunc(func() { close(release) })
	defer finishActivity()
	fixture.beforeActivity = sync.OnceFunc(func() {
		close(entered)
		<-release
	})
	done := make(chan error, 1)
	admitted := false
	go func() {
		done <- op.Restart(t.Context(), opts, review, func() error {
			admitted = true
			return nil
		})
	}()
	testutil.Receive(t, entered, "activity inspection")
	changed.Store(true)
	finishActivity()

	require.ErrorIs(t, testutil.Receive(t, done, "restart after the loaded hook changed"), agent.ErrGatewayStale)
	assert.False(t, admitted)
	assert.Zero(t, fixture.signals)
}
