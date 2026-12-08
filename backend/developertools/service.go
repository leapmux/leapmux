package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/version"
)

func (h *Host) buildStatus(ctx context.Context, a Account, state AccountState) (*pb.DeveloperToolsStatus, map[string]string, map[string]shellTarget, map[string]skillTargetRef) {
	if h.cfg.Ephemeral {
		return h.buildEphemeralStatus(a), nil, nil, nil
	}
	sp := h.searchPath(a)
	inv := h.discoverShells(a, sp)
	return h.buildStatusWith(ctx, a, state, sp, inv)
}

func (h *Host) buildEphemeralStatus(a Account) *pb.DeveloperToolsStatus {
	hostname, _ := os.Hostname()
	reason := "Temporary SSH sessions cannot persist developer tools."
	return &pb.DeveloperToolsStatus{
		DestinationId: a.destinationID(),
		WorkerId:      h.cfg.WorkerID,
		Hostname:      hostname,
		Account:       a.Name,
		Os:            runtime.GOOS,
		Home:          a.Home,
		Terminal: &pb.SetupCapabilityStatus{
			Capability:        pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			State:             pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE,
			UnavailableReason: reason,
		},
		Agents: &pb.SetupCapabilityStatus{
			Capability:        pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
			State:             pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE,
			UnavailableReason: reason,
		},
	}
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
) (*pb.DeveloperToolsStatus, map[string]string, map[string]shellTarget, map[string]skillTargetRef) {
	if h.cfg.Ephemeral {
		return h.buildEphemeralStatus(a), nil, nil, nil
	}

	hostname, _ := os.Hostname()
	status := &pb.DeveloperToolsStatus{
		DestinationId: a.destinationID(),
		WorkerId:      h.cfg.WorkerID,
		Hostname:      hostname,
		Account:       a.Name,
		Os:            runtime.GOOS,
		Home:          a.Home,
	}

	cliInsp := h.inspectCLI(a, state, sp)
	shellInsp := h.inspectShells(a, state, inv)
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
	status.Agents = agentsInsp.status

	return status, cliInsp.resolvableNotes, shellInsp.resolvableNotes, agentsInsp.resolvableNotes
}

// Get inspects the current Developer Tools status. It is strictly read-only
// and never creates or writes <stateRoot>/state.json.
func (h *Host) Get(ctx context.Context, _ *pb.GetDeveloperToolsRequest) (*pb.GetDeveloperToolsResponse, error) {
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
	return &pb.GetDeveloperToolsResponse{Status: status}, nil
}

