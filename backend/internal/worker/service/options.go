package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/encoding/protojson"
)

// OptionMap is the agent's option id->value map -- the agents.options column, the proto
// Settings.Options map, the launch-option set, and a refresh delta are all this shape. It is an
// ALIAS for optionmap.Map, the leaf type both this layer and worker/agent share, so the
// clone-on-write + empty-value (delete-on-merge / drop-on-marshal) contract lives in ONE place
// (see the optionmap package doc) instead of being re-stated at each boundary.
type OptionMap = optionmap.Map

// parseOptions decodes the agents.options JSON column into an OptionMap, dropping empty values.
// Never nil.
func parseOptions(raw string) OptionMap { return optionmap.Parse(raw) }

// marshalOptions, mergeOptions, and resolveProviderDefaults are the canonical caller-facing
// spelling for the three OptionMap operations: callers (and tests) use these uniformly rather
// than mixing in the equivalent OptionMap methods, so there is one vocabulary to read. The
// wrappers also accept a bare map[string]string argument (assignable to OptionMap) without an
// explicit conversion, which the method form would force at every map-literal call site.

// marshalOptions encodes an OptionMap for the agents.options column (see optionmap.Map.Marshal).
func marshalOptions(options OptionMap) string { return options.Marshal() }

// mergeOptions overlays incoming onto current with the empty-deletes wire semantics (see
// optionmap.Map.Merge).
func mergeOptions(current, incoming OptionMap) OptionMap { return current.Merge(incoming) }

// resolveProviderDefaults returns a clone of options with missing well-known and provider-
// specific values filled: the model default, plus the provider's seed defaults (e.g. Codex's
// permission profile, collaboration mode and service tier). options is left untouched.
// It lives here, not on optionmap.Map, because filling defaults needs the worker/agent
// provider registry, which the leaf option-map package deliberately does not depend on.
//
// It never fills the effort: an absent effort is one that nobody chose, and the agent runs the
// level of its own configuration. The operator's default effort applies to a new agent only
// (resolveLaunchOptions), so it cannot refill an effort that the Worker cleared on a model
// switch (clearEffortUnsupportedByModel), and a stored EffortAuto always means that someone
// chose Auto.
func resolveProviderDefaults(registry *agent.Registry, options OptionMap, provider leapmuxv1.AgentProvider) OptionMap {
	out := options.Clone()
	if out[agent.OptionIDModel] == "" {
		out[agent.OptionIDModel] = registry.DefaultModel(provider)
	}
	// Provider-specific seed defaults, declared in the provider's registry entry so this layer
	// carries no per-provider branch.
	for id, def := range registry.ProviderOptionDefaults(provider) {
		if out[id] == "" {
			out[id] = def
		}
	}
	return out
}

// launchOptions is one launch decision in one value: the complete resolved option set,
// and the ids whose value came from the new-session safe defaults rather than from the
// request. The two travel together because a provider's launch fallback keys on the
// second -- Copilot may downgrade Assisted Approval only when LeapMux, not the user,
// chose it -- and deriving them apart let the set claim an id the conflict resolver had
// since overwritten.
type launchOptions struct {
	Options OptionMap
	// DefaultedIDs is never nil, so a caller can index it without a check.
	DefaultedIDs map[string]bool
}

// resolveLaunchOptions fills every default of a new agent and settles the provider's option
// conflicts. An explicit request value always beats a default, and a safe default applies only
// to a session opened without a resume handle.
//
// The operator's default effort (LEAPMUX_*_DEFAULT_EFFORT) fills an absent effort here, for
// any provider that registers one, and the agent row stores it like a chosen effort: a
// provider that manages its effort (Claude Code, Codex, Pi, native Copilot -- see
// Registry.ManagesEffort) launches with it, an ACP provider (Grok Build) has it written to the
// server's "effort" config option by applyStartupOptions, and OpenCode states it when it opens
// or resumes the session. Only a new agent takes it (see resolveProviderDefaults).
func resolveLaunchOptions(registry *agent.Registry, options OptionMap, provider leapmuxv1.AgentProvider, resumed bool) launchOptions {
	safeDefaults := registry.NewAgentOptionDefaults(provider)
	defaulted := map[string]bool{}
	resolved := options.Clone()
	if resolved[agent.OptionIDEffort] == "" {
		if env := registry.EffortEnvOverride(provider); env != "" {
			resolved[agent.OptionIDEffort] = env
		}
	}
	if !resumed {
		for id, value := range safeDefaults {
			if options[id] == "" {
				resolved[id] = value
				defaulted[id] = true
			}
		}
	}
	resolved = resolveProviderDefaults(registry, resolved, provider)
	if resolved[agent.OptionIDPermissionMode] == "" {
		resolved[agent.OptionIDPermissionMode] = registry.PermissionModeOrDefault(provider, "")
	}
	resolved = registry.Plugin(provider).ResolveOptionConflicts(resolved, options)
	// The conflict resolver can overwrite a safe default: a request for Copilot's Allow
	// All turns Assisted Approval off. The id then no longer describes a defaulted
	// value, so drop it -- a provider's launch fallback must not fire for a value the
	// user's own request produced.
	for id := range defaulted {
		if resolved[id] != safeDefaults[id] {
			delete(defaulted, id)
		}
	}
	return launchOptions{Options: resolved, DefaultedIDs: defaulted}
}

