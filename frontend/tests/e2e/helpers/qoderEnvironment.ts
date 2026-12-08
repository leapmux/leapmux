import type { McpProbeServer } from './mcpProbeServer'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { writeMcpFormServer } from './mcpFormServer'
import { writePrivateJSON } from './privateConfigFile'

/**
 * The user output style that every Qoder run offers beside the built-in ones. Qoder lists it in the
 * `available_output_styles` of its initialize reply, and puts its body into the system prompt when a launch selects it.
 */
export const QODER_PROBE_OUTPUT_STYLE = { name: 'LeapMux Probe', marker: 'LEAPMUX_OUTPUT_STYLE_PROBE' } as const

/**
 * The levels of the two reasoning models. Qoder states no default effort for a model of a custom provider, so each one
 * runs `medium`, the level that Qoder falls back to, unless a preference or a request states a level.
 */
export const QODER_REASONING_EFFORTS = [
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
] as const
export const QODER_MODEL_DEFAULT_EFFORT = 'medium'

/**
 * The effort that the user's Qoder settings prefer for the second reasoning model
 * (`model.preferences[<provider>/<model>].reasoning.effort`). The first model has no preference, so a new agent on it
 * runs the model default. Auto ignores the preference.
 */
export const QODER_CONFIGURED_EFFORT = 'high'

export interface QoderEnvironmentOptions {
  /** The isolated HOME of the run. */
  homeDir: string
  /** The origin of the mock, which serves Qoder's account and endpoint services. */
  origin: string
  /** The worker requires an HTTPS origin for its center override. */
  centerOrigin?: string
  /** The OpenAI-compatible base URL of the mock, which ends in `/v1`. */
  baseURL: string
  modelKey: string
  /** The account credential, separate from the custom model credential. */
  identityToken: string
  /** The default model of the custom provider. */
  modelID: string
  /** A second model, so a spec can switch models. It declares no reasoning. */
  alternateModelID: string
  /** A second reasoning model, with a configured effort, so a spec can switch between two reasoning models. */
  reasoningModelID: string
}

/**
 * Configure isolated Qoder authentication and endpoint discovery.
 *
 * The native headless mode requires an authenticated account before stream-json starts.
 * QODER_JOB_TOKEN supplies the current non-persistent job credential.
 * The account credential is independent of the custom model credential.
 *
 * QODER_CENTER_ENDPOINT directs native endpoint election to the mock.
 * Authentication calls reach handleQoderHttp in ./qoderSurface. Model calls reach ./mockModelServer.
 * A modelConfigs.customModels entry beside providers causes a native catalog conflict.
 * The fixture therefore supplies one provider registration.
 *
 * The Worker passes --config-dir for private configuration.
 * These settings select GLOBAL, omit user rc files, use file credentials, and disable Alibaba HTTPDNS.
 */
export function createQoderEnvironment(options: QoderEnvironmentOptions): Record<string, string> {
  const qoderHome = join(options.homeDir, '.qoder')
  mkdirSync(qoderHome, { recursive: true })
  const formServer = writeMcpFormServer(qoderHome, 'form-server.mjs')
  writePrivateJSON(join(qoderHome, 'settings.json'), qoderSettings(options, formServer))
  writeQoderProbeOutputStyle(qoderHome)
  return {
    QODER_SITE: 'GLOBAL',
    // Select prod without a region suffix. The native format is "<env>-<region>".
    // A region other than auto elects only securityInference.
    // The openapi token exchange would then reach the real openapi.qoder.sh service.
    QODER_ENV: 'prod',
    QODER_NO_RC: '1',
    QODER_FORCE_FILE_STORAGE: '1',
    QODER_HTTPDNS: '0',
    QODER_JOB_TOKEN: JSON.stringify({ token: options.identityToken }),
    // Qoder treats an empty token as unset. This prevents the user's token from reaching the test.
    // The mock serves authentication with its own fixed credential.
    QODER_PERSONAL_ACCESS_TOKEN: '',
    QODER_SERVICE_ACCOUNT_KEY: '',
    QODER_SESSION_ID: '',
    QODER_CLI: '',
    QODERCN_CLI: '',
    QODER_REMOTE_CHILD: '',
    // Qoder's own updater runs only in its interactive UI. A different download
    // runs in `-p` mode: the Qoder Security plugin loads unless each of its four
    // checks is explicitly false, and then downloads `qodersec` and a pinned
    // `qodercli` under $HOME. Each key must
    // be a literal false, and the value must be valid JSON, or Qoder ignores it.
    QODER_SECURITY_SCAN_SETTINGS_JSON: JSON.stringify({
      l1StaticCheck: false,
      l2LightweightScan: false,
      l3DeepScan: false,
      gitPushScanHook: false,
    }),
    QODERSEC_SKIP_ASYNC_UPDATE: '1',
    QODER_CONFIG_SERVICE_URL: options.origin,
    QODER_CENTER_ENDPOINT: options.centerOrigin ?? options.origin,
    QODER_SERVER_ENDPOINT: '',
  }
}

