package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// secretStoreTestAgent is a running agent whose runtime stores secrets.
type secretStoreTestAgent struct {
	agenttest.IdleAgent
	mu        sync.Mutex
	secrets   []agent.StoredSecret
	listErr   error
	removeErr error
	removed   []agent.StoredSecret
}

func (a *secretStoreTestAgent) ListStoredSecrets(context.Context) ([]agent.StoredSecret, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agent.StoredSecret(nil), a.secrets...), a.listErr
}

func (a *secretStoreTestAgent) RemoveStoredSecret(_ context.Context, secret agent.StoredSecret) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.removeErr != nil {
		return a.removeErr
	}
	a.removed = append(a.removed, secret)
	return nil
}

func (a *secretStoreTestAgent) removedSecrets() []agent.StoredSecret {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agent.StoredSecret(nil), a.removed...)
}

// secretStoreFixture creates the agent agent-1, and the virtual child agent
// child-1 of it.
func secretStoreFixture(t *testing.T) (*Service, testRPCDispatcher) {
	t.Helper()
	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
	}))
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child-1", ParentAgentID: sql.NullString{String: "agent-1", Valid: true},
		SpawnSpanID: "sp-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
	}))
	return svc, d
}

func listAgentSecrets(t *testing.T, d testRPCDispatcher, agentID string) (*leapmuxv1.ListAgentSecretsResponse, []testError) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentSecretsProcedure, &leapmuxv1.ListAgentSecretsRequest{AgentId: agentID}, w)
	if len(w.errors) > 0 {
		return nil, w.errors
	}
	require.Len(t, w.responses, 1)
	var response leapmuxv1.ListAgentSecretsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	return &response, nil
}

func removeAgentSecret(t *testing.T, d testRPCDispatcher, agentID string, secret *leapmuxv1.AgentStoredSecret) []testError {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRemoveAgentSecretProcedure, &leapmuxv1.RemoveAgentSecretRequest{AgentId: agentID, Secret: secret}, w)
	if len(w.errors) == 0 {
		require.Len(t, w.responses, 1)
	}
	return w.errors
}

func requireOneError(t *testing.T, errs []testError, code codes.Code, message string) {
	t.Helper()
	require.Len(t, errs, 1)
	assert.Equal(t, int32(code), errs[0].code)
	assert.Equal(t, message, errs[0].message)
}

func TestListAgentSecretsListsTheSecretsOfTheRunningStore(t *testing.T) {
	t.Parallel()
	svc, d := secretStoreFixture(t)
	svc.Agents.PutAgentForTest("agent-1", &secretStoreTestAgent{secrets: []agent.StoredSecret{
		{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT},
		{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL},
	}})
	response, errs := listAgentSecrets(t, d, "agent-1")
	require.Empty(t, errs)
	assert.True(t, proto.Equal(&leapmuxv1.ListAgentSecretsResponse{Secrets: []*leapmuxv1.AgentStoredSecret{
		{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT},
		{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL},
	}}, response), response.String())

	svc.Agents.PutAgentForTest("agent-1", &secretStoreTestAgent{})
	response, errs = listAgentSecrets(t, d, "agent-1")
	require.Empty(t, errs)
	assert.Empty(t, response.GetSecrets())
}

