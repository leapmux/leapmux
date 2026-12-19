package service

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The stored secrets of an agent's runtime (agent.StoredSecretStore), such as
// the API keys that OpenCode keeps for the agent's shell commands. The Worker
// lists them by name and scope, and removes one at the user's request. No value
// passes the Worker: the store drops each value before a secret reaches it.

// agentSecretTimeout limits one list or one removal. The runtime answers from
// its local store, so a slower answer means that the runtime hangs.
const agentSecretTimeout = 30 * time.Second

func registerAgentSecretHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceListAgentSecretsProcedure, svc.handleListAgentSecrets)
	registerAgentGuarded(d, leapmuxv1connect.WorkerAgentServiceRemoveAgentSecretProcedure, svc.handleRemoveAgentSecret)
}

// agentSecretStore returns the store of the running agent of row, or the reason
// that the agent has none, in words for the user. A virtual child agent has no
// store of its own: it runs in the process of its root agent, whose tab manages
// the secrets.
func (svc *Service) agentSecretStore(row db.Agent) (agent.StoredSecretStore, string) {
	switch {
	case row.ClosedAt.Valid:
		return nil, "the agent is closed"
	case row.ParentAgentID.Valid:
		return nil, "a subagent uses the stored secrets of its parent agent; manage them in the parent agent's tab"
	}
	live := svc.Agents.RunningAgent(row.ID)
	if live == nil {
		return nil, "start the agent to manage the secrets that it stores"
	}
	store, ok := live.(agent.StoredSecretStore)
	if !ok {
		return nil, "the agent stores no secrets that LeapMux can list"
	}
	return store, ""
}

// agentStoresSecrets reports whether the running agent of a has a store of
// secrets that LeapMux can list (AgentInfo.supports_stored_secrets).
func (svc *Service) agentStoresSecrets(a *db.Agent) bool {
	store, _ := svc.agentSecretStore(*a)
	return store != nil
}

func (svc *Service) handleListAgentSecrets(parentCtx context.Context, _ channel.Caller, r *leapmuxv1.ListAgentSecretsRequest, row db.Agent, sender channel.ResponseWriter) {
	store, refusal := svc.agentSecretStore(row)
	if store == nil {
		sendFailedPrecondition(sender, refusal)
		return
	}
	ctx, cancel := context.WithTimeout(parentCtx, agentSecretTimeout)
	defer cancel()
	secrets, err := store.ListStoredSecrets(ctx)
	if err != nil {
		sendAgentSecretError(sender, err)
		return
	}
	response := &leapmuxv1.ListAgentSecretsResponse{Secrets: make([]*leapmuxv1.AgentStoredSecret, 0, len(secrets))}
	for _, secret := range secrets {
		response.Secrets = append(response.Secrets, &leapmuxv1.AgentStoredSecret{Name: secret.Name, Scope: secret.Scope})
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleRemoveAgentSecret(parentCtx context.Context, _ channel.Caller, r *leapmuxv1.RemoveAgentSecretRequest, row db.Agent, sender channel.ResponseWriter) {
	secret := r.GetSecret()
	if secret.GetName() == "" {
		sendInvalidArgument(sender, "secret.name is required")
		return
	}
	switch secret.GetScope() {
	case leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT, leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL:
	default:
		sendInvalidArgument(sender, "secret.scope must be a project or a global scope")
		return
	}
	store, refusal := svc.agentSecretStore(row)
	if store == nil {
		sendFailedPrecondition(sender, refusal)
		return
	}
	ctx, cancel := context.WithTimeout(parentCtx, agentSecretTimeout)
	defer cancel()
	if err := store.RemoveStoredSecret(ctx, agent.StoredSecret{Name: secret.GetName(), Scope: secret.GetScope()}); err != nil {
		sendAgentSecretError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RemoveAgentSecretResponse{})
}

// sendAgentSecretError sends the reason of a failed list or removal, which the
// store states in words for the user. A store holds no value to put in it.
func sendAgentSecretError(sender channel.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		_ = sender.SendError(int32(codes.DeadlineExceeded), err.Error())
	case errors.Is(err, context.Canceled):
		_ = sender.SendError(int32(codes.Canceled), err.Error())
	default:
		sendFailedPrecondition(sender, err.Error())
	}
}
