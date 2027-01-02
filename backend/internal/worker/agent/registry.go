package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// StartFunc starts one agent of a provider.
type StartFunc func(ctx context.Context, opts Options, sink ProviderServices) (Agent, error)

// CatalogProbe holds the result of probing a provider's live option-group
// catalog. SignIn is valid even when the probe returns an error; UNSPECIFIED
// means the provider did not report its sign-in state.
type CatalogProbe struct {
	OptionGroups []*leapmuxv1.AvailableOptionGroup
	SignIn       leapmuxv1.AgentSignInState
	Cached       bool
}

// CatalogProbeFunc discovers a provider's live option-group catalog without
// leaving a persistent session behind.
type CatalogProbeFunc func(ctx context.Context, opts Options, services ProviderServices) (CatalogProbe, error)

// Lookup is the resolved command details from a provider's Locator.
type Lookup = launch.Lookup

// Installation describes the installed version of one provider.
type Installation struct {
	Version    string
	VersionErr error
}

// InstallationFunc inspects one provider's installed version using the lookup
// resolved during discovery.
type InstallationFunc func(ctx context.Context, opts Options, lookup Lookup) Installation

// SignInFunc reports whether one provider has an active account without
// starting a session.
type SignInFunc func(ctx context.Context, opts Options) (leapmuxv1.AgentSignInState, error)

// ForkSupport describes native history forks. A running provider can also
// withdraw support for a particular session through ForkCapable.
type ForkSupport struct {
	ActiveSource, StoredSource      bool
	DifferentDirectory, NewWorktree bool
	RequiresCompletedTurn           bool
}

// DirectorySupport reports the operations that can carry additional roots.
// CheckAtStart requires verification by the running provider.
// NoCommaOrOuterSpace rejects paths containing commas or surrounding whitespace
// for providers whose CLI flag splits comma-separated lists.
type DirectorySupport struct {
	Fresh, Resume, Fork, CheckAtStart, NoCommaOrOuterSpace bool
}

// Validate rejects unsupported grants before publication and again on process restart.
func (s DirectorySupport) Validate(kind SessionInitKind, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	supported := (kind == SessionInitFresh && s.Fresh) ||
		(kind == SessionInitResume && s.Resume) ||
		(kind == SessionInitFork && s.Fork)
	if !supported {
		return errors.New("the selected provider does not support additional directories for this launch")
	}
	if s.NoCommaOrOuterSpace {
		for _, dir := range dirs {
			if strings.Contains(dir, ",") || strings.TrimSpace(dir) != dir {
				return errors.New("this provider cannot preserve an additional directory with commas or surrounding whitespace")
			}
		}
	}
	return nil
}

// IncludeDirectoryArgs validates comma/outer-whitespace constraints and appends
// repeated `--include-directories` flag pairs for providers that split comma lists.
func IncludeDirectoryArgs(provider string, dirs []string) ([]string, error) {
	if len(dirs) == 0 {
		return nil, nil
	}
	args := make([]string, 0, len(dirs)*2)
	for _, dir := range dirs {
		if strings.Contains(dir, ",") || strings.TrimSpace(dir) != dir {
			return nil, fmt.Errorf("%s cannot preserve an additional directory with commas or surrounding whitespace", provider)
		}
		args = append(args, "--include-directories", dir)
	}
	return args, nil
}

// MemoryStart says how a new session of a program gets the start text of the shared memory.
type MemoryStart int

const (
	// MemoryStartWithInput: with the first input. The program has no place for the text, or its
	// place replaces something of the user.
	MemoryStartWithInput MemoryStart = iota + 1
	// MemoryStartNative: in the system prompt, with Options.MemoryStartText and with the argument of
	// ClearContext.
	MemoryStartNative
)

// MemorySupport says how a program gets the shared memory.
type MemorySupport struct {
	// StartText has no default, so a new provider must decide.
	StartText MemoryStart
	// KeepsBlocks: the program keeps the block of each input also after a compaction.
	KeepsBlocks bool
}

