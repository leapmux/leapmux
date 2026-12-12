package devtools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/version"
)

func (h *Host) buildStatus(ctx context.Context, a Account, state AccountState) (*pb.DevtoolsStatus, map[string]string, map[string]shellTarget, map[string]skillTargetRef) {
	if h.cfg.Ephemeral {
		return h.unavailableStatus(a, "Temporary SSH sessions cannot persist developer tools."), nil, nil, nil
	}
	sp := h.searchPath(a)
	inv := h.discoverShells(a, sp)
	return h.buildStatusWith(ctx, a, state, sp, inv)
}

func (h *Host) identity(a Account) *pb.DevtoolsStatus {
	hostname, _ := os.Hostname()
	return &pb.DevtoolsStatus{DestinationId: a.destinationID(), WorkerId: h.cfg.WorkerID, Hostname: hostname, Account: a.Name, Os: runtime.GOOS, Home: a.Home}
}

func (h *Host) unavailableStatus(a Account, reason string) *pb.DevtoolsStatus {
	status := h.identity(a)
	status.Terminal = &pb.SetupCapabilityStatus{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, UnavailableReason: reason}
	status.Agents = &pb.SetupCapabilityStatus{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, State: pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE, UnavailableReason: reason}
	return status
}

func (h *Host) terminalUnavailable(cliInsp cliInspection, shellInsp shellInspection, state AccountState) bool {
	canConfigureCompletions := h.cfg.Generator != "" && len(shellInsp.shells) > 0
	return !cliInsp.sourceAvailable && !canConfigureCompletions && !state.TerminalEnabled && cliInsp.installedCount == 0
}

func (h *Host) buildStatusWith(
	ctx context.Context,
	a Account,
	state AccountState,
	sp accountSearchPath,
	inv shelldiscovery.Inventory,
) (*pb.DevtoolsStatus, map[string]string, map[string]shellTarget, map[string]skillTargetRef) {
	if h.cfg.Ephemeral {
		return h.unavailableStatus(a, "Temporary SSH sessions cannot persist developer tools."), nil, nil, nil
	}

	status := h.identity(a)
	cliInsp := h.inspectCLI(a, state, sp)
	shellInsp := h.inspectShells(a, state, sp, inv)
	agentsInsp := h.inspectAgents(ctx, a, state)

	termNotes := append([]*pb.SetupNote(nil), cliInsp.notes...)
	termNotes = append(termNotes, shellInsp.notes...)

	termState := pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF
	termUnavailable := ""

	switch {
	case h.terminalUnavailable(cliInsp, shellInsp, state):
		termState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE
		termUnavailable = cliInsp.unavailableReason
	case state.TerminalEnabled:
		termState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON
		if !cliInsp.sourceAvailable {
			termUnavailable = cliInsp.unavailableReason
		}
	default:
		if !cliInsp.sourceAvailable {
			termUnavailable = cliInsp.unavailableReason
		}
	}

	status.Terminal = &pb.SetupCapabilityStatus{
		Capability:        pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
		State:             termState,
		UnavailableReason: termUnavailable,
		CliBinDir:         cliInsp.binDir,
		Shells:            shellInsp.shells,
		Notes:             termNotes,
	}
	for _, entry := range cliInsp.entries {
		status.Terminal.CliCommands = append(status.Terminal.CliCommands, entry.command)
	}
	status.BackupDirectory = backupDirectory(a)
	status.Agents = agentsInsp.status

	return status, cliInsp.resolvableNotes, shellInsp.resolvableNotes, agentsInsp.resolvableNotes
}

// Get inspects the current Developer Tools status. It is strictly read-only
// and never creates or writes <stateRoot>/state.json.
func (h *Host) Get(ctx context.Context, _ *pb.GetDevtoolsRequest) (*pb.GetDevtoolsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	state, err := readAccountState(a)
	if err != nil {
		return nil, err
	}
	status, _, _, _ := h.buildStatus(ctx, a, state)
	if err := checkAdmission(ctx); err != nil {
		return nil, err
	}
	return &pb.GetDevtoolsResponse{Status: status}, nil
}

