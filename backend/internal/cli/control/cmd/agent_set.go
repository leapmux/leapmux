package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/optionids"
)

// permissionsFlag selects a standard permission preset on `agent open`,
// `agent fork`, `agent set`, and `agent approve`.
const permissionsFlag = "permissions"

// addPermissionsFlag registers --permissions for commands that accept Smart or Bypass.
func addPermissionsFlag(fs *pflag.FlagSet) {
	fs.String(permissionsFlag, "", "a standard permission preset, which the Worker turns into the settings of the agent's provider")
	cli.SetEnum(fs, permissionsFlag, optionids.PermissionPresetNames()...)
}

// addLaunchPermissionsFlag registers --permissions for launch commands that also accept "default".
func addLaunchPermissionsFlag(fs *pflag.FlagSet) {
	fs.String(permissionsFlag, "", "a standard permission preset (smart, bypass), or default for the provider's own default")
	cli.SetEnum(fs, permissionsFlag, append(optionids.PermissionPresetNames(), launchspec.DefaultPermissions)...)
}

// permissionPresetFlag reads --permissions. Without the flag it returns
// UNSPECIFIED, which selects no preset.
func permissionPresetFlag(inv *cli.Invocation) (leapmuxv1.PermissionPresetKind, error) {
	kind, err := launchspec.PermissionPreset(writtenFlag(inv, permissionsFlag), launchFlagName)
	return kind, specError(err)
}

// agentSetResult is the result of `agent set`.
type agentSetResult struct {
	ID string `json:"id"`
	// Role is the name of the new role, or "none".
	Role string `json:"role,omitempty"`
	// PermissionPresetStatus reports whether the provider confirmed every axis of a requested preset.
	PermissionPresetStatus string `json:"permission_preset_status,omitempty"`
	// Applied maps each axis that took effect to the value the agent
	// confirmed.
	Applied map[string]string `json:"applied"`
	// NotApplied lists the axes that the provider removed instead of
	// setting.
	NotApplied []string `json:"not_applied,omitempty"`
	// Unresolved lists the axes that the agent did not confirm.
	Unresolved []string `json:"unresolved,omitempty"`
}

// runAgentSet updates --model / --effort / --permission-mode /
// --option key=value (repeatable) / --permissions / --role.
func runAgentSet(inv *cli.Invocation) (any, error) {
	for _, name := range []string{"model", "effort", "permission-mode"} {
		if inv.Changed(name) && strings.TrimSpace(stringFlag(inv, name)) == "" {
			return nil, cli.Usagef("--%s is empty", name)
		}
	}
	options := inv.StringArray("option")
	opts, err := buildAgentSetOptions(
		strings.TrimSpace(stringFlag(inv, "model")),
		strings.TrimSpace(stringFlag(inv, "effort")),
		strings.TrimSpace(stringFlag(inv, "permission-mode")),
		options,
	)
	if err != nil {
		return nil, err
	}
	preset, err := permissionPresetFlag(inv)
	if err != nil {
		return nil, err
	}
	roleHandle, err := readRoleFlag(inv)
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 && preset == leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED && roleHandle == "" {
		return nil, cli.Usagef("nothing to set").
			WithHint("pass --model, --effort, --permission-mode, --option, --permissions or --role")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	got, err := s.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, got.WorkerID); err != nil {
		return nil, err
	}
	settings := &leapmuxv1.AgentSettings{Options: opts, PermissionPreset: preset}
	roleName := ""
	switch roleHandle {
	case "":
	case noRole:
		roleName, settings.RoleId = noRole, new("")
	default:
		call := func(method string, in, out proto.Message) error {
			return callInnerRPC(s.ctx, s.c, got.WorkerID, method, in, out)
		}
		info, err := readAgentInfo(call, got.ID)
		if err != nil {
			return nil, err
		}
		dir := info.GetWorkingDir()
		if info.GetScratchId() != "" {
			dir = ""
		}
		role, _, err := s.roleOnWorker(call, dir, roleHandle)
		if err != nil {
			return nil, err
		}
		roleName, settings.RoleId = role.GetRole().GetName(), new(role.GetRoleId())
	}
	resp := &leapmuxv1.UpdateAgentSettingsResponse{}
	if err := callInnerRPC(s.ctx, s.c, got.WorkerID, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId:  got.ID,
		Settings: settings,
	}, resp); err != nil {
		return nil, err
	}
	applied, notApplied, unresolved := appliedFromSettlements(opts, resp.GetOptionSettlements())
	result := agentSetResult{ID: got.ID, Role: roleName, Applied: applied, NotApplied: notApplied, Unresolved: unresolved}
	if preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		result.PermissionPresetStatus = enumToken(resp.GetPermissionPresetSettlement())
	}
	return result, nil
}

// appliedFromSettlements classifies each requested axis. A confirmed
// settlement without a value means that the provider removed the axis.
func appliedFromSettlements(
	requested map[string]string,
	settlements map[string]*leapmuxv1.AgentOptionSettlement,
) (applied map[string]string, notApplied, unresolved []string) {
	applied = make(map[string]string, len(requested))
	for k := range requested {
		settlement := settlements[k]
		if settlement == nil || settlement.GetState() != leapmuxv1.AgentOptionSettlementState_AGENT_OPTION_SETTLEMENT_STATE_CONFIRMED {
			unresolved = append(unresolved, k)
			continue
		}
		if settlement.Value == nil || settlement.GetValue() == "" {
			notApplied = append(notApplied, k)
			continue
		}
		applied[k] = settlement.GetValue()
	}
	sort.Strings(notApplied)
	sort.Strings(unresolved)
	return applied, notApplied, unresolved
}

// buildAgentSetOptions merges the dedicated --model / --effort / --permission-mode flags and
// the repeatable --option key=value into one option map keyed by option-group id. It rejects any
// key set more than once -- via a dedicated flag and an --option, or two --options -- so a
// contradictory pair like `--effort high --option effort=low` (or a repeated `--option k=`)
// can't silently resolve to whichever assignment the loop happens to apply last.
func buildAgentSetOptions(model, effort, permissionMode string, options []string) (map[string]string, error) {
	set, err := optionFlags(model, effort, permissionMode, options)
	if err != nil {
		return nil, err
	}
	merged, err := set.Map(launchFlagName)
	return merged, specError(err)
}

func splitKV(s string) (string, string, error) {
	rawKey, rawVal, ok := strings.Cut(s, "=")
	if !ok {
		return "", "", fmt.Errorf("expected key=value, got %q", s)
	}
	k := strings.TrimSpace(rawKey)
	v := strings.TrimSpace(rawVal)
	// Reject an empty or whitespace-only key (`--option =value`) and value (`--option key=`) at
	// parse time. Without this the empty key persists no axis (the worker drops an unknown id) and
	// the empty value is a silent no-op (the worker skips an empty value rather than clearing) --
	// both would report "applied" with the assignment silently vanished. Failing fast is clearer,
	// and clearing an option is not supported via the CLI.
	if k == "" {
		return "", "", fmt.Errorf("empty option key in %q", s)
	}
	if v == "" {
		return "", "", fmt.Errorf("empty option value for key %q (a value is required; clearing is not supported)", k)
	}
	return k, v, nil
}
