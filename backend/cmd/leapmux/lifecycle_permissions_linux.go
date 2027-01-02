package main

import (
	"context"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/permissions"
)

func addServicePermissions(ctx context.Context, status *lifecycle.Status, configuration *lifecycleConfiguration, _ modeDependencies) {
	if configuration.role == lifecycle.RoleHub || status.Startup == nil || status.Process.State != "running" {
		return
	}
	dir := permissions.WorkerDir(configuration.role, configuration.dataDirectory)
	available, err := requestComputerAvailability(ctx, dir)
	if err == nil {
		addInputDiagnostic(status, available)
	}
}

func addInputDiagnostic(status *lifecycle.Status, available *v1.ComputerAvailability) {
	enabled := available.GetEffectivePolicy() == v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL || available.GetEffectivePolicy() == v1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE
	if !enabled || available.GetOs() != "linux" || available.GetLinuxInputSetup() == nil {
		return
	}
	status.Diagnostics = append(status.Diagnostics, lifecycle.Diagnostic{
		Kind: "permissions", Title: "Keyboard access", Body: "The stop shortcut needs keyboard access. Run leapmux daemon worker computer check on this machine.",
	})
}
