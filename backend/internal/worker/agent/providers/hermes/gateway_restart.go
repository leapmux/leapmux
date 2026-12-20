package hermes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	systemdUser = leapmuxv1.GatewayRestartService_GATEWAY_RESTART_SERVICE_SYSTEMD_USER
	launchAgent = leapmuxv1.GatewayRestartService_GATEWAY_RESTART_SERVICE_LAUNCH_AGENT
)

type serviceBinding struct {
	service                       leapmuxv1.GatewayRestartService
	uid                           uint32
	domain, key, home, definition string
	sharedCleanup                 bool
	cleanupTool                   string
	manager                       string
	configuration                 [32]byte
}

func (observed serviceBinding) provesChange(reviewed serviceBinding) bool {
	return observed.cleanupTool != "" && observed.cleanupTool != reviewed.cleanupTool ||
		observed.manager != "" && observed.manager != reviewed.manager ||
		observed.definition != "" && observed.definition != reviewed.definition ||
		observed.configuration != [32]byte{} && observed.configuration != reviewed.configuration
}

func gatewayConfigurationDigest(configuration any) ([32]byte, error) {
	raw, err := json.Marshal(configuration)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func sortedCopy[T ~string | ~int32](values []T) []T {
	result := slices.Clone(values)
	slices.Sort(result)
	return result
}

type gatewayInstance struct {
	peer                   controlPeer
	id, supervisor, origin string
	epoch                  int64
	profiles               []agent.GatewayProfile
}
type gatewayTarget struct {
	binding  serviceBinding
	instance gatewayInstance
}

// New profiles can arrive after the signal. The replacement must still
// serve every profile that the owner reviewed.
func (t gatewayTarget) retainsService(previous gatewayTarget) bool {
	if t.binding != previous.binding {
		return false
	}
	current := make(map[agent.GatewayProfile]struct{}, len(t.instance.profiles))
	for _, p := range t.instance.profiles {
		current[p] = struct{}{}
	}
	for _, p := range previous.instance.profiles {
		if _, ok := current[p]; !ok {
			return false
		}
	}
	return true
}

func (t gatewayTarget) SameTarget(target agent.GatewayTarget) bool {
	other, ok := target.(gatewayTarget)
	return ok && t.binding == other.binding && slices.Equal(t.instance.profiles, other.instance.profiles) &&
		t.instance.id == other.instance.id && t.instance.epoch == other.instance.epoch &&
		t.instance.peer == other.instance.peer && t.instance.origin == other.instance.origin &&
		t.instance.supervisor == other.instance.supervisor
}

type signalTarget interface {
	signalRestart() error
	exited() (bool, error)
	close()
}

type gatewayOperator struct {
	clock   quartz.Clock
	dial    gatewayControl
	service func(context.Context, string, controlPeer) (serviceBinding, error)
	open    func(controlPeer) (signalTarget, error)
}

func (o gatewayOperator) inspectGateway(ctx context.Context, opts agent.Options, previous agent.GatewayTarget, requireIdle bool) (gatewayTarget, signalTarget, error) {
	var empty gatewayTarget
	// Both supported supervisors use Unix paths, regardless of the OS
	// that runs the gateway protocol tests.
	if !path.IsAbs(opts.HomeDir) {
		return empty, nil, agent.ErrGatewayUnsupported
	}
	home := path.Join(opts.HomeDir, ".hermes")
	query := func(verb string) ([]byte, controlPeer, error) {
		return o.dial.query(ctx, home, verb, opts.EffectiveAPITimeout())
	}
	raw, peer, err := query("identify")
	if err != nil {
		return empty, nil, err
	}
	if reviewed, ok := previous.(gatewayTarget); ok && peer != reviewed.instance.peer {
		return empty, nil, agent.ErrGatewayStale
	}
	instance, err := readGatewayIdentity(raw, peer, home)
	if err != nil {
		return empty, nil, err
	}
	binding, err := o.service(ctx, home, peer)
	target := gatewayTarget{binding, instance}
	if old, ok := previous.(gatewayTarget); ok {
		// An incomplete observation can still prove that the loaded unit
		// changed. A failed read alone cannot invalidate the reviewed binding.
		if !old.SameTarget(gatewayTarget{old.binding, instance}) ||
			err == nil && !old.SameTarget(target) ||
			err != nil && binding.provesChange(old.binding) {
			return empty, nil, agent.ErrGatewayStale
		}
	}
	if err != nil {
		return empty, nil, err
	}
	supervised := binding.service == systemdUser && instance.supervisor == "systemd" ||
		binding.service == launchAgent && instance.supervisor == "launchd" && !binding.sharedCleanup
	if binding.home != home || binding.uid != peer.uid || !supervised {
		return empty, nil, agent.ErrGatewayUnsupported
	}
	handle, err := o.open(peer)
	if err != nil {
		return empty, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			handle.close()
		}
	}()
	raw, next, err := query("active-work")
	if err != nil || next != peer {
		return empty, nil, agent.ErrGatewayUnverified
	}
	busy, err := readGatewayActivity(raw, peer)
	if err != nil {
		return empty, nil, err
	}
	raw, next, err = query("identify")
	if err != nil || next != peer {
		return empty, nil, agent.ErrGatewayUnverified
	}
	final, err := readGatewayIdentity(raw, next, home)
	if err != nil {
		return empty, nil, err
	}
	if !target.SameTarget(gatewayTarget{binding, final}) {
		return empty, nil, agent.ErrGatewayStale
	}
	if previous != nil {
		// A reload can change the job at the same PID during the socket checks.
		loaded, err := o.service(ctx, home, next)
		if err != nil {
			if loaded.provesChange(binding) {
				return empty, nil, agent.ErrGatewayStale
			}
			return empty, nil, err
		}
		if loaded != binding {
			return empty, nil, agent.ErrGatewayStale
		}
	}
	if requireIdle && busy {
		return empty, nil, agent.ErrGatewayBusy
	}
	ok = true
	return target, handle, nil
}

