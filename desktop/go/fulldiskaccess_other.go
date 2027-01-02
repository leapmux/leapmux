//go:build !darwin

package main

import (
	"context"
	"errors"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
)

func (*App) launcherPermissions(context.Context, *pb.LauncherPermissionsRequest) (*pb.LauncherPermissions, error) {
	return nil, errors.New("the permission setup requires macOS")
}

func checkFullDiskAccess() bool { return true }

func openFullDiskAccessSettings() error { return nil }