// defaultSourcedOptionIDs rebuilds the defaulted-id set from VALUES alone, for a launch
// that replays a stored option map rather than a request -- a restart, a clear-context
// relaunch, or a cold start. The agents.options column records what each axis IS, never
// where it came from, so an explicitly chosen value that happens to equal the safe
// default is indistinguishable here and counts as defaulted. That is deliberate: a
// provider whose CLI cannot accept the value then degrades, instead of leaving the tab
// with no process at all on every relaunch.
func defaultSourcedOptionIDs(registry *agent.Registry, options OptionMap, provider leapmuxv1.AgentProvider) map[string]bool {
	ids := map[string]bool{}
	for id, value := range registry.NewAgentOptionDefaults(provider) {
		if options[id] == value {
			ids[id] = true
		}
	}
	return ids
}

// sortedOptionKeys returns the sorted union of keys across the given maps.
func sortedOptionKeys(mapsToMerge ...OptionMap) []string {
	keys := make(map[string]struct{})
	for _, options := range mapsToMerge {
		for key := range options {
			keys[key] = struct{}{}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for key := range keys {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// loadOptions parses the persisted options JSON and fills in provider defaults.
func loadOptions(registry *agent.Registry, raw string, provider leapmuxv1.AgentProvider) OptionMap {
	return resolveProviderDefaults(registry, parseOptions(raw), provider)
}

// marshalOptionGroups serializes the option-group catalog for the agents.option_groups column.
// It returns an error rather than a TRUNCATED catalog when any group fails to marshal: a partial
// slice would never compare equal (optionGroupsEqual) to the full live catalog, so persisting it
// would churn the column on every push and silently hide the dropped group. Callers must skip the
// persist on error and keep the prior catalog (the next clean push re-persists a full one).
//
// NOTE: protojson.Marshal is intentionally NON-deterministic (it randomizes whitespace between
// runs), so the output must NOT be string-compared for change detection. The options-value CAS
// (PersistSettingsRefresh) compares marshalOptions output, which uses deterministic
// encoding/json; this proto-slice form is for storage only. A future "skip the option_groups
// write when unchanged" guard must diff the decoded slices (optionGroupsEqual / proto.Equal),
// not the marshaled strings, or it would churn every time.
func marshalOptionGroups(groups []*leapmuxv1.AvailableOptionGroup) (string, error) {
	if len(groups) == 0 {
		return "[]", nil
	}
	raw := make([]json.RawMessage, 0, len(groups))
	for _, g := range groups {
		b, err := protojson.Marshal(g)
		if err != nil {
			return "", fmt.Errorf("marshal AvailableOptionGroup %q: %w", g.GetId(), err)
		}
		raw = append(raw, b)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("marshal AvailableOptionGroup slice: %w", err)
	}
	return string(data), nil
}

// parseOptionGroups deserializes the agents.option_groups column. A single malformed group
// drops the WHOLE catalog (returns nil) rather than a truncated slice -- the all-or-nothing
// mirror of marshalOptionGroups, which errors rather than drop a group. A partial slice would
// be doubly harmful: the offline picker would silently omit a whole axis (a dropped group reads
// as "absent"), and it would never compare equal (optionGroupsEqual) to the full live catalog,
// churning the option_groups column on every status push. Returning nil instead falls back to
// the static reconstruction (structurally complete for the well-known axes) and lets the next
// clean live push re-persist a full catalog.
func parseOptionGroups(raw string) []*leapmuxv1.AvailableOptionGroup {
	if raw == "" || raw == "[]" {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		slog.Warn("invalid option_groups JSON", "error", err)
		return nil
	}
	groups := make([]*leapmuxv1.AvailableOptionGroup, 0, len(items))
	for _, item := range items {
		g := &leapmuxv1.AvailableOptionGroup{}
		if err := protojson.Unmarshal(item, g); err != nil {
			slog.Warn("invalid option_groups: dropping whole catalog on malformed group", "error", err)
			return nil
		}
		groups = append(groups, g)
	}
	return groups
}

// optionGroupsEqual reports whether two catalogs are equivalent, delegating to
// agent.OptionGroupSetEqualExact so this layer and the ACP layer share ONE definition of
// "unchanged catalog": keyed by group id (group order-INSENSITIVE) with option lists compared as
// sets (option order-insensitive), via proto.Equal per group. Used to decide whether a freshly-
// built live catalog differs from the persisted one before writing it back -- order-insensitive
// so a server re-sending the same groups/options in a different order doesn't churn the
// option_groups column, and proto.Equal is immune to the non-deterministic whitespace
// marshalOptionGroups (protojson) emits.
func optionGroupsEqual(a, b []*leapmuxv1.AvailableOptionGroup) bool {
	return agent.OptionGroupSetEqualExact(a, b)
}

// recordProviderOptionCatalog sanitizes and saves the latest live option-group
// catalog for provider on a best-effort basis so ListAvailableProviders can
// serve learned models and option axes before an agent starts.
func recordProviderOptionCatalog(ctx context.Context, queries *db.Queries, registry *agent.Registry, provider leapmuxv1.AgentProvider, groups []*leapmuxv1.AvailableOptionGroup) {
	if queries == nil || registry == nil || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || len(groups) == 0 {
		return
	}
	sanitized := registry.SanitizeProviderOptionCatalog(provider, groups)
	persistSanitizedProviderOptionCatalog(ctx, queries, provider, sanitized)
}

func persistSanitizedProviderOptionCatalog(ctx context.Context, queries *db.Queries, provider leapmuxv1.AgentProvider, sanitized []*leapmuxv1.AvailableOptionGroup) bool {
	if queries == nil || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || len(sanitized) == 0 {
		return false
	}
	catalog, err := marshalOptionGroups(sanitized)
	if err != nil || catalog == "" || catalog == "[]" {
		if err != nil {
			slog.Warn("failed to marshal provider option-group catalog", "provider", provider, "error", err)
		}
		return false
	}
	if err := queries.UpsertProviderOptionCatalog(ctx, db.UpsertProviderOptionCatalogParams{
		AgentProvider: provider,
		OptionGroups:  catalog,
	}); err != nil {
		slog.Warn("failed to persist provider option-group catalog", "provider", provider, "error", err)
		return false
	}
	return true
}

type cachedProviderCatalog struct {
	groups    []*leapmuxv1.AvailableOptionGroup
	updatedAt time.Time
}

func loadCachedProviderOptionCatalog(ctx context.Context, queries *db.Queries, provider leapmuxv1.AgentProvider) cachedProviderCatalog {
	if queries == nil || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return cachedProviderCatalog{}
	}
	row, err := queries.GetProviderOptionCatalog(ctx, provider)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("failed to load cached provider option catalog; falling back to static defaults", "provider", provider, "error", err)
		}
		return cachedProviderCatalog{}
	}
	if groups := parseOptionGroups(row.OptionGroups); len(groups) > 0 {
		return cachedProviderCatalog{
			groups:    groups,
			updatedAt: row.UpdatedAt.Time,
		}
	}
	return cachedProviderCatalog{}
}

func loadCachedProviderOptionCatalogs(ctx context.Context, queries *db.Queries) map[leapmuxv1.AgentProvider]cachedProviderCatalog {
	cached := map[leapmuxv1.AgentProvider]cachedProviderCatalog{}
	if queries == nil {
		return cached
	}
	rows, err := queries.ListProviderOptionCatalogs(ctx)
	if err != nil {
		slog.Warn("failed to load cached provider option catalogs; falling back to static defaults", "error", err)
		return cached
	}
	for _, row := range rows {
		if groups := parseOptionGroups(row.OptionGroups); len(groups) > 0 {
			cached[row.AgentProvider] = cachedProviderCatalog{
				groups:    groups,
				updatedAt: row.UpdatedAt.Time,
			}
		}
	}
	return cached
}