func (o gatewayOperator) Review(ctx context.Context, opts agent.Options) (agent.GatewayReview, error) {
	target, handle, err := o.inspectGateway(ctx, opts, nil, true)
	if err != nil {
		return agent.GatewayReview{}, err
	}
	defer handle.close()
	return agent.GatewayReview{Service: target.binding.service, SharedCleanup: target.binding.sharedCleanup, InstanceKey: target.instance.id, Profiles: slices.Clone(target.instance.profiles), Target: target}, nil
}

func (o gatewayOperator) Restart(ctx context.Context, opts agent.Options, review agent.GatewayReview, admit func() error) error {
	current, handle, err := o.inspectGateway(ctx, opts, review.Target, true)
	if err != nil {
		return err
	}
	defer handle.close()
	if !current.SameTarget(review.Target) || ctx.Err() != nil {
		return agent.ErrGatewayStale
	}
	if err := admit(); err != nil {
		return err
	}
	if err := handle.signalRestart(); err != nil {
		return agent.ErrGatewayUnconfirmed
	}
	return o.waitForGatewayReplacement(ctx, opts, current, handle)
}

func (o gatewayOperator) waitForGatewayReplacement(ctx context.Context, opts agent.Options, old gatewayTarget, handle signalTarget) error {
	exited := false
	for ctx.Err() == nil {
		if !exited {
			var err error
			exited, err = handle.exited()
			if err != nil {
				return agent.ErrGatewayUnconfirmed
			}
		}
		if exited {
			current, successor, err := o.inspectGateway(ctx, opts, nil, false)
			if err == nil {
				successor.close()
				if !current.retainsService(old) {
					return agent.ErrGatewayUnconfirmed
				}
				if current.instance.id != old.instance.id {
					return nil
				}
			} else if errors.Is(err, agent.ErrGatewayStale) {
				return agent.ErrGatewayUnconfirmed
			}
		}
		timer := o.clock.NewTimer(250*time.Millisecond, "Hermes gateway replacement")
		select {
		case <-ctx.Done():
			timer.Stop()
			return agent.ErrGatewayUnconfirmed
		case <-timer.C:
		}
	}
	return agent.ErrGatewayUnconfirmed
}
