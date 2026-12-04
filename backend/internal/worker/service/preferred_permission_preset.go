package service

import (
	"context"
	"errors"
	"maps"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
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
func (svc *Service) startAgentWithPermissionPreference(ctx context.Context, initial, baseline agent.Options, sink agent.ProviderServices) (map[string]string, *leapmuxv1.PermissionPreset, error) {
	preset := baseline.PreferredPermissionPreset
	baseline.PreferredPermissionPreset = nil
	// Some providers already request Smart by default. Their ordinary startup
	// can resolve the same selection without a second launch.
	if preset == nil || !samePermissionPresetAxes(preset, initial.Options, baseline.Options) ||
		agent.PermissionPresetMatches(preset.GetOptions(), baseline.Get) {
		confirmed, err := svc.startAgent(ctx, baseline, sink)
		return confirmed, nil, err
	}

	launch := svc.agentLauncher()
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
		return confirmed, nil, err
	}
	if err == nil {
		return confirmed, preset, nil
	}
	if !errors.Is(err, agent.ErrPermissionPresetUnavailable) || ctx.Err() != nil {
		return nil, nil, err
	}

	var refusedSession *agent.PermissionPresetSessionError
	errors.As(err, &refusedSession)
	row, err := svc.readOpenAgentForLaunch(baseline.AgentID)
	if err != nil {
		return nil, nil, err
	}
	baseline = applyDBSettingsToAgentOptions(svc.Agents.Registry(), baseline, &row)
	// If the provider already opened or forked a session before discovering a
	// refusal, keep that identity when starting with the ordinary settings.
	handle := storedResumeHandle(row)
	if handle == "" && refusedSession != nil {
		handle = refusedSession.ResumeHandle
	}
	if handle != "" {
		baseline.Session = agent.ResumeSession(handle)
	}
	// The rejected process must not publish a late settings refresh through
	// the source of the replacement.
	sink, err = svc.Output.NewRootSink(baseline.AgentID, baseline.AgentProvider)
	if err != nil {
		return nil, nil, err
	}
	confirmed, err = svc.startAgent(ctx, baseline, sink)
	return confirmed, nil, err
}
