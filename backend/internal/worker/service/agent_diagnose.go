package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func (svc *Service) handleDiagnoseAgentProvider(
	ctx context.Context,
	_ channel.Caller,
	r *leapmuxv1.DiagnoseAgentProviderRequest,
	sender channel.ResponseWriter,
) {
	provider := r.GetProvider()
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		sendInvalidArgument(sender, "provider is required")
		return
	}
	registry := svc.Agents.Registry()
	if _, ok := registry.Registration(provider); !ok {
		sendInvalidArgument(sender, fmt.Sprintf("unknown provider %v", provider))
		return
	}

	opts := svc.baseAgentOptions("", "", provider)
	diagnosis, err := svc.Agents.DiagnoseProvider(ctx, provider, opts, r.GetRefresh())
	if err != nil {
		switch {
		case errors.Is(err, context.Canceled) && ctx.Err() != nil:
			_ = sender.SendError(int32(codes.Canceled), "agent diagnostic canceled")
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil:
			_ = sender.SendError(int32(codes.DeadlineExceeded), "agent diagnostic timed out")
		case errors.Is(err, agent.ErrManagerClosed):
			sendUnavailable(sender, "worker is shutting down")
		default:
			sendFailedPrecondition(sender, err.Error())
		}
		return
	}

	if diagnosis.ProbeOK {
		cachedForResponse := svc.persistProbedCatalog(
			provider,
			diagnosis.OptionGroups,
			diagnosis.Diagnostic.GetSignIn(),
			diagnosis.ProbeCached,
		)
		diagnosis.Diagnostic.Available = buildAvailableAgentProvider(svc.Agents, provider, cachedForResponse)
	}
	sendProtoResponse(sender, &leapmuxv1.DiagnoseAgentProviderResponse{
		Diagnostic:  diagnosis.Diagnostic,
		Environment: diagnosis.Environment,
	})
}

// persistProbedCatalog sanitizes and persists a live probed catalog when it
// was not served from cache and does not replace stored models with an empty
// signed-out result. It returns the stored catalog record (with its timestamp)
// or a zero record when none is stored.
func (svc *Service) persistProbedCatalog(
	provider leapmuxv1.AgentProvider,
	groups []*leapmuxv1.AvailableOptionGroup,
	signIn leapmuxv1.AgentSignInState,
	cached bool,
) cachedProviderCatalog {
	registry := svc.Agents.Registry()
	shouldStore := !cached
	if shouldStore && signIn == leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT {
		modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
		if modelGroup == nil || len(modelGroup.GetOptions()) == 0 {
			shouldStore = false
		}
	}
	if shouldStore {
		sanitized := registry.SanitizeProviderOptionCatalog(provider, groups)
		if len(sanitized) > 0 {
			if persistSanitizedProviderOptionCatalog(bgCtx(), svc.Queries, provider, sanitized) {
				if stored := loadCachedProviderOptionCatalog(bgCtx(), svc.Queries, provider); len(stored.groups) > 0 {
					return stored
				}
			}
			// Upsert failed or no DB is configured: return the freshly probed
			// catalog rather than falling back to a stale database row.
			return cachedProviderCatalog{groups: sanitized, updatedAt: time.Now().UTC()}
		}
	}
	if stored := loadCachedProviderOptionCatalog(bgCtx(), svc.Queries, provider); len(stored.groups) > 0 {
		return stored
	}
	if cached {
		if sanitized := registry.SanitizeProviderOptionCatalog(provider, groups); len(sanitized) > 0 {
			return cachedProviderCatalog{groups: sanitized, updatedAt: time.Now().UTC()}
		}
	}
	return cachedProviderCatalog{}
}
