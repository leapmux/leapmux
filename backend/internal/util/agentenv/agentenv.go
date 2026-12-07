// Package agentenv holds the single source of truth for coding-agent harness
// environment variables shared across the Worker and the control CLI:
//   - HarnessDetectionMarkers identifies processes running inside a coding-agent
//     harness so CLI commands avoid interactive prompts, spinners, and
//     disruptive window focus changes.
//   - IdentityScrubKeys lists the environment variables that the Worker removes
//     from spawned child agents so an agent started from a Worker running inside
//     another harness does not inherit a parent session, sandbox, or trace.
//
// Every registered AgentProvider declares its audited environment markers in
// providerEnvMarkers below; both slices derive from that single per-provider
// table so new providers stay aligned across detection and scrubbing.
package agentenv

import (
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ProviderEnv describes the unambiguous harness environment variables for one
// coding-agent provider:
//   - PrimaryDetectionMarkers are detected by the CLI as harness markers, but
//     IdentityScrubKeys intentionally omits them (because the provider handles
//     its own rc-detection/entrypoint variable before FinalizeAgentEnv runs, or
//     the variable is detection-only).
//   - SessionMarkers are session, nesting, and sandbox variables injected into
//     child commands. They belong to both HarnessDetectionMarkers and
//     IdentityScrubKeys.
type ProviderEnv struct {
	PrimaryDetectionMarkers []string
	SessionMarkers          []string
}

// providerEnvMarkers is the exhaustive per-provider audit of unambiguous
// harness and child-session environment variables for every supported
// AgentProvider. An empty entry records that the provider was audited and
// injects no provider-specific variable into ordinary shell commands.
var providerEnvMarkers = map[leapmuxv1.AgentProvider]ProviderEnv{
	// Claude Code: CLI rc-detection/entrypoint markers, child-env session/project
	// markers, IDE/MCP SSE bridge port, and plugin root.
	// CLAUDE_CODE_SSE_PORT is injected into IDE/MCP-integrated terminals; an
	// inheriting child auto-connects to the parent's IDE bridge.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE: {
		PrimaryDetectionMarkers: []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"},
		SessionMarkers: []string{
			"CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID", "CLAUDE_PROJECT_DIR",
			"CLAUDE_CODE_SSE_PORT", "CLAUDE_PLUGIN_ROOT",
		},
	},
	// Codex: rc-detection marker plus thread/session/tool-call/version/profile/
	// sandbox/network-proxy markers injected by codex-rs exec_env.rs.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX: {
		PrimaryDetectionMarkers: []string{"CODEX_CI"},
		SessionMarkers: []string{
			"CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID",
			"CODEX_VERSION", "CODEX_PERMISSION_PROFILE",
			"CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED",
			"CODEX_NETWORK_PROXY_ACTIVE", "CODEX_NETWORK_ALLOW_LOCAL_BINDING",
			"CODEX_ROLLOUT_TRACE_ROOT",
		},
	},
	// Cursor: agent harness marker plus conversation/request/sandbox/trace ids.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CURSOR: {
		PrimaryDetectionMarkers: []string{"CURSOR_AGENT"},
		SessionMarkers: []string{
			"CURSOR_CONVERSATION_ID", "CURSOR_REQUEST_ID", "CURSOR_SANDBOX", "CURSOR_TRACE_ID",
		},
	},
	// GitHub Copilot CLI: SEA/app launch markers and session/detached-session ids.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT: {
		SessionMarkers: []string{
			"COPILOT_CLI_BINARY_VERSION", "COPILOT_CLI_RESOLVED_DIST_DIR",
			"COPILOT_RUN_APP", "COPILOT_AGENT_SESSION_ID",
			"COPILOT_DETACHED_SESSION", "COPILOT_DETACHED_PARENT_SESSION_ID",
		},
	},
	// Kilo (OpenCode fork): rc-detection marker, PID, and run/role identity.
	// Kilo also sets OPENCODE=1 and AGENT=1 on itself at startup.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_KILO: {
		PrimaryDetectionMarkers: []string{"KILO_CLIENT"},
		SessionMarkers:          []string{"KILO_PID", "KILO_RUN_ID", "KILO_PROCESS_ROLE"},
	},
	// OpenCode: harness and rc-detection markers plus run/role/port identity.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE: {
		PrimaryDetectionMarkers: []string{"OPENCODE", "OPENCODE_CLIENT"},
		SessionMarkers:          []string{"OPENCODE_RUN_ID", "OPENCODE_PROCESS_ROLE", "_EXTENSION_OPENCODE_PORT"},
	},
	// Goose (ACP): developer shell tool injects GOOSE_TERMINAL=1 (and AGENT=goose).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_GOOSE: {
		SessionMarkers: []string{"GOOSE_TERMINAL"},
	},
	// Pi: cli/setup and rpc-entry set PI_CODING_AGENT=true; bash tool injects
	// PI_SESSION_ID and PI_SESSION_FILE on every command.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_PI: {
		SessionMarkers: []string{"PI_CODING_AGENT", "PI_SESSION_ID", "PI_SESSION_FILE"},
	},
	// Reasonix (ACP): persistent bash injects only generic non-interactive vars
	// (TERM=dumb, NO_COLOR=1, PAGER=cat, GIT_PAGER=cat); plugins receive
	// REASONIX_PLUGIN_ROOT. Inside LeapMux, LEAPMUX_CONTROL_NO_PROMPT=1 covers it.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX: {
		SessionMarkers: []string{"REASONIX_PLUGIN_ROOT"},
	},
	// ZCode: bash handler injects ZCODE_SESSION_ID and ZCODE_PROJECT_DIR (along
	// with CLAUDE_CODE_SESSION_ID, CLAUDE_SESSION_ID, and CLAUDE_PROJECT_DIR).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE: {
		SessionMarkers: []string{"ZCODE_SESSION_ID", "ZCODE_PROJECT_DIR"},
	},
	// Codewhale: sandbox markers (current and legacy DeepSeek spelling) and
	// session id.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE: {
		SessionMarkers: []string{"CODEWHALE_SANDBOX", "DEEPSEEK_SANDBOX", "CODEWHALE_SESSION_ID"},
	},
	// Kimi Code: bash tool injects KIMI_CODE_SESSION_ID and KIMI_CODE_WORKSPACE_ID.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_KIMI_CODE: {
		SessionMarkers: []string{"KIMI_CODE_SESSION_ID", "KIMI_CODE_WORKSPACE_ID"},
	},
	// MiMo Code: sets MIMOCODE=1, MIMOCODE_PID, run id, and process role at start.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE: {
		PrimaryDetectionMarkers: []string{"MIMOCODE_CLIENT"},
		SessionMarkers:          []string{"MIMOCODE", "MIMOCODE_PID", "MIMOCODE_RUN_ID", "MIMOCODE_PROCESS_ROLE"},
	},
	// Qwen Code (ACP): shell context vars injected by getShellContextEnvVars.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_QWEN_CODE: {
		SessionMarkers: []string{
			"QWEN_CODE", "QWEN_CODE_SESSION_ID", "QWEN_CODE_PROJECT_DIR", "QWEN_CODE_CLI",
			"QWEN_CODE_MODEL", "QWEN_CODE_MODEL_IDENTITY", "QWEN_CODE_AGENT_ID", "QWEN_CODE_PROMPT_ID",
		},
	},
	// Oh My Pi: bash-executor injects PI_SESSION_ID and PI_SESSION_FILE (plus
	// CI=true and AGENT=1 via NON_INTERACTIVE_ENV).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI: {
		SessionMarkers: []string{"PI_CODING_AGENT", "PI_SESSION_ID", "PI_SESSION_FILE"},
	},
	// Grok Build (ACP): session id given to commands, MCP servers, and hooks.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD: {
		SessionMarkers: []string{"GROK_SESSION_ID"},
	},
	// Kiro (ACP): root session id and chat shell markers (current and Amazon Q
	// legacy spelling).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_KIRO: {
		SessionMarkers: []string{"KIRO_SESSION_ID", "KIRO_CHAT_SHELL", "AMAZON_Q_CHAT_SHELL"},
	},
	// Amp: thread markers injected into tool commands (also sets AGENT=amp,
	// AI_AGENT=amp, and AGENT_THREAD_ID).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_AMP: {
		SessionMarkers: []string{"AMP_THREAD_ID", "AMP_CURRENT_THREAD_ID"},
	},
	// Cline: terminal active marker, daemon/connector/hook/sandbox markers.
	// User config directories (CLINE_DIR, CLINE_DATA_DIR, etc.) stay unless a
	// sandbox marker turns on conditional scrubbing in providerkit.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE: {
		SessionMarkers: []string{
			"CLINE_ACTIVE",
			"CLINE_RUN_AS_HUB_DAEMON", "CLINE_NO_INTERACTIVE", "CLINE_WRAPPER_PATH",
			"CLINE_CONNECTOR_CLI_LAUNCH", "CLINE_CONNECTOR_STARTING_INSTANCE", "CLINE_CONNECTOR_SUPERVISED",
			"CLINE_HOOK_AGENT_RESUME", "CLINE_SANDBOX", "CLINE_SANDBOX_DATA_DIR",
		},
	},
	// CodeBuddy Code: harness marker, session/request/tool-call ids, and daemon
	// session kind.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEBUDDY: {
		SessionMarkers: []string{
			"CODEBUDDY", "CODEBUDDY_SESSION_ID", "CODEBUDDY_SESSION_KIND",
			"CODEBUDDY_CONVERSATION_REQUEST_ID", "CODEBUDDY_TOOL_CALL_ID",
		},
	},
	// Junie (ACP): session id markers (current Junie and legacy Matterhorn
	// spelling).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_JUNIE: {
		SessionMarkers: []string{"JUNIE_SESSION_ID", "MATTERHORN_SESSION_ID"},
	},
	// Letta Code: prefixed agent, conversation, subagent, and memory markers.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_LETTA: {
		SessionMarkers: []string{
			"LETTA_AGENT_ID", "LETTA_CONVERSATION_ID",
			"LETTA_PARENT_AGENT_ID", "LETTA_PARENT_CONVERSATION_ID", "LETTA_SUBAGENT_NAME",
			"LETTA_CODE_AGENT_ROLE", "LETTA_CODE_AGENT_TYPE", "LETTA_CODE_SUBAGENT_TAG",
			"LETTA_MEMORY_DIR",
		},
	},
	// Dirac (ACP): terminal active marker injected into managed terminals.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_DIRAC: {
		SessionMarkers: []string{"DIRAC_ACTIVE"},
	},
	// Qoder CLI: session, CLI, workspace, hook, and external command markers.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER: {
		SessionMarkers: []string{
			"QODER_SESSION_ID", "QODER_CLI_VERSION", "QODER_CLI_BIN",
			"QODER_WORKSPACE", "QODER_HOOK_SOURCE", "QODER_EXTERNAL_COMMAND_NAME",
		},
	},
	// Factory Droid: session/project/plugin/sandbox markers (both FACTORY_ and
	// DROID_ spellings).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_DROID: {
		SessionMarkers: []string{
			"FACTORY_SESSION_PARENT_ID", "DROID_PARENT_SESSION_ID",
			"FACTORY_PROJECT_DIR", "DROID_PROJECT_DIR",
			"DROID_PLUGIN_ROOT", "DROID_SANDBOXED",
		},
	},
	// Fast Agent (ACP): shell runtime injects no provider-specific variable;
	// inside LeapMux, LEAPMUX_CONTROL_NO_PROMPT=1 and LEAPMUX_CONTROL_TAB_TYPE=agent
	// cover it.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_FAST_AGENT: {},
	// Command Code: scratchpad and worktree session markers.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE: {
		SessionMarkers: []string{
			"COMMANDCODE_SCRATCHPAD", "COMMAND_CODE_WORKTREE_NAME", "COMMAND_CODE_WORKTREE_PATH",
		},
	},
	// DeepSeek Harness: shell-env registry injects DSH_SHELL=1 and
	// DSH_SESSION_ID on every model shell call.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS: {
		SessionMarkers: []string{"DSH_SHELL", "DSH_SESSION_ID"},
	},
	// Gemini CLI (ACP): shellExecutionService injects GEMINI_CLI=1 and
	// GEMINI_CLI_IN_SHELL=1 (plus GEMINI_CLI_NESTED_SESSION).
	leapmuxv1.AgentProvider_AGENT_PROVIDER_GEMINI_CLI: {
		PrimaryDetectionMarkers: []string{"GEMINI_CLI"},
		SessionMarkers:          []string{"GEMINI_CLI_IN_SHELL", "GEMINI_CLI_NESTED_SESSION"},
	},
	// Muse Code: session, thread, tool-use, parent-session, log, and plugin markers.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE: {
		SessionMarkers: []string{
			"MUSE_SESSION_ID", "MUSE_THREAD_ID", "MUSE_TOOL_USE_ID",
			"MUSE_CURRENT_SESSION_LOG", "MUSE_PARENT_SESSION_ID", "MUSE_PLUGIN_ROOT",
		},
	},
	// Antigravity CLI: injects ANTIGRAVITY_AGENT=1 and session/language-server
	// identity markers into every tool command.
	leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI: {
		PrimaryDetectionMarkers: []string{"ANTIGRAVITY_AGENT"},
		SessionMarkers: []string{
			"ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_TRAJECTORY_ID",
			"ANTIGRAVITY_LS_ADDRESS", "ANTIGRAVITY_CSRF_TOKEN",
			"ANTIGRAVITY_SOURCE_METADATA", "ANTIGRAVITY_AGENTAPI_EXE",
		},
	},
}