// Registration is everything the worker knows about one provider before any of
// its agents runs: how to find and start its program, its wire-format plugin, its
// static catalog, and its option policy. Each provider states one Registration,
// and NewRegistry collects them; nothing mutates a Registration after that.
type Registration struct {
	SharedGateway GatewayOperator
	Memory        MemorySupport
	// OwnMemory is the memory that the program has without LeapMux.
	OwnMemory   OwnMemory
	Fork        ForkSupport
	Directories DirectorySupport
	// ShutdownGrace permits the native relay to drain before forced process cleanup.
	// Zero selects the common process grace.
	ShutdownGrace time.Duration
	// Provider is the enum value the Registration answers for.
	Provider leapmuxv1.AgentProvider
	// Plugin is the provider's stateless wire-format plugin.
	Plugin Provider
	// Start starts one agent of the provider.
	Start StartFunc
	// SideQuestionOptions selects the source settings that a native read-only
	// launch may reuse. Nil means the adapter cannot enforce that launch.
	SideQuestionOptions func(baseOptions map[string]string) map[string]string
	// SideQuestionReady checks the installed program and credentials for
	// discovery. Startup still confirms the effective native permissions.
	SideQuestionReady func(context.Context) bool
	// ProbeCatalog discovers the provider's live option-group catalog without
	// leaving a persistent session behind. Every registered provider must supply this probe.
	ProbeCatalog CatalogProbeFunc
	// InspectInstallation inspects the provider's installed program and version.
	InspectInstallation InstallationFunc
	// CheckSignIn reports the provider's sign-in state without opening a session.
	// Nil when ProbeCatalog reports the sign-in state.
	CheckSignIn SignInFunc
	// CredentialVariables lists the environment variables whose presence the
	// diagnostic reports and whose values it redacts.
	CredentialVariables []string
	// RedactVariables lists additional environment variables whose values the
	// diagnostic redacts without reporting their presence in the UI or CLI.
	RedactVariables []string
	// UntrustFolder takes a folder out of the program's own list of trusted folders. The Worker calls it directly before
	// it deletes the folder, when no agent works there any more. nil for a program whose list gets no entry for each
	// worktree.
	UntrustFolder func(ctx context.Context, opts Options, folder string) error
	// StaticCatalogOnly marks a provider whose option catalog is entirely
	// static (no live models or options to probe on demand).
	StaticCatalogOnly bool
	// Locator supplies a shared candidate list or resolver for availability and launch.
	Locator launch.Locator
	// DefaultModels is the static model catalog served before a running agent
	// reports its own. nil for a provider whose catalog is always discovered.
	DefaultModels []*ModelInfo
	// OptionGroups are the static option-group templates (the secondary
	// permission-mode or primary-agent axis, Codex's permission-profile axis).
	OptionGroups []*leapmuxv1.AvailableOptionGroup
	// ModelSubGroups builds the model-dependent sub_groups carried on each model
	// option (nil selects EffortSubGroups; Claude supplies its own to also emit the
	// per-model extended-thinking group). Used by the manager's static fallback
	// so a restarting agent's groups still carry every model's dependent groups.
	ModelSubGroups ModelSubGroupsFunc
	// NormalizeModelID canonicalizes a model id into the provider's alias space (e.g.
	// Claude's "claude-opus-4-8" -> "opus[1m]"). nil leaves the id unchanged. Registry.NormalizeModelID (the offline-label path) reads it, and the
	// provider hands the same function to its live agent, so the two can't drift.
	NormalizeModelID func(string) string
	// LaunchEffort reports the effort the provider requests at startup.
	// An empty result means the provider omits a requested level. A nil
	// function leaves the choice to the running program.
	LaunchEffort func(model, effort string) string
	// AdditionalOptionIDs lists the option-group ids this provider can carry BEYOND the
	// universal "model" axis and the static OptionGroups templates (the secondary
	// permission-mode/primary-agent axis): the well-known "effort" axis where the
	// provider has one, Codex's permission-profile/collaboration/service-tier options,
	// Pi's pi_provider, and the server-driven ACP config options each family exposes
	// (Devin's thought_level).
	// Together with "model" and OptionGroups they form KnownOptionIDs -- the static
	// allowlist UpdateAgentSettings validates an incoming options map against, so a
	// foreign axis the provider can't apply is dropped instead of persisting a
	// phantom key and emitting a misleading settings_changed notification.
	AdditionalOptionIDs []string
	// EffortOptionID is the option that holds the reasoning effort. Empty selects OptionIDEffort. A provider whose
	// server reports the effort as its own option states the ID of that option. Registry.EffortOptionID reads it.
	EffortOptionID string
	// PersistedOnlyOptionIDs lists option ids the provider persists but NEVER
	// surfaces as a group -- Pi's pi_provider (the underlying LLM provider behind a model
	// id). They are a SUBSET of the known ids (folded into KnownOptionIDs below) but, unlike
	// every other axis, their absence from a confirmed catalog is by design, not orphaning:
	// confirmedOptions preserves them from the base instead of reconciling them away.
	PersistedOnlyOptionIDs []string
	// ProviderOptionDefaults seeds provider-specific option values (id->default) into a fresh
	// agent's launch options beyond model/effort -- e.g. Codex's permission-profile /
	// collaboration / service-tier defaults. resolveProviderDefaults stamps these
	// uniformly for every provider, so a new provider declares its seeds here rather
	// than the service layer growing a per-provider branch.
	ProviderOptionDefaults map[string]string
	// PermissionDefaults holds this provider's two permission-policy answers in one
	// place, so a reader sees both at once and neither can be changed alone.
	PermissionDefaults PermissionDefaults
	// PermissionPresets states the standard permission presets that the provider
	// offers. The Worker publishes them in AgentInfo, and it adds one to the
	// options of an OpenAgent or UpdateAgentSettings request that asks for it.
	// nil for a provider that offers none.
	PermissionPresets PermissionPresets
	// ManagesEffort marks a provider whose effort tiers depend on the MODEL although
	// DefaultModels carries none to read them from. Native Copilot is the one: its
	// account decides which models exist, so it reads the catalog -- and each model's
	// reasoning-effort list -- from the open session. Without this flag
	// Registry.ManagesEffort answers from DefaultModels alone, and a nil catalog reads
	// as "this provider has no per-model effort".
	ManagesEffort bool
	// FixedPermissionModes marks a provider whose permission-mode enum LeapMux
	// states itself, completely, so ValidateLaunchOptions may reject a value the
	// static group omits. An ACP provider DISCOVERS its modes from the daemon, and
	// its static group is only a seed, so validating against that seed would refuse
	// a mode the daemon really offers.
	//
	// It is a SEPARATE flag from ManagesEffort on purpose. The two answered one
	// question for as long as the same providers happened to give the same answer,
	// and the moment native Copilot set ManagesEffort -- for its model-dependent
	// effort catalog alone -- it silently gained permission-mode validation
	// authority as well. NewRegistry refuses the flag on a provider with no static
	// permission-mode group, because there would be nothing to validate against.
	FixedPermissionModes bool
	// IsPermissionMode recognizes a launch mode independently of live
	// availability when a provider can confirm only a subset at runtime.
	IsPermissionMode func(string) bool
	// ModelCatalogProvider is the provider in the model catalog that sells every
	// model of this agent, such as "github-copilot". Its prices and its context
	// windows differ from those of the vendors. "" for an agent that uses the
	// vendors, or a provider that the user selects.
	ModelCatalogProvider string
	// EnvModelKey specifies the operator's default-model variable, e.g.
	// "LEAPMUX_CLAUDE_DEFAULT_MODEL". "" for a provider that honors none.
	EnvModelKey string
	// EnvEffortKey specifies the operator's default-effort variable, e.g.
	// "LEAPMUX_CLAUDE_DEFAULT_EFFORT". "" for a provider that honors none.
	EnvEffortKey string
	// AgentDir states the private directory of each agent of the provider: the
	// prefix of its name, the socket that the provider binds in it, and the hook
	// that ends what a stale one records. nil for a provider whose agents keep
	// no private files. At its start the worker sweeps the directories that
	// ended workers left, for every provider that states one, and an agent
	// creates its own through Options.AgentDirs with the same spec.
	AgentDir *agentdir.Spec
}

