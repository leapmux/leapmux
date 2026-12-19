package opencode

import (
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// storeRequest is one request that the test server of OpenCode received.
type storeRequest struct {
	method, path string
	query        url.Values
}

// secretStoreAgent is an Agent whose root session ses_1 belongs to the project
// prj_1. store answers each request to the secret store, and the agent records
// it.
func secretStoreAgent(t *testing.T, store http.HandlerFunc) (*Agent, func() []storeRequest) {
	t.Helper()
	var mu sync.Mutex
	var requests []storeRequest
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_1" {
			_, _ = w.Write([]byte(`{"data":{"id":"ses_1","projectID":"prj_1","location":{"directory":"/project"}}}`))
			return
		}
		mu.Lock()
		requests = append(requests, storeRequest{method: r.Method, path: r.URL.Path, query: r.URL.Query()})
		mu.Unlock()
		store(w, r)
	})
	a, _ := assemblyAgent(t, rpc)
	return a, func() []storeRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]storeRequest(nil), requests...)
	}
}

const (
	projectScope = leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT
	globalScope  = leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL
)

// The list reads the global secrets and those of the project of the root
// session, ordered by name and scope. No value of the reply leaves the list.
func TestListStoredSecretsReadsTheSecretsOfTheProjectWithoutAValue(t *testing.T) {
	t.Parallel()
	a, requests := secretStoreAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"sec_3","name":"ZED_KEY","scope":"global","timeCreated":1,"timeUpdated":1},
			{"id":"sec_2","name":"API_KEY","scope":"project","projectID":"prj_1","timeCreated":1,"timeUpdated":1,"value":"` + envSecretValue + `"},
			{"id":"sec_1","name":"API_KEY","scope":"global","timeCreated":1,"timeUpdated":1},
			{"id":"sec_4","name":"TEAM_KEY","scope":"team","timeCreated":1,"timeUpdated":1},
			{"id":"sec_5","name":"","scope":"global","timeCreated":1,"timeUpdated":1}]}`))
	})
	secrets, err := a.ListStoredSecrets(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []agent.StoredSecret{
		{Name: "API_KEY", Scope: projectScope},
		{Name: "API_KEY", Scope: globalScope},
		{Name: "ZED_KEY", Scope: globalScope},
	}, secrets, "the list skips a scope that LeapMux does not know and a secret without a name")
	assert.Equal(t, []storeRequest{{method: http.MethodGet, path: "/api/experimental/secret", query: url.Values{"projectID": {"prj_1"}}}}, requests())
}

func TestListStoredSecretsOfAnEmptyStoreIsEmpty(t *testing.T) {
	t.Parallel()
	a, _ := secretStoreAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	secrets, err := a.ListStoredSecrets(t.Context())
	require.NoError(t, err)
	assert.Empty(t, secrets)
}

// A project secret states its project, and a global secret states none, as
// OpenCode requires.
func TestRemoveStoredSecretStatesTheProjectOfAProjectSecretOnly(t *testing.T) {
	t.Parallel()
	a, requests := secretStoreAgent(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	require.NoError(t, a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY", Scope: projectScope}))
	require.NoError(t, a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY", Scope: globalScope}))
	assert.Equal(t, []storeRequest{
		{method: http.MethodDelete, path: "/api/experimental/secret", query: url.Values{"name": {"API_KEY"}, "scope": {"project"}, "projectID": {"prj_1"}}},
		{method: http.MethodDelete, path: "/api/experimental/secret", query: url.Values{"name": {"API_KEY"}, "scope": {"global"}}},
	}, requests())
	assert.Error(t, a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY"}), "OpenCode keeps no secret without a scope")
	assert.Len(t, requests(), 2)
}

// A refusal states OpenCode's reason, so the user reads why. A failure of the
// server states its status only.
func TestStoredSecretErrorsStateTheReasonOfOpenCode(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status       int
		body, reason string
	}{
		"the flag off": {
			http.StatusForbidden,
			`{"_tag":"ForbiddenError","message":"Environment secrets are disabled; enable experimental.env_secrets."}`,
			"OpenCode refused to remove API_KEY: Environment secrets are disabled; enable experimental.env_secrets.",
		},
		"a refusal without a message": {http.StatusBadRequest, `not json`, "OpenCode refused to remove API_KEY: HTTP 400"},
		"a server failure": {
			http.StatusInternalServerError,
			`{"message":"` + envSecretValue + `"}`,
			"OpenCode could not remove API_KEY (HTTP 500)",
		},
	} {
		a, _ := secretStoreAgent(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		err := a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY", Scope: projectScope})
		require.Error(t, err, name)
		assert.Equal(t, tc.reason, err.Error(), name)
		_, err = a.ListStoredSecrets(t.Context())
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "list the secrets that it stores", name)
		assert.NotContains(t, err.Error(), envSecretValue, name)
	}
}

func TestStoredSecretsNeedTheProjectOfTheSession(t *testing.T) {
	t.Parallel()
	var storeRequests atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_1" {
			_, _ = w.Write([]byte(`{"data":{"id":"ses_1","location":{"directory":"/project"}}}`))
			return
		}
		storeRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	a, _ := assemblyAgent(t, rpc)
	_, err := a.ListStoredSecrets(t.Context())
	require.EqualError(t, err, "OpenCode states no project for its session")
	require.EqualError(t, a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY", Scope: projectScope}), "OpenCode states no project for its session")
	require.NoError(t, a.RemoveStoredSecret(t.Context(), agent.StoredSecret{Name: "API_KEY", Scope: globalScope}), "a global secret needs no project")
	assert.EqualValues(t, 1, storeRequests.Load())
}
