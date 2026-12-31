package claude

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func sideQuestionOptions(base map[string]string) map[string]string {
	return agent.CopySideQuestionOptions(base, nil, agent.OptionIDModel, agent.OptionIDEffort)
}

func sideQuestionArgs() []string {
	return []string{
		"--print",
		"--strict-mcp-config", "--disallowedTools", "mcp__*",
		"--no-session-persistence",
		"--tools", "Read", "--permission-mode", contracts.ClaudeModeDontAsk,
	}
}

func validateSideQuestionLaunch(opts agent.Options) error {
	if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil ||
		len(opts.AdditionalDirs) != 0 || opts.LoginShell || opts.AgentDirs == nil {
		return errors.New("a Claude Code side question requires isolated launch settings")
	}
	return nil
}

// The initialize response precedes the first prompt. Refuse a different
// effective permission mode before giving Claude the question.
func (a *Agent) confirmSideQuestionLaunch(payload json.RawMessage) error {
	var observed struct {
		PermissionMode string `json:"current_permission_mode"`
	}
	if err := json.Unmarshal(payload, &observed); err != nil {
		return fmt.Errorf("read Claude Code side question settings: %w", err)
	}
	if observed.PermissionMode != contracts.ClaudeModeDontAsk {
		return errors.New("the installed Claude Code could not confirm a read-only side question session")
	}
	a.Mu.Lock()
	a.confirmPermissionModeLocked(observed.PermissionMode)
	a.Mu.Unlock()
	return nil
}
