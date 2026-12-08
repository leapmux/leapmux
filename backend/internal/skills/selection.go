package skills

import (
	"encoding/json"
	"maps"
)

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

func ReviewWorkerUpdate(previous WorkerState, req WorkerStateUpdate) (ExplicitUpdate, error) {
	p, err := planWorkerStateUpdate(previous, req)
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