// RefreshOnStartup silently refreshes managed shell scripts/completions and
// unmodified managed skills whenever their capability is enabled. It never
// modifies user dotfiles or locally edited skills, and never creates
// <stateRoot>/account.lock when both switches are off and no retired command remains.
func (h *Host) RefreshOnStartup(ctx context.Context) error {
	if h.cfg.Ephemeral {
		return nil
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return err
	}
	pre, err := readAccountState(a)
	if err != nil {
		return err
	}
	if !needsRefresh(pre) {
		return nil
	}
	return withAccountLock(ctx, a, func() error {
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		if !needsRefresh(state) {
			return nil
		}

		now := h.cfg.Now()
		before := slices.Clone(state.ManagedCLIPaths)
		var refreshErr error
		currentVersion := version.Format()
		skipGeneratorIfCurrent := state.LastVersion == currentVersion
		needSave := state.TerminalEnabled && state.LastVersion != currentVersion

		if state.TerminalEnabled {
			sp := h.searchPath(a)
			inv := h.discoverShells(a, sp)
			cliResult, err := h.installCLI(a, &state, sp, nil, false, false, true, now)
			refreshErr = err
			// A generator-only installation has no commands to refresh. Preserve
			// retired images when startup cannot refresh recorded command ownership.
			if len(before) > 0 && (cliResult.unavailableReason != "" || len(cliResult.ownershipGuidance) > 0) {
				refreshErr = errors.Join(refreshErr, errors.New("could not refresh managed CLI commands"))
			}
			if len(cliResult.changes) > 0 {
				needSave = true
			}
			shChanges, warnings, err := h.syncShellCompletions(ctx, a, &state, sp, inv, nil, false, false, false, skipGeneratorIfCurrent, now)
			if len(warnings) > 0 {
				err = errors.Join(err, errors.New("could not refresh all shell files"))
			}
			refreshErr = errors.Join(refreshErr, err)
			if refreshErr == nil {
				state.LastVersion = currentVersion
			}
			needSave = needSave || len(shChanges) > 0
		}

		if ws := state.toWorkerState(); ws.AutoSync && len(ws.Enabled) > 0 {
			var work skillWork
			for _, loc := range h.allInspectableTargets(a, state, false) {
				work.apply(a, loc, ws.Enabled, false, false, false, now)
			}
			if len(work.failures) > 0 || len(work.warnings) > 0 {
				refreshErr = errors.Join(refreshErr, errors.New("some skill copies could not be refreshed"))
			}
		}
		if needSave {
			return errors.Join(refreshErr, h.persistCLI(a, before, state, nil, refreshErr == nil))
		}
		if refreshErr == nil && cleanupRetiredCLI(userCommandDir(a), before, &state) {
			return h.saveState(a, state)
		}
		return refreshErr
	})
}

func (h *Host) resolveSkillTargets(a Account, raw []string) ([]skills.Target, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]skills.Target, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if strings.EqualFold(trimmed, string(skills.TargetAuto)) {
			for _, discovered := range skills.DiscoverUserTargets(a.Home, h.cfg.Getenv) {
				if !slices.Contains(out, discovered) {
					out = append(out, discovered)
				}
			}
			continue
		}
		norm, err := skills.NormalizeTarget(trimmed)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out, nil
}

func (h *Host) resolveSkillTargetSlice(a Account, raw []skills.Target) ([]skills.Target, error) {
	if raw == nil {
		return nil, nil
	}
	if len(raw) == 0 {
		return []skills.Target{}, nil
	}
	strs := make([]string, len(raw))
	for i, t := range raw {
		strs[i] = string(t)
	}
	return h.resolveSkillTargets(a, strs)
}

// DiffSkills compares on-disk Agent Skills against the bundled catalog.
func (h *Host) DiffSkills(ctx context.Context, req *pb.DiffWorkerSkillsRequest) (*pb.DiffWorkerSkillsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	state, err := readAccountState(a)
	if err != nil {
		return nil, err
	}

	var targets []skills.Target
	if len(req.GetTargets()) > 0 {
		targets, err = h.resolveSkillTargets(a, req.GetTargets())
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
		}
	} else {
		targets = h.configuredOrDiscoveredTargets(a, state)
	}

	opts := skills.DiffOptions{
		SkipNotInstalled: !req.GetIncludeMissing(),
		ReviewPreview:    true,
	}
	resp := &pb.DiffWorkerSkillsResponse{}
	for _, target := range targets {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil {
			return nil, err
		}
		diffs, err := DiffSkillRoot(ctx, dir, req.GetSkillNames(), opts)
		if err != nil {
			if errors.Is(err, skills.ErrUnknownSkill) {
				return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
			}
			return nil, err
		}
		for _, d := range diffs {
			pbDiff := &pb.SetupSkillDiff{
				Target: string(target),
				Name:   d.Name,
				Path:   d.Path,
				State:  string(d.State),
				Files:  make([]*pb.SetupSkillFileDiff, 0, len(d.Files)),
			}
			for _, f := range d.Files {
				pbDiff.Files = append(pbDiff.Files, &pb.SetupSkillFileDiff{
					RelativeFile: f.RelPath,
					UnifiedDiff:  f.Diff,
					Truncated:    f.Truncated,
				})
			}
			resp.Results = append(resp.Results, pbDiff)
		}
	}
	if err := checkAdmission(ctx); err != nil {
		return nil, err
	}
	return resp, nil
}

