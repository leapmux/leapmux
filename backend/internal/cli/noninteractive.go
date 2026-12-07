package cli

import (
	"os"
	"strings"

	"github.com/leapmux/leapmux/internal/util/agentenv"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// NoPromptEnv disables interactive prompts regardless of terminal detection.
// Presence is the whole test, matching NO_COLOR: any non-empty value turns
// prompting off.
const NoPromptEnv = controlenv.NoPromptVariable

// isTruthyEnv reports whether a CI or coding-agent environment marker is set
// to an active value. Empty strings, "0", and "false" (case-insensitive) are
// treated as inactive so operators can explicitly disable a marker.
func isTruthyEnv(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	switch strings.ToLower(trimmed) {
	case "0", "false":
		return false
	default:
		return true
	}
}

// NonInteractiveReason reports why the current environment disables interactive
// prompts and animated spinners even if a PTY is attached, or "" when no
// non-interactive environment signal is active.
//
// Checked in order:
//  1. LEAPMUX_CONTROL_NO_PROMPT (any non-empty value)
//  2. LEAPMUX_CONTROL_TAB_TYPE=agent (human LeapMux terminal tabs stay interactive)
//  3. CI (truthy value)
//  4. Unambiguous coding-agent harness markers (agentenv.HarnessDetectionMarkers)
func NonInteractiveReason() string {
	if os.Getenv(NoPromptEnv) != "" {
		return NoPromptEnv + " is set"
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv(controlenv.TabTypeVariable)), "agent") {
		return controlenv.TabTypeVariable + "=agent"
	}
	if isTruthyEnv(os.Getenv("CI")) {
		return "CI is set"
	}
	for _, key := range agentenv.HarnessDetectionMarkers {
		if isTruthyEnv(os.Getenv(key)) {
			return key + " is set"
		}
	}
	return ""
}

// PromptsAllowed reports whether this process may open an interactive prompt
// reading from in, honoring non-interactive environment signals and terminal
// detection.
func PromptsAllowed(in *os.File) bool {
	return NonInteractiveReason() == "" && IsTerminalFile(in)
}

// NoPromptReason states why this process may not open an interactive prompt so
// error hints tell the caller which condition to change or which flags to pass.
func NoPromptReason() string {
	if reason := NonInteractiveReason(); reason != "" {
		return reason
	}
	return "stdin is not a terminal"
}

// ClearNonInteractiveEnv clears every environment variable checked by
// NonInteractiveReason for tests that exercise interactive terminal flows
// (for example, when `go test` runs inside CI or a coding agent).
func ClearNonInteractiveEnv(t interface{ Setenv(string, string) }) {
	t.Setenv(NoPromptEnv, "")
	t.Setenv(controlenv.TabTypeVariable, "")
	t.Setenv("CI", "")
	for _, key := range agentenv.HarnessDetectionMarkers {
		t.Setenv(key, "")
	}
}
