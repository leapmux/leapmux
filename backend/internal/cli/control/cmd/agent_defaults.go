package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const (
	launchContextNewTabs        = "new-tabs"
	launchContextOpenedByAgents = "opened-by-agents"
	launchContextNewAutomations = "new-automations"
)

func launchDefaultContextTokens() []string {
	return []string{launchContextNewTabs, launchContextOpenedByAgents, launchContextNewAutomations}
}

func defaultPermissionTokens() []string {
	return []string{"default", "smart", "bypass"}
}

func newAgentDefaultsCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:              "defaults",
		Short:            "Show or set the account launch defaults for new agents and Automations",
		QuietUnsupported: true,
		Long: `Show or set the account-wide launch defaults used when a new agent or Automation
does not state its own agent, model, effort, or permissions and no role provides them.

Three launch contexts are configured independently:
  - new-tabs: fresh agent tabs from the launcher and "leapmux agent open"
  - opened-by-agents: child or peer agents opened by another agent
  - new-automations: pre-filled settings for newly created Automations

Pass no change flags to print all contexts (or filter with --context).
When changing defaults, pass --context for one or more contexts along with
--provider, --model, --effort, --permissions, or --reset. Use "none" to clear
--provider (which also clears model and effort), --model, or --effort.
When an agent changes defaults, the change applies at once and appears in Needs
Attention for review and restore.`,
		Examples: []cli.Example{
			{Command: "leapmux agent defaults"},
			{Comment: "Set Codex with gpt-5.5 and high effort for new tabs.", Command: "leapmux agent defaults --context new-tabs --provider codex --model gpt-5.5 --effort high"},
			{Comment: "Use the agent's own default permissions for agents opened by another agent.", Command: "leapmux agent defaults --context opened-by-agents --permissions default"},
			{Comment: "Clear the default agent for new tabs while keeping its permissions.", Command: "leapmux agent defaults --context new-tabs --provider none"},
			{Comment: "Reset new-automations to unset agent/model/effort and Smart permissions.", Command: "leapmux agent defaults --context new-automations --reset"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringSlice("context", nil, "launch context to show or update (repeat or comma-separate: new-tabs, opened-by-agents, new-automations)")
			cli.SetEnum(fs, "context", launchDefaultContextTokens()...)
			fs.String("provider", "", `default agent provider, or "none" to clear agent, model, and effort`)
			fs.String("model", "", `default model for the default agent, or "none" to clear`)
			fs.String("effort", "", `default reasoning effort for the default agent, or "none" to clear`)
			fs.String("permissions", "", "default permissions (default, smart, bypass)")
			cli.SetEnum(fs, "permissions", defaultPermissionTokens()...)
			fs.Bool("reset", false, "reset targeted context(s) to unset agent, model, and effort with smart permissions")
			for _, name := range []string{"provider", "model", "effort", "permissions", "reset"} {
				cli.SetFlagGroup(fs, name, "Defaults")
			}
			addMemoryWorkerFlag(fs)
			for _, name := range []string{"context", "worker"} {
				cli.SetFlagGroup(fs, name, "Target")
			}
		},
		FlagComplete: map[string]cobra.CompletionFunc{
			"provider": completeProviderFlag,
		},
		Run: runAgentDefaults,
	})
}

func parseLaunchContexts(inv *cli.Invocation) ([]string, error) {
	if !inv.Changed("context") {
		return nil, nil
	}
	raw, err := inv.Command.Flags().GetStringSlice("context")
	if err != nil {
		return nil, err
	}
	valid := launchDefaultContextTokens()
	var out []string
	for _, item := range raw {
		token := strings.TrimSpace(item)
		if !slices.Contains(valid, token) {
			return nil, cli.Usagef("--context must be one of %s; got %q", strings.Join(valid, ", "), token)
		}
		if !slices.Contains(out, token) {
			out = append(out, token)
		}
	}
	if len(out) == 0 {
		return nil, cli.Usagef("--context must be one of %s", strings.Join(valid, ", "))
	}
	return out, nil
}