// PermissionDefaults is a provider's complete permission-policy declaration: what a NEW
// session asks for, and what a session that stored nothing falls back to.
//
// Keep both in one declaration. A fallback that disagrees with the new-session
// policy could disable prompts when the Worker resumes a session.
//
// They stay two FIELDS because they are genuinely two values: Claude asks for Auto Mode
// but falls back to Default, since a CLI that cannot enter Auto must still start.
type PermissionDefaults struct {
	// NewSession is the option id->value set stamped only into a session opened WITHOUT a
	// resume handle. It is a map because a provider may stamp more than one axis; every
	// provider that declares one today states its permission mode alone.
	NewSession map[string]string
	// Fallback is the permission mode for a session that carries no stored one -- a
	// resume, a relaunch, or a row written before the axis existed. "" means the provider
	// has no permission-mode axis at all, and the option is left unset.
	Fallback string
}

// DefaultModel returns the provider's default model id: the operator's override
// in EnvModelKey when it is set, else the catalog entry marked IsDefault, else
// the first catalog entry. "" for a provider with neither.
func (r Registration) DefaultModel() string {
	if env := r.defaultModelEnvOverride(); env != "" {
		return env
	}
	for _, m := range r.DefaultModels {
		if m.IsDefault {
			return m.Id
		}
	}
	if len(r.DefaultModels) > 0 {
		return r.DefaultModels[0].Id
	}
	return ""
}

