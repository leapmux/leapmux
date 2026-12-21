package servicelaunch

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/leapmux/leapmux/lifecycle"
)

// StartPreparation describes exactly one authorized launch under the operation lock.
type StartPreparation struct {
	Previous  *LaunchSpec
	Desired   LaunchSpec
	Configure bool
	Running   bool
	Timeout   time.Duration
}

type StartPreparer interface {
	PrepareStart(context.Context, StartPreparation) (PreparedStart, error)
}

type PreparedStart interface {
	Manager
	Close() error
}

// Keep the approved values independent of the caller's mutable launch inputs.
func snapshotLaunch(spec LaunchSpec) LaunchSpec {
	spec.RuntimeArguments = slices.Clone(spec.RuntimeArguments)
	spec.RuntimeEnvironment = maps.Clone(spec.RuntimeEnvironment)
	if spec.EnvironmentFile != nil {
		spec.EnvironmentFile = new(*spec.EnvironmentFile)
	}
	return spec
}

// PrepareStart keeps credentials and native helpers private to one invocation.
// The caller must close the prepared manager on every return path.
func (c *Controller) PrepareStart(ctx context.Context, p StartPreparation) (*Controller, func() error, error) {
	p.Desired = snapshotLaunch(p.Desired)
	if err := ValidateLaunchSpec(p.Desired); err != nil {
		return nil, nil, err
	}
	previous, err := c.previousLaunch(p.Desired)
	if err != nil {
		return nil, nil, err
	}
	p.Previous = nil
	if previous != nil {
		p.Previous = new(snapshotLaunch(*previous))
	}
	if _, err := p.Desired.LoadEnvironment(); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	manager := c.Manager
	closePrepared := func() error { return nil }
	if adapter, ok := manager.(StartPreparer); ok {
		prepared, err := adapter.PrepareStart(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		manager = prepared
		closePrepared = prepared.Close
	} else if authorizer, ok := manager.(StartAuthorizer); ok {
		if err := authorizer.AuthorizeStart(ctx, p.Desired); err != nil {
			return nil, nil, err
		}
	}
	result := *c
	scoped := &preparedManager{Manager: manager, plan: p, next: p.firstStep()}
	result.Manager = scoped
	return &result, func() error {
		scoped.next = preparationEnded
		return closePrepared()
	}, nil
}

type preparedStep uint8

const (
	preparationEnded preparedStep = iota
	removePrevious
	installDesired
	startDesired
)

func (p StartPreparation) firstStep() preparedStep {
	if !p.Configure {
		return startDesired
	}
	if p.Previous != nil && p.Previous.Startup != p.Desired.Startup {
		return removePrevious
	}
	return installDesired
}

type preparedManager struct {
	Manager
	plan StartPreparation
	next preparedStep
}

var errUnprepared = errors.New("the requested native operation differs from the prepared start")

func (m *preparedManager) permitsChange(previous *LaunchSpec, desired LaunchSpec) bool {
	p := m.plan
	if !p.Configure || m.next != p.firstStep() || !lifecycle.ServiceSpec(p.Desired).Equal(lifecycle.ServiceSpec(desired)) {
		return false
	}
	if previous == nil || p.Previous == nil {
		return previous == p.Previous
	}
	return lifecycle.ServiceSpec(*p.Previous).Equal(lifecycle.ServiceSpec(*previous))
}

// Consume permission before the native call. Only success permits the next step.
func (m *preparedManager) Remove(ctx context.Context, s LaunchSpec) error {
	if m.next != removePrevious || !lifecycle.ServiceSpec(*m.plan.Previous).Equal(lifecycle.ServiceSpec(s)) {
		return errUnprepared
	}
	m.next = preparationEnded
	if err := m.Manager.Remove(ctx, s); err != nil {
		return err
	}
	m.next = installDesired
	return nil
}

func (m *preparedManager) Install(ctx context.Context, s LaunchSpec) error {
	if m.next != installDesired || !lifecycle.ServiceSpec(m.plan.Desired).Equal(lifecycle.ServiceSpec(s)) {
		return errUnprepared
	}
	m.next = preparationEnded
	if err := m.Manager.Install(ctx, s); err != nil {
		return err
	}
	m.next = startDesired
	return nil
}

func (m *preparedManager) Start(ctx context.Context, s LaunchSpec) error {
	if m.next != startDesired || !lifecycle.ServiceSpec(m.plan.Desired).Equal(lifecycle.ServiceSpec(s)) {
		return errUnprepared
	}
	m.next = preparationEnded
	return m.Manager.Start(ctx, s)
}

func (*preparedManager) Stop(context.Context, LaunchSpec) error { return errUnprepared }

// RecheckStart checks grants after the caller revalidates the instance.
func (c *Controller) RecheckStart(ctx context.Context) error {
	m, ok := c.Manager.(*preparedManager)
	if !ok || m.next != m.plan.firstStep() {
		return errUnprepared
	}
	if checker, ok := m.Manager.(interface{ Recheck(context.Context) error }); ok {
		if err := checker.Recheck(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
