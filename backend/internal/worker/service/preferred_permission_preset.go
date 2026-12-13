package service

import (
	"context"
	"errors"
	"fmt"
	"maps"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// samePermissionPresetAxes checks whether an edit changed any axis the
// preference would select. The entire preference yields to such an edit.
func samePermissionPresetAxes(preset *leapmuxv1.PermissionPreset, before, after OptionMap) bool {
	for id := range preset.GetOptions() {
		if before[id] != after[id] {
			return false
		}
	}
	return true
}

// optionsWithPermissionPreference resolves the preset together with the
// provider's other settings. The baseline belongs to the caller.
func (svc *Service) optionsWithPermissionPreference(provider leapmuxv1.AgentProvider, options OptionMap, preset *leapmuxv1.PermissionPreset) OptionMap {
	return svc.Agents.Registry().Plugin(provider).ResolveOptionConflicts(options.Clone(), maps.Clone(preset.GetOptions()))
}

// startAgentWithPermissionPreference attempts the complete preset. The
// baseline stays on the row throughout startup, so a refusal can use it even
// after a Worker restart. The Manager confirms the complete preset before it
// registers the provider and makes it available to the input queue.
func (svc *Service) startAgentWithPermissionPreference(ctx context.Context, initial, baseline agent.Options, sink agent.ProviderServices, launch agentLauncher) (map[string]string, *leapmuxv1.PermissionPreset, agent.SessionInit, error) {
	preset := baseline.PreferredPermissionPreset
	baseline.PreferredPermissionPreset = nil
	// Some providers already request Smart by default. Their ordinary startup
	// can resolve the same selection without a second launch.
	if preset == nil || !samePermissionPresetAxes(preset, initial.Options, baseline.Options) ||
		agent.PermissionPresetMatches(preset.GetOptions(), baseline.Get) {
		confirmed, err := svc.startAgentWithTurnReset(ctx, baseline, sink, launch)
		return confirmed, nil, baseline.Session, err
	}

	attempted := false
	confirmed, err := svc.startAgentWithTurnReset(ctx, baseline, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		// An explicit pending selection can arrive after the startup phase read
		// the row. startAgentWithTurnReset resolves it before invoking the launch.
		if opts.RequiredPermissionPreset != nil {
			return launch(ctx, opts, sink)
		}
		attempted = true
		opts.RequiredPermissionPreset = preset
		opts.Options = svc.optionsWithPermissionPreference(opts.AgentProvider, opts.Options, preset)
		opts.NewSessionDefaultOptionIDs = maps.Clone(opts.NewSessionDefaultOptionIDs)
		for id := range preset.GetOptions() {
			delete(opts.NewSessionDefaultOptionIDs, id)
		}
		return launch(ctx, opts, sink)
	})
	if !attempted {
		return confirmed, nil, baseline.Session, err
	}
	if err == nil {
		return confirmed, preset, baseline.Session, nil
	}
	if !errors.Is(err, agent.ErrPermissionPresetUnavailable) {
		return nil, nil, baseline.Session, err
	}

	var refusedSession *agent.PermissionPresetSessionError
	errors.As(err, &refusedSession)
	if ctx.Err() != nil && (refusedSession == nil || refusedSession.ResumeHandle == "") {
		return nil, nil, baseline.Session, err
	}
	row, checkpointErr := svc.checkpointPermissionFallback(baseline.AgentID, refusedSession)
	if checkpointErr != nil {
		return nil, nil, baseline.Session, checkpointErr
	}
	if ctx.Err() != nil {
		return nil, nil, baseline.Session, err
	}
	baseline = applyDBSettingsToAgentOptions(svc.Agents.Registry(), baseline, &row)
	// If the provider already opened or forked a session before discovering a
	// refusal, keep that identity when starting with the ordinary settings.
	handle := storedResumeHandle(row)
	if handle != "" {
		baseline.Session = agent.ResumeSession(handle)
	}
	// The rejected process must not publish a late settings refresh through
	// the source of the replacement.
	sink, err = svc.Output.NewRootSink(baseline.AgentID, baseline.AgentProvider)
	if err != nil {
		return nil, nil, baseline.Session, err
	}
	confirmed, err = svc.startAgentWithTurnReset(ctx, baseline, sink, launch)
	return confirmed, nil, baseline.Session, err
}

// Commit the rejected attempt's identity before the replacement starts.
// Creation recovery can then resume the same conversation after an interruption.
func (svc *Service) checkpointPermissionFallback(agentID string, rejected *agent.PermissionPresetSessionError) (db.Agent, error) {
	unlock := svc.Agents.LockAgent(agentID)
	defer unlock()
	row, err := svc.readOpenAgentForLaunch(agentID)
	if err != nil || storedResumeHandle(row) != "" || rejected == nil || rejected.ResumeHandle == "" {
		return row, err
	}
	if err := svc.Queries.UpdateAgentSessionID(bgCtx(), db.UpdateAgentSessionIDParams{
		ID: agentID, AgentSessionID: rejected.ResumeHandle,
	}); err != nil {
		return row, fmt.Errorf("checkpoint the native session before permission fallback: %w", err)
	}
	row.AgentSessionID = rejected.ResumeHandle
	return row, nil
}