func parseDefaultPermissionFlag(inv *cli.Invocation, name string) (leapmuxv1.DefaultPermission, bool, error) {
	if !inv.Changed(name) {
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_UNSPECIFIED, false, nil
	}
	raw := strings.TrimSpace(stringFlag(inv, name))
	switch raw {
	case "default":
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT, true, nil
	case "smart":
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART, true, nil
	case "bypass":
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, true, nil
	default:
		return leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_UNSPECIFIED, true,
			cli.Usagef("--%s must be one of %s; got %q", name, strings.Join(defaultPermissionTokens(), ", "), raw)
	}
}

func defaultPermissionToken(v leapmuxv1.DefaultPermission) string {
	switch memory.NormalizeDefaultPermission(v) {
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS:
		return "bypass"
	case leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT:
		return "default"
	default:
		return "smart"
	}
}

func isClearToken(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, "none")
}

type launchDefaultRow struct {
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Permissions string `json:"permissions"`
}

func launchDefaultRowFromProto(d *leapmuxv1.LaunchDefault) *launchDefaultRow {
	clean := memory.CleanLaunchDefault(d)
	row := &launchDefaultRow{
		Model:       clean.GetModel(),
		Effort:      clean.GetEffort(),
		Permissions: defaultPermissionToken(clean.GetPermission()),
	}
	if clean.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		row.Provider = agentlabels.CLIAlias(clean.GetProvider())
	}
	return row
}

func parseClearableStringFlag(inv *cli.Invocation, name string) (changed, clear bool, value string) {
	if !inv.Changed(name) {
		return false, false, ""
	}
	raw := stringFlag(inv, name)
	if isClearToken(raw) {
		return true, true, ""
	}
	return true, false, strings.TrimSpace(raw)
}

func formatLaunchDefaultRowText(row *launchDefaultRow, clean func(string) string) string {
	var parts []string
	if row.Provider != "" {
		parts = append(parts, clean(row.Provider))
	}
	if row.Model != "" {
		parts = append(parts, "model="+clean(row.Model))
	}
	if row.Effort != "" {
		parts = append(parts, "effort="+clean(row.Effort))
	}
	parts = append(parts, "permissions="+clean(row.Permissions))
	return strings.Join(parts, ", ")
}

type agentDefaultsResult struct {
	NewTabs        *launchDefaultRow `json:"new_tabs,omitempty"`
	OpenedByAgents *launchDefaultRow `json:"opened_by_agents,omitempty"`
	NewAutomations *launchDefaultRow `json:"new_automations,omitempty"`
}

func (r agentDefaultsResult) textLines(clean func(string) string) []string {
	var lines []string
	if r.NewTabs != nil {
		lines = append(lines, "new tabs: "+formatLaunchDefaultRowText(r.NewTabs, clean))
	}
	if r.OpenedByAgents != nil {
		lines = append(lines, "opened by agents: "+formatLaunchDefaultRowText(r.OpenedByAgents, clean))
	}
	if r.NewAutomations != nil {
		lines = append(lines, "new automations: "+formatLaunchDefaultRowText(r.NewAutomations, clean))
	}
	return lines
}

func (r agentDefaultsResult) RenderText(w io.Writer) error {
	_, err := fmt.Fprintln(w, strings.Join(r.textLines(termsanitize.SingleLine), "\n"))
	return err
}

func agentDefaultsResultFromProto(d *leapmuxv1.LaunchDefaults, filter []string) agentDefaultsResult {
	norm := memory.NormalizeLaunchDefaults(d)
	include := func(ctx string) bool {
		return len(filter) == 0 || slices.Contains(filter, ctx)
	}
	var out agentDefaultsResult
	if include(launchContextNewTabs) {
		out.NewTabs = launchDefaultRowFromProto(norm.GetNewTabs())
	}
	if include(launchContextOpenedByAgents) {
		out.OpenedByAgents = launchDefaultRowFromProto(norm.GetOpenedByAgents())
	}
	if include(launchContextNewAutomations) {
		out.NewAutomations = launchDefaultRowFromProto(norm.GetNewAutomations())
	}
	return out
}

func contextLaunchDefault(d *leapmuxv1.LaunchDefaults, ctx string) *leapmuxv1.LaunchDefault {
	switch ctx {
	case launchContextNewTabs:
		return d.GetNewTabs()
	case launchContextOpenedByAgents:
		return d.GetOpenedByAgents()
	case launchContextNewAutomations:
		return d.GetNewAutomations()
	default:
		return nil
	}
}

