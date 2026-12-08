package qwen

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// qwenEffortDefault is the value of Qwen Code's reasoning_effort config option that
// restores the resolved model configuration's own reasoning and drops the effort that
// `model.reasoningEffort` in ~/.qwen/settings.json applied ("Use the model or provider
// default"). Qwen lists it only for a model whose reasoning profile states no
// defaultEffort. The ACP base lists it first in the effort menu under the label Auto
// (acp.Hooks.EffortAutoValue).
const qwenEffortDefault = "default"

// UpdateSettings applies a change of the Output Style through a restart,
// because Qwen reads `--output-style` only at start. Every other axis goes to
// the shared ACP writer.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	if requested := strings.TrimSpace(options.Get(OptionOutputStyle)); requested != "" {
		a.stateMu.Lock()
		running := a.displayedOutputStyleLocked()
		a.stateMu.Unlock()
		if requested != running {
			return agent.RestartRequiredSettings(options)
		}
	}
	return a.Base.UpdateSettings(options)
}

// displayedOutputStyleLocked shows Auto for an agent that launched with Auto
// or with no style.
func (a *Agent) displayedOutputStyleLocked() string {
	if strings.TrimSpace(a.outputStyle) == "" || a.outputStyle == qwenOutputStyleAuto {
		return qwenOutputStyleAuto
	}
	return a.outputStyle
}

// outputStyleGroups serves the Output Style group with the launch value.
func (a *Agent) outputStyleGroups() []*leapmuxv1.AvailableOptionGroup {
	a.stateMu.Lock()
	current := a.displayedOutputStyleLocked()
	a.stateMu.Unlock()
	return []*leapmuxv1.AvailableOptionGroup{qwenOutputStyleGroup(current, qwenBuiltinOutputStyles)}
}

// qwenModes lists Qwen's approval modes in the order its own session reports
// them. The session replaces this list as soon as it reports its own.
func qwenModes() []*leapmuxv1.AvailableOption {
	return []*leapmuxv1.AvailableOption{
		{Id: contracts.QwenModePlan, Name: "Plan", Description: "Analyze only, do not modify files or execute commands"},
		{Id: contracts.QwenModeDefault, Name: "Default", Description: "Require approval for file edits or shell commands"},
		{Id: contracts.QwenModeAutoEdit, Name: "Auto Edit", Description: "Automatically approve file edits"},
		{Id: contracts.QwenModeAuto, Name: "Auto", Description: "A classifier model approves safe actions and blocks risky ones"},
		{Id: contracts.QwenModeYolo, Name: "YOLO", Description: "Approve every action without asking"},
	}
}

// launchApprovalMode is the mode that the launch flag states: the stored mode
// when Qwen knows it, else the safe default. Qwen's own default is `auto`,
// which sends every tool call to a classifier model, so the flag is always
// stated.
func launchApprovalMode(requested string) string {
	if slices.ContainsFunc(qwenModes(), func(option *leapmuxv1.AvailableOption) bool { return option.GetId() == requested }) {
		return requested
	}
	return contracts.QwenModeDefault
}

// decorateModel reads the context window Qwen states in a model's `_meta`.
func decorateModel(model *agent.ModelInfo, meta json.RawMessage) {
	var info struct {
		ContextLimit int64 `json:"contextLimit"`
	}
	if len(meta) == 0 || json.Unmarshal(meta, &info) != nil || info.ContextLimit <= 0 {
		return
	}
	model.ContextWindow = info.ContextLimit
}
