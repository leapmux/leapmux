package cmd

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// secretsWorker stands for the Worker of an agent whose runtime stores secrets.
type secretsWorker struct {
	mu        sync.Mutex
	secrets   []*leapmuxv1.AgentStoredSecret
	listErr   string
	removeErr string
	removed   []*leapmuxv1.RemoveAgentSecretRequest
}

func (w *secretsWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentSecretsProcedure:
		if w.listErr != "" {
			_ = rw.SendError(int32(codes.FailedPrecondition), w.listErr)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListAgentSecretsResponse{Secrets: w.secrets})
	case leapmuxv1connect.WorkerAgentServiceRemoveAgentSecretProcedure:
		var in leapmuxv1.RemoveAgentSecretRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if w.removeErr != "" {
			_ = rw.SendError(int32(codes.FailedPrecondition), w.removeErr)
			return
		}
		w.removed = append(w.removed, &in)
		writeProtoResponse(rw, &leapmuxv1.RemoveAgentSecretResponse{})
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func (w *secretsWorker) removals() []*leapmuxv1.RemoveAgentSecretRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.RemoveAgentSecretRequest(nil), w.removed...)
}

func storedSecret(name string, scope leapmuxv1.AgentSecretScope) *leapmuxv1.AgentStoredSecret {
	return &leapmuxv1.AgentStoredSecret{Name: name, Scope: scope}
}

var (
	cliProjectScope = leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT
	cliGlobalScope  = leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL
)

func TestAgentSecretsListPrintsTheNameAndTheScopeOfEachSecret(t *testing.T) {
	id := fullTestID("ag-secrets")
	startAgentWorker(t, id, &secretsWorker{secrets: []*leapmuxv1.AgentStoredSecret{
		storedSecret("API_KEY", cliProjectScope),
		storedSecret("API_KEY", cliGlobalScope),
		storedSecret("ZED_KEY", cliGlobalScope),
	}})

	data := runControl(t, "agent", "secrets", "list", id).Data(t)
	assert.Equal(t, []any{
		map[string]any{"name": "API_KEY", "scope": "project"},
		map[string]any{"name": "API_KEY", "scope": "global"},
		map[string]any{"name": "ZED_KEY", "scope": "global"},
	}, data["secrets"])

	o := runControlText(t, "agent", "secrets", "list", id)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, []string{"NAME", "SCOPE"}, strings.Fields(o.lines()[0]))
	assert.Equal(t, []string{"API_KEY", "project"}, strings.Fields(o.lines()[1]))

	o = runControlText(t, "agent", "secrets", "ls", id, "-q")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "API_KEY\nAPI_KEY\nZED_KEY\n", o.Stdout, "-q prints the name of each secret")
}

func TestAgentSecretsListStatesTheReasonOfTheWorker(t *testing.T) {
	id := fullTestID("ag-secrets-off")
	startAgentWorker(t, id, &secretsWorker{listErr: "start the agent to manage the secrets that it stores"})
	f := runControl(t, "agent", "secrets", "list", id).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "start the agent to manage the secrets that it stores")
}

func TestAgentSecretsRemoveRemovesTheOneSecretOfTheName(t *testing.T) {
	id := fullTestID("ag-secrets-rm")
	worker := &secretsWorker{secrets: []*leapmuxv1.AgentStoredSecret{
		storedSecret("API_KEY", cliProjectScope),
		storedSecret("OTHER_KEY", cliGlobalScope),
	}}
	startAgentWorker(t, id, worker)

	data := runControl(t, "agent", "secrets", "remove", id, "API_KEY").Data(t)
	assert.Equal(t, map[string]any{"agent_id": id, "name": "API_KEY", "scope": "project"}, data)
	removals := worker.removals()
	require.Len(t, removals, 1)
	assert.Equal(t, id, removals[0].GetAgentId())
	assert.True(t, proto.Equal(storedSecret("API_KEY", cliProjectScope), removals[0].GetSecret()))
}

// A name of both scopes needs --scope, and the scope selects the one secret.
func TestAgentSecretsRemoveNeedsTheScopeOfANameOfBothScopes(t *testing.T) {
	id := fullTestID("ag-secrets-both")
	worker := &secretsWorker{secrets: []*leapmuxv1.AgentStoredSecret{
		storedSecret("API_KEY", cliProjectScope),
		storedSecret("API_KEY", cliGlobalScope),
	}}
	startAgentWorker(t, id, worker)

	f := runControl(t, "agent", "secrets", "remove", id, "API_KEY").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "stores API_KEY in both scopes; give --scope project or --scope global")
	assert.Empty(t, worker.removals())

	data := runControl(t, "agent", "secrets", "rm", id, "API_KEY", "--scope", "global").Data(t)
	assert.Equal(t, "global", data["scope"])
	removals := worker.removals()
	require.Len(t, removals, 1)
	assert.True(t, proto.Equal(storedSecret("API_KEY", cliGlobalScope), removals[0].GetSecret()))
}

func TestAgentSecretsRemoveRefusesASecretThatTheAgentDoesNotStore(t *testing.T) {
	id := fullTestID("ag-secrets-none")
	worker := &secretsWorker{secrets: []*leapmuxv1.AgentStoredSecret{storedSecret("API_KEY", cliProjectScope)}}
	startAgentWorker(t, id, worker)

	f := runControl(t, "agent", "secrets", "remove", id, "OTHER_KEY").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, "stores no secret OTHER_KEY")
	f = runControl(t, "agent", "secrets", "remove", id, "API_KEY", "--scope", "global").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, "stores no global secret API_KEY")
	f = runControl(t, "agent", "secrets", "remove", id, "API_KEY", "--scope", "team").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--scope must be project or global")
	f = runControl(t, "agent", "secrets", "remove", id, " ").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "must not be empty")
	assert.Empty(t, worker.removals())
}

func TestAgentSecretsRemoveStatesTheReasonOfAFailedRemoval(t *testing.T) {
	id := fullTestID("ag-secrets-fail")
	worker := &secretsWorker{
		secrets:   []*leapmuxv1.AgentStoredSecret{storedSecret("API_KEY", cliProjectScope)},
		removeErr: "OpenCode refused to remove API_KEY: HTTP 400",
	}
	startAgentWorker(t, id, worker)
	f := runControl(t, "agent", "secrets", "remove", id, "API_KEY").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "OpenCode refused to remove API_KEY: HTTP 400")
}
