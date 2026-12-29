package cmd

import (
	"context"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func completeWords(words []string, word string) []string {
	var matches []string
	for _, candidate := range words {
		if strings.HasPrefix(candidate, word) {
			matches = append(matches, candidate)
		}
	}
	return matches
}

func completeMemoryLevel(_ *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	return completeWords([]string{levelUser, levelRepository, levelWorkspace, levelRole, levelRepository + ":", levelWorkspace + ":", levelRole + ":"}, word),
		cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}

func completeMemoryLevelArgument(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "level" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeMemoryLevel(cmd, nil, word)
}

func completeAgentFlag(cmd *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	return completeTargetsOfKind(cmd, resolve.KindAgent, word, true)
}

// memoryCandidate is one value of a completion: an ID, and the title that explains it.
type memoryCandidate struct {
	id, title string
}

// completeMemory lists the values that one machine gives. A completion has no time to look for a better
// machine.
func completeMemory(cmd *cobra.Command, word string, list func(ctx context.Context, c control.Peer, workerID string) []memoryCandidate) ([]string, cobra.ShellCompDirective) {
	return withCompletionWorker(cmd, func(ctx context.Context, c control.Peer, workerID string) []string {
		candidates := list(ctx, c, workerID)
		ids := make([]string, len(candidates))
		for i, candidate := range candidates {
			ids[i] = candidate.id
		}
		shortest := shortestUniquePrefixes(ids)
		var matches []string
		for _, candidate := range candidates {
			if strings.HasPrefix(candidate.id, word) {
				matches = append(matches, formatCompletionCandidate(completionIDToken(candidate.id, shortest[candidate.id], word), candidate.title))
			}
		}
		return matches
	})
}

func completeMemoryEntries(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "entry" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeMemory(cmd, word, func(ctx context.Context, c control.Peer, workerID string) []memoryCandidate {
		resp := &leapmuxv1.ListMemoryResponse{}
		// Only "restore" needs a deleted entry.
		if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{IncludeDeleted: cmd.Name() == "restore"}, resp) != nil {
			return nil
		}
		var candidates []memoryCandidate
		for _, entry := range resp.GetEntries() {
			candidates = append(candidates, memoryCandidate{id: entry.GetEntryId(), title: entry.GetEntry().GetTitle()})
		}
		return candidates
	})
}

func requestCandidates(ctx context.Context, c control.Peer, workerID string) []memoryCandidate {
	resp := &leapmuxv1.ListMemoryRequestsResponse{}
	if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, &leapmuxv1.ListMemoryRequestsRequest{}, resp) != nil {
		return nil
	}
	var candidates []memoryCandidate
	for _, request := range resp.GetRequests() {
		title := request.GetPresent().GetEntry().GetTitle()
		if title == "" {
			title = request.GetRequest().GetRemoteChange().GetFolder()
		}
		candidates = append(candidates, memoryCandidate{id: request.GetRequestId(), title: title})
	}
	return candidates
}

func noticeCandidates(ctx context.Context, c control.Peer, workerID string) []memoryCandidate {
	resp := &leapmuxv1.ListMemoryNoticesResponse{}
	if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, resp) != nil {
		return nil
	}
	var candidates []memoryCandidate
	for _, n := range resp.GetNotices() {
		candidates = append(candidates, memoryCandidate{id: n.GetNoticeId(), title: n.GetSummary()})
	}
	return candidates
}

func completeMemoryRequests(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "change" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeMemory(cmd, word, requestCandidates)
}

func completeMemoryNotices(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "notice" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeMemory(cmd, word, noticeCandidates)
}

func completeMemorySnooze(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "id" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeMemory(cmd, word, func(ctx context.Context, c control.Peer, workerID string) []memoryCandidate {
		var (
			reqs    []memoryCandidate
			notices []memoryCandidate
			wg      sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			reqs = requestCandidates(ctx, c, workerID)
		}()
		go func() {
			defer wg.Done()
			notices = noticeCandidates(ctx, c, workerID)
		}()
		wg.Wait()
		return append(reqs, notices...)
	})
}
