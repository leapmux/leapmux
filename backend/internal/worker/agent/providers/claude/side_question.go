package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const firstVerifiedSideQuestionVersion = "v2.1.358"

var sideQuestionInstallation struct {
	sync.Mutex
	checkedAt time.Time
	supported bool
}

func sideQuestionVersionSupported(version string) bool {
	version = "v" + version
	return semver.IsValid(version) && semver.Compare(version, firstVerifiedSideQuestionVersion) >= 0
}

func sideQuestionReady() bool {
	if os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return false
	}
	sideQuestionInstallation.Lock()
	defer sideQuestionInstallation.Unlock()
	if time.Since(sideQuestionInstallation.checkedAt) >= time.Minute {
		version, err := providerkit.CLIVersion(context.Background(), claudeLocator, "Claude Code", agent.Options{}, 2*time.Second)
		sideQuestionInstallation.supported = err == nil && sideQuestionVersionSupported(version)
		sideQuestionInstallation.checkedAt = time.Now()
	}
	return sideQuestionInstallation.supported
}

func sideQuestionOptions(base map[string]string) map[string]string {
	options := make(map[string]string, 2)
	for _, key := range []string{agent.OptionIDModel, agent.OptionIDEffort} {
		if value, present := base[key]; present {
			options[key] = value
		}
	}
	return options
}

func sideQuestionArgs() []string {
	return []string{
		"--print", "--bare", "--restricted",
		"--strict-mcp-config", "--disallowedTools", "mcp__*",
		"--setting-sources", "", "--no-session-persistence",
		"--tools", "Read", "--permission-mode", contracts.ClaudeModeDontAsk,
	}
}

func validateSideQuestionLaunch(opts agent.Options) error {
	if opts.Session.IsFork() || opts.Session.IsResume() || opts.ResumeOutput != nil ||
		len(opts.AdditionalDirs) != 0 || opts.LoginShell || opts.AgentDirs == nil {
		return errors.New("a Claude Code side question requires isolated launch settings")
	}
	env := envutil.PinEnv(os.Environ(), opts.ExtraEnv...)
	if !slices.ContainsFunc(envutil.ValuesFor(env, "ANTHROPIC_API_KEY"), nonempty) &&
		!slices.ContainsFunc(envutil.ValuesFor(env, "ANTHROPIC_AUTH_TOKEN"), nonempty) {
		return errors.New("set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN to use Claude Code for a side question")
	}
	return nil
}

func nonempty(value string) bool {
	return value != ""
}

// The initialize response precedes the first prompt. Refuse older programs and
// a different effective permission mode before giving Claude the question.
func (a *Agent) confirmSideQuestionLaunch(payload json.RawMessage) error {
	var observed struct {
		Version        string `json:"claude_code_version"`
		PermissionMode string `json:"current_permission_mode"`
	}
	if err := json.Unmarshal(payload, &observed); err != nil {
		return fmt.Errorf("read Claude Code side question settings: %w", err)
	}
	if !sideQuestionVersionSupported(observed.Version) ||
		observed.PermissionMode != contracts.ClaudeModeDontAsk {
		return errors.New("the installed Claude Code could not confirm a read-only side question session")
	}
	a.Mu.Lock()
	a.confirmPermissionModeLocked(observed.PermissionMode)
	a.Mu.Unlock()
	return nil
}