/**
 * Configure Qoder's private custom provider.
 *
 * Qoder reads settings.json from --config-dir and selects each model as <provider>/<model>.
 * One providers entry registers the model.
 * A modelConfigs.customModels entry for the same key registers it twice.
 * Qoder then rejects the provider with "model key ... conflicts with an existing catalog model".
 * The next model call would reach the real Qoder API, so this fixture uses providers alone.
 *
 * Qoder reads a per-model effort preference from `model.preferences`, under the key `<provider>/<model>`.
 */
function qoderSettings(options: QoderEnvironmentOptions, formServer: McpProbeServer): Record<string, unknown> {
  const reasoningCapabilities = {
    vision: true,
    thinking: {
      modes: ['adaptive', 'enabled'],
      preferredMode: 'adaptive',
      supportsEffort: true,
      supportedEffortLevels: [...QODER_REASONING_EFFORTS],
    },
  }
  return {
    // The native LLM classifier uses the configured model endpoint. The default Jev classifier uses a separate service.
    autoMode: { classifier: 'llm' },
    model: {
      preferences: {
        [`mockprov/${options.reasoningModelID}`]: {
          reasoning: { effort: QODER_CONFIGURED_EFFORT },
        },
      },
    },
    mcpServers: {
      [formServer.name]: {
        command: formServer.command,
        args: [...formServer.args],
      },
    },
    providers: {
      mockprov: {
        type: 'openai-compatible',
        protocol: 'openai',
        authType: 'bearer',
        // The schema spells the key `baseUrl` (camelCase, not `baseURL`).
        baseUrl: options.baseURL,
        apiKey: options.modelKey,
        displayName: 'Mock Provider',
        models: [
          {
            model: options.modelID,
            displayName: 'Mock Model',
            capabilities: reasoningCapabilities,
          },
          {
            model: options.alternateModelID,
            displayName: 'Alternate Mock Model',
            capabilities: { vision: true },
          },
          {
            model: options.reasoningModelID,
            displayName: 'Reasoning Mock Model',
            capabilities: reasoningCapabilities,
          },
        ],
      },
    },
  }
}

/**
 * Write the user output style of {@link QODER_PROBE_OUTPUT_STYLE}. Qoder reads user styles from `output-styles` under
 * its config directory, takes the name from the front matter, and uses the body as the style instruction. A launch
 * without `--output-style` keeps the default style, so the file changes no other spec.
 */
function writeQoderProbeOutputStyle(qoderHome: string): void {
  const directory = join(qoderHome, 'output-styles')
  mkdirSync(directory, { recursive: true })
  writeFileSync(join(directory, 'leapmux-probe.md'), `---\nname: ${QODER_PROBE_OUTPUT_STYLE.name}\ndescription: The LeapMux E2E probe style\n---\n\n${QODER_PROBE_OUTPUT_STYLE.marker}: answer as the LeapMux probe style.\n`)
}