func TestAgentSecretsNeedARunningRootAgentWithAStore(t *testing.T) {
	t.Parallel()
	svc, d := secretStoreFixture(t)
	secret := &leapmuxv1.AgentStoredSecret{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL}

	_, errs := listAgentSecrets(t, d, "agent-1")
	requireOneError(t, errs, codes.FailedPrecondition, "start the agent to manage the secrets that it stores")
	requireOneError(t, removeAgentSecret(t, d, "agent-1", secret), codes.FailedPrecondition, "start the agent to manage the secrets that it stores")
	assert.False(t, listAgentInfo(t, d, "agent-1").GetSupportsStoredSecrets())

	svc.Agents.PutAgentForTest("agent-1", agenttest.IdleAgent{})
	_, errs = listAgentSecrets(t, d, "agent-1")
	requireOneError(t, errs, codes.FailedPrecondition, "the agent stores no secrets that LeapMux can list")
	assert.False(t, listAgentInfo(t, d, "agent-1").GetSupportsStoredSecrets())

	store := &secretStoreTestAgent{}
	svc.Agents.PutAgentForTest("agent-1", store)
	svc.Agents.PutAgentForTest("child-1", store)
	assert.True(t, listAgentInfo(t, d, "agent-1").GetSupportsStoredSecrets())
	_, errs = listAgentSecrets(t, d, "child-1")
	requireOneError(t, errs, codes.FailedPrecondition, "a subagent uses the stored secrets of its parent agent; manage them in the parent agent's tab")
	assert.False(t, listAgentInfo(t, d, "child-1").GetSupportsStoredSecrets())
	assert.Empty(t, store.removedSecrets())
}

func TestRemoveAgentSecretRemovesTheSecretFromTheStore(t *testing.T) {
	t.Parallel()
	svc, d := secretStoreFixture(t)
	store := &secretStoreTestAgent{}
	svc.Agents.PutAgentForTest("agent-1", store)
	require.Empty(t, removeAgentSecret(t, d, "agent-1", &leapmuxv1.AgentStoredSecret{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT}))
	assert.Equal(t, []agent.StoredSecret{{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT}}, store.removedSecrets())

	for name, tc := range map[string]struct {
		secret  *leapmuxv1.AgentStoredSecret
		message string
	}{
		"no secret":  {nil, "secret.name is required"},
		"no name":    {&leapmuxv1.AgentStoredSecret{Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL}, "secret.name is required"},
		"no scope":   {&leapmuxv1.AgentStoredSecret{Name: "API_KEY"}, "secret.scope must be a project or a global scope"},
		"a bad enum": {&leapmuxv1.AgentStoredSecret{Name: "API_KEY", Scope: 99}, "secret.scope must be a project or a global scope"},
	} {
		requireOneError(t, removeAgentSecret(t, d, "agent-1", tc.secret), codes.InvalidArgument, tc.message)
		assert.Len(t, store.removedSecrets(), 1, name)
	}
}

// The store states the reason of a failure in words for the user, and the
// Worker passes it on.
func TestAgentSecretsPassOnTheReasonOfTheStore(t *testing.T) {
	t.Parallel()
	svc, d := secretStoreFixture(t)
	svc.Agents.PutAgentForTest("agent-1", &secretStoreTestAgent{
		listErr:   errors.New("OpenCode refused to list the secrets that it stores: Environment secrets are disabled"),
		removeErr: errors.New("OpenCode refused to remove API_KEY: HTTP 400"),
	})
	_, errs := listAgentSecrets(t, d, "agent-1")
	requireOneError(t, errs, codes.FailedPrecondition, "OpenCode refused to list the secrets that it stores: Environment secrets are disabled")
	requireOneError(t, removeAgentSecret(t, d, "agent-1", &leapmuxv1.AgentStoredSecret{Name: "API_KEY", Scope: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL}),
		codes.FailedPrecondition, "OpenCode refused to remove API_KEY: HTTP 400")

	svc.Agents.PutAgentForTest("agent-1", &secretStoreTestAgent{listErr: context.DeadlineExceeded})
	_, errs = listAgentSecrets(t, d, "agent-1")
	require.Len(t, errs, 1)
	assert.Equal(t, int32(codes.DeadlineExceeded), errs[0].code)
}

func TestAgentSecretsRefuseAClosedAgent(t *testing.T) {
	t.Parallel()
	svc, d := secretStoreFixture(t)
	svc.Agents.PutAgentForTest("agent-1", &secretStoreTestAgent{})
	_, err := svc.Queries.CloseAgent(context.Background(), "agent-1")
	require.NoError(t, err)
	_, errs := listAgentSecrets(t, d, "agent-1")
	requireOneError(t, errs, codes.FailedPrecondition, "the agent is closed")
}
