package agentenv

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestEveryAgentProviderIsAuditedInProviderEnvMarkers(t *testing.T) {
	t.Parallel()

	for ordinal, name := range leapmuxv1.AgentProvider_name {
		provider := leapmuxv1.AgentProvider(ordinal)
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			continue
		}
		_, ok := providerEnvMarkers[provider]
		assert.Truef(t, ok, "AgentProvider %s (%d) must have an audited entry in providerEnvMarkers", name, ordinal)
	}
	for provider := range providerEnvMarkers {
		assert.NotEqual(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, provider)
		_, ok := leapmuxv1.AgentProvider_name[int32(provider)]
		assert.Truef(t, ok, "providerEnvMarkers contains unknown AgentProvider %d", provider)
	}
}

func TestSlicesHaveNoDuplicatesOrBlankKeys(t *testing.T) {
	t.Parallel()

	for name, keys := range map[string][]string{
		"HarnessDetectionMarkers": HarnessDetectionMarkers,
		"IdentityScrubKeys":       IdentityScrubKeys,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NotEmpty(t, keys)

			seen := make(map[string]struct{}, len(keys))
			for _, key := range keys {
				assert.NotEmpty(t, key, "key must not be empty")
				assert.Equal(t, strings.TrimSpace(key), key, "key %q must not contain surrounding whitespace", key)
				_, duplicate := seen[key]
				assert.Falsef(t, duplicate, "%s contains duplicate key %q", name, key)
				seen[key] = struct{}{}
			}
		})
	}
}

func TestHarnessDetectionMarkersCoverSupportedHarnesses(t *testing.T) {
	t.Parallel()

	expected := []string{
		// Claude Code
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID", "CLAUDE_CODE_SSE_PORT", "CLAUDE_PLUGIN_ROOT",
		// Codex
		"CODEX_CI", "CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "CODEX_SANDBOX",
		// Cursor
		"CURSOR_AGENT", "CURSOR_CONVERSATION_ID", "CURSOR_SANDBOX",
		// GitHub Copilot CLI
		"COPILOT_CLI_BINARY_VERSION", "COPILOT_RUN_APP", "COPILOT_AGENT_SESSION_ID",
		// OpenCode, Kilo, MiMo Code
		"OPENCODE", "OPENCODE_CLIENT", "OPENCODE_RUN_ID",
		"KILO_CLIENT", "KILO_PID", "KILO_RUN_ID",
		"MIMOCODE", "MIMOCODE_CLIENT", "MIMOCODE_PID", "MIMOCODE_RUN_ID",
		// Goose, Pi, Oh My Pi, Reasonix
		"GOOSE_TERMINAL", "PI_CODING_AGENT", "PI_SESSION_ID", "PI_SESSION_FILE", "REASONIX_PLUGIN_ROOT",
		// ZCode, Codewhale, Kimi Code, Qwen Code
		"ZCODE_SESSION_ID", "ZCODE_PROJECT_DIR",
		"CODEWHALE_SANDBOX", "DEEPSEEK_SANDBOX", "CODEWHALE_SESSION_ID",
		"KIMI_CODE_SESSION_ID", "KIMI_CODE_WORKSPACE_ID",
		"QWEN_CODE", "QWEN_CODE_SESSION_ID",
		// Grok Build, Kiro, Amp, Cline
		"GROK_SESSION_ID",
		"KIRO_SESSION_ID", "KIRO_CHAT_SHELL", "AMAZON_Q_CHAT_SHELL",
		"AMP_THREAD_ID", "AMP_CURRENT_THREAD_ID",
		"CLINE_ACTIVE", "CLINE_SANDBOX", "CLINE_RUN_AS_HUB_DAEMON",
		// CodeBuddy, Junie, Letta, Dirac, Qoder
		"CODEBUDDY", "CODEBUDDY_SESSION_ID", "CODEBUDDY_SESSION_KIND",
		"JUNIE_SESSION_ID", "MATTERHORN_SESSION_ID",
		"LETTA_AGENT_ID", "LETTA_CONVERSATION_ID",
		"DIRAC_ACTIVE",
		"QODER_SESSION_ID", "QODER_CLI_VERSION",
		// Factory Droid, Command Code, DeepSeek Harness
		"FACTORY_SESSION_PARENT_ID", "DROID_PARENT_SESSION_ID", "DROID_SANDBOXED",
		"COMMANDCODE_SCRATCHPAD", "COMMAND_CODE_WORKTREE_NAME",
		"DSH_SHELL", "DSH_SESSION_ID",
		// Gemini CLI, Muse Code, Antigravity CLI, Aider
		"GEMINI_CLI", "GEMINI_CLI_IN_SHELL", "GEMINI_CLI_NESTED_SESSION",
		"MUSE_SESSION_ID", "MUSE_THREAD_ID", "MUSE_TOOL_USE_ID",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_LS_ADDRESS",
		"AIDER",
	}

	for _, key := range expected {
		assert.Containsf(t, HarnessDetectionMarkers, key, "HarnessDetectionMarkers must include %q", key)
	}
}

