package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/version"
)

func (h *Host) buildStatus(ctx context.Context, a Account, state AccountState) (*pb.DeveloperToolsStatus, map[string]string, map[string]shellTarget, map[string]skillTargetRef) {
	hostname, _ := os.Hostname()
	status := &pb.DeveloperToolsStatus{
		DestinationId: a.destinationID(),
		WorkerId:      h.cfg.WorkerID,
		Hostname:      hostname,
		Account:       a.Name,
		Os:            runtime.GOOS,
		Home:          a.Home,
	}

	if h.cfg.Ephemeral {
		reason := "Temporary SSH sessions cannot persist developer tools."
		status.Terminal = &pb.SetupCapabilityStatus{
			Capability:        pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			State:             pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE,
			Summary:           "Unavailable",
			UnavailableReason: reason,
		}
		status.Agents = &pb.SetupCapabilityStatus{
			Capability:        pb.SetupCapability_SETUP_CAPABILITY_AGENTS,
			State:             pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE,
			Summary:           "Unavailable",
			UnavailableReason: reason,
		}
		return status, nil, nil, nil
	}

	sp := h.searchPath(a)
	inv := h.discoverShells(a, sp)
	cliInsp := h.inspectCLI(a, state, sp)
	shellInsp := h.inspectShells(a, state, inv)
	agentsInsp := h.inspectAgents(ctx, a, state)

	termNotes := append([]*pb.SetupNote(nil), cliInsp.notes...)
	termNotes = append(termNotes, shellInsp.notes...)

	termState := pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF
	termSummary := "Off"
	termUnavailable := ""

	switch {
	case !cliInsp.sourceAvailable && !state.TerminalEnabled && cliInsp.installedCount == 0 && len(shellInsp.shells) == 0:
		termState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE
		termSummary = "Unavailable"
		termUnavailable = cliInsp.unavailableReason
	case !cliInsp.sourceAvailable && !state.TerminalEnabled && cliInsp.installedCount == 0:
		termState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE
		termSummary = "Unavailable"
		termUnavailable = cliInsp.unavailableReason
	case state.TerminalEnabled:
		termState = pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON
		var configuredLabels []string
		for _, sh := range shellInsp.shells {
			if sh.GetConfigured() {
				configuredLabels = append(configuredLabels, sh.GetLabel())
			}
		}
		if len(configuredLabels) > 0 {
			termSummary = "On (" + strings.Join(configuredLabels, ", ") + ")"
		} else {
			termSummary = "On"
		}
		if !cliInsp.sourceAvailable {
			termUnavailable = cliInsp.unavailableReason
		}
	}

	status.Terminal = &pb.SetupCapabilityStatus{
		Capability:        pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
		State:             termState,
		Summary:           termSummary,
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

		// Determine effective capability active flags for note validation.
		effectiveTerminal := state.TerminalEnabled
		if req.Terminal != nil {
			effectiveTerminal = req.GetTerminal()
		}
		effectiveAgents := state.AgentsEnabled
		if req.Agents != nil {
			effectiveAgents = req.GetAgents()
		}

		// Inspect current active resolvable notes to validate resolve_note_ids upfront.
		validationState := state
		validationState.TerminalEnabled = effectiveTerminal
		validationState.AgentsEnabled = effectiveAgents
		_, cliNotes, shellNotes, agentNotes := h.buildStatus(ctx, a, validationState)

		resolveIDs := make(map[string]bool, len(req.GetResolveNoteIds()))
		for _, id := range req.GetResolveNoteIds() {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				return fmt.Errorf("%w: empty note id", ErrInvalidArgument)
			}
			_, isCLI := cliNotes[trimmed]
			_, isShell := shellNotes[trimmed]
			_, isAgent := agentNotes[trimmed]
			if isCLI && !effectiveTerminal {
				return fmt.Errorf("%w: note %q is inactive while Terminal is off", ErrInvalidArgument, trimmed)
			}
			if isShell && !effectiveTerminal {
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

		dryRun := req.GetDryRun()
		force := req.GetForce()
		now := h.cfg.Now()

		dirty := false
		defer func() {
			if dirty && !dryRun {
				_ = saveAccountState(a, state)
			}
		}()

		if !dryRun {
			state.SuggestionClaimed = true
			state.LastVersion = version.Format()
			dirty = true
		}

		sp := h.searchPath(a)
		inv := h.discoverShells(a, sp)

		var changes []*pb.SetupPlannedChange
		var warnings []string

		// Apply Terminal changes or note resolutions.
		if req.Terminal != nil {
			if req.GetTerminal() {
				if !dryRun {
					state.TerminalEnabled = true
				}
				cliChanges, cliWarnings, err := h.installCLI(a, &state, sp, resolveIDs, force, dryRun, false, now)
				changes = append(changes, cliChanges...)
				warnings = append(warnings, cliWarnings...)
				if err != nil {
					return err
				}
				shChanges, shWarnings, err := h.syncShellCompletions(ctx, a, &state, sp, inv, resolveIDs, dryRun, true, now)
				changes = append(changes, shChanges...)
				warnings = append(warnings, shWarnings...)
				if err != nil {
					return err
				}
			} else {
				if !dryRun {
					state.TerminalEnabled = false
				}
				cliChanges, err := h.uninstallCLI(a, &state, dryRun)
				changes = append(changes, cliChanges...)
				if err != nil {
					return err
				}
				shChanges, err := h.removeShellCompletions(a, &state, inv, dryRun)
				changes = append(changes, shChanges...)
				if err != nil {
					return err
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
				if err != nil {
					return err
				}
			}
			if hasShellNote {
				shChanges, shWarnings, err := h.syncShellCompletions(ctx, a, &state, sp, inv, resolveIDs, dryRun, true, now)
				changes = append(changes, shChanges...)
				warnings = append(warnings, shWarnings...)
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
			} else {
				agChanges, err := h.removeAgents(a, &state, force, dryRun)
				changes = append(changes, agChanges...)
				if err != nil {
					return err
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
			if err := saveAccountState(a, state); err != nil {
				return err
			}
			dirty = false
		}

		status, _, _, _ := h.buildStatus(ctx, a, state)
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
		targets, err = skills.NormalizeTargets(req.GetTargets())
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
		}
	} else {
		targets = h.configuredOrDiscoveredTargets(a, state)
	}

	opts := skills.DiffOptions{SkipNotInstalled: !req.GetIncludeMissing()}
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
	return h.buildWorkerSkillsResponse(ctx, a, state.toWorkerState(), requestedTargets)
}

func (h *Host) buildWorkerSkillsResponse(ctx context.Context, a Account, ws skills.WorkerState, requestedTargets []string) (*pb.GetWorkerSkillsResponse, error) {
	inspected := ws.Targets
	if len(requestedTargets) > 0 {
		var err error
		inspected, err = skills.NormalizeTargets(requestedTargets)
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

	perTarget := make(map[skills.Target]map[string]skills.SkillStatus, len(inspected))
	for _, target := range inspected {
		dir, err := skills.UserTargetDir(a.Home, target, h.cfg.Getenv)
		if err != nil {
			return nil, err
		}
		rows, err := InspectSkillRoot(ctx, dir)
		if err != nil {
			return nil, err
		}
		byName := make(map[string]skills.SkillStatus, len(rows))
		for _, r := range rows {
			byName[r.Name] = r
		}
		perTarget[target] = byName
	}

	catalog := skills.Catalog()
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

// UpdateWorkerSkills atomically validates, executes, and persists a Worker
// Agent Skills update in <stateRoot>/state.json under the account lock.
func (h *Host) UpdateWorkerSkills(ctx context.Context, upd skills.WorkerStateUpdate, dryRun bool) (*pb.UpdateWorkerSkillsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return nil, err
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

		// Preflight all remove and install steps before mutating disk or state.
		var removeDirs []string
		for _, step := range plan.Remove {
			dir, err := skills.UserTargetDir(a.Home, step.Target, h.cfg.Getenv)
			if err != nil {
				return fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
			}
			removeDirs = append(removeDirs, dir)
			opts := step.Options
			opts.DryRun = true
			if _, err := skills.UninstallTargets([]string{dir}, step.Skills, opts); err != nil {
				return err
			}
		}
		var installDirs []string
		for _, step := range plan.Install {
			dir, err := skills.UserTargetDir(a.Home, step.Target, h.cfg.Getenv)
			if err != nil {
				return fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
			}
			installDirs = append(installDirs, dir)
			opts := step.Options
			opts.DryRun = true
			if _, err := skills.InstallTargets([]string{dir}, step.Skills, opts); err != nil {
				return err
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
			for _, outs := range results {
				for _, o := range outs {
					pbOutcomes = append(pbOutcomes, &pb.WorkerSkillOutcome{
						Name:   o.Name,
						Target: string(step.Target),
						Action: string(o.Action),
						Path:   o.Path,
					})
				}
			}
		}
		for i, step := range plan.Install {
			opts := step.Options
			opts.DryRun = dryRun
			results, err := skills.InstallTargets([]string{installDirs[i]}, step.Skills, opts)
			if err != nil {
				return err
			}
			for _, outs := range results {
				for _, o := range outs {
					pbOutcomes = append(pbOutcomes, &pb.WorkerSkillOutcome{
						Name:   o.Name,
						Target: string(step.Target),
						Action: string(o.Action),
						Path:   o.Path,
					})
				}
			}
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
// dirs. On non-dry-run uninstall when pruneEnabled is true, removed skills are
// pruned from state.EnabledSkills in <stateRoot>/state.json so RefreshOnStartup
// does not resurrect them.
func (h *Host) MutateLocalSkills(
	ctx context.Context,
	install bool,
	dirs []string,
	labels []string,
	pruneEnabled bool,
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

		if !install && !opts.DryRun && pruneEnabled && len(removedNames) > 0 {
			state, err := readAccountState(a)
			if err != nil {
				return err
			}
			if len(state.EnabledSkills) > 0 {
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