// GetWorkerSkills returns the Worker's configured Agent Skills selection and
// on-disk status backed by <stateRoot>/state.json.
func (h *Host) GetWorkerSkills(ctx context.Context, requestedTargets []string) (*pb.GetWorkerSkillsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	state, err := readAccountState(a)
	if err != nil {
		return nil, err
	}
	resp, err := h.buildWorkerSkillsResponse(ctx, a, state.toWorkerState(), requestedTargets)
	if err != nil {
		return nil, err
	}
	if err := checkAdmission(ctx); err != nil {
		return nil, err
	}
	return resp, nil
}

func (h *Host) buildWorkerSkillsResponse(ctx context.Context, a Account, ws skills.WorkerState, requestedTargets []string) (*pb.GetWorkerSkillsResponse, error) {
	inspected := ws.Targets
	if len(requestedTargets) > 0 {
		var err error
		inspected, err = h.resolveSkillTargets(a, requestedTargets)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
		}
	}

	configuredStrings := make([]string, len(ws.Targets))
	for i, t := range ws.Targets {
		configuredStrings[i] = string(t)
	}
	inspectedStrings := make([]string, len(inspected))
	for i, t := range inspected {
		inspectedStrings[i] = string(t)
	}

	primaryDir, _ := skills.UserTargetDir(a.Home, skills.TargetAgents, h.cfg.Getenv)
	if len(inspected) > 0 {
		if d, err := skills.UserTargetDir(a.Home, inspected[0], h.cfg.Getenv); err == nil {
			primaryDir = d
		}
	}

	catalog := skills.Catalog()
	perTarget := make(map[skills.Target]map[string]skills.SkillStatus, len(inspected))
	for _, target := range inspected {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil {
			return nil, err
		}
		rows, err := InspectSkillRoot(ctx, dir)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Isolate one broken target root into StateNeedsReview so healthy
			// targets remain inspectable.
			byName := make(map[string]skills.SkillStatus, len(catalog))
			for _, s := range catalog {
				byName[s.Name] = skills.SkillStatus{
					Name:  s.Name,
					State: skills.StateNeedsReview,
					Path:  filepath.Join(dir, s.Name),
				}
			}
			perTarget[target] = byName
			continue
		}
		byName := make(map[string]skills.SkillStatus, len(rows))
		for _, r := range rows {
			byName[r.Name] = r
		}
		perTarget[target] = byName
	}

	pbSkills := make([]*pb.WorkerSkillStatus, 0, len(catalog))
	for _, s := range catalog {
		targetStatuses := make([]*pb.WorkerSkillTargetStatus, 0, len(inspected))
		states := make([]skills.State, 0, len(inspected))
		var installedVersion, primaryPath string
		for _, target := range inspected {
			row := perTarget[target][s.Name]
			if primaryPath == "" {
				primaryPath = row.Path
			}
			if installedVersion == "" && row.InstalledVersion != "" {
				installedVersion = row.InstalledVersion
			}
			states = append(states, row.State)
			targetStatuses = append(targetStatuses, &pb.WorkerSkillTargetStatus{
				Target:           string(target),
				State:            string(row.State),
				InstalledVersion: row.InstalledVersion,
				Path:             row.Path,
			})
		}
		pbSkills = append(pbSkills, &pb.WorkerSkillStatus{
			Name:             s.Name,
			Description:      s.Description,
			Enabled:          slices.Contains(ws.Enabled, s.Name),
			State:            string(skills.AggregateState(states)),
			InstalledVersion: installedVersion,
			BundledVersion:   skills.BundledVersion(),
			Path:             primaryPath,
			References:       slices.Clone(s.References),
			Targets:          targetStatuses,
		})
	}

	return &pb.GetWorkerSkillsResponse{
		AutoSync:          ws.AutoSync,
		Targets:           inspectedStrings,
		PrimarySkillsDir:  primaryDir,
		Skills:            pbSkills,
		ConfiguredTargets: configuredStrings,
	}, nil
}