// externalHarnessDetectionMarkers lists unambiguous markers for coding-agent
// harnesses that LeapMux does not register as a Worker provider.
var externalHarnessDetectionMarkers = []string{
	"AIDER",
}

// scrubOnlyKeys lists generic trace, ambient, subagent, and effort-override
// variables that IdentityScrubKeys must remove from spawned child agents, but
// HarnessDetectionMarkers omits because they can appear in an ordinary shell.
var scrubOnlyKeys = []string{
	// Cross-harness W3C distributed-trace context and generic agent markers.
	// Oh My Pi sets AGENT=1 on bash commands; Amp sets AGENT=amp and AI_AGENT=amp;
	// Goose injects AGENT_SESSION_ID; Amp injects AGENT_THREAD_ID.
	"TRACEPARENT", "TRACESTATE", "AI_AGENT", "AGENT", "AGENT_SESSION_ID", "AGENT_THREAD_ID",
	// Claude Code effort overrides (a user can also export these in a shell
	// profile, so they do not prove the shell runs inside Claude Code).
	"CLAUDE_CODE_EFFORT_LEVEL", "CLAUDE_EFFORT",
	// Unprefixed Letta Code subagent variables that are too generic for shell
	// harness detection.
	"AGENT_ID", "CONVERSATION_ID", "MEMORY_DIR", "TRANSCRIPT_PATH",
}

