package claude

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
)

// thirdPartyProviderEnvVars are the env vars that indicate a third-party LLM
// provider is in use, meaning --model/--effort args should not be passed.
var thirdPartyProviderEnvVars = []string{
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_USE_VERTEX",
}

// claudeMetaCanChangeModelAndEffort is the preamble metadata key through which the
// shell wrapper reports whether the user's shell sets up a third-party provider:
// "false" when it does, so the session hides the model/effort UI.
const claudeMetaCanChangeModelAndEffort = "can_change_model_and_effort"

// claudeModelEffortGate gates Claude's --model/--effort arguments on the environment
// the user's shell sets up. detectThirdPartyProvider reads only the settings files
// and the worker's own environment, and a provider exported by a shell profile is
// visible to neither. So the check runs inside the shell, and a default-model launch
// with no arguments to send still asks for it: its answer is what decides whether
// the model/effort UI shows.
func claudeModelEffortGate(modelEffortArgs []string) *shellwrap.EnvGatedArgs {
	return &shellwrap.EnvGatedArgs{
		EnvVars: thirdPartyProviderEnvVars,
		MetaKey: claudeMetaCanChangeModelAndEffort,
		Args:    modelEffortArgs,
	}
}

// detectThirdPartyProvider checks whether any third-party LLM provider env
// vars are configured, either in Claude Code settings files or in the process
// environment. Settings are merged in priority order per Claude Code docs:
// User (lowest) < Project < Local < Managed (highest).
func detectThirdPartyProvider(homeDir, workingDir string) bool {
	return detectThirdPartyProviderWithEnv(homeDir, workingDir, os.Getenv)
}

func detectThirdPartyProviderWithEnv(homeDir, workingDir string, getenv func(string) string) bool {
	// Merge env vars from settings files (lowest to highest priority).
	merged := make(map[string]string)

	// 1. User settings (lowest priority).
	if homeDir != "" {
		mergeSettingsEnv(merged, filepath.Join(homeDir, ".claude", "settings.json"))
	}

	// 2. Project and local settings (skip when workingDir is empty so we never
	// read relative to the Worker process working directory).
	if workingDir != "" {
		mergeSettingsEnv(merged, filepath.Join(workingDir, ".claude", "settings.json"))
		mergeSettingsEnv(merged, filepath.Join(workingDir, ".claude", "settings.local.json"))
	}

	// 4. Managed settings (highest priority).
	if path := managedSettingsPath(); path != "" {
		mergeSettingsEnv(merged, path)
	}

	// Check merged settings for third-party provider vars.
	for _, key := range thirdPartyProviderEnvVars {
		if v, ok := merged[key]; ok && v != "" {
			return true
		}
	}

	// Also check environment (process or probed launch shell).
	for _, key := range thirdPartyProviderEnvVars {
		if getenv(key) != "" {
			return true
		}
	}

	return false
}

// mergeSettingsEnv reads a Claude Code settings JSON file and merges its "env"
// entries into dst. Later calls override earlier values for the same key.
func mergeSettingsEnv(dst map[string]string, path string) {
	data, err := regularfile.Read(path, regularfile.ConfigLimit)
	if err != nil {
		return // File doesn't exist or unreadable — skip silently.
	}

	var settings struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return // Malformed JSON — skip silently.
	}

	maps.Copy(dst, settings.Env)
}

// managedSettingsPath returns the OS-specific path for managed settings.
func managedSettingsPath() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode/managed-settings.json"
	case "linux":
		return "/etc/claude-code/managed-settings.json"
	case "windows":
		return `C:\Program Files\ClaudeCode\managed-settings.json`
	default:
		return ""
	}
}
