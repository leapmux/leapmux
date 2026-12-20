//go:build !setup_e2e

package service

import (
	"context"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

func restartFixturePrompt(context.Context, string, agent.StartupPromptConfirmer) error { return nil }
