//go:build setup_e2e

package service

import (
	"context"
	"errors"
	"os"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

const restartPromptTitle = "LEAPMUX_E2E_RESTART_PROMPT_AGENT"

func (svc *Service) initialAgentLauncher() agentLauncher {
	return svc.withRestartPrompt(svc.Agents.StartAgent, os.Getenv(restartPromptTitle))
}

func (svc *Service) withRestartPrompt(start agentLauncher, title string) agentLauncher {
	if title == "" {
		return start
	}
	return func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		state, ok := svc.AgentStartup.readSnapshot(opts.AgentID)
		if !ok || !state.manualRestart {
			return start(ctx, opts, sink)
		}
		row, err := svc.Queries.GetAgentByID(ctx, opts.AgentID)
		if err != nil {
			return nil, err
		}
		if row.Title != title {
			return start(ctx, opts, sink)
		}
		ok, err = opts.ConfirmStartupPrompt(ctx, agent.StartupPrompt{
			Title:        "Review fixture instructions",
			Description:  "Continue to start the replacement process.",
			ConfirmLabel: "Continue", CancelLabel: "Cancel", WaitingMessage: "Waiting for confirmation…", ProceedMessage: "Restarting…",
		})
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("the fixture launch was declined")
		}
		return start(ctx, opts, sink)
	}
}
