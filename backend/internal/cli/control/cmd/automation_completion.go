package cmd

import (
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// automationOnWorker is an Automation with the ID of its machine.
type automationOnWorker struct {
	*leapmuxv1.Automation
	workerID string
}

// completionValue is one value of a completion with the text that explains it.
type completionValue struct{ id, title string }

// completeFromAutomations completes an ID with the ones that list finds in the Automations of every online machine. runs reads
// the newest runs of an Automation.
func completeFromAutomations(cmd *cobra.Command, word string, list func(automations []automationOnWorker, runs func(automationOnWorker) []*leapmuxv1.AutomationRun) []completionValue) ([]string, cobra.ShellCompDirective) {
	const directive = cobra.ShellCompDirectiveNoFileComp
	c, err := controlClientForCompletion(cmd)
	if err != nil {
		return nil, directive
	}
	ctx, cancel := completionContext(cmd)
	defer cancel()
	workers, err := listAllWorkers(ctx, c)
	if err != nil {
		return nil, directive
	}
	var mu sync.Mutex
	var automations []automationOnWorker
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for _, worker := range workers {
		if !worker.GetOnline() {
			continue
		}
		g.Go(func() error {
			resp := &leapmuxv1.ListAutomationsResponse{}
			if callInnerRPC(ctx, c, worker.GetId(), leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, &leapmuxv1.ListAutomationsRequest{}, resp) != nil {
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			for _, automation := range resp.GetAutomations() {
				automations = append(automations, automationOnWorker{automation, worker.GetId()})
			}
			return nil
		})
	}
	_ = g.Wait()
	values := list(automations, func(automation automationOnWorker) []*leapmuxv1.AutomationRun {
		resp := &leapmuxv1.ListAutomationRunsResponse{}
		_ = callInnerRPC(ctx, c, automation.workerID, leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, &leapmuxv1.ListAutomationRunsRequest{AutomationId: automation.GetAutomationId()}, resp)
		return resp.GetRuns()
	})
	ids := make([]string, len(values))
	for i, value := range values {
		ids[i] = value.id
	}
	shortest := shortestUniquePrefixes(ids)
	var matches []string
	for _, value := range values {
		if strings.HasPrefix(value.id, word) {
			matches = append(matches, formatCompletionCandidate(completionIDToken(value.id, shortest[value.id], word), value.title))
		}
	}
	slices.Sort(matches)
	return matches, directive
}

// completeAutomationArgument completes an Automation. completeAnyAutomationArgument also has the ones that an agent deleted.
func completeAutomationArgument(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	return completeAutomations(cmd, spec, word, func(automation *leapmuxv1.Automation) bool { return !isDeletedAutomation(automation) })
}

func completeAnyAutomationArgument(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	return completeAutomations(cmd, spec, word, func(*leapmuxv1.Automation) bool { return true })
}

func completeAutomations(cmd *cobra.Command, spec cli.ArgSpec, word string, fits func(automation *leapmuxv1.Automation) bool) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "automation" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeFromAutomations(cmd, word, func(automations []automationOnWorker, _ func(automationOnWorker) []*leapmuxv1.AutomationRun) []completionValue {
		var values []completionValue
		for _, automation := range automations {
			if fits(automation.Automation) {
				values = append(values, completionValue{automation.GetAutomationId(), automation.GetName()})
			}
		}
		return values
	})
}

// completedAutomation returns the Automation that the first argument selects, for a flag that completes a part of it.
func completedAutomation(automations []automationOnWorker, args []string) *automationOnWorker {
	if len(args) == 0 {
		return nil
	}
	all := &automationMachines{}
	for _, automation := range automations {
		machine := all.machine(automation.workerID)
		if machine == nil {
			machine = &automationMachine{id: automation.workerID}
			all.online = append(all.online, machine)
		}
		machine.automations = append(machine.automations, automation.Automation)
	}
	found, err := all.find(args[0], false)
	if err != nil {
		return nil
	}
	return &automationOnWorker{found.Automation, found.machine.id}
}

func completeAutomationEventFlag(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
	return completeFromAutomations(cmd, word, func(automations []automationOnWorker, _ func(automationOnWorker) []*leapmuxv1.AutomationRun) []completionValue {
		var values []completionValue
		if automation := completedAutomation(automations, args); automation != nil {
			for _, event := range automation.GetEvents() {
				values = append(values, completionValue{event.GetEventId(), event.GetTitle()})
			}
		}
		return values
	})
}

func completeAutomationRunFlag(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
	return completeFromAutomations(cmd, word, func(automations []automationOnWorker, runs func(automationOnWorker) []*leapmuxv1.AutomationRun) []completionValue {
		var values []completionValue
		if automation := completedAutomation(automations, args); automation != nil {
			for _, run := range runs(*automation) {
				values = append(values, completionValue{run.GetRunId(), run.GetTitle()})
			}
		}
		return values
	})
}
