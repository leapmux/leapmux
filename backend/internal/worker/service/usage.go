package service

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/periodic"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/usage"
)

const (
	usagePruneInterval = 24 * time.Hour
	usagePruneJitter   = 15 * time.Minute
)

// SetUsageEngine attaches the Worker's usage Engine to Service and wires its
// private-state publisher, quota publish stripe lock, scheduled-retry lister,
// and OutputHandler hooks.
func (svc *Service) SetUsageEngine(eng *usage.Engine) {
	svc.Usage = eng
	if svc.Output != nil {
		svc.Output.SetUsageEngine(eng, svc.UsageWorkspaceHint)
	}
	if eng == nil {
		return
	}
	if svc.PrivateEvents != nil {
		eng.SetLockQuotaPublish(func() func() {
			return svc.PrivateEvents.LockEntityPublish(
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE,
				"quota",
			)
		})
		eng.SetPrivateStatePublisher(func(update *leapmuxv1.WorkerStateUpdate) {
			owner := svc.RegisteredBy()
			if owner.IsZero() || svc.PrivateEvents == nil {
				return
			}
			svc.PrivateEvents.PublishState(owner, update)
		})
	}
	eng.SetRetryLister(svc.listScheduledUsageLimitRetries)
}

// LiveQuotaRefresherForProvider returns all live running agents implementing
// agent.LiveQuotaRefresher for provider in deterministic AgentID order.
func (svc *Service) LiveQuotaRefresherForProvider(provider leapmuxv1.AgentProvider) []agent.LiveQuotaRefresher {
	if svc.Agents == nil {
		return nil
	}
	var out []agent.LiveQuotaRefresher
	for _, candidate := range svc.Agents.LiveQuotaCandidates() {
		if candidate.AgentProvider == provider {
			out = append(out, candidate.Refresher)
			continue
		}
		if candidate.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && svc.Queries != nil {
			p, err := svc.Queries.GetAgentProvider(bgCtx(), candidate.AgentID)
			if err == nil && p == provider {
				out = append(out, candidate.Refresher)
			}
		}
	}
	return out
}

// UsageWorkspaceHint derives a stable human-readable workspace/repo hint for a
// working directory using the in-memory Git repo cache without spawning git.
func (svc *Service) UsageWorkspaceHint(workingDir string) string {
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return ""
	}
	if svc.GitRepos != nil {
		if top := svc.GitRepos.ToplevelForDir(dir); top != "" {
			return filepath.Base(top)
		}
	}
	return filepath.Base(dir)
}

func (svc *Service) listScheduledUsageLimitRetries(ctx context.Context) ([]*leapmuxv1.UsageScheduledRetry, error) {
	if svc.InputQueue == nil {
		return nil, nil
	}
	rows, err := svc.InputQueue.ListScheduledUsageLimitRetries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*leapmuxv1.UsageScheduledRetry, 0, len(rows))
	for _, r := range rows {
		var sched string
		if r.ScheduledAt != nil {
			sched = timefmt.Format(*r.ScheduledAt)
		}
		out = append(out, &leapmuxv1.UsageScheduledRetry{
			AgentId:       r.AgentID,
			InputId:       r.InputID,
			Title:         r.Title,
			AgentProvider: r.AgentProvider,
			ScheduledAt:   sched,
			Reason:        r.Reason,
		})
	}
	return out, nil
}

// StartUsagePruneLoop runs Usage.PruneExpired once per day with jitter until
// ctx is canceled. The returned channel closes when the loop exits.
func (svc *Service) StartUsagePruneLoop(ctx context.Context) <-chan struct{} {
	return periodic.Start(ctx, periodic.Schedule{
		Interval: usagePruneInterval,
		Jitter:   usagePruneJitter,
	}, func(runCtx context.Context) {
		if svc.Usage == nil {
			return
		}
		if _, _, err := svc.Usage.PruneExpired(runCtx); err != nil && runCtx.Err() == nil {
			slog.Warn("usage retention prune failed", "error", err)
		}
	})
}

func registerUsageHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, dispatchPlain, svc.handleQueryUsageOverview)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, dispatchPlain, svc.handleQueryUsageSessions)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure, dispatchPlain, svc.handleQueryUsageSessionTurns)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure, dispatchPlain, svc.handleListUsageQuotas)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceListUsagePriceOverridesProcedure, dispatchPlain, svc.handleListUsagePriceOverrides)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceGetUsageConfigProcedure, dispatchPlain, svc.handleGetUsageConfig)

	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure, dispatchTracked, svc.handleRefreshUsageQuotas)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, dispatchTracked, svc.handleSetUsagePriceOverride)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure, dispatchTracked, svc.handleUpdateUsageConfig)
}

func canWriteUsage(caller channel.Caller) bool {
	return caller.IsLiveDirectAccount() && caller.Allows(leapmuxv1.Scope_SCOPE_AGENT_WRITE)
}

func isUsageInvalidInputError(err error) bool {
	return errors.Is(err, usage.ErrInvalidFilter) ||
		errors.Is(err, usage.ErrInvalidCursor) ||
		errors.Is(err, usage.ErrInvalidConfig) ||
		errors.Is(err, usage.ErrInvalidPriceOverride) ||
		errors.Is(err, usage.ErrPriceOverrideAliasCycle)
}

func sendUsageError(sender channel.ResponseWriter, op string, err error) {
	if isUsageInvalidInputError(err) {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		sendValidationError(sender, err)
		return
	}
	slog.Error("usage RPC failed", "op", op, "error", err)
	sendInternalError(sender, op+" failed")
}

func (svc *Service) handleQueryUsageOverview(
	ctx context.Context,
	_ channel.Caller,
	req *leapmuxv1.QueryUsageOverviewRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.QueryOverview(ctx, req)
	if err != nil {
		sendUsageError(sender, "query usage overview", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleQueryUsageSessions(
	ctx context.Context,
	_ channel.Caller,
	req *leapmuxv1.QueryUsageSessionsRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.QuerySessions(ctx, req)
	if err != nil {
		sendUsageError(sender, "query usage sessions", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleQueryUsageSessionTurns(
	ctx context.Context,
	_ channel.Caller,
	req *leapmuxv1.QueryUsageSessionTurnsRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.QuerySessionTurns(ctx, req)
	if err != nil {
		sendUsageError(sender, "query usage session turns", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleListUsageQuotas(
	ctx context.Context,
	_ channel.Caller,
	req *leapmuxv1.ListUsageQuotasRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.ListQuotas(ctx, req)
	if err != nil {
		sendUsageError(sender, "list usage quotas", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleRefreshUsageQuotas(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.RefreshUsageQuotasRequest,
	sender channel.ResponseWriter,
) {
	if !canWriteUsage(caller) {
		sendPermissionDenied(sender, "refreshing usage quotas requires a direct account with agent:write scope")
		return
	}
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.RefreshQuotas(ctx, req)
	if err != nil {
		sendUsageError(sender, "refresh usage quotas", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleListUsagePriceOverrides(
	ctx context.Context,
	_ channel.Caller,
	_ *leapmuxv1.ListUsagePriceOverridesRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.ListPriceOverrides(ctx)
	if err != nil {
		sendUsageError(sender, "list usage price overrides", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleSetUsagePriceOverride(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.SetUsagePriceOverrideRequest,
	sender channel.ResponseWriter,
) {
	if !canWriteUsage(caller) {
		sendPermissionDenied(sender, "updating usage price overrides requires a direct account with agent:write scope")
		return
	}
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.SetPriceOverride(ctx, req)
	if err != nil {
		sendUsageError(sender, "set usage price override", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleGetUsageConfig(
	ctx context.Context,
	_ channel.Caller,
	_ *leapmuxv1.GetUsageConfigRequest,
	sender channel.ResponseWriter,
) {
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.GetConfig(ctx)
	if err != nil {
		sendUsageError(sender, "get usage config", err)
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleUpdateUsageConfig(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.UpdateUsageConfigRequest,
	sender channel.ResponseWriter,
) {
	if !canWriteUsage(caller) {
		sendPermissionDenied(sender, "updating usage config requires a direct account with agent:write scope")
		return
	}
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	if svc.Usage == nil {
		sendUnavailable(sender, "usage tracking is not enabled")
		return
	}
	resp, err := svc.Usage.UpdateConfig(ctx, req)
	if err != nil {
		sendUsageError(sender, "update usage config", err)
		return
	}
	sendProtoResponse(sender, resp)
}
