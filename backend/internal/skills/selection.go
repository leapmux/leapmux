package skills

import (
	"encoding/json"
	"maps"
	"slices"
)

// ConfigureSelection changes which skills a Worker manages. Only an explicit
// uninstall requests removal of files that leave this selection.
func ConfigureSelection(previous WorkerState, enabled []string, targets []Target, autoSync bool) (WorkerState, error) {
	valid, err := validateSkillNames(enabled)
	if err != nil {
		return WorkerState{}, err
	}
	roots, err := validateTargetTokens(targets)
	if err != nil {
		return WorkerState{}, err
	}
	next := previous
	next.Enabled = append([]string{}, valid...)
	next.Targets = append([]Target{}, roots...)
	next.AutoSync = autoSync
	next.ResolvedRoots = maps.Clone(previous.ResolvedRoots)
	for key := range next.ResolvedRoots {
		if !slices.Contains(next.Targets, key) {
			delete(next.ResolvedRoots, key)
		}
	}
	return next, nil
}

func NewMarker(s Skill, hashes map[string]string) Marker {
	return Marker{Name: s.Name, ManagedBy: "leapmux", Version: BundledVersion(), ContentHash: s.ContentHash, Files: maps.Clone(hashes)}
}
func RecordBytes(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

type TargetWork struct {
	Target  Target
	Skills  []string
	Options Options
}
type ExplicitUpdate struct {
	State           WorkerState
	Remove, Install []TargetWork
}

func ReviewWorkerUpdate(previous WorkerState, home string, req WorkerStateUpdate) (ExplicitUpdate, error) {
	p, err := planWorkerStateUpdate(previous, home, req)
	if err != nil {
		return ExplicitUpdate{}, err
	}
	out := ExplicitUpdate{State: p.next}
	for _, step := range p.uninstallSteps {
		out.Remove = append(out.Remove, TargetWork{step.target, step.skills, step.opts})
	}
	for _, step := range p.syncSteps {
		out.Install = append(out.Install, TargetWork{step.target, step.skills, step.opts})
	}
	return out, nil
}
