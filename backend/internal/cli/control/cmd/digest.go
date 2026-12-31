package cmd

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

func newDigestCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:      "digest",
		Short:    "Summarize recent agent work from online Workers",
		Examples: []cli.Example{{Command: "leapmux digest --since 24h"}, {Command: "leapmux digest --workspace self"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("since", "24h", "positive duration or RFC3339 timestamp")
			fs.String("workspace", "", "include only activity of this workspace")
			fs.String("worker", "", "include only activity of this Worker")
		},
		Run: runDigest,
	})
}

type digestResult struct {
	Since                time.Time                   `json:"since"`
	TotalTurnsFinished   uint32                      `json:"total_turns_finished"`
	TotalErrors          uint32                      `json:"total_errors"`
	TotalTodosCompleted  uint32                      `json:"total_todos_completed"`
	TotalTodos           uint32                      `json:"total_todos"`
	TotalAutomationRuns  uint32                      `json:"total_automation_runs"`
	FailedAutomationRuns uint32                      `json:"failed_automation_runs"`
	TotalInputTokens     uint64                      `json:"total_input_tokens"`
	TotalOutputTokens    uint64                      `json:"total_output_tokens"`
	TotalCostUSDMicros   int64                       `json:"total_cost_usd_micros"`
	Agents               []*v1.DigestAgentEntry      `json:"agents"`
	AutomationRuns       []*v1.DigestAutomationEntry `json:"automation_runs"`
	OfflineWorkers       []string                    `json:"offline_workers,omitempty"`
}

func (out *digestResult) merge(digest *v1.GetWorkerDigestResponse) {
	out.TotalTurnsFinished += digest.GetTotalTurnsFinished()
	out.TotalErrors += digest.GetTotalErrors()
	out.TotalTodosCompleted += digest.GetTotalTodosCompleted()
	out.TotalTodos += digest.GetTotalTodos()
	out.TotalAutomationRuns += digest.GetTotalAutomationRuns()
	out.FailedAutomationRuns += digest.GetFailedAutomationRuns()
	out.TotalInputTokens += digest.GetTotalInputTokens()
	out.TotalOutputTokens += digest.GetTotalOutputTokens()
	out.TotalCostUSDMicros += digest.GetTotalCostUsdMicros()
	out.Agents = append(out.Agents, digest.GetAgents()...)
	out.AutomationRuns = append(out.AutomationRuns, digest.GetAutomationRuns()...)
}

func digestSince(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if duration, err := time.ParseDuration(value); err == nil && duration > 0 {
		return now.Add(-min(duration, 30*24*time.Hour)).UTC(), nil
	}
	if since, err := time.Parse(time.RFC3339Nano, value); err == nil && !since.After(now) {
		if earliest := now.Add(-30 * 24 * time.Hour); since.Before(earliest) {
			return earliest.UTC(), nil
		}
		return since.UTC(), nil
	}
	return time.Time{}, cli.Usagef("--since must be a positive duration or an RFC3339 timestamp in the past")
}

func runDigest(inv *cli.Invocation) (any, error) {
	since, err := digestSince(stringFlag(inv, "since"), time.Now())
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	req := &v1.GetWorkerDigestRequest{Since: timestamppb.New(since)}
	if inv.Changed("workspace") {
		ws, err := s.resolveExistingWorkspace(stringFlag(inv, "workspace"))
		if err != nil {
			return nil, err
		}
		req.WorkspaceId = ws.ID
	}
	result := digestResult{Since: since, Agents: []*v1.DigestAgentEntry{}, AutomationRuns: []*v1.DigestAutomationEntry{}}
	var workerIDs []string
	if s.hasActiveWorkerFilter() {
		worker, err := s.resolveFilterWorker()
		if err != nil {
			return nil, err
		}
		workerIDs = append(workerIDs, worker)
	} else {
		workers, err := listAllWorkers(s.ctx, s.c)
		if err != nil {
			return nil, err
		}
		for _, worker := range workers {
			if worker.GetOnline() {
				workerIDs = append(workerIDs, worker.GetId())
			} else {
				result.OfflineWorkers = append(result.OfflineWorkers, worker.GetId())
			}
		}
	}
	var mu sync.Mutex
	group, groupCtx := errgroup.WithContext(s.ctx)
	group.SetLimit(detailFanoutLimit)
	for _, workerID := range workerIDs {
		group.Go(func() error {
			ctx, cancel := rpcDeadline(groupCtx)
			defer cancel()
			var response v1.GetWorkerDigestResponse
			err := callInnerRPC(ctx, s.c, workerID, rpc.WorkerPrivateServiceGetWorkerDigestProcedure, req, &response)
			if err != nil {
				if s.hasActiveWorkerFilter() || (!isWorkerUnreachable(err) && !errors.Is(err, context.DeadlineExceeded)) {
					return err
				}
				mu.Lock()
				result.OfflineWorkers = append(result.OfflineWorkers, workerID)
				mu.Unlock()
				return nil
			}
			mu.Lock()
			result.merge(&response)
			mu.Unlock()
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	slices.Sort(result.OfflineWorkers)
	slices.SortFunc(result.Agents, func(a, b *v1.DigestAgentEntry) int {
		return cmp.Or(b.GetLastActivityAt().AsTime().Compare(a.GetLastActivityAt().AsTime()), cmp.Compare(a.GetAgentId(), b.GetAgentId()))
	})
	slices.SortFunc(result.AutomationRuns, func(a, b *v1.DigestAutomationEntry) int {
		return cmp.Or(digestAutomationTime(b).Compare(digestAutomationTime(a)), cmp.Compare(a.GetRunId(), b.GetRunId()))
	})
	return result, nil
}

func digestAutomationTime(entry *v1.DigestAutomationEntry) time.Time {
	if ended := entry.GetEndedAt(); ended != nil {
		return ended.AsTime()
	}
	if started := entry.GetStartedAt(); started != nil {
		return started.AsTime()
	}
	return time.Time{}
}