func TestProviderDetectionMarkers(t *testing.T) {
	t.Parallel()

	claude := ProviderDetectionMarkers(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	assert.Contains(t, claude, "CLAUDECODE")
	assert.Contains(t, claude, "CLAUDE_CODE_SESSION_ID")
	// Returned slice must be an isolated copy.
	claude[0] = "MUTATED"
	assert.Contains(t, ProviderDetectionMarkers(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), "CLAUDECODE")

	assert.Empty(t, ProviderDetectionMarkers(leapmuxv1.AgentProvider_AGENT_PROVIDER_FAST_AGENT))
	assert.Empty(t, ProviderDetectionMarkers(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED))
}

func TestHarnessDetectionMarkersExcludeGenericAndPreferenceKeys(t *testing.T) {
	t.Parallel()

	excluded := []string{
		// Generic trace, memory, transcript, and ambient agent keys.
		"TRACEPARENT", "TRACESTATE", "AI_AGENT", "AGENT",
		"AGENT_ID", "AGENT_SESSION_ID", "AGENT_THREAD_ID",
		"CONVERSATION_ID", "MEMORY_DIR", "TRANSCRIPT_PATH",
		// User-configurable effort overrides and auth/config dirs.
		"CLAUDE_EFFORT", "CLAUDE_CODE_EFFORT_LEVEL",
		"CLAUDE_CONFIG_DIR", "GEMINI_API_KEY", "OPENAI_API_KEY", "LEAPMUX_HUB",
		// CI is checked separately by callers that want to include CI.
		"CI",
	}

	for _, key := range excluded {
		assert.NotContainsf(t, HarnessDetectionMarkers, key, "HarnessDetectionMarkers must exclude %q to avoid shell false positives", key)
	}
}

func TestIdentityScrubKeysPreservePrimaryRCMarkersAndUserConfig(t *testing.T) {
	t.Parallel()

	excluded := []string{
		// Primary rc-detection and entrypoint markers handled by individual providers.
		"CLAUDECODE", "CODEX_CI", "OPENCODE_CLIENT", "KILO_CLIENT",
		"MIMOCODE_CLIENT", "CLAUDE_CODE_ENTRYPOINT",
		// Standalone detection-only markers.
		"OPENCODE", "GEMINI_CLI", "ANTIGRAVITY_AGENT", "CURSOR_AGENT", "AIDER",
		// Auth, config, and directory variables that must survive scrubbing.
		"CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY",
		"CODEX_HOME", "OPENCODE_CONFIG", "PI_CODING_AGENT_DIR",
		"AMP_URL", "CLINE_DIR", "CLINE_DATA_DIR",
	}

	for _, key := range excluded {
		assert.NotContainsf(t, IdentityScrubKeys, key, "IdentityScrubKeys must exclude %q", key)
	}
}

func TestIdentityScrubKeysIncludeScrubOnlyAndSharedSessionKeys(t *testing.T) {
	t.Parallel()

	required := []string{
		"TRACEPARENT", "TRACESTATE", "AI_AGENT", "AGENT",
		"AGENT_ID", "AGENT_SESSION_ID", "AGENT_THREAD_ID",
		"CONVERSATION_ID", "MEMORY_DIR", "TRANSCRIPT_PATH",
		"CLAUDE_CODE_EFFORT_LEVEL", "CLAUDE_EFFORT",
		"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "OPENCODE_RUN_ID",
		"KILO_RUN_ID", "MIMOCODE_RUN_ID", "QWEN_CODE_SESSION_ID",
		"LETTA_AGENT_ID", "AMP_THREAD_ID", "CLINE_SANDBOX",
		"ZCODE_SESSION_ID", "KIMI_CODE_SESSION_ID", "CODEBUDDY_SESSION_ID",
		"JUNIE_SESSION_ID", "DIRAC_ACTIVE", "QODER_SESSION_ID",
		"DSH_SHELL", "MUSE_SESSION_ID", "ANTIGRAVITY_CONVERSATION_ID",
	}

	for _, key := range required {
		assert.Containsf(t, IdentityScrubKeys, key, "IdentityScrubKeys must include %q", key)
	}
	for provider, env := range providerEnvMarkers {
		for _, key := range env.SessionMarkers {
			assert.Containsf(t, IdentityScrubKeys, key, "IdentityScrubKeys must include session marker %q for %v", key, provider)
			assert.Containsf(t, HarnessDetectionMarkers, key, "HarnessDetectionMarkers must include session marker %q for %v", key, provider)
		}
		for _, key := range env.PrimaryDetectionMarkers {
			assert.Containsf(t, HarnessDetectionMarkers, key, "HarnessDetectionMarkers must include primary marker %q for %v", key, provider)
		}
	}
}
