package service

import (
	"context"
	"errors"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type launchDefaultContext int

const (
	launchDefaultNewAgent launchDefaultContext = iota
	launchDefaultNewAutomation
)

func registerLaunchDefaultsHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, dispatchTracked, svc.handleSetLaunchDefaults)
}

func rawLaunchDefaultsIn(view accountstore.View) (*leapmuxv1.LaunchDefaults, string) {
	var (
		raw      *leapmuxv1.LaunchDefaults
		changeID string
	)
	if v, ok := view.Object(seal.LaunchDefaultsObjectID); ok && !v.Object.GetDeleted() {
		if defaults := v.Object.GetLaunchDefaults(); defaults != nil {
			raw = proto.CloneOf(defaults)
			changeID = v.ChangeID
		}
	}
	for _, change := range view.Waiting() {
		for _, v := range change.Versions {
			o := v.Object
			if o.GetObjectId() == seal.LaunchDefaultsObjectID && !o.GetDeleted() && (change.Confirmed || !view.IsKnown(seal.LaunchDefaultsObjectID)) {
				if defaults := o.GetLaunchDefaults(); defaults != nil {
					raw = proto.CloneOf(defaults)
					changeID = v.ChangeID
				}
			}
		}
	}
	return raw, changeID
}

func launchDefaultsIn(view accountstore.View) (*leapmuxv1.LaunchDefaults, string) {
	raw, changeID := rawLaunchDefaultsIn(view)
	return memory.NormalizeLaunchDefaults(raw), changeID
}

func defaultPermissionToPreset(v leapmuxv1.DefaultPermission) leapmuxv1.PermissionPresetKind {
	switch memory.NormalizeDefaultPermission(v) {
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART:
		return agent.PermissionPresetSmart
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS:
		return agent.PermissionPresetBypass
	default:
		return leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	}
}

// launchDefault returns the normalized account launch defaults for a new agent or Automation.
// A Worker that has no account store copy yet defaults to unset agent/model/effort and Smart permissions.
func (svc *Service) launchDefault(ctx context.Context, caller channel.Caller, kind launchDefaultContext) *leapmuxv1.LaunchDefault {
	var defaults *leapmuxv1.LaunchDefaults
	if svc.AccountStore != nil {
		if view, err := svc.AccountStore.View(ctx); err == nil {
			defaults, _ = launchDefaultsIn(view)
		}
	}
	defaults = memory.NormalizeLaunchDefaults(defaults)
	switch {
	case kind == launchDefaultNewAutomation:
		return defaults.GetNewAutomations()
	case len(caller.Agents) > 0:
		return defaults.GetOpenedByAgents()
	default:
		return defaults.GetNewTabs()
	}
}

func (svc *Service) lazyRoleWorker(ctx context.Context) func() roleWorker {
	var here *roleWorker
	return func() roleWorker {
		if here == nil {
			v := svc.roleWorkerHere(ctx)
			here = &v
		}
		return *here
	}
}

// resolveDefaultProvider returns def's provider when it is installed on this Worker, or UNSPECIFIED otherwise.
func resolveDefaultProvider(def *leapmuxv1.LaunchDefault, getHere func() roleWorker) leapmuxv1.AgentProvider {
	p := def.GetProvider()
	if p == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
	}
	if getHere().hasProgram(p) {
		return p
	}
	return leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
}

// applyDefaultModelAndEffort overlays def's model and effort onto options when the effective
// provider matches def.Provider, degrading gracefully when a cached catalog does not offer the
// default model or the effective model/provider does not support the default effort.
// roleOptions holds model/effort set by a role outside options (for Automations). defaultOptions
// lists option IDs that explicitly opt out of launch defaults. preloaded reuses a catalog loaded
// earlier for the same provider. Never mutates options.
func (svc *Service) applyDefaultModelAndEffort(
	ctx context.Context,
	def *leapmuxv1.LaunchDefault,
	provider leapmuxv1.AgentProvider,
	options map[string]string,
	roleOptions map[string]string,
	defaultOptions []string,
	preloaded *cachedProviderCatalog,
) (OptionMap, bool) {
	if def == nil || def.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || def.GetProvider() != provider {
		return options, false
	}
	needModel := options[agent.OptionIDModel] == "" && roleOptions[agent.OptionIDModel] == "" &&
		!slices.Contains(defaultOptions, agent.OptionIDModel) && def.GetModel() != ""
	needEffort := options[agent.OptionIDEffort] == "" && roleOptions[agent.OptionIDEffort] == "" &&
		!slices.Contains(defaultOptions, agent.OptionIDEffort) && def.GetEffort() != ""
	if !needModel && !needEffort {
		return options, false
	}
	registry := svc.Agents.Registry()
	if !needModel && !registry.KnownOptionIDs(provider)[agent.OptionIDEffort] {
		return options, false
	}
	var cached cachedProviderCatalog
	if preloaded != nil {
		cached = *preloaded
	} else {
		cached = loadCachedProviderOptionCatalog(ctx, svc.Queries, provider)
	}
	model, effort := registry.ResolveLaunchDefaultModelAndEffort(
		provider, cached.groups, options, roleOptions, defaultOptions, def.GetModel(), def.GetEffort(),
	)
	if model == "" && effort == "" {
		return options, false
	}
	out := OptionMap(options).Clone()
	if model != "" {
		out[agent.OptionIDModel] = model
	}
	if effort != "" {
		out[agent.OptionIDEffort] = effort
	}
	return out, true
}

func sendLaunchDefaultsError(sender channel.ResponseWriter, what string, err error) {
	if refusal, ok := errors.AsType[*memory.Refusal](err); ok {
		_ = sender.SendError(int32(refusal.Code), refusal.Text)
		return
	}
	sendAccountStoreError(sender, what, err)
}

func (svc *Service) handleSetLaunchDefaults(ctx context.Context, caller channel.Caller, r *leapmuxv1.SetLaunchDefaultsRequest, sender channel.ResponseWriter) {
	const what = "change the launch defaults"
	actor, _, _, err := svc.agentMemoryActor(ctx, caller)
	if err != nil {
		sendLaunchDefaultsError(sender, what, err)
		return
	}
	outcome, err := svc.changeMemoryAlwaysOn(ctx, caller, r.GetChangeId(), func(m memoryView) ([]*leapmuxv1.StoredObject, error) {
		return memory.SetLaunchDefaults(m.Model, actor, r.GetDefaults(), r.ExpectedChangeId)
	})
	if err != nil {
		sendLaunchDefaultsError(sender, what, err)
		return
	}
	if len(outcome.Versions) > 0 {
		noticeObjID := seal.MemoryObjectPrefix + memory.NoticeObjectID(memory.NoticeIDLaunchDefaults)
		hasExpected := false
		for _, v := range outcome.Versions {
			switch v.Object.GetObjectId() {
			case seal.LaunchDefaultsObjectID, noticeObjID:
				hasExpected = true
			default:
				sendInvalidArgument(sender, "this change ID belongs to another change")
				return
			}
		}
		if !hasExpected {
			sendInvalidArgument(sender, "this change ID belongs to another change")
			return
		}
	}
	view, err := svc.AccountStore.View(ctx)
	if err != nil {
		sendAccountStoreError(sender, "read the launch defaults", err)
		return
	}
	defaults, changeID := launchDefaultsIn(view)
	sendProtoResponse(sender, &leapmuxv1.SetLaunchDefaultsResponse{
		Defaults: defaults,
		ChangeId: changeID,
	})
}
