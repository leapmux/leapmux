package qoder

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// qoderLocator finds the Qoder CLI on the user's PATH.
var qoderLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER]...)

func agentDirSpec() agentdir.Spec { return agentdir.Spec{Prefix: "qoder"} }

// qoderPermissionModes are the modes the wire emits in camelCase. The flag
// vocabulary is snake_case and is normalized before emission.
var qoderPermissionModes = []agent.OptionDef{
	{Id: contracts.QoderModeDefault, Name: "Default", Default: true, Description: "Prompt for dangerous operations."},
	{Id: contracts.QoderModeAcceptEdits, Name: "Accept Edits", Description: "Auto-accept file edit operations."},
	{Id: contracts.QoderModeAuto, Name: "Auto", Description: "Approve what a safety check finds safe, ask about the rest."},
	{Id: contracts.QoderModeDontAsk, Name: "Don't Ask", Description: "Do not prompt; deny what is not pre-approved."},
	{Id: contracts.QoderModePlan, Name: "Plan", Description: "Plan the work without modifying files."},
	{Id: contracts.QoderModeBypassPermissions, Name: "Bypass Permissions", Description: "Run every tool without a permission prompt."},
}

func qoderPermissionModeGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Permissions", agent.OptionOrderPermissionMode, current, qoderPermissionModes)
}

// qoderEffortLevels are the reasoning-effort values Qoder takes, strongest
// first, with LeapMux's Auto ahead of them.
//
// Auto is not a strength: it runs the model's own default effort and ignores
// the user's preference for the model in the Qoder settings. A launch sends
// Qoder's own `--reasoning-effort auto`, and a running session gets set_model
// with a null effort (see qoderReasoningArgs and qoderNativeEffort). No entry
// is the default: an agent that nobody chose an effort for runs the effort of
// the Qoder configuration. The five levels below are words that Qoder's own
// effort validator admits. Qoder also admits `none` (and its aliases `disabled`
// and `off`), which turns thinking off. The Extended Thinking setting owns that
// choice, so the effort menu does not offer it: an effort of `none` with
// thinking On would be a state that Qoder does not run.
var qoderEffortLevels = []agent.OptionDef{
	{Id: agent.EffortAuto, Name: providerkit.EffortLabel(agent.EffortAuto), Description: "Use the model's default effort, not the level in your Qoder configuration"},
	{Id: contracts.QoderEffortLevelMax, Name: providerkit.EffortLabel(contracts.QoderEffortLevelMax)},
	{Id: contracts.QoderEffortLevelXhigh, Name: providerkit.EffortLabel(contracts.QoderEffortLevelXhigh)},
	{Id: contracts.QoderEffortLevelHigh, Name: providerkit.EffortLabel(contracts.QoderEffortLevelHigh)},
	{Id: contracts.QoderEffortLevelMedium, Name: providerkit.EffortLabel(contracts.QoderEffortLevelMedium)},
	{Id: contracts.QoderEffortLevelLow, Name: providerkit.EffortLabel(contracts.QoderEffortLevelLow)},
}

func qoderEffortGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDEffort, "Effort", agent.OptionOrderEffort, current, qoderEffortLevels)
}

// OptionThinking is the Extended Thinking axis. Its values are LeapMux's own
// words. qoderReasoningArgs maps them onto Qoder's
// `--thinking` and `--reasoning-effort` flags.
const (
	OptionThinking    = "thinking"
	qoderThinkingAuto = "auto"
	qoderThinkingOff  = "false"
	qoderThinkingOn   = "true"
)

var qoderThinkingModes = []agent.OptionDef{
	{Id: qoderThinkingAuto, Name: "Auto", Description: "Use Qoder's own thinking default and the selected effort.", Default: true},
	{Id: qoderThinkingOff, Name: "Off", Description: "Do not think. The selected effort applies again when thinking returns."},
	{Id: qoderThinkingOn, Name: "On", Description: "Think on models that support it, at the selected effort."},
}