// Set idempotently reconciles Developer Tools to the desired capability states
// and resolves any explicitly requested notes under the account lock.
func (h *Host) Set(ctx context.Context, req *pb.SetDeveloperToolsRequest) (*pb.SetDeveloperToolsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.cfg.Ephemeral {
		return nil, ErrEphemeral
	}
	if req == nil {
		req = &pb.SetDeveloperToolsRequest{}
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}

	var resp *pb.SetDeveloperToolsResponse
	err = withAccountLock(ctx, a, func() error {
		state, err := readAccountState(a)
		if err != nil {
			return err
		}

		sp := h.searchPath(a)
		inv := h.discoverShells(a, sp)

		var (
			cliNotes   map[string]string
			shellNotes map[string]shellTarget
			agentNotes map[string]skillTargetRef
			resolveIDs map[string]bool
		)
		if len(req.GetResolveNoteIds()) > 0 {
			effectiveTerminal := state.TerminalEnabled
			if req.Terminal != nil {
				effectiveTerminal = req.GetTerminal()
			}
			effectiveAgents := state.AgentsEnabled
			if req.Agents != nil {
				effectiveAgents = req.GetAgents()
			}

			validationState := state
			validationState.TerminalEnabled = effectiveTerminal
			validationState.AgentsEnabled = effectiveAgents
			_, cliNotes, shellNotes, agentNotes = h.buildStatusWith(ctx, a, validationState, sp, inv)

			resolveIDs = make(map[string]bool, len(req.GetResolveNoteIds()))
			for _, id := range req.GetResolveNoteIds() {
				trimmed := strings.TrimSpace(id)
				if trimmed == "" {
					return fmt.Errorf("%w: empty note id", ErrInvalidArgument)
				}
				_, isCLI := cliNotes[trimmed]
				_, isShell := shellNotes[trimmed]
				_, isAgent := agentNotes[trimmed]
				if (isCLI || isShell) && !effectiveTerminal {
					return fmt.Errorf("%w: note %q is inactive while Terminal is off", ErrInvalidArgument, trimmed)
				}
				if isAgent && !effectiveAgents {
					return fmt.Errorf("%w: note %q is inactive while Coding agents is off", ErrInvalidArgument, trimmed)
				}
				if !isCLI && !isShell && !isAgent {
					return fmt.Errorf("%w: unknown or non-resolvable note id %q", ErrInvalidArgument, trimmed)
				}
				resolveIDs[trimmed] = true
			}
		}

		dryRun := req.GetDryRun()
		force := req.GetForce()
		now := h.cfg.Now()

		// Persist partial disk-tracking state only if at least one step already
		// mutated disk before a later step failed. Never flip capability flags
		// or SuggestionClaimed until their corresponding mutations succeed.
		dirty := false
		defer func() {
			if dirty && !dryRun {
				_ = saveAccountState(a, state)
			}
		}()

		var changes []*pb.SetupPlannedChange
		var warnings []string

		// Apply Terminal changes or note resolutions.
		if req.Terminal != nil {
			if req.GetTerminal() {
				cliInsp := h.inspectCLI(a, state, sp)
				shellInsp := h.inspectShells(a, state, inv)
				if h.terminalUnavailable(cliInsp, shellInsp, state) {
					if cliInsp.unavailableReason != "" {
						warnings = append(warnings, cliInsp.unavailableReason)
					}
				} else {
					cliChanges, cliWarnings, err := h.installCLI(a, &state, sp, resolveIDs, force, dryRun, false, now)
					changes = append(changes, cliChanges...)
					warnings = append(warnings, cliWarnings...)
					if !dryRun && len(cliChanges) > 0 {
						dirty = true
					}
					if err != nil {
						return err
					}
					shChanges, shWarnings, err := h.syncShellCompletions(ctx, a, &state, sp, inv, resolveIDs, force, dryRun, true, false, now)
					changes = append(changes, shChanges...)
					warnings = append(warnings, shWarnings...)
					if !dryRun && len(shChanges) > 0 {
						dirty = true
					}
					if err != nil {
						return err
					}
					if !dryRun {
						state.TerminalEnabled = true
						dirty = true
					}
				}
			} else {
				cliChanges, err := h.uninstallCLI(a, &state, dryRun)
				changes = append(changes, cliChanges...)
				if !dryRun && len(cliChanges) > 0 {
					dirty = true
				}
				if err != nil {
					return err
				}
				shChanges, err := h.removeShellCompletions(a, &state, inv, dryRun)
				changes = append(changes, shChanges...)
				if !dryRun && len(shChanges) > 0 {
					dirty = true
				}
				if err != nil {
					return err
				}
				if !dryRun {
					state.TerminalEnabled = false
					dirty = true
				}
			}
		} else if len(resolveIDs) > 0 && state.TerminalEnabled {
			hasCLINote, hasShellNote := false, false
			for id := range resolveIDs {
				if _, ok := cliNotes[id]; ok {
					hasCLINote = true
				}
				if _, ok := shellNotes[id]; ok {
					hasShellNote = true
				}
			}
			if hasCLINote {
				cliChanges, cliWarnings, err := h.installCLI(a, &state, sp, resolveIDs, force, dryRun, false, now)
				changes = append(changes, cliChanges...)
				warnings = append(warnings, cliWarnings...)
				if !dryRun && len(cliChanges) > 0 {
					dirty = true
				}
				if err != nil {
					return err
				}
			}
			if hasShellNote {
				shChanges, shWarnings, err := h.syncShellCompletions(ctx, a, &state, sp, inv, resolveIDs, force, dryRun, true, false, now)
				changes = append(changes, shChanges...)
				warnings = append(warnings, shWarnings...)
				if !dryRun && len(shChanges) > 0 {
					dirty = true
				}
				if err != nil {
					return err
				}
			}
		}

		// Apply Coding agents changes or note resolutions.
		if req.Agents != nil {
			if req.GetAgents() {
				agChanges, err := h.syncAgents(a, &state, resolveIDs, force, dryRun, now)
				changes = append(changes, agChanges...)
				if err != nil {
					return err
				}
				if !dryRun {
					dirty = true
				}
			} else {
				agChanges, err := h.removeAgents(a, &state, force, dryRun, now)
				changes = append(changes, agChanges...)
				if err != nil {
					return err
				}
				if !dryRun {
					dirty = true
				}
			}
		} else if len(resolveIDs) > 0 && state.AgentsEnabled {
			for id := range resolveIDs {
				ref, ok := agentNotes[id]
				if !ok {
					continue
				}
				ch, err := h.resolveSkillNote(a, ref, dryRun, now)
				if err != nil {
					return err
				}
				if ch != nil {
					changes = append(changes, ch)
				}
			}
		}

		if !dryRun {
			state.SuggestionClaimed = true
			state.LastVersion = version.Format()
			if err := saveAccountState(a, state); err != nil {
				return err
			}
			dirty = false
		}

		status, _, _, _ := h.buildStatusWith(ctx, a, state, sp, inv)
		resp = &pb.SetDeveloperToolsResponse{
			Status:   status,
			Changes:  changes,
			Warnings: warnings,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// RefreshOnStartup silently refreshes managed shell scripts/completions and
// unmodified managed skills whenever their capability is enabled. It never
// modifies user dotfiles or locally edited skills, and never creates
// <stateRoot>/account.lock when both capabilities are off.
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
	if !pre.TerminalEnabled && !pre.AgentsEnabled {
		return nil
	}
	return withAccountLock(ctx, a, func() error {
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		if !state.TerminalEnabled && !state.AgentsEnabled {
			return nil
		}

		now := h.cfg.Now()
		currentVersion := version.Format()
		skipGeneratorIfCurrent := state.LastVersion == currentVersion
		needSave := state.LastVersion != currentVersion

		if state.TerminalEnabled {
			sp := h.searchPath(a)
			inv := h.discoverShells(a, sp)
			if cliChanges, _, err := h.installCLI(a, &state, sp, nil, false, false, true, now); err == nil && len(cliChanges) > 0 {
				needSave = true
			}
			if shChanges, _, err := h.syncShellCompletions(ctx, a, &state, sp, inv, nil, false, false, false, skipGeneratorIfCurrent, now); err == nil && len(shChanges) > 0 {
				needSave = true
			}
		}

		if state.AgentsEnabled && len(state.EnabledSkills) > 0 {
			targets := h.configuredOrDiscoveredTargets(a, state)
			for _, target := range targets {
				dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
				if err != nil {
					continue
				}
				if err := validateDestinationPath(a, dir); err != nil {
					continue
				}
				_, _ = skills.SyncEnabled(dir, state.EnabledSkills, false)
			}
		}

		if !needSave {
			return nil
		}
		state.LastVersion = currentVersion
		return saveAccountState(a, state)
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
			state.applyWorkerState(plan.State)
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
// state.EnabledSkills in <stateRoot>/state.json whenever rawTargets is empty,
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
			if len(state.EnabledSkills) > 0 && h.targetsCoverConfigured(a, state, dirs, labels, rawTargets) {
				kept := make([]string, 0, len(state.EnabledSkills))
				for _, name := range state.EnabledSkills {
					if !removedNames[name] {
						kept = append(kept, name)
					}
				}
				if len(kept) != len(state.EnabledSkills) {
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