func setContextLaunchDefault(d *leapmuxv1.LaunchDefaults, ctx string, val *leapmuxv1.LaunchDefault) {
	switch ctx {
	case launchContextNewTabs:
		d.NewTabs = val
	case launchContextOpenedByAgents:
		d.OpenedByAgents = val
	case launchContextNewAutomations:
		d.NewAutomations = val
	}
}

func runAgentDefaults(inv *cli.Invocation) (any, error) {
	contexts, err := parseLaunchContexts(inv)
	if err != nil {
		return nil, err
	}
	hasProvider := inv.Changed("provider")
	hasModel, clearModel, model := parseClearableStringFlag(inv, "model")
	hasEffort, clearEffort, effort := parseClearableStringFlag(inv, "effort")
	perm, hasPerm, err := parseDefaultPermissionFlag(inv, "permissions")
	if err != nil {
		return nil, err
	}
	reset := boolFlag(inv, "reset")
	mutates := hasProvider || hasModel || hasEffort || hasPerm || reset

	if mutates && len(contexts) == 0 {
		return nil, cli.Usagef("--context is required when changing launch defaults (%s)", strings.Join(launchDefaultContextTokens(), ", "))
	}
	if reset && (hasProvider || hasModel || hasEffort || hasPerm) {
		return nil, cli.Usagef("--reset cannot be combined with --provider, --model, --effort, or --permissions")
	}

	var (
		clearProvider bool
		provider      leapmuxv1.AgentProvider
	)
	if hasProvider {
		raw := stringFlag(inv, "provider")
		if isClearToken(raw) {
			clearProvider = true
		} else if provider, err = parseProviderFlag(raw); err != nil {
			return nil, err
		}
	}
	if clearProvider && ((hasModel && !clearModel) || (hasEffort && !clearEffort)) {
		return nil, cli.Usagef("cannot set --model or --effort while clearing --provider")
	}

	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		if !mutates {
			result = agentDefaultsResultFromProto(m.machine.store.GetLevel().GetLaunchDefaults(), contexts)
			m.noteOldCopy()
			return nil
		}
		patch := &leapmuxv1.LaunchDefaults{}
		var expectedChangeID *string
		if reset {
			for _, ctxName := range contexts {
				setContextLaunchDefault(patch, ctxName, &leapmuxv1.LaunchDefault{
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
				})
			}
		} else {
			// Outside a tab, withMemory already ran GetAccountStore{Refresh: true}. Inside a tab,
			// refresh explicitly so we do not base a partial edit on a stale local copy.
			storeResp := m.machine.store
			if m.inTab() {
				storeResp = &leapmuxv1.GetAccountStoreResponse{}
				if err := m.call(leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: true}, storeResp); err != nil {
					return err
				}
			}
			level := storeResp.GetLevel()
			current := memory.NormalizeLaunchDefaults(level.GetLaunchDefaults())
			seenChangeID := level.GetLaunchDefaultsChangeId()
			expectedChangeID = &seenChangeID
			for _, ctxName := range contexts {
				next := proto.CloneOf(contextLaunchDefault(current, ctxName))
				if hasProvider {
					if clearProvider {
						next.Provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
						next.Model = ""
						next.Effort = ""
					} else if provider != next.GetProvider() {
						next.Provider = provider
						next.Model = ""
						next.Effort = ""
					}
				}
				if hasModel {
					if clearModel {
						next.Model = ""
					} else {
						next.Model = model
					}
				}
				if hasEffort {
					if clearEffort {
						next.Effort = ""
					} else {
						next.Effort = effort
					}
				}
				if hasPerm {
					next.Permission = perm
				}
				if next.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && (next.GetModel() != "" || next.GetEffort() != "") {
					return cli.Usagef("context %s has no default agent; pass --provider with --model or --effort", ctxName)
				}
				setContextLaunchDefault(patch, ctxName, next)
			}
		}
		req := &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId:         newChangeID(),
			Defaults:         patch,
			ExpectedChangeId: expectedChangeID,
		}
		resp := &leapmuxv1.SetLaunchDefaultsResponse{}
		if err := m.call(leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, req, resp); err != nil {
			return err
		}
		result = agentDefaultsResultFromProto(resp.GetDefaults(), nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
