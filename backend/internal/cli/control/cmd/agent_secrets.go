package cmd

import (
	"context"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// `agent secrets` lists and removes the secrets that the runtime of a running
// agent stores for the agent's shell commands, such as the API keys that
// OpenCode keeps after the agent asked for them (WorkerAgentService
// ListAgentSecrets and RemoveAgentSecret). No command reads or prints a value:
// the Worker never has one.

func newAgentSecretsCommand() *cobra.Command {
	return cli.Group("secrets", "List and remove the secrets that an agent's runtime stores for its shell commands",
		cli.NewLeaf(cli.Leaf{
			Use:     "list [agent]",
			Aliases: []string{"ls"},
			Short:   "List the secrets that an agent's runtime stores, by name and scope (default: this agent)",
			Long: `List the secrets that the runtime of a running agent stores and gives the
agent's shell commands, by name and scope. The values stay in the runtime.

The scope states where the runtime keeps a secret:
  - project: for the project of the agent's working directory.
  - global: for every project.

The agent must run. -q prints the name of each secret.`,
			Examples: []cli.Example{
				{Command: "leapmux agent secrets list 87a19d5f"},
			},
			Flags:    addTargetWorkspaceFlag,
			Complete: completeTargets,
			Run:      runAgentSecretsList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "remove <agent> <name>",
			Aliases:     []string{"rm"},
			Short:       "Remove a secret that an agent's runtime stores, so its shell commands no longer receive it",
			Mutates:     true,
			Destructive: true,
			Args:        map[string]string{"name": "the name of the secret, as `agent secrets list` prints it"},
			Long: `Remove one secret that the runtime of a running agent stores. The agent's
later shell commands, and those of every agent that shares the store, no
longer receive it.

A name that the runtime stores in both scopes needs --scope.`,
			Examples: []cli.Example{
				{Command: "leapmux agent secrets remove 87a19d5f PROBE_API_KEY"},
				{Comment: "Remove the global secret of a name that both scopes hold.", Command: "leapmux agent secrets remove 87a19d5f PROBE_API_KEY --scope global"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("scope", "", "the scope of the secret: "+strings.Join(enumTokens(leapmuxv1.AgentSecretScope(0)), " or "))
				addTargetWorkspaceFlag(fs)
			},
			FlagComplete: map[string]cobra.CompletionFunc{
				"scope": cobra.FixedCompletions(enumTokens(leapmuxv1.AgentSecretScope(0)), cobra.ShellCompDirectiveNoFileComp),
			},
			Complete: completeTargets,
			Run:      runAgentSecretsRemove,
		}),
	)
}

// agentSecretRow is one stored secret. It has no value field, because no
// value leaves the runtime.
type agentSecretRow struct {
	Name  string `json:"name" table:"NAME"`
	Scope string `json:"scope" table:"SCOPE"`
}

// agentSecretList holds the list alone, so the text form is its table.
type agentSecretList struct {
	Secrets []agentSecretRow `json:"secrets"`
}

// QuietLines prints the name of each secret.
func (l agentSecretList) QuietLines() []string {
	names := make([]string, 0, len(l.Secrets))
	for _, secret := range l.Secrets {
		names = append(names, secret.Name)
	}
	return names
}

type agentSecretRemoval struct {
	AgentID string `json:"agent_id"`
	Name    string `json:"name"`
	Scope   string `json:"scope"`
}

// QuietLines prints the name of the removed secret.
func (r agentSecretRemoval) QuietLines() []string { return []string{r.Name} }

// agentSecrets is one channel to the Worker of the agent that the arguments
// give.
type agentSecrets struct {
	ctx     context.Context
	agentID string
	w       workerCall
}

func (a agentSecrets) call(method string, in, out proto.Message) error {
	return a.w.Call(a.ctx, method, in, out)
}

func (a agentSecrets) list() ([]*leapmuxv1.AgentStoredSecret, error) {
	var response leapmuxv1.ListAgentSecretsResponse
	if err := a.call(leapmuxv1connect.WorkerAgentServiceListAgentSecretsProcedure, &leapmuxv1.ListAgentSecretsRequest{AgentId: a.agentID}, &response); err != nil {
		return nil, err
	}
	return response.GetSecrets(), nil
}

// runAgentSecrets resolves the agent that the arguments give, and runs body on
// one channel to its Worker.
func runAgentSecrets(inv *cli.Invocation, body func(a agentSecrets) (any, error)) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	got, err := s.resolveTab(resolve.KindAgent, inv.Arg("agent"), resolve.Need{WorkerID: true})
	if err != nil {
		return nil, err
	}
	var result any
	err = withWorkerChannel(s.ctx, s.c, got.WorkerID, func(w workerCall) error {
		var err error
		result, err = body(agentSecrets{ctx: s.ctx, agentID: got.ID, w: w})
		return err
	})
	return result, err
}

func runAgentSecretsList(inv *cli.Invocation) (any, error) {
	return runAgentSecrets(inv, func(a agentSecrets) (any, error) {
		secrets, err := a.list()
		if err != nil {
			return nil, err
		}
		rows := make([]agentSecretRow, 0, len(secrets))
		for _, secret := range secrets {
			rows = append(rows, agentSecretRow{Name: secret.GetName(), Scope: enumToken(secret.GetScope())})
		}
		return agentSecretList{Secrets: rows}, nil
	})
}

// runAgentSecretsRemove removes the secret that the name and --scope give. The
// command reads the list first, so a name that the runtime does not store
// fails as not found, where the runtime itself reports a success.
func runAgentSecretsRemove(inv *cli.Invocation) (any, error) {
	name := inv.Arg("name")
	if strings.TrimSpace(name) == "" {
		return nil, cli.Usagef("the name of the secret must not be empty")
	}
	var scope leapmuxv1.AgentSecretScope
	if token, _ := inv.Command.Flags().GetString("scope"); token != "" {
		number, ok := parseEnumToken(scope, token)
		if !ok {
			return nil, cli.Usagef("--scope must be %s, not %q", strings.Join(enumTokens(scope), " or "), token)
		}
		scope = leapmuxv1.AgentSecretScope(number)
	}
	return runAgentSecrets(inv, func(a agentSecrets) (any, error) {
		agentID := a.agentID
		secrets, err := a.list()
		if err != nil {
			return nil, err
		}
		var matches []*leapmuxv1.AgentStoredSecret
		for _, secret := range secrets {
			if secret.GetName() == name && (scope == leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_UNSPECIFIED || secret.GetScope() == scope) {
				matches = append(matches, secret)
			}
		}
		switch len(matches) {
		case 0:
			if scope != leapmuxv1.AgentSecretScope_AGENT_SECRET_SCOPE_UNSPECIFIED {
				return nil, cli.Newf(cli.CodeNotFound, "agent %s stores no %s secret %s", agentID, enumToken(scope), name).
					WithHint(`list the secrets with "leapmux agent secrets list %s"`, agentID)
			}
			return nil, cli.Newf(cli.CodeNotFound, "agent %s stores no secret %s", agentID, name).
				WithHint(`list the secrets with "leapmux agent secrets list %s"`, agentID)
		case 1:
		default:
			return nil, cli.Usagef("agent %s stores %s in both scopes; give --scope %s", agentID, name, strings.Join(enumTokens(scope), " or --scope "))
		}
		secret := matches[0]
		if err := a.call(leapmuxv1connect.WorkerAgentServiceRemoveAgentSecretProcedure, &leapmuxv1.RemoveAgentSecretRequest{AgentId: agentID, Secret: secret}, &leapmuxv1.RemoveAgentSecretResponse{}); err != nil {
			return nil, err
		}
		return agentSecretRemoval{AgentID: agentID, Name: secret.GetName(), Scope: enumToken(secret.GetScope())}, nil
	})
}
