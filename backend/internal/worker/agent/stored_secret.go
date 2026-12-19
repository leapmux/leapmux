package agent

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// StoredSecret is one secret that an agent's runtime stores for the agent's
// shell commands, such as an API key that the user gave the agent: its name and
// its scope. It holds no value, and no StoredSecretStore hands one out.
type StoredSecret struct {
	Name  string
	Scope leapmuxv1.AgentSecretScope
}

// StoredSecretStore is an optional interface for a RUNNING agent whose runtime
// stores secrets that LeapMux can list and remove, such as OpenCode's secret
// store. The service type-asserts it on the live Agent.
//
// A store never returns a value: an implementation drops each value that its
// runtime returns before the secret leaves the provider package. The error of
// each method states the reason of the failure in words for the user, such as a
// store that the user turned off.
type StoredSecretStore interface {
	// ListStoredSecrets lists the secrets that the agent's shell commands
	// receive: those of the agent's project, and those of every project. The
	// list is ordered by name, then by scope.
	ListStoredSecrets(ctx context.Context) ([]StoredSecret, error)
	// RemoveStoredSecret deletes one stored secret, so the agent's later shell
	// commands no longer receive it.
	RemoveStoredSecret(ctx context.Context, secret StoredSecret) error
}
