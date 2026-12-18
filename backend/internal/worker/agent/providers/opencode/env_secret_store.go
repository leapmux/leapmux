package opencode

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The Agent lists and removes the secrets of OpenCode's store
// (agent.StoredSecretStore), which env_secret.go fills when the model asks
// for a secret:
//
//   - `GET /api/experimental/secret?projectID=` lists the global secrets and the
//     secrets of one project, by name and scope. OpenCode states no value.
//   - `DELETE /api/experimental/secret?name=&scope=&projectID=` removes one. A
//     project secret states its project, and a global secret states none.
//
// The project is the one of the root session. OpenCode keeps each project
// secret by the project of the directory, so every session of the agent shares
// it.

var _ agent.StoredSecretStore = (*Agent)(nil)

const openCodeEnvSecretPath = "/api/experimental/secret"

// openCodeEnvSecretScopes maps OpenCode's scopes to the neutral ones.
var openCodeEnvSecretScopes = map[string]leapmuxv1.AgentSecretScope{
	openCodeEnvSecretScopeProject: leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT,
	openCodeEnvSecretScopeGlobal:  leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL,
}

// ListStoredSecrets lists the secrets of OpenCode's store that the agent's
// shell commands receive: the global ones and those of the agent's project.
//
// The reply reads into the name and the scope of each secret only, so a value
// that the reply holds never leaves this function. The list skips a secret of a
// scope that LeapMux does not know.
func (a *Agent) ListStoredSecrets(ctx context.Context) ([]agent.StoredSecret, error) {
	projectID, err := a.envSecretProject(ctx)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Data []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		} `json:"data"`
	}
	if err := a.rpc.callQuery(ctx, http.MethodGet, openCodeEnvSecretPath, url.Values{"projectID": {projectID}}, nil, &reply); err != nil {
		return nil, openCodeEnvSecretStoreError("list the secrets that it stores", err)
	}
	secrets := make([]agent.StoredSecret, 0, len(reply.Data))
	for _, summary := range reply.Data {
		scope, known := openCodeEnvSecretScopes[summary.Scope]
		if summary.Name == "" || !known {
			continue
		}
		secrets = append(secrets, agent.StoredSecret{Name: summary.Name, Scope: scope})
	}
	slices.SortFunc(secrets, func(left, right agent.StoredSecret) int {
		return cmp.Or(cmp.Compare(left.Name, right.Name), cmp.Compare(left.Scope, right.Scope))
	})
	return secrets, nil
}

// RemoveStoredSecret removes one secret from OpenCode's store. OpenCode
// answers a removal of a secret that it does not hold as a success.
func (a *Agent) RemoveStoredSecret(ctx context.Context, secret agent.StoredSecret) error {
	query := url.Values{"name": {secret.Name}}
	switch secret.Scope {
	case leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_PROJECT:
		projectID, err := a.envSecretProject(ctx)
		if err != nil {
			return err
		}
		query.Set("scope", openCodeEnvSecretScopeProject)
		query.Set("projectID", projectID)
	case leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_GLOBAL:
		query.Set("scope", openCodeEnvSecretScopeGlobal)
	default:
		return fmt.Errorf("OpenCode keeps no secret in the scope %v", secret.Scope)
	}
	if err := a.rpc.callQuery(ctx, http.MethodDelete, openCodeEnvSecretPath, query, nil, nil); err != nil {
		return openCodeEnvSecretStoreError("remove "+secret.Name, err)
	}
	return nil
}

// envSecretProject is the project of the root session, which OpenCode keeps
// the project secrets of the agent by.
func (a *Agent) envSecretProject(ctx context.Context) (string, error) {
	run, err := a.rootRun()
	if err != nil {
		return "", fmt.Errorf("OpenCode has no session to read its secrets for: %w", err)
	}
	session, err := a.rpc.session(ctx, run.id)
	if err != nil {
		return "", fmt.Errorf("OpenCode could not state the project of its session: %w", err)
	}
	if session.ProjectID == "" {
		return "", errors.New("OpenCode states no project for its session")
	}
	return session.ProjectID, nil
}

// openCodeEnvSecretStoreError states why a request about OpenCode's secret
// store failed:
//
//   - A refusal states the message of OpenCode's reply, such as the store that
//     the env_secrets flag leaves off, else the status of the reply.
//   - A failure of OpenCode's server states the status only. The reply of a
//     failure that the server did not plan can hold anything that it read.
//   - Any other failure keeps its error, which holds no reply.
func openCodeEnvSecretStoreError(action string, err error) error {
	var status *providerkit.HTTPStatusError
	if !errors.As(err, &status) {
		return fmt.Errorf("OpenCode could not %s: %w", action, err)
	}
	if openCodeDeliveryUncertain(err) {
		return fmt.Errorf("OpenCode could not %s (HTTP %d)", action, status.StatusCode)
	}
	reason := fmt.Sprintf("HTTP %d", status.StatusCode)
	var reply struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(status.Body), &reply) == nil && strings.TrimSpace(reply.Message) != "" {
		reason = strings.TrimSpace(reply.Message)
	}
	return fmt.Errorf("OpenCode refused to %s: %s", action, reason)
}
