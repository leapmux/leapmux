//go:build windows

package servicelaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/leapmux/leapmux/lifecycle"
)

type windowsPreparation struct {
	logon         func(LaunchSpec, []byte, uint32) error
	taskAccess    func(context.Context, LaunchSpec) bool
	serviceAccess func(LaunchSpec) error
	prepare       func(context.Context, string, nativeOperationRequest) (*preparedNativeOperation, error)
}

func taskWriteAccess(ctx context.Context, spec LaunchSpec) bool {
	return withTaskFolder(ctx, func(folder *ole.IDispatch) error {
		return withRegisteredTask(folder, spec, func(task *ole.IDispatch) error {
			snapshot, err := readTaskSnapshot(task)
			if err != nil {
				return err
			}
			if snapshot.Identity.PrincipalSID != spec.AccountID || !snapshot.Access.matches(spec.AccountID) {
				return errUnprepared
			}
			return nil
		})
	}) == nil
}

func serviceStartAccess(spec LaunchSpec) error {
	return withWindowsService(spec, windows.SERVICE_START|windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS, func(s *mgr.Service) error { return verifyServiceOwner(s, spec) })
}

type preparedWindowsStart struct {
	*windowsAdapter
	checkLogon      func() error
	password        []byte
	install, remove *preparedNativeOperation
}

func (p *preparedWindowsStart) Close() error {
	defer clear(p.password)
	var result error
	for _, op := range []*preparedNativeOperation{p.install, p.remove} {
		if op != nil {
			result = errors.Join(result, op.Close())
		}
	}
	return result
}

func (p *preparedWindowsStart) Recheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.checkLogon != nil {
		if err := p.checkLogon(); err != nil {
			return err
		}
	}
	for _, op := range []*preparedNativeOperation{p.install, p.remove} {
		if op != nil {
			if err := op.check(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *preparedWindowsStart) Install(ctx context.Context, spec LaunchSpec) error {
	if p.install == nil {
		return p.windowsAdapter.Install(ctx, spec)
	}
	defer clear(p.password)
	return p.install.Commit(ctx)
}

func (p *preparedWindowsStart) Remove(ctx context.Context, spec LaunchSpec) error {
	if p.remove == nil {
		return p.windowsAdapter.Remove(ctx, spec)
	}
	return p.remove.Commit(ctx)
}

func (p *preparedWindowsStart) Start(ctx context.Context, spec LaunchSpec) error {
	err := p.windowsAdapter.Start(ctx, spec)
	if err != nil && (credentialErrorCode(err) == 1069 || credentialErrorCode(err) == 1326) {
		return fmt.Errorf("the stored account credential failed the Windows logon. Run enable to update the password: %w", err)
	}
	return err
}

func (m *windowsAdapter) prepareWindowsStart(ctx context.Context, plan StartPreparation, deps windowsPreparation) (prepared PreparedStart, result error) {
	spec := plan.Desired
	if err := validateWindowsLaunch(ctx, spec, spec.Startup); err != nil {
		return nil, err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return nil, err
	}
	if plan.Previous != nil {
		if err := validateWindowsLaunch(ctx, *plan.Previous, plan.Previous.Startup); err != nil {
			return nil, err
		}
	}
	p := &preparedWindowsStart{windowsAdapter: m}
	if !plan.Configure {
		status, err := m.Inspect(ctx, spec)
		if err != nil {
			return nil, err
		}
		if !status.Installed || !status.DefinitionMatches {
			return nil, errors.New("the native definition changed before start")
		}
		// Task inspection already verifies the principal and its complete ACL.
		if spec.Startup == lifecycle.StartupBoot {
			if err := deps.serviceAccess(spec); err != nil {
				return nil, err
			}
		}
		return p, nil
	}
	if !plan.Running {
		return p, nil
	}
	helper, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if !sameWindowsExecutable(spec.Executable) {
		return nil, errors.New("run the selected LeapMux executable to change its native definition")
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, p.Close())
		}
	}()
	credential := m.task.credential
	kind := uint32(4)
	grant, install := nativeGrantBatchRight, nativePreparedInstallTask
	if spec.Startup == lifecycle.StartupBoot {
		credential = m.service.credential
		kind, grant, install = 5, nativeGrantServiceRight, nativePreparedInstallService
	}
	err = withAccountPassword(ctx, spec.AccountName, credential, func(password []byte) error {
		p.password = slices.Clone(password)
		p.checkLogon = func() error { return deps.logon(spec, p.password, kind) }
		if err := p.checkLogon(); err != nil {
			if credentialErrorCode(err) != 1385 {
				return fmt.Errorf("%s: %w", credentialErrorClass(err), err)
			}
			// The configuration preview requests consent for this specific right.
			if err := runGrant(ctx, m, grant, spec); err != nil {
				return err
			}
			return p.checkLogon()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if old := plan.Previous; old != nil && old.Startup != spec.Startup {
		switch {
		case old.Startup == lifecycle.StartupBoot:
			p.remove, err = deps.prepare(ctx, helper, nativeOperationRequest{Operation: nativeRemoveService, Spec: *old})
		case deps.taskAccess(ctx, *old):
			p.remove = &preparedNativeOperation{local: func(ctx context.Context) error { return m.task.removeTask(ctx, *old) }}
		default:
			p.remove, err = deps.prepare(ctx, helper, nativeOperationRequest{Operation: nativeRemoveTask, Spec: *old})
		}
		if err != nil {
			return nil, err
		}
	}
	if spec.Startup == lifecycle.StartupLogin && deps.taskAccess(ctx, spec) {
		p.install = &preparedNativeOperation{local: func(ctx context.Context) error { return m.task.upsertTask(ctx, spec, p.password) }}
	} else {
		p.install, err = deps.prepare(ctx, helper, nativeOperationRequest{Operation: install, Spec: spec, Password: p.password})
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func runGrant(ctx context.Context, m *windowsAdapter, op nativeOperation, spec LaunchSpec) error {
	elevate := m.task.elevate
	if op == nativeGrantServiceRight {
		elevate = m.service.elevate
	}
	return elevate(ctx, nativeOperationRequest{Operation: op, Spec: spec})
}