// defaultModelEnvOverride returns the value of EnvModelKey, or "" when the
// provider honors no such variable or the operator did not set it.
func (r Registration) defaultModelEnvOverride() string {
	if r.EnvModelKey == "" {
		return ""
	}
	return os.Getenv(r.EnvModelKey)
}

// Registry holds one Registration for each provider the worker supports. It is
// immutable: NewRegistry builds it, and every method only reads it, so one
// Registry serves every goroutine without a lock.
//
// The Manager that starts agents carries the Registry every other caller reads,
// so the wiring is a constructor argument and not package state. A caller cannot
// read a registry nobody filled.
type Registry struct {
	byProvider map[leapmuxv1.AgentProvider]Registration
	// providers lists the registered providers in enum order.
	providers []leapmuxv1.AgentProvider
}

// NewRegistry builds a Registry from one Registration for each provider. It
// refuses a Registration that could not serve a provider:
//
//   - a Provider that is UNSPECIFIED or not an AgentProvider value;
//   - a second Registration for the same Provider;
//   - a nil Plugin or a nil Start;
//   - a Locator that states no way, or two ways, to find the program;
//   - FixedPermissionModes without a static permission-mode group;
//   - an EffortOptionID that is no option of the provider;
//   - a permission preset that validatePermissionPresets refuses;
//   - an AgentDir that agentdir.Spec.Validate refuses, and two AgentDir specs
//     with one prefix.
//
// A nil ModelSubGroups selects EffortSubGroups.
func NewRegistry(regs ...Registration) (*Registry, error) {
	r := &Registry{byProvider: make(map[leapmuxv1.AgentProvider]Registration, len(regs))}
	var errs []error
	for _, reg := range regs {
		if err := validateRegistration(reg); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := r.byProvider[reg.Provider]; dup {
			errs = append(errs, fmt.Errorf("provider %v: registered twice", reg.Provider))
			continue
		}
		if reg.ModelSubGroups == nil {
			reg.ModelSubGroups = EffortSubGroups
		}
		reg.PermissionPresets = reg.PermissionPresets.clone()
		r.byProvider[reg.Provider] = reg
		r.providers = append(r.providers, reg.Provider)
	}
	slices.Sort(r.providers)
	// Each spec is valid by now, so this reports two specs with one prefix.
	if err := agentdir.ValidateSpecs(r.AgentDirSpecs()); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return r, nil
}

func validateRegistration(reg Registration) error {
	if _, known := leapmuxv1.AgentProvider_name[int32(reg.Provider)]; !known || reg.Provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return fmt.Errorf("provider %v: not a registrable provider", reg.Provider)
	}
	var errs []error
	if isNilProvider(reg.Plugin) {
		errs = append(errs, errors.New("nil Plugin"))
	}
	if reg.Start == nil {
		errs = append(errs, errors.New("nil Start"))
	}
	if !reg.Locator.Valid() {
		errs = append(errs, errors.New("the Locator states no single way to find the program"))
	}
	if reg.FixedPermissionModes && optionids.GroupByID(reg.OptionGroups, OptionIDPermissionMode) == nil {
		errs = append(errs, errors.New("FixedPermissionModes with no static permission-mode group"))
	}
	if reg.EffortOptionID != "" && !reg.knownOptionIDs()[reg.EffortOptionID] {
		errs = append(errs, fmt.Errorf("the effort option %q is no option of the provider", reg.EffortOptionID))
	}
	if err := validatePermissionPresets(reg.PermissionPresets, reg.knownOptionIDs(), reg.OptionGroups, reg.FixedPermissionModes); err != nil {
		errs = append(errs, err)
	}
	if reg.AgentDir != nil {
		if err := reg.AgentDir.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("provider %v: %w", reg.Provider, errors.Join(errs...))
	}
	return nil
}

