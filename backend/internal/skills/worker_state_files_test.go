package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func saveWorkerState(dataDir string, st WorkerState) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("worker data directory is not configured")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create worker data directory: %w", err)
	}
	return writeJSONAtomic(filepath.Join(dataDir, WorkerStateFileName), normalizeWorkerState(st), 0o600)
}

// applyWorkerStateFilesForTest feeds the pure delta into the standalone
// filesystem fixture. Shipped Worker commands use the journal-backed writer.
func applyWorkerStateFilesForTest(dataDir, homeDir string, req WorkerStateUpdate) (WorkerState, []TargetOutcome, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(homeDir) == "" {
		return WorkerState{}, nil, errors.New("worker home or data directory is not configured")
	}
	prev, err := LoadWorkerState(dataDir)
	if err != nil {
		return WorkerState{}, nil, err
	}
	plan, err := planWorkerStateUpdate(prev, req)
	if err != nil {
		return WorkerState{}, nil, err
	}

	// Preflight every sync and uninstall target before mutating anything on
	// disk so a blocked target or strict conflict never causes partial writes
	// or premature removals.
	type plannedUninstall struct {
		dir   string
		step  targetOpStep
		plans []uninstallPlan
	}
	type plannedInstall struct {
		dir      string
		step     targetOpStep
		plans    []installPlan
		anyWrite bool
	}

	plannedInstalls := make([]plannedInstall, 0, len(plan.syncSteps))
	for _, step := range plan.syncSteps {
		dir, err := UserTargetDir(homeDir, step.target, func(string) string { return "" })
		if err != nil {
			return WorkerState{}, nil, fmt.Errorf("%w: %w", ErrInvalidWorkerStateUpdate, err)
		}
		plans, anyWrite, pErr := planInstall(dir, step.skills, step.opts)
		if pErr != nil {
			return WorkerState{}, nil, pErr
		}
		plannedInstalls = append(plannedInstalls, plannedInstall{dir: dir, step: step, plans: plans, anyWrite: anyWrite})
	}
	plannedUninstalls := make([]plannedUninstall, 0, len(plan.uninstallSteps))
	for _, step := range plan.uninstallSteps {
		dir, err := UserTargetDir(homeDir, step.target, func(string) string { return "" })
		if err != nil {
			return WorkerState{}, nil, fmt.Errorf("%w: %w", ErrInvalidWorkerStateUpdate, err)
		}
		plans, pErr := planUninstall(dir, step.skills, step.opts)
		if pErr != nil {
			return WorkerState{}, nil, pErr
		}
		plannedUninstalls = append(plannedUninstalls, plannedUninstall{dir: dir, step: step, plans: plans})
	}

	var outcomes []TargetOutcome
	uninstalled := false
	for _, pu := range plannedUninstalls {
		res, uErr := executeUninstall(pu.dir, pu.plans)
		if uErr != nil {
			return WorkerState{}, nil, uErr
		}
		for _, o := range res {
			outcomes = append(outcomes, TargetOutcome{
				Name:   o.Name,
				Target: pu.step.target,
				Action: o.Action,
				Path:   o.Path,
			})
		}
		uninstalled = true
	}

	for _, pi := range plannedInstalls {
		res, sErr := executeInstall(pi.dir, pi.plans, pi.anyWrite)
		if sErr != nil {
			if uninstalled {
				// Record the already-completed removals without persisting
				// failed additions so state matches disk.
				remaining := make([]string, 0, len(prev.Enabled))
				for _, name := range prev.Enabled {
					if !slices.Contains(plan.toUninstall, name) {
						remaining = append(remaining, name)
					}
				}
				partial := prev
				partial.Enabled = remaining
				if len(plan.removedTargets) > 0 {
					remainingTargets := make([]Target, 0, len(prev.Targets))
					for _, t := range prev.Targets {
						if !slices.Contains(plan.removedTargets, t) {
							remainingTargets = append(remainingTargets, t)
						}
					}
					partial.Targets = remainingTargets
				}
				_ = saveWorkerState(dataDir, partial)
			}
			return WorkerState{}, nil, sErr
		}
		for _, o := range res {
			outcomes = append(outcomes, TargetOutcome{
				Name:   o.Name,
				Target: pi.step.target,
				Action: o.Action,
				Path:   o.Path,
			})
		}
	}

	if err := saveWorkerState(dataDir, plan.next); err != nil {
		return WorkerState{}, nil, err
	}
	return normalizeWorkerState(plan.next), outcomes, nil
}
