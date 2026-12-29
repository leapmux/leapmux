package service

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
)

// roleWorker describes the machine on which a role agent may start.
type roleWorker struct {
	name      string
	system    string // "macos", "linux", or "windows"
	installed []leapmuxv1.AgentProvider
	// complete is false when the Worker does not know all of its installed programs;
	// every program then counts as present.
	complete bool
}

func (w roleWorker) hasProgram(provider leapmuxv1.AgentProvider) bool {
	return !w.complete || slices.Contains(w.installed, provider)
}

func roleSystem(goos string) string {
	if goos == "darwin" {
		return "macos"
	}
	return goos
}

// roleMachine returns the machine identity without probing installed providers.
func (svc *Service) roleMachine() roleWorker {
	return roleWorker{
		name:   svc.DisplayName(),
		system: roleSystem(runtime.GOOS),
	}
}

// roleWorkerHere returns the machine identity and its installed providers.
func (svc *Service) roleWorkerHere(ctx context.Context) roleWorker {
	here := svc.roleMachine()
	ctx, cancel := context.WithTimeout(ctx, svc.agentAPITimeout())
	defer cancel()
	here.installed, here.complete = svc.Agents.Registry().ListAvailable(ctx, svc.agentShell(), svc.agentLoginShell())
	return here
}

// allowedHere is the only reader of RoleAgent.workers and RoleAgent.systems.
// It reports whether agent's machine and system limits allow here.
func allowedHere(agent *leapmuxv1.RoleAgent, here roleWorker) bool {
	if workers := agent.GetWorkers(); len(workers) > 0 {
		if !slices.ContainsFunc(workers, func(pattern string) bool { return matchWorkerPattern(pattern, here.name) }) {
			return false
		}
	}
	if systems := agent.GetSystems(); len(systems) > 0 {
		if !slices.Contains(systems, here.system) {
			return false
		}
	}
	return true
}

// matchWorkerPattern matches a machine display name against a pattern where only "*"
// (any text) and "?" (one character) have a special meaning. Matching is case-sensitive.
func matchWorkerPattern(pattern, name string) bool {
	var b strings.Builder
	b.WriteString("^(?s:")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString(")$")
	matched, _ := regexp.MatchString(b.String(), name)
	return matched
}

// onlyWorker returns the machine name when every agent of role lists that exact single
// machine name without "*" or "?", and empty otherwise.
func onlyWorker(role *leapmuxv1.MemoryRole) string {
	agents := role.GetAgents()
	if len(agents) == 0 {
		return ""
	}
	only := ""
	for _, a := range agents {
		workers := a.GetWorkers()
		if len(workers) != 1 || strings.ContainsAny(workers[0], "*?") {
			return ""
		}
		if only == "" {
			only = workers[0]
		} else if workers[0] != only {
			return ""
		}
	}
	return only
}

// isRoleAgentEmpty reports whether a RoleAgent carries no configuration at all.
func isRoleAgentEmpty(a *leapmuxv1.RoleAgent) bool {
	return a.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED &&
		a.GetModel() == "" &&
		a.GetEffort() == "" &&
		a.GetPermissions() == nil &&
		len(a.GetOptions()) == 0 &&
		len(a.GetWorkers()) == 0 &&
		len(a.GetSystems()) == 0
}

// pickRoleAgent selects the agent of role that starts on here for the requested provider
// (UNSPECIFIED when the caller stated no program). It returns (nil, nil) when the role
// has no agent for this launch, and a memory.Refusal when matching agents exist and none
// can start on here.
func pickRoleAgent(role *leapmuxv1.MemoryRole, provider leapmuxv1.AgentProvider, here roleWorker) (*leapmuxv1.RoleAgent, error) {
	var matching []*leapmuxv1.RoleAgent
	for _, a := range role.GetAgents() {
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED ||
			a.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED ||
			a.GetProvider() == provider {
			matching = append(matching, a)
		}
	}
	if len(matching) == 0 {
		return nil, nil
	}
	var reasons []string
	allMissingProgram := true
	for _, a := range matching {
		reason, missingProgram := roleAgentRefusalReason(a, here)
		if reason == "" {
			return a, nil
		}
		if !missingProgram {
			allMissingProgram = false
		}
		reasons = append(reasons, reason)
	}
	if len(matching) == 1 && allMissingProgram && matching[0].GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return nil, &memory.Refusal{
			Code: codes.NotFound,
			Text: fmt.Sprintf("The role %q needs %s, which this machine does not have.", role.GetName(), agentlabels.DisplayName(matching[0].GetProvider())),
		}
	}
	code := codes.FailedPrecondition
	if allMissingProgram {
		code = codes.NotFound
	}
	machine := cmp.Or(here.name, "this machine")
	if len(matching) == 1 {
		return nil, &memory.Refusal{
			Code: code,
			Text: fmt.Sprintf("The role %q cannot start on %s: %s.", role.GetName(), machine, reasons[0]),
		}
	}
	return nil, &memory.Refusal{
		Code: code,
		Text: fmt.Sprintf("No agent of the role %q can start on %s:\n- %s", role.GetName(), machine, strings.Join(reasons, "\n- ")),
	}
}

func checkRoleAgentHere(roleName string, a *leapmuxv1.RoleAgent, here roleWorker) error {
	reason, missingProgram := roleAgentRefusalReason(a, here)
	if reason == "" {
		return nil
	}
	if missingProgram && a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return &memory.Refusal{
			Code: codes.NotFound,
			Text: fmt.Sprintf("The role %q needs %s, which this machine does not have.", roleName, agentlabels.DisplayName(a.GetProvider())),
		}
	}
	code := codes.FailedPrecondition
	if missingProgram {
		code = codes.NotFound
	}
	return &memory.Refusal{
		Code: code,
		Text: fmt.Sprintf("The role %q cannot start on %s: %s.", roleName, cmp.Or(here.name, "this machine"), reason),
	}
}

func roleAgentRefusalReason(a *leapmuxv1.RoleAgent, here roleWorker) (reason string, missingProgram bool) {
	label := ""
	if p := a.GetProvider(); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		label = agentlabels.DisplayName(p)
	}
	machine := cmp.Or(here.name, "this machine")
	if !allowedHere(a, here) {
		if label != "" {
			return fmt.Sprintf("%s is not for %s", label, machine), false
		}
		return fmt.Sprintf("not for %s", machine), false
	}
	if p := a.GetProvider(); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !here.hasProgram(p) {
		return fmt.Sprintf("%s is not installed on %s", label, machine), true
	}
	return "", false
}
