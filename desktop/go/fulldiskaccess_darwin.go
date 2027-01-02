package main

import (
	"context"
	"errors"
	"log/slog"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/permissions"
	"github.com/leapmux/leapmux/solo"
)

const permissionCheckProblem = "Could not check Computer Use permissions right now. LeapMux will try again."

func checkFullDiskAccess() bool { return permissions.FullDiskAccess() }
func openFullDiskAccessSettings() error {
	return permissions.Open(context.Background(), permissions.Files)
}

func (a *App) launcherPermissions(ctx context.Context, req *pb.LauncherPermissionsRequest) (*pb.LauncherPermissions, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	a.beginTransition()
	defer a.endTransition()
	a.lifecycleMu.RLock()
	err = a.rejectIfCannotConnect()
	a.lifecycleMu.RUnlock()
	if err != nil {
		return nil, err
	}
	if req.OpenPane != "" {
		return &pb.LauncherPermissions{}, permissions.Open(ctx, permissions.Pane(req.OpenPane))
	}
	if req.ConnectAfterRestart {
		if !checkFullDiskAccess() {
			return nil, errors.New("grant Full Disk Access before launching")
		}
		return &pb.LauncherPermissions{}, a.updateConfig(func(cfg *DesktopConfig) { cfg.Mode = "solo"; cfg.HubURL = "" })
	}
	result := &pb.LauncherPermissions{
		FileSteps: permissions.Files.Steps(false), RecordingSteps: permissions.Recording.Steps(false),
		ControlSteps: permissions.Control.Steps(false), Password: permissions.Password, FilePassword: permissions.FilePassword, DirectAccess: permissions.DirectAccess,
	}
	cfg, err := solo.Prepare(desktopSoloConfigFromEnv())
	if err != nil {
		result.Problem = err.Error()
		return result, nil
	}
	root := cfg.DataDirectory()
	dir := permissions.WorkerDir(cfg.Role(), root)
	if req.VerifyScreen && req.Enabled != nil {
		return nil, errors.New("enable Computer Use before checking the screen")
	}
	if req.Enabled == nil {
		policy, err := permissions.PolicyAt(ctx, dir)
		if err != nil {
			result.Problem = err.Error()
			return result, nil
		}
		result.Enabled = policy.Enabled
		if !result.Enabled {
			return result, nil
		}
	}
	// The start screen cannot change the policy of a running service.
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(cfg.Role(), root), lifecycle.RoleWorker, dir)
	if err != nil {
		if req.Enabled != nil || req.VerifyScreen {
			return nil, err
		}
		result.Problem = err.Error()
		return result, nil
	}
	defer func() { _ = lease.Close() }()
	if req.Enabled != nil {
		if err := permissions.SetLocal(ctx, dir, req.GetEnabled()); err != nil {
			return nil, err
		}
		result.Enabled = req.GetEnabled()
		if !result.Enabled {
			return result, nil
		}
	}
	if req.VerifyScreen {
		// A verification is never a way to turn on Computer Use.
		if err := permissions.VerifyDesktop(ctx, dir); err != nil {
			slog.Warn("macOS direct screen access check failed", "error", err)
			return result, err
		}
		return result, nil
	}
	grants, err := permissions.DesktopHelper(ctx, dir, req.GetEnabled())
	if err != nil {
		slog.Warn("macOS Computer Use permission check failed", "error", err)
		result.Problem = permissionCheckProblem
		return result, nil
	}
	result.Recording = grants.Screen
	result.Control = grants.Control
	return result, nil
}
