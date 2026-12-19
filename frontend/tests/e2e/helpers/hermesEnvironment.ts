import type { McpServerLaunch } from './agentEnvironmentInputs'
import { lstatSync, mkdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs'
import { isAbsolute, join, resolve } from 'node:path'
import { isObject } from '../../../src/lib/jsonPick'
import { requireLoopbackHttpURL, validatedMcpServers } from './agentEnvironmentInputs'

/** The provider slug that Hermes gives to the endpoint of its own configuration. */
export const HERMES_PROVIDER_SLUG = 'custom'
/** The context window that the private profile states for its models, in tokens. */
export const HERMES_CONTEXT_WINDOW = 128_000
/** The effort of the private profile, which a session runs while nobody chose another one. */
export const HERMES_PROFILE_EFFORT = 'medium'
/** How long the gateway of a run waits without a client before it ends by itself, in seconds. */
const GATEWAY_IDLE_SECONDS = 60

/** The LeapMux model ID of a model that the mock endpoint lists. */
export function hermesModelID(wireID: string): string {
  return `${HERMES_PROVIDER_SLUG}/${wireID}`
}

/**
 * The directory of the Python environments that every run shares.
 *
 * Hermes keeps them in `installs` of its home: 430 MB, which a run must not install again. The directory lies outside
 * the home of the user and outside the private directory of a run. `hermesInstall.ts` fills it before the first
 * Hermes spec of a run starts an agent.
 */
export const HERMES_SHARED_HOME = resolve(import.meta.dirname, '../../../node_modules/.cache/leapmux-e2e-hermes/home/.hermes')

export interface HermesEnvironmentOptions {
  homeDir: string
  baseURL: string
  modelKey: string
  modelID: string
  /** A model that the profile declares as one without reasoning. */
  plainModelID: string
  mcpServers?: readonly McpServerLaunch[]
  /** The shared home that holds `installs`. The default is {@link HERMES_SHARED_HOME}. */
  sharedHome?: string
}

/** The configuration of a private Hermes profile that can reach only the supplied model endpoint. */
export function hermesConfiguration(options: HermesEnvironmentOptions): Record<string, unknown> {
  const endpoint = requireLoopbackHttpURL(options.baseURL, 'The Hermes model endpoint')
  if (!options.modelKey)
    throw new Error('The Hermes mock model key must be present.')
  const mcpServers = validatedMcpServers(options.mcpServers, 'Hermes', 32)
  return {
    model: {
      provider: HERMES_PROVIDER_SLUG,
      default: options.modelID,
      base_url: endpoint.href.replace(/\/$/, ''),
      api_key: options.modelKey,
      context_length: HERMES_CONTEXT_WINDOW,
      supports_vision: true,
      supports_audio: true,
    },
    model_overrides: {
      [HERMES_PROVIDER_SLUG]: {
        [options.plainModelID]: { supports_reasoning: false },
      },
    },
    approvals: { mode: 'manual' },
    // Hermes uses the logins of Codex and Claude Code by default, and reads one of them from the macOS Keychain.
    auth: { adopt_external_logins: false },
    // One repeated model call proves a retry. Hermes waits 15 seconds before each further cycle.
    agent: { auto_recovery_cycles: 0, api_max_retries: 2, reasoning_effort: HERMES_PROFILE_EFFORT },
    // Every turn that no test scripted would fail the run: a model-written title and a review of the conversation.
    auxiliary: {
      title_generation: { model_upgrade_enabled: false },
      background_review: { enabled: false },
    },
    gateway: { unmanaged_idle_exit_seconds: GATEWAY_IDLE_SECONDS },
    // The model then calls every tool by its own name.
    tools: {
      tool_search: { enabled: 'off' },
    },
    plugins: { auto_apply: false, enabled: [] },
    _default_plugins_installed: [
      'google',
      'hermes-mobile-app-connector',
      'qqbot',
      'weixin',
    ],
    model_catalog: { enabled: false },
    // Hermes installs the package of each service whose key it finds. The environment of a run holds the keys of every
    // other agent.
    security: { allow_lazy_installs: false },
    ...(mcpServers.length > 0
      ? {
          mcp_servers: Object.fromEntries(mcpServers.map(server => [
            server.name,
            {
              command: server.command,
              args: [...server.args],
            },
          ])),
        }
      : {}),
  }
}

/**
 * Create one Hermes home with the stated configuration, and link the Python environments that every home shares.
 * A home has a gateway of its own.
 */
export function createHermesHome(home: string, configuration: Record<string, unknown>, sharedHome: string = HERMES_SHARED_HOME): void {
  if (!isAbsolute(home))
    throw new Error('The Hermes home must be absolute.')
  const installs = join(sharedHome, 'installs')
  mkdirSync(home, { recursive: true, mode: 0o700 })
  mkdirSync(installs, { recursive: true, mode: 0o700 })
  // JSON is valid YAML.
  writeFileSync(join(home, 'config.yaml'), `${JSON.stringify(configuration, null, 2)}\n`, { mode: 0o600 })
  const link = join(home, 'installs')
  if (!lstatSync(link, { throwIfNoEntry: false }))
    symlinkSync(installs, link, 'junction')
}

/** Read the configuration that {@link createHermesHome} wrote. */
export function readHermesConfiguration(home: string): Record<string, unknown> {
  const configuration: unknown = JSON.parse(readFileSync(join(home, 'config.yaml'), 'utf8'))
  if (!isObject(configuration))
    throw new Error(`The Hermes configuration in ${home} is not an object.`)
  return configuration
}

/** Create the private Hermes home of a run. */
export function createHermesEnvironment(options: HermesEnvironmentOptions): Record<string, string> {
  if (!isAbsolute(options.homeDir))
    throw new Error('The Hermes agent home must be absolute.')
  const home = join(options.homeDir, '.hermes')
  createHermesHome(home, hermesConfiguration(options), options.sharedHome)
  return { HERMES_HOME: home }
}