func appendWorkerSkillOutcomes(dst []*pb.WorkerSkillOutcome, target skills.Target, results [][]skills.InstallOutcome) []*pb.WorkerSkillOutcome {
	for _, outs := range results {
		for _, o := range outs {
			dst = append(dst, &pb.WorkerSkillOutcome{
				Name:   o.Name,
				Target: string(target),
				Action: string(o.Action),
				Path:   o.Path,
			})
		}
	}
	return dst
}

// UpdateWorkerSkills atomically validates, executes, and persists a Worker
// Agent Skills update in <stateRoot>/state.json under the account lock.
func (h *Host) UpdateWorkerSkills(ctx context.Context, upd skills.WorkerStateUpdate, dryRun bool) (*pb.UpdateWorkerSkillsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.cfg.Ephemeral {
		return nil, ErrEphemeral
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}

	if upd.Targets != nil {
		resolved, err := h.resolveSkillTargetSlice(a, upd.Targets)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
		}
		upd.Targets = resolved
	}
	if len(upd.AddTargets) > 0 {
		resolved, err := h.resolveSkillTargetSlice(a, upd.AddTargets)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
		}
		upd.AddTargets = resolved
	}
	if len(upd.RemoveTargets) > 0 {
		resolved, err := h.resolveSkillTargetSlice(a, upd.RemoveTargets)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
		}
		upd.RemoveTargets = resolved
	}

	var resp *pb.UpdateWorkerSkillsResponse
	err = withAccountLock(ctx, a, func() error {
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		prevWS := state.toWorkerState()
		plan, err := skills.ReviewWorkerUpdate(prevWS, upd)
		if err != nil {
			return err
		}

		removeDirs := make([]string, len(plan.Remove))
		for i, step := range plan.Remove {
			dir, err := skills.UserTargetDir(a.Home, step.Target, h.cfg.Getenv)
			if err != nil {
				return fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
			}
			if !dryRun {
				if err := validateDestinationPath(a, dir); err != nil {
					return err
				}
			}
			removeDirs[i] = dir
		}
		installDirs := make([]string, len(plan.Install))
		for i, step := range plan.Install {
			dir, err := skills.UserTargetDir(a.Home, step.Target, h.cfg.Getenv)
			if err != nil {
				return fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
			}
			if !dryRun {
				if err := validateDestinationPath(a, dir); err != nil {
					return err
				}
			}
			installDirs[i] = dir
		}

		// Preflight multi-step real mutations before touching disk so a later
		// target failure cannot leave an earlier target partially mutated.
		if !dryRun && len(plan.Remove)+len(plan.Install) > 1 {
			for i, step := range plan.Remove {
				opts := step.Options
				opts.DryRun = true
				if _, err := skills.UninstallTargets([]string{removeDirs[i]}, step.Skills, opts); err != nil {
					return err
				}
			}
			for i, step := range plan.Install {
				opts := step.Options
				opts.DryRun = true
				if _, err := skills.InstallTargets([]string{installDirs[i]}, step.Skills, opts); err != nil {
					return err
				}
			}
		}

		var pbOutcomes []*pb.WorkerSkillOutcome
		for i, step := range plan.Remove {
			opts := step.Options
			opts.DryRun = dryRun
			results, err := skills.UninstallTargets([]string{removeDirs[i]}, step.Skills, opts)
			if err != nil {
				return err
			}
			pbOutcomes = appendWorkerSkillOutcomes(pbOutcomes, step.Target, results)
		}
		for i, step := range plan.Install {
			opts := step.Options
			opts.DryRun = dryRun
			results, err := skills.InstallTargets([]string{installDirs[i]}, step.Skills, opts)
			if err != nil {
				return err
			}
			pbOutcomes = appendWorkerSkillOutcomes(pbOutcomes, step.Target, results)
		}

		finalWS := plan.State
		if !dryRun {
			state.applyWorkerState(plan.State, upd)
			if err := saveAccountState(a, state); err != nil {
				return err
			}
			finalWS = state.toWorkerState()
		}

		stateResp, err := h.buildWorkerSkillsResponse(ctx, a, finalWS, nil)
		if err != nil {
			return err
		}
		resp = &pb.UpdateWorkerSkillsResponse{
			State:    stateResp,
			Outcomes: pbOutcomes,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// MutateLocalSkills runs a local user-scope skill install or uninstall across
// dirs under the account lock, performing a single atomic preflight across all
// dirs. On non-dry-run uninstall, removed skills are pruned from
// the effective selection in <stateRoot>/state.json whenever rawTargets is empty,
// requests "auto", or covers every configured target in state.json.
func (h *Host) MutateLocalSkills(
	ctx context.Context,
	install bool,
	dirs []string,
	labels []string,
	rawTargets []string,
	names []string,
	opts skills.Options,
) ([]skills.TargetOutcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(dirs) != len(labels) {
		return nil, fmt.Errorf("%w: target directories and labels length mismatch", ErrInvalidArgument)
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}

	var outcomes []skills.TargetOutcome
	err = withAccountLock(ctx, a, func() error {
		if !opts.DryRun {
			for _, dir := range dirs {
				if err := validateDestinationPath(a, dir); err != nil {
					return err
				}
			}
		}
		var perDir [][]skills.InstallOutcome
		var opErr error
		if install {
			perDir, opErr = skills.InstallTargets(dirs, names, opts)
		} else {
			perDir, opErr = skills.UninstallTargets(dirs, names, opts)
		}
		if opErr != nil {
			return opErr
		}
		removedNames := make(map[string]bool)
		for i, dirOuts := range perDir {
			for _, o := range dirOuts {
				outcomes = append(outcomes, skills.TargetOutcome{
					Name:   o.Name,
					Target: skills.Target(labels[i]),
					Action: o.Action,
					Path:   o.Path,
				})
				if !install && (o.Action == skills.ActionRemoved || o.Action == skills.ActionNotInstalled) {
					removedNames[o.Name] = true
				}
			}
		}

		if !install && !opts.DryRun && len(removedNames) > 0 {
			state, err := readAccountState(a)
			if err != nil {
				return err
			}
			enabled := state.toWorkerState().Enabled
			if len(enabled) > 0 && h.targetsCoverConfigured(a, state, dirs, labels, rawTargets) {
				kept := make([]string, 0, len(enabled))
				for _, name := range enabled {
					if !removedNames[name] {
						kept = append(kept, name)
					}
				}
				if len(kept) != len(enabled) {
					state.AllBundledSkills = false
					state.EnabledSkills = kept
					if len(kept) == 0 {
						state.AgentsEnabled = false
					}
					if err := saveAccountState(a, state); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return outcomes, nil
}

func (h *Host) targetsCoverConfigured(a Account, state AccountState, dirs, labels, rawTargets []string) bool {
	if len(rawTargets) == 0 || slices.ContainsFunc(rawTargets, func(t string) bool {
		return strings.EqualFold(strings.TrimSpace(t), string(skills.TargetAuto))
	}) {
		return true
	}
	coveredNames := slices.Clone(labels)
	for _, rawTarget := range rawTargets {
		trimmed := strings.TrimSpace(rawTarget)
		if strings.HasPrefix(strings.ToLower(trimmed), "dir:") {
			continue
		}
		if norm, err := skills.NormalizeTarget(trimmed); err == nil && !slices.Contains(coveredNames, string(norm)) {
			coveredNames = append(coveredNames, string(norm))
		}
	}
	configured := state.toWorkerState().Targets
	for _, ct := range configured {
		if slices.Contains(coveredNames, string(ct)) {
			continue
		}
		ctDir, err := skills.UserTargetDir(a.Home, ct, h.cfg.Getenv)
		if err != nil || !slices.ContainsFunc(dirs, func(d string) bool { return sameDirectory(d, ctDir) }) {
			return false
		}
	}
	return true
}

type restoreError struct{ source, destination, instruction string }

func (e *restoreError) Error() string { return "LeapMux couldn’t restore the original file." }

func needsRefresh(state AccountState) bool {
	return state.TerminalEnabled || state.AgentsEnabled || slices.ContainsFunc(state.ManagedCLIPaths, func(e ManagedCLIEntry) bool { return e.Retired })
}

// Save new ownership before considering any previously retired image for deletion.
func (h *Host) persistCLI(a Account, before []ManagedCLIEntry, state AccountState, changes *[]*pb.SetupPlannedChange, cleanup bool) error {
	if err := h.saveState(a, state); err != nil {
		restored, restoreErr := restoreLockedCLI(before, state.ManagedCLIPaths)
		if changes != nil && len(restored) > 0 {
			*changes = slices.DeleteFunc(*changes, func(change *pb.SetupPlannedChange) bool {
				return len(change.Paths) == 1 && slices.Contains(restored, change.Paths[0])
			})
		}
		return errors.Join(err, restoreErr)
	}
	if cleanup && cleanupRetiredCLI(userCommandDir(a), before, &state) {
		return h.saveState(a, state)
	}
	return nil
}

type repairSelection struct {
	commands, profiles map[string]bool
	copies             []skillTargetRef
}

func (h *Host) resolveNotes(ctx context.Context, a Account, state AccountState, sp accountSearchPath, inv shelldiscovery.Inventory, ids []string, res *pb.SetDevtoolsResponse) (repairSelection, error) {
	selection := repairSelection{commands: map[string]bool{}, profiles: map[string]bool{}}
	if len(ids) == 0 {
		return selection, nil
	}
	requested := make(map[string]bool, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return selection, fmt.Errorf("%w: empty repair selection", ErrInvalidArgument)
		}
		requested[id] = true
	}
	status, commands, profiles, copies := h.buildStatusWith(ctx, a, state, sp, inv)
	for _, capability := range []*pb.SetupCapabilityStatus{status.Terminal, status.Agents} {
		if capability.State != pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON {
			continue
		}
		for _, note := range capability.Notes {
			if !requested[note.Id] || !note.CanResolve {
				continue
			}
			if _, ok := commands[note.Id]; ok {
				selection.commands[note.Id] = true
			} else if profile, ok := profiles[note.Id]; ok {
				selection.profiles[canonicalProfileKey(profile.profilePath)] = true
			} else if ref, ok := copies[note.Id]; ok {
				selection.copies = append(selection.copies, ref)
			} else {
				continue
			}
			delete(requested, note.Id)
		}
	}
	if len(selection.commands)+len(selection.profiles)+len(selection.copies) == 0 {
		return selection, fmt.Errorf("%w: this selection changed. Refresh to check again", ErrInvalidArgument)
	}
	if len(requested) > 0 {
		res.Warnings = append(res.Warnings, "This item changed. Refresh to check again.")
	}
	return selection, nil
}

// Keep each failed restoration separate, even when the state save also failed.
func collectRestores(res *pb.SetDevtoolsResponse, err error) {
	switch cause := err.(type) {
	case *restoreError:
		res.RestoreFailures = append(res.RestoreFailures, &pb.SetupRestoreFailure{SourcePath: cause.source, DestinationPath: cause.destination, Instruction: cause.instruction})
	case interface{ Unwrap() []error }:
		for _, child := range cause.Unwrap() {
			collectRestores(res, child)
		}
	case interface{ Unwrap() error }:
		collectRestores(res, cause.Unwrap())
	}
}

func recordSetupFailure(res *pb.SetDevtoolsResponse, err error, message string) {
	if err == nil {
		return
	}
	collectRestores(res, err)
	if errors.Is(err, os.ErrPermission) {
		message += " Check file permissions."
	}
	if res.ApplyError != "" {
		res.ApplyError += " "
	}
	res.ApplyError += message
}

// Set validates the inspected account before creating a lock, then checks each
// selection against the current installation under that lock.
func (h *Host) Set(ctx context.Context, req *pb.SetDevtoolsRequest) (*pb.SetDevtoolsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.cfg.Ephemeral {
		return nil, ErrEphemeral
	}
	if req == nil {
		req = &pb.SetDevtoolsRequest{}
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	if id := req.ExpectedDestinationId; id != "" && id != a.destinationID() {
		return nil, fmt.Errorf("%w: this machine changed. Refresh to check again", ErrInvalidArgument)
	}
	res := &pb.SetDevtoolsResponse{}
	err = withAccountLock(ctx, a, func() error {
		switches := req.Terminal != nil || req.Agents != nil
		if len(req.ResolveNoteIds) > 0 && (switches || req.Force) {
			return fmt.Errorf("%w: send repair choices separately from switches and force", ErrInvalidArgument)
		}
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		sp := h.searchPath(a)
		inv := h.discoverShells(a, sp)
		selected, err := h.resolveNotes(ctx, a, state, sp, inv, req.ResolveNoteIds, res)
		if err != nil {
			return err
		}
		before := state
		state.ManagedCLIPaths = slices.Clone(state.ManagedCLIPaths)
		state.Shells = maps.Clone(state.Shells)
		if !req.DryRun && req.Terminal != nil && !req.GetTerminal() {
			state.TerminalEnabled = false
		}
		if !req.DryRun && req.Agents != nil && !req.GetAgents() {
			state.AgentsEnabled = false
		}
		if !req.DryRun && (before.TerminalEnabled != state.TerminalEnabled || before.AgentsEnabled != state.AgentsEnabled) {
			// Startup must see Off even when cleanup only partly succeeds.
			if err := h.saveState(a, state); err != nil {
				recordSetupFailure(res, err, "Couldn’t save the Off setting. No files were removed.")
				h.reloadStatus(ctx, a, sp, inv, res)
				return nil
			}
			before.TerminalEnabled, before.AgentsEnabled = state.TerminalEnabled, state.AgentsEnabled
		}
		now := h.cfg.Now()
		terminalWork := req.Terminal != nil || len(selected.commands)+len(selected.profiles) > 0
		var terminalSetupSucceeded bool
		var ownershipGuidance []string
		if terminalWork {
			terminalSetupSucceeded, ownershipGuidance = h.applyTerminal(ctx, a, &state, req, selected, sp, inv, now, res)
			res.Warnings = append(res.Warnings, ownershipGuidance...)
		}
		if req.Agents != nil {
			var changes []*pb.SetupPlannedChange
			var warnings []string
			message := "Couldn’t set up all coding agent skills."
			if req.GetAgents() {
				changes, warnings, err = h.syncAgents(a, &state, req.Force, req.DryRun, now)
			} else {
				changes, warnings, err = h.removeAgents(a, &state, req.Force, req.DryRun, now)
				message = "Couldn’t remove all skills. Retry with leapmux setup agents --off --yes."
			}
			res.Changes = append(res.Changes, changes...)
			res.Warnings = append(res.Warnings, warnings...)
			recordSetupFailure(res, err, message)
		}
		for _, ref := range selected.copies {
			if ref.kind == pb.SetupNoteKind_SETUP_NOTE_KIND_SKILL_TARGET_UNCONFIGURED {
				var work skillWork
				work.apply(a, skillLocation{target: ref.target, dir: ref.targetDir}, skills.Names(), false, false, req.DryRun, now)
				res.Changes = append(res.Changes, work.changes...)
				res.Warnings = append(res.Warnings, work.warnings...)
				if len(work.failures) == 0 {
					if !req.DryRun {
						targets := make([]string, 0)
						for _, t := range state.toWorkerState().Targets {
							targets = append(targets, string(t))
						}
						targets = append(targets, string(ref.target))
						state.SkillTargets = &targets
					}
					res.Changes = append(res.Changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_AGENTS, Summary: "Enable " + string(ref.target) + " skills", Paths: []string{ref.targetDir}})
				} else {
					recordSetupFailure(res, errors.Join(work.failures...), "Couldn’t set up "+string(ref.target)+" skills.")
				}
				continue
			}
			change, err := h.resolveSkillNote(a, ref, req.DryRun, now)
			if change != nil {
				res.Changes = append(res.Changes, change)
			}
			if prune, ok := errors.AsType[*skills.PruneError](err); ok {
				res.Warnings = appendSkillPruneWarnings(res.Warnings, prune)
			} else {
				recordSetupFailure(res, err, "Couldn’t repair "+ref.skillName+".")
			}
		}
		if !req.DryRun {
			if switches && res.ApplyError == "" && (req.Agents != nil || !req.GetTerminal() || state.TerminalEnabled) {
				state.SuggestionClaimed = true
			}
			cleanup := terminalSetupSucceeded && res.ApplyError == "" && len(res.Warnings) == len(ownershipGuidance)
			if !reflect.DeepEqual(state, before) {
				err = h.persistCLI(a, before.ManagedCLIPaths, state, &res.Changes, cleanup)
			} else if cleanup && cleanupRetiredCLI(userCommandDir(a), before.ManagedCLIPaths, &state) {
				err = h.saveState(a, state)
			} else {
				err = nil
			}
			if err != nil {
				recordSetupFailure(res, err, "Couldn’t save developer tools settings. Refresh to check again.")
				h.reloadStatus(ctx, a, sp, inv, res)
				return nil
			}
		}
		res.Status, _, _, _ = h.buildStatusWith(ctx, a, state, sp, inv)
		res.TerminalConfigured = !req.DryRun && terminalSetupSucceeded && res.ApplyError == "" && terminalReady(res, sp, h.cfg.CommandSource)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (h *Host) reloadStatus(ctx context.Context, a Account, sp accountSearchPath, inv shelldiscovery.Inventory, res *pb.SetDevtoolsResponse) {
	stored, err := readAccountState(a)
	if err != nil {
		res.Status = h.unavailableStatus(a, "Couldn’t read settings. Refresh to check again.")
		res.Status.BackupDirectory = backupDirectory(a)
		return
	}
	res.Status, _, _, _ = h.buildStatusWith(ctx, a, stored, sp, inv)
}

func terminalReady(res *pb.SetDevtoolsResponse, sp accountSearchPath, source string) bool {
	if !slices.ContainsFunc(res.Changes, func(change *pb.SetupPlannedChange) bool {
		return change.Capability == pb.SetupCapability_SETUP_CAPABILITY_TERMINAL
	}) {
		return false
	}
	terminal := res.Status.Terminal
	for _, cmd := range terminal.CliCommands {
		if cmd.Command != "lmx" || cmd.State != cliCurrent && cmd.State != cliExternal {
			continue
		}
		winner := sp.winningCommand("lmx", sp.directories, nil)
		if cmd.State == cliExternal && winner != "" && usableLeapMuxCommand(winner, source) {
			return true
		}
		dest := filepath.Join(terminal.CliBinDir, commandFilename("lmx"))
		return commandIsExecutable(dest) && (sameCommandEntry(dest, winner) ||
			slices.ContainsFunc(terminal.Shells, func(shell *pb.SetupShellStatus) bool { return shell.Configured }))
	}
	return false
}

func (h *Host) applyTerminal(ctx context.Context, a Account, state *AccountState, req *pb.SetDevtoolsRequest, selected repairSelection, sp accountSearchPath, inv shelldiscovery.Inventory, now time.Time, res *pb.SetDevtoolsResponse) (setupSucceeded bool, ownershipGuidance []string) {
	if req.Terminal != nil && !req.GetTerminal() {
		commands, cliErr := h.uninstallCLI(a, state, req.DryRun)
		profiles, warnings, profileErr := h.removeShellCompletions(a, state, inv, req.DryRun, now)
		res.Warnings = append(res.Warnings, warnings...)
		res.Changes = append(res.Changes, commands...)
		res.Changes = append(res.Changes, profiles...)
		recordSetupFailure(res, errors.Join(cliErr, profileErr), "Couldn’t remove all Terminal files. Retry with leapmux setup terminal --off --yes.")
		return false, nil
	}
	if req.GetTerminal() {
		cli := h.inspectCLI(a, *state, sp)
		if h.terminalUnavailable(cli, h.inspectShells(a, *state, sp, inv), *state) {
			res.Warnings = append(res.Warnings, cli.unavailableReason)
			return false, nil
		}
	}
	warningCount := len(res.Warnings)
	if req.GetTerminal() || len(selected.commands) > 0 {
		cliResult, err := h.installCLI(a, state, sp, selected.commands, req.Force, req.DryRun, false, now)
		res.Changes = append(res.Changes, cliResult.changes...)
		if cliResult.unavailableReason != "" {
			res.Warnings = append(res.Warnings, cliResult.unavailableReason)
		}
		ownershipGuidance = cliResult.ownershipGuidance
		recordSetupFailure(res, err, "Couldn’t install all CLI commands.")
	}
	if req.GetTerminal() || len(selected.profiles) > 0 {
		changes, warnings, err := h.syncShellCompletions(ctx, a, state, sp, inv, selected.profiles, req.Force, req.DryRun, true, false, now)
		res.Changes = append(res.Changes, changes...)
		res.Warnings = append(res.Warnings, warnings...)
		recordSetupFailure(res, err, "Couldn’t update all shell files.")
		if req.GetTerminal() && !req.DryRun && res.ApplyError == "" {
			state.TerminalEnabled = true
			if len(warnings) == 0 {
				state.LastVersion = version.Format()
			}
		}
	}
	return res.ApplyError == "" && len(res.Warnings) == warningCount, ownershipGuidance
}