// qoderThinkingValue reads a stored value. An empty or unknown value is Auto,
// which sends no `--thinking` flag.
func qoderThinkingValue(value string) string {
	for _, mode := range qoderThinkingModes {
		if mode.Id == value {
			return value
		}
	}
	return qoderThinkingAuto
}

func qoderThinkingGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(OptionThinking, "Extended Thinking", agent.OptionOrderProviderFirst, qoderThinkingValue(current), qoderThinkingModes)
}

// OptionOutputStyle is the Output Style axis. Its values are Qoder's own style
// names, which `--output-style` takes, and LeapMux's Auto, which sends no flag
// so that the style of Qoder's own settings applies.
const (
	OptionOutputStyle    = "outputStyle"
	qoderOutputStyleAuto = "auto"
)

// qoderBuiltinOutputStyles are the styles that every Qoder session offers. A
// running session reports its own list, which adds the user's styles.
var qoderBuiltinOutputStyles = []string{qoderOutputStyleDefault, qoderOutputStyleExplanatory, qoderOutputStyleLearning}

// qoderOutputStyleGroup lists Auto and the given native styles, each once. An
// empty current value is Auto.
func qoderOutputStyleGroup(current string, styles []string) *leapmuxv1.AvailableOptionGroup {
	defs := []agent.OptionDef{{Id: qoderOutputStyleAuto, Name: "Auto", Description: "Use the output style of Qoder's own settings.", Default: true}}
	seen := map[string]bool{qoderOutputStyleAuto: true}
	for _, style := range styles {
		if strings.TrimSpace(style) == "" || seen[style] {
			continue
		}
		seen[style] = true
		name := style
		if style == qoderOutputStyleDefault {
			name = "Default"
		}
		defs = append(defs, agent.OptionDef{Id: style, Name: name})
	}
	if current == "" {
		current = qoderOutputStyleAuto
	}
	return agent.SelectGroup(OptionOutputStyle, "Output Style", agent.OptionOrderProviderSecond, current, defs)
}

// Registration states everything the worker knows about Qoder CLI before any of
// its agents runs.
func Registration() agent.Registration {
	directory := agentDirSpec()
	return agent.Registration{
		Memory:              agent.MemorySupport{StartText: agent.MemoryStartNative},
		OwnMemory:           agent.OwnMemory{Notes: agent.NoteReaderFunc(readNotes)},
		Fork:                agent.ForkSupport{ActiveSource: true, StoredSource: true, RequiresCompletedTurn: true},
		Directories:         agent.DirectorySupport{Fresh: true, Resume: true, Fork: true},
		AgentDir:            &directory,
		Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
		Plugin:              qoderProvider{},
		Start:               Start,
		ProbeCatalog:        ProbeCatalog,
		CredentialVariables: []string{"QODER_JOB_TOKEN", "QODER_SERVICE_ACCOUNT_KEY", "QODER_PERSONAL_ACCESS_TOKEN"},
		Locator:             qoderLocator,
		// The account decides which models exist, so the catalog is read from the
		// open session rather than declared here.
		DefaultModels: nil,
		OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			qoderEffortGroup(""),
			qoderThinkingGroup(""),
			qoderOutputStyleGroup("", qoderBuiltinOutputStyles),
			qoderPermissionModeGroup(""),
		},
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// Auto approves the calls that Qoder finds safe and asks about the rest, so
		// it is the Smart preset. Bypass Permissions runs every call without a
		// prompt, and Qoder itself withdraws a pending ask when the mode changes to
		// it, so it is the Bypass preset. Don't Ask denies calls instead of
		// bypassing prompts.
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.QoderModeAuto},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.QoderModeBypassPermissions},
		},
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.QoderModeDefault},
			Fallback:   contracts.QoderModeDefault,
		},
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_QODER_DEFAULT_MODEL",
		EnvEffortKey:         "LEAPMUX_QODER_DEFAULT_EFFORT",
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(
				base,
				map[string]string{
					agent.OptionIDPermissionMode: contracts.QoderModeDontAsk,
				},
				agent.OptionIDModel,
				agent.OptionIDEffort,
				OptionThinking,
				OptionOutputStyle,
			)
		},
	}
}
