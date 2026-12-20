//go:build setup_e2e

package service

import (
	"context"
	"errors"
	"os"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

const restartPromptTitle = "LEAPMUX_E2E_RESTART_PROMPT_AGENT"

func restartFixturePrompt(ctx context.Context, title string, confirm agent.StartupPromptConfirmer) error {
	if title == "" || title != os.Getenv(restartPromptTitle) {
		return nil
	}
	ok, err := confirm(ctx, agent.StartupPrompt{
		Title:        "Review fixture instructions",
		Description:  "Continue to start the replacement process.",
		ConfirmLabel: "Continue", CancelLabel: "Cancel", WaitingMessage: "Waiting for confirmation…", ProceedMessage: "Restarting…",
	})
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the fixture launch was declined")
	}
	return nil
}