// isNilProvider also detects a typed nil inside the Provider interface.
// Such a value passes an interface nil check but must not serve as a plugin.
func isNilProvider(plugin Provider) bool {
	if plugin == nil {
		return true
	}
	value := reflect.ValueOf(plugin)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// Providers returns the registered providers in enum order. The caller owns the
// returned slice.
func (r *Registry) Providers() []leapmuxv1.AgentProvider {
	return slices.Clone(r.providers)
}

// AgentDirSpecs returns the agent directory spec of each provider that states
// one, in enum order.
func (r *Registry) AgentDirSpecs() []agentdir.Spec {
	var specs []agentdir.Spec
	for _, provider := range r.providers {
		if spec := r.byProvider[provider].AgentDir; spec != nil {
			specs = append(specs, *spec)
		}
	}
	return specs
}

// ForkSupport returns a value copy without cloning unrelated permission presets.
func (r *Registry) ForkSupport(provider leapmuxv1.AgentProvider) ForkSupport {
	return r.byProvider[provider].Fork
}

func (r *Registry) SupportsSideQuestion(provider leapmuxv1.AgentProvider) bool {
	return r.byProvider[provider].SideQuestionOptions != nil
}

func (r *Registry) SideQuestionOptions(provider leapmuxv1.AgentProvider, baseOptions map[string]string) map[string]string {
	build := r.byProvider[provider].SideQuestionOptions
	if build == nil {
		return nil
	}
	return build(baseOptions)
}

// Registration returns the provider's Registration and whether it has one.
func (r *Registry) Registration(provider leapmuxv1.AgentProvider) (Registration, bool) {
	reg, ok := r.byProvider[provider]
	reg.PermissionPresets = reg.PermissionPresets.clone()
	return reg, ok
}

// Plugin returns the provider's wire-format plugin. A provider with no
// Registration -- only UNSPECIFIED reaches here, because a request that omits the
// field is resolved through ProviderOrDefault first -- gets ProviderDefaults,
// which answers every question with the neutral default.
func (r *Registry) Plugin(provider leapmuxv1.AgentProvider) Provider {
	if reg, ok := r.byProvider[provider]; ok {
		return reg.Plugin
	}
	return ProviderDefaults{}
}

// IsInterrupt reports whether content is an interrupt frame in the wire format
// used by provider. Unknown providers and unparseable payloads both return false.
func (r *Registry) IsInterrupt(provider leapmuxv1.AgentProvider, content string) bool {
	return r.Plugin(provider).IsInterrupt(content)
}

// PermissionModeStoredSentinel is the literal an OLDER agents.options row can carry for a
// provider that never had a mode named "default". It is a cross-provider DB value, so it
// is spelled here and NOT as contracts.ClaudeModeDefault: that constant means Claude
// Code's own Default mode, and reading it while deciding about a Codex or ZCode row would
// claim Claude's vocabulary governs a provider that never used it. The two strings
// coincide, and that coincidence is not a shared meaning.
const PermissionModeStoredSentinel = "default"

// PermissionModeOrDefault normalizes an empty permission mode to the
// provider-native default. It also treats the historical DB schema default
// "default" as unset for providers whose native default is different.
func (r *Registry) PermissionModeOrDefault(provider leapmuxv1.AgentProvider, mode string) string {
	defaultMode := r.FallbackPermissionMode(provider)
	if mode == "" {
		return defaultMode
	}
	if mode == PermissionModeStoredSentinel && defaultMode != "" && defaultMode != PermissionModeStoredSentinel {
		return defaultMode
	}
	return mode
}

// HasFixedPermissionModes reports whether ValidateLaunchOptions may reject a
// permission mode for this provider. See Registration.FixedPermissionModes.
func (r *Registry) HasFixedPermissionModes(provider leapmuxv1.AgentProvider) bool {
	return r.byProvider[provider].FixedPermissionModes
}

// PersistedOnlyOptionIDs returns the set of option ids the provider persists but never
// surfaces as a group, so confirmedOptions preserves them from the base rather than
// reconciling them away when the running agent's catalog omits them.
func (r *Registry) PersistedOnlyOptionIDs(provider leapmuxv1.AgentProvider) map[string]bool {
	ids := map[string]bool{}
	for _, id := range r.byProvider[provider].PersistedOnlyOptionIDs {
		ids[id] = true
	}
	return ids
}

// NewAgentOptionDefaults returns the safe option values for a new session.
// The returned map is shared and read-only.
func (r *Registry) NewAgentOptionDefaults(provider leapmuxv1.AgentProvider) map[string]string {
	return r.byProvider[provider].PermissionDefaults.NewSession
}

// FallbackPermissionMode returns the mode a session with no stored one takes, or "" for a
// provider with no permission-mode axis.
func (r *Registry) FallbackPermissionMode(provider leapmuxv1.AgentProvider) string {
	return r.byProvider[provider].PermissionDefaults.Fallback
}

// ProviderOptionDefaults returns the provider-specific seed option values (id->default)
// for a fresh agent, or nil when the provider declares none. resolveProviderDefaults
// stamps these uniformly so the service layer carries no per-provider branch.
//
// The returned map is the Registration's own (shared across every agent of this provider)
// and is READ-ONLY: callers must not mutate it (resolveProviderDefaults only ranges over it).
// Unlike KnownOptionIDs, which builds a fresh map, this hands out the live map to avoid an
// allocation on every loadOptions; a mutating caller would corrupt the defaults for all
// subsequent agents.
func (r *Registry) ProviderOptionDefaults(provider leapmuxv1.AgentProvider) map[string]string {
	return r.byProvider[provider].ProviderOptionDefaults
}

// KnownOptionIDs returns the complete static allowlist of option-group ids a provider
// can legitimately carry in its options map: the universal "model" axis, the static
// OptionGroups templates (the secondary permission-mode/primary-agent axis), the
// provider's declared AdditionalOptionIDs (effort where applicable, Codex options, the ACP
// server config options), and its PersistedOnlyOptionIDs (Pi's pi_provider). It is the
// not-running floor UpdateAgentSettings validates against; for a running or previously-run
// agent the caller additionally unions in the live/persisted catalog, so a newly
// server-reported config option is accepted even before it is added here. An unknown provider
// yields just {"model"}.
func (r *Registry) KnownOptionIDs(provider leapmuxv1.AgentProvider) map[string]bool {
	reg, ok := r.byProvider[provider]
	if !ok {
		return map[string]bool{OptionIDModel: true}
	}
	return reg.knownOptionIDs()
}

// knownOptionIDs returns the static allowlist of Registry.KnownOptionIDs for
// this Registration, in a new map.
func (reg Registration) knownOptionIDs() map[string]bool {
	ids := map[string]bool{OptionIDModel: true}
	for _, g := range reg.OptionGroups {
		ids[g.GetId()] = true
	}
	for _, id := range reg.AdditionalOptionIDs {
		ids[id] = true
	}
	for _, id := range reg.PersistedOnlyOptionIDs {
		ids[id] = true
	}
	return ids
}

// DefaultModelEnvOverride returns the value of the provider's
// LEAPMUX_*_DEFAULT_MODEL environment variable, or "" if unset. It is the
// explicit operator override that takes precedence over both a CLI-reported
// default and the static catalog's preferred model (see defaultModelIDForList).
func (r *Registry) DefaultModelEnvOverride(provider leapmuxv1.AgentProvider) string {
	return r.byProvider[provider].defaultModelEnvOverride()
}

// DefaultModel returns the default model ID for a provider, checking the
// provider's environment variable first, then falling back to the model
// marked IsDefault in the registered model list. "" for an unknown provider.
func (r *Registry) DefaultModel(provider leapmuxv1.AgentProvider) string {
	return r.byProvider[provider].DefaultModel()
}

// ModelCatalogProvider returns the provider in the model catalog that sells
// every model of an agent, or "".
func (r *Registry) ModelCatalogProvider(provider leapmuxv1.AgentProvider) string {
	return r.byProvider[provider].ModelCatalogProvider
}

// NormalizeModelID canonicalizes a provider's model id into the alias space the
// provider stores and compares against, so two spellings of the same model -- e.g.
// the CLI's fully-qualified "claude-opus-4-8[1m]" and the alias "opus[1m]" -- compare
// equal. Providers without an alias space return the id unchanged. Used by the
// settings-change notification so a model that merely re-normalizes (not a user
// switch) isn't reported as a change.
func (r *Registry) NormalizeModelID(provider leapmuxv1.AgentProvider, model string) string {
	if fn := r.byProvider[provider].NormalizeModelID; fn != nil {
		return fn(model)
	}
	return model
}

// EffortEnvOverride returns the value of the provider's
// LEAPMUX_*_DEFAULT_EFFORT environment variable, or "" if unset. This is the
// only way LeapMux injects an effort at agent-open time; when the env var is
// unset, a new agent has no effort, and the agent binary runs the level of its
// own configuration. This avoids pinning users on newer effort names
// (e.g. "xhigh") that an older CLI binary may not recognize.
func (r *Registry) EffortEnvOverride(provider leapmuxv1.AgentProvider) string {
	key := r.byProvider[provider].EnvEffortKey
	if key == "" {
		return ""
	}
	return os.Getenv(key)
}

// EffortOptionID returns the ID of the option that holds the reasoning effort of the provider.
func (r *Registry) EffortOptionID(provider leapmuxv1.AgentProvider) string {
	return cmp.Or(r.byProvider[provider].EffortOptionID, OptionIDEffort)
}

// ManagesEffort reports whether leapmux owns a model-dependent effort
// default for this provider -- i.e. its effort tiers belong to the model. A provider
// with a STATIC catalog states them in DefaultModels (Claude, Codex, Pi).
// Providers with dynamic catalogs set Registration.ManagesEffort instead. For example,
// Copilot reads its catalog from the open session. For these providers,
// providerHasModelDependentGroups rebuilds the effort tiers on a model change. A model
// switch that sends no effort keeps the stored tier when the catalog offers it for the
// new model, and clears it otherwise (clearEffortUnsupportedByModel).
//
// A provider whose server owns the effort axis is not managed here, even when the
// server's menu depends on the model: an ACP config option (Grok Build or Devin) or OpenCode's per-model variants. The server settles the value
// on a model switch, so leapmux must not clear it, and must not store a value that
// the server never reported (that option's id is OptionIDEffort).
func (r *Registry) ManagesEffort(provider leapmuxv1.AgentProvider) bool {
	reg, ok := r.byProvider[provider]
	if !ok {
		return false
	}
	if reg.ManagesEffort {
		return true
	}
	for _, m := range reg.DefaultModels {
		if m != nil && len(m.SupportedEfforts) > 0 {
			return true
		}
	}
	return false
}

// StaticOptionGroups returns the provider's static option-group templates, or nil
// for an unknown provider. The slice is the Registration's own and is READ-ONLY.
func (r *Registry) StaticOptionGroups(provider leapmuxv1.AgentProvider) []*leapmuxv1.AvailableOptionGroup {
	return r.byProvider[provider].OptionGroups
}

// ListAvailable returns providers that resolve in the worker's current shell.
// The second return is false when a probe could not establish availability.
func (r *Registry) ListAvailable(ctx context.Context, shellPath string, useLoginShell bool) ([]leapmuxv1.AgentProvider, bool) {
	locators := make([]launch.Locator, len(r.providers))
	for i, provider := range r.providers {
		locators[i] = r.byProvider[provider].Locator
	}
	availability := launch.ScanAvailability(ctx, shellPath, useLoginShell, locators)
	if ctx.Err() != nil {
		return nil, false
	}
	var result []leapmuxv1.AgentProvider
	for i, resolution := range availability {
		switch resolution {
		case launch.Found:
			result = append(result, r.providers[i])
		case launch.Unknown:
			return nil, false
		case launch.Missing:
			continue
		}
	}
	return result, true
}

// GatewayOperator controls a shared service independently of its viewers.
type GatewayOperator interface {
	Review(context.Context, Options) (GatewayReview, error)
	Restart(context.Context, Options, GatewayReview, func() error) error
}

type GatewayReview struct {
	Service       leapmuxv1.GatewayRestartService
	SharedCleanup bool
	InstanceKey   string
	Profiles      []GatewayProfile
	Target        GatewayTarget
}

type GatewayProfile struct{ Label, ProfileID string }
type GatewayTarget interface{ SameTarget(GatewayTarget) bool }

var (
	ErrGatewayBusy        = errors.New("the gateway has active work")
	ErrGatewayUnverified  = errors.New("could not verify the gateway")
	ErrGatewayUnsupported = errors.New("a verified gateway user service is required")
	ErrGatewayStale       = errors.New("the gateway review expired or changed")
	ErrGatewayUnconfirmed = errors.New("the gateway restart may still happen")
)

type GatewayBinding struct{ InstanceID, ProfileID string }
type GatewayViewer interface{ GatewayBinding() (GatewayBinding, bool) }
