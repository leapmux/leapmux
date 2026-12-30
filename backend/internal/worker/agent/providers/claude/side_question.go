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

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

const verifiedSideQuestionVersion = "2.1.358"

var sideQuestionInstallation struct {
	sync.Mutex
	checkedAt time.Time
	supported bool
}

func sideQuestionVersionSupported(version string) bool {
	return version == verifiedSideQuestionVersion
}

func sideQuestionReady() bool {
	if os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return false
	}
	sideQuestionInstallation.Lock()
	defer sideQuestionInstallation.Unlock()
	if time.Since(sideQuestionInstallation.checkedAt) >= time.Minute {
		sideQuestionInstallation.supported = probeSideQuestionLaunch()
		sideQuestionInstallation.checkedAt = time.Now()
	}
	return sideQuestionInstallation.supported
}

// Discovery checks the same native exchange as an isolated query. It sends no
// user input and uses an empty working directory.
func probeSideQuestionLaunch() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	work, err := os.MkdirTemp("", "leapmux-claude-side-question-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(work) }()
	dirs, err := agentdir.Start(ctx, agentdir.Config{
		Bases: []string{work},
		Specs: []agentdir.Spec{*Registration().AgentDir},
	})
	if err != nil {
		return false
	}
	defer func() { <-dirs.Swept() }()
	process, err := Start(ctx, agent.Options{
		AgentID:        "claude-side-question-probe",
		WorkingDir:     work,
		AgentDirs:      dirs,
		Shell:          terminal.ResolveDefaultShell(),
		StartupTimeout: 3 * time.Second,
		SideQuestion:   true,
		SkipGitExclude: true,
	}, agent.NewProbeProviderServices())
	if err != nil {
		return false
	}
	process.Stop()
	_ = process.Wait()
	return true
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
		"--print", "--bare", "--restricted", "--safe-mode",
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

// Claude can apply managed settings in restricted and safe modes. Its settings
// reply must confirm that those sources added no effective configuration.
func (a *Agent) confirmSideQuestionSettings(ctx context.Context, timeout time.Duration) error {
	reply, err := a.sendControlAndWait(ctx, `{"subtype":"get_settings"}`, timeout)
	if err != nil {
		return fmt.Errorf("read Claude Code side question settings: %w", err)
	}
	var settings struct {
		Effective map[string]json.RawMessage `json:"effective"`
		Sources   []json.RawMessage          `json:"sources"`
	}
	if err := json.Unmarshal(reply.RawResponse, &settings); err != nil {
		return fmt.Errorf("read Claude Code side question settings: %w", err)
	}
	if settings.Effective == nil || len(settings.Effective) != 0 || settings.Sources == nil || len(settings.Sources) != 0 {
		return errors.New("the Claude Code session loaded settings that a side question cannot use")
	}
	return a.Context().Err()
}
