package cmd

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func completeViaWorkerFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeTargetsOfKind(cmd, resolve.KindWorker, toComplete, false)
}

func completeSshFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, true)
}

func completeSshHostArg(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, false)
}

func completeSshTargetArg(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSshTargets(cmd, toComplete, true)
}

func completeSshTargets(cmd *cobra.Command, toComplete string, includeConfigHosts bool) ([]string, cobra.ShellCompDirective) {
	ctx, cancel := completionContext(cmd)
	defer cancel()
	return completeSshTargetsWithin(ctx, cmd, toComplete, includeConfigHosts, workerProbeTimeout(sshCompletionProbeTimeout))
}

func completeSshTargetsWithin(
	ctx context.Context,
	cmd *cobra.Command,
	toComplete string,
	includeConfigHosts bool,
	contextForWorker func(context.Context, string) (context.Context, context.CancelFunc),
) ([]string, cobra.ShellCompDirective) {
	seen := map[string]struct{}{}
	var out []string
	add := func(value, desc string) {
		clean := termsanitize.SingleLine(value)
		if clean == "" {
			return
		}
		if _, dup := seen[clean]; dup {
			return
		}
		if !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(toComplete)) {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, formatCompletionCandidate(clean, desc))
	}

	if c, err := controlClientForCompletion(cmd); err == nil {
		viaRef, viaChanged := explicitViaWorker(cmd)
		var entries []managedSshHost
		if viaChanged {
			entries, _, _, _ = listManagedSshHosts(ctx, c, viaRef, true)
		} else if disc, dErr := discoverSshGatewaysWithOptions(ctx, c, true, sshCompletionMaxProbedWorkers, workerProbeOptions{
			limit:            sshCompletionMaxProbedWorkers,
			contextForWorker: contextForWorker,
		}); dErr == nil {
			if len(disc.Gateways) > 0 {
				entries = disc.Hosts
			} else if hc, ok := c.(*control.HubClient); ok {
				if mgr, mErr := control.NewLocalSshManager(hc, nil); mErr == nil {
					if localHosts, lErr := mgr.ListWithOnlineMap(ctx, workerOnlineStatusMap(disc.Workers)); lErr == nil {
						entries = make([]managedSshHost, 0, len(localHosts))
						for _, h := range localHosts {
							entries = append(entries, managedSshHost{Host: h})
						}
					}
				}
			}
		}
		for _, entry := range entries {
			h := entry.Host
			name := h.GetConfig().GetDisplayName()
			target := h.GetConfig().GetTarget()
			if name != "" {
				add(name, target+" ("+sshStateLabel(h.GetStatus().GetState())+")")
			}
			add(target, sshStateLabel(h.GetStatus().GetState()))
		}
	}

	if includeConfigHosts && !inTabEnv() {
		for _, alias := range sshworker.DiscoverSSHConfigAliases("", toComplete) {
			add(alias, "~/.ssh/config")
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