func orderedProviders() []leapmuxv1.AgentProvider {
	providers := make([]leapmuxv1.AgentProvider, 0, len(providerEnvMarkers))
	for p := range providerEnvMarkers {
		providers = append(providers, p)
	}
	slices.Sort(providers)
	return providers
}

func appendUnique(dst []string, seen map[string]struct{}, keys []string) []string {
	for _, key := range keys {
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		dst = append(dst, key)
	}
	return dst
}

func buildHarnessDetectionMarkers() []string {
	var out []string
	seen := make(map[string]struct{})
	for _, p := range orderedProviders() {
		env := providerEnvMarkers[p]
		out = appendUnique(out, seen, env.PrimaryDetectionMarkers)
	}
	out = appendUnique(out, seen, externalHarnessDetectionMarkers)
	for _, p := range orderedProviders() {
		env := providerEnvMarkers[p]
		out = appendUnique(out, seen, env.SessionMarkers)
	}
	return out
}

func buildIdentityScrubKeys() []string {
	var out []string
	seen := make(map[string]struct{})
	out = appendUnique(out, seen, scrubOnlyKeys)
	for _, p := range orderedProviders() {
		env := providerEnvMarkers[p]
		out = appendUnique(out, seen, env.SessionMarkers)
	}
	return out
}

// ProviderDetectionMarkers returns a copy of all unambiguous harness-detection
// environment variable names recorded for provider.
func ProviderDetectionMarkers(provider leapmuxv1.AgentProvider) []string {
	env := providerEnvMarkers[provider]
	out := make([]string, 0, len(env.PrimaryDetectionMarkers)+len(env.SessionMarkers))
	seen := make(map[string]struct{}, len(env.PrimaryDetectionMarkers)+len(env.SessionMarkers))
	out = appendUnique(out, seen, env.PrimaryDetectionMarkers)
	out = appendUnique(out, seen, env.SessionMarkers)
	return out
}

// HarnessDetectionMarkers lists unambiguous coding-agent environment variables
// that indicate the current process runs inside a coding-agent harness.
//
// Callers must treat this slice as read-only. It excludes generic trace,
// memory, transcript, and CI variables (such as TRACEPARENT, CONVERSATION_ID,
// MEMORY_DIR, TRANSCRIPT_PATH, AGENT_ID, and CI) that can appear in ordinary
// shells or non-agent automation.
var HarnessDetectionMarkers = buildHarnessDetectionMarkers()

// IdentityScrubKeys lists the exact environment variables that the Worker
// strips from spawned child agents so each agent starts as a clean top-level
// session regardless of which harness launched the Worker.
//
// Callers must treat this slice as read-only. It is deliberately surgical and
// preserves:
//   - Auth tokens: *_API_KEY, CLAUDE_CODE_OAUTH_TOKEN, CODEX_API_KEY, AWS_*.
//   - Home and config dirs: CODEX_HOME, OPENCODE_CONFIG, PI_CODING_AGENT_DIR,
//     GROK_HOME, QWEN_HOME, MIMOCODE_HOME, CODEWHALE_HOME, KIRO_HOME,
//     CLINE_DIR, CLINE_DATA_DIR, and GOOSE_MODEL/GOOSE_PROVIDER user overrides.
//   - Server addresses: AMP_URL.
//   - Provider-selection config: CLAUDE_CODE_USE_BEDROCK/VERTEX/FOUNDRY.
//   - Primary rc-detection and entrypoint markers: CLAUDECODE, CODEX_CI,
//     OPENCODE_CLIENT, KILO_CLIENT, MIMOCODE_CLIENT, CLAUDE_CODE_ENTRYPOINT.
var IdentityScrubKeys = buildIdentityScrubKeys()
