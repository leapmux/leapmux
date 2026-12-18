import { mkdirSync, writeFileSync } from 'node:fs'
import { delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { requireLoopbackHttpURL } from './agentEnvironmentInputs'
import { agentSearchPathEnv } from './binaryOnPath'
import { createClaudeEnvironment } from './claudeEnvironment'
import { createCodexEnvironment } from './codexEnvironment'
import { createCommandCodeEnvironment } from './commandCodeEnvironment'
import { createCopilotEnvironment } from './copilotEnvironment'
import { createDeepseekHarnessEnvironment } from './deepseekHarnessEnvironment'
import { createDevinEnvironment } from './devinEnvironment'
import { createGrokEnvironment } from './grokEnvironment'
import { createHermesEnvironment, hermesModelID } from './hermesEnvironment'
import { writeMcpEchoServer } from './mcpEchoServer'
import { createMuseEnvironment } from './museEnvironment'
import { createOhMyPiEnvironment, ohMyPiAgentDirectory } from './ohMyPiEnvironment'
import { createOpenCodeEnvironment } from './openCodeEnvironment'
import { createPiEnvironment, piAgentDirectory } from './piEnvironment'
import { createQoderEnvironment } from './qoderEnvironment'
import { quotePosixShellArgument } from './shellArguments'
import { createZcodeEnvironment } from './zcodeEnvironment'

/*
 * The isolated agent environment of an E2E run: the catalog of mock identities that
 * the fixtures and the specs pin, and `createMockAgentEnvironment`, which writes each
 * provider's private configuration through the provider's own module and returns the
 * process environment of every agent.
 */

/** The default Command Code model, which offers the low and high efforts. */
export const GEMINI_MODEL_ID = 'gemini-2.5-pro'
export const COMMAND_CODE_MODEL_ID = 'leapmux-e2e/command-code-e2e'
/** The second Command Code model, which declares no reasoning and so offers no effort. */
export const COMMAND_CODE_ALT_MODEL_ID = 'leapmux-e2e/command-code-e2e-alt'
/** The third Command Code model, which offers the low, medium, and high efforts. */
export const COMMAND_CODE_REASONING_MODEL_ID = 'leapmux-e2e/command-code-e2e-reasoning'
/**
 * The Codex model whose catalog entry offers `request_user_input_async`.
 * The bundled Codex catalog lists `send_user_message_async` for this model, and
 * Codex keeps the bundled catalog for the `leapmux-e2e` provider because that
 * provider states no `model_catalog_url`.
 */
export const CODEX_ASYNC_QUESTION_MODEL = 'gpt-6-luna'

export const MODEL_KEY = 'leapmux-e2e-model-key'
export const MOCK_IDENTITY_TOKEN = 'leapmux-e2e-token'
export const MOCK_SESSION_TOKEN = 'leapmux-e2e-session-token'
export const MOCK_COPILOT_GITHUB_TOKEN = 'github_pat_leapmuxe2e000000000000000000000000000000000000000000'

/**
 * Keep one catalog of model identifiers for isolated provider configuration and mock responses.
 *
 * The configuration writers and pinned settings use these identifiers.
 * The mock advertises the same identifiers, so each selected model exists in its catalog.
 */
export const MOCK_MODELS = {
  /** Claude Code, over the Anthropic Messages protocol. */
  anthropic: 'sonnet',
  /** Codex and GitHub Copilot, over the OpenAI protocols. */
  openai: 'gpt-5.6-luna',
  /** OpenCode and ZCode. */
  zai: 'glm-5.3-flash',
  /** Copilot uses this model without reasoning. */
  copilotPlain: 'gpt-4o',
  /** Copilot uses this reasoning model in focused tests. */
  copilotReasoning: 'gpt-5.4',
  /** Pi. */
  pi: 'glm-5.3',
  /** Oh My Pi. */
  ohMyPi: 'glm-5.3',
  /** Qoder CLI. */
  deepseek: 'deepseek-flash',
  /** Grok Build uses the same model identifier in config.toml, LeapMux state, and native model requests. */
  grok: 'grok-e2e',
  /** Qoder CLI. */
  qoder: 'qoder-e2e',
  /** Qoder CLI's second reasoning model, which a settings spec switches to. */
  qoderReasoning: 'qoder-e2e-reasoning',
  /** Muse Code uses the native Responses provider. */
  muse: 'muse-spark-1.2',
  /** Antigravity CLI, over the Google generative-language protocol. */
  antigravity: 'gemini-3.8-flash',
  /** Muse Code's second bundled Spark route, which a settings spec switches to. */
  museAlt: 'muse-spark-1.3',
  hermes: 'hermes-e2e',
  hermesAlt: 'hermes-e2e-alt',
  hermesPlain: 'hermes-e2e-plain',
} as const

/**
 * Keep the provider identifiers that qualify native model IDs.
 *
 * OpenCode and ZCode address each model as <provider>/<model>.
 * The selected identifier must match the provider registration of each provider module.
 */
export const MOCK_PROVIDER_IDS = {
  /** A built-in ID could merge a public endpoint into the test configuration. */
  openCode: 'leapmux-e2e',
  /** The ZCode personal provider block of ./zcodeEnvironment. */
  zcode: 'personal:leapmux-e2e',
  /** The Oh My Pi `models.yml` provider of ./ohMyPiEnvironment, which qualifies its model as `<provider>/<id>`. */
  ohMyPi: 'leapmux-e2e',
} as const

/** The private omp profile. See `ohMyPiAgentDirectory` for why omp needs one. */
export const OH_MY_PI_PROFILE = 'leapmux-e2e'

/**
 * The hosts that every client reaches directly, past the refusing proxy: the
 * loopback addresses where the mock listens.
 */
const LOOPBACK_NO_PROXY = '127.0.0.1,localhost,::1'

/**
 * The OpenCode model that does not reason, so it declares no reasoning variant and offers no effort.
 * OpenCode lists it beside the two reasoning models.
 */
export const OPENCODE_PLAIN_MODEL_WIRE_ID = 'glm-5.3-plain'
export const OPENCODE_PLAIN_MODEL_ID = `${MOCK_PROVIDER_IDS.openCode}/${OPENCODE_PLAIN_MODEL_WIRE_ID}`

/**
 * The model that Codex runs for a thread that states no model, which is what the Default model entry resolves to. It
 * differs from the pinned model of the Codex fixture (`MOCK_MODELS.openai`), so a resolution to it cannot pass for a
 * kept model.
 */
export const CODEX_NATIVE_DEFAULT_MODEL = 'gpt-5.6-terra'
/** The second Grok model, which offers no reasoning effort. */
export const GROK_ALT_MODEL_ID = 'grok-e2e-alt'
/** The third Grok model, which offers the effort ladder of the default model and starts at another level. */
export const GROK_REASONING_MODEL_ID = 'grok-e2e-reasoning'
/** The Pi model that does not reason, so Pi offers it only Auto and Off. */
export const PI_PLAIN_MODEL_ID = 'glm-5.3-plain'
/**
 * The ZCode model whose reasoning is off. ZCode then offers it only the thought levels Enabled and Disabled, so it lacks
 * every level of the two GLM models.
 */
export const ZCODE_PLAIN_MODEL_WIRE_ID = 'zcode-e2e-plain'
export const ZCODE_PLAIN_MODEL_ID = `${MOCK_PROVIDER_IDS.zcode}/${ZCODE_PLAIN_MODEL_WIRE_ID}`
export const OH_MY_PI_ALT_MODEL_WIRE_ID = 'glm-5.3-alt'
export const OH_MY_PI_ALT_MODEL_ID = `${MOCK_PROVIDER_IDS.ohMyPi}/${OH_MY_PI_ALT_MODEL_WIRE_ID}`
export const QODER_MODEL_ID = `mockprov/${MOCK_MODELS.deepseek}`
export const QODER_ALTERNATE_MODEL_ID = `mockprov/${MOCK_MODELS.qoder}`
export const QODER_REASONING_MODEL_ID = `mockprov/${MOCK_MODELS.qoderReasoning}`

/** Hermes addresses a model by the slug of its provider and the ID that the endpoint lists. */
export const HERMES_MODEL_ID = hermesModelID(MOCK_MODELS.hermes)
export const HERMES_ALT_MODEL_ID = hermesModelID(MOCK_MODELS.hermesAlt)
/** The model that the private Hermes profile declares as one without reasoning. */
export const HERMES_PLAIN_MODEL_ID = hermesModelID(MOCK_MODELS.hermesPlain)

/** Every pinned identifier, for the mock endpoint's catalog route. */
export const MOCK_MODEL_IDS: readonly string[] = [
  ...new Set(Object.values(MOCK_MODELS)),
]

export interface MockAgentEnvironment {
  env: Record<string, string>
  homeDir: string
  piAgentDir: string
  /** The agent directory of omp's profile, which holds its configuration and sessions. */
  ohMyPiAgentDir: string
}

interface MockAgentEnvironmentOptions {
  realHomeDir?: string
  modelTLS?: { url: string, certificatePath: string }
}

/** Write isolated agent configuration and return its process environment. */
export function createMockAgentEnvironment(
  runDir: string,
  serverURL: string,
  options: MockAgentEnvironmentOptions = {},
): MockAgentEnvironment {
  const origin = requireLoopbackHttpURL(serverURL, 'The mock model server URL', { originOnly: true }).origin
  const temporaryDirectory = resolve(runDir, 'tmp')
  mkdirSync(temporaryDirectory, { recursive: true, mode: 0o700 })
  const temporaryEnv = { TMPDIR: temporaryDirectory, TEMP: temporaryDirectory, TMP: temporaryDirectory }
  const openAIBaseURL = `${origin}/v1`
  const homeDir = join(runDir, 'agent-home')
  const cliShimsDir = join(runDir, 'cli-shims')
  const xdgDirectories = xdgBaseDirectories(homeDir)
  // A spec that asserts a private path needs the directory before an agent writes to it,
  // so the environment creates each directory that one of its variables points at. Each
  // provider module creates the directories of its own variables.
  for (const directory of [
    homeDir,
    ...Object.values(xdgDirectories),
    cliShimsDir,
  ])
    mkdirSync(directory, { recursive: true })

  // macOS zsh's system login profile rebuilds PATH: path_helper moves every
  // system directory first. Reapply the private shims after that profile, so
  // a credential probe cannot reach the keychain. Reapply the directory of
  // the Worker's own CLI too: a `leapmux` that the developer installed in a
  // system directory would otherwise run in an agent's tool instead of the
  // binary under test.
  const privatePath = [
    `export PATH=${quotePosixShellArgument(cliShimsDir)}:"$PATH"`,
    'if [[ -n $LEAPMUX_CONTROL_CLI ]]; then export PATH="$(dirname -- "$LEAPMUX_CONTROL_CLI"):$PATH"; fi',
    '',
  ].join('\n')
  for (const file of ['.zshrc', '.zlogin'])
    writeFileSync(join(homeDir, file), privatePath, { mode: 0o600 })

  // Each configuration registers a server under the name that the server states, so a tool call reaches it
  // under that name.
  const mcpEchoServer = writeMcpEchoServer(runDir)
  const mcpServers = [
    {
      name: mcpEchoServer.name,
      command: mcpEchoServer.command,
      args: [...mcpEchoServer.args],
    },
  ]
  const openCode = {
    baseURL: openAIBaseURL,
    modelKey: MODEL_KEY,
    providerID: MOCK_PROVIDER_IDS.openCode,
    models: [
      { id: MOCK_MODELS.zai, name: 'GLM-5.3 Flash' },
      { id: MOCK_MODELS.pi, name: 'GLM-5.3' },
      { id: OPENCODE_PLAIN_MODEL_WIRE_ID, name: 'GLM-5.3 Plain', reasoning: false },
    ],
    mcpEchoServer,
  }
  const searchPathEnv = agentSearchPathEnv()
  // Devin takes its account and its settings from files alone, so it needs no variable.
  createDevinEnvironment({
    configHome: xdgDirectories.XDG_CONFIG_HOME,
    dataHome: xdgDirectories.XDG_DATA_HOME,
    origin,
    modelKey: MODEL_KEY,
    mcpEchoServer,
  })
  return {
    homeDir,
    piAgentDir: piAgentDirectory(homeDir),
    ohMyPiAgentDir: ohMyPiAgentDirectory(homeDir, OH_MY_PI_PROFILE),
    env: {
      HOME: homeDir,
      USERPROFILE: homeDir,
      ...temporaryEnv,
      // A user's ZDOTDIR can make the login shell load real startup files.
      // Those files can replace PATH and expose the system keychain to the test.
      ZDOTDIR: homeDir,
      // The developer's PATH, with the real install directory of each mise tool
      // before mise's shims, which cannot start a tool under the isolated HOME
      // above. See `agentSearchPath`.
      ...searchPathEnv,
      ...(options.modelTLS
        ? { NODE_EXTRA_CA_CERTS: options.modelTLS.certificatePath }
        : {}),
      // Override inherited XDG directories so every agent reads the isolated profile.
      ...xdgDirectories,
      LEAPMUX_E2E_MODEL_API_KEY: MODEL_KEY,
      NO_PROXY: LOOPBACK_NO_PROXY,
      no_proxy: LOOPBACK_NO_PROXY,
      // The mock is also the HTTPS proxy of the `leapmux dev` process, and so of
      // the hub, the worker, the terminal shells and every agent. It refuses
      // tunnels except Qoder's startup hosts, which it serves from the local TLS mock.
      //
      // There is NO plain-HTTP proxy, and none may be added. The mock's own origin
      // is plain HTTP, and an agent's HTTP client can read HTTP_PROXY for an `http:` URL
      // and never reads NO_PROXY, so a plain-HTTP proxy carries even the calls
      // to the mock into the refusal, and every turn of that agent fails. Every real host
      // is HTTPS, so the HTTPS proxy alone keeps each one closed.
      HTTPS_PROXY: origin,
      https_proxy: origin,
      // The generic OpenAI credentials of the mock endpoint.
      OPENAI_API_KEY: MODEL_KEY,
      OPENAI_BASE_URL: openAIBaseURL,

      ...createClaudeEnvironment({ homeDir, modelURL: origin, modelKey: MODEL_KEY }),
      ...createCodexEnvironment({ homeDir, baseURL: openAIBaseURL, defaultModelID: CODEX_NATIVE_DEFAULT_MODEL }),
      ...createOpenCodeEnvironment(openCode),
      ...createPiEnvironment({
        homeDir,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        modelID: MOCK_MODELS.pi,
        flashModelID: MOCK_MODELS.zai,
        plainModelID: PI_PLAIN_MODEL_ID,
        mcpEchoServer,
        realHomeDir: options.realHomeDir,
        shimsDirectory: cliShimsDir,
      }),
      ...createOhMyPiEnvironment({
        homeDir,
        origin,
        baseURL: openAIBaseURL,
        profile: OH_MY_PI_PROFILE,
        providerID: MOCK_PROVIDER_IDS.ohMyPi,
        modelID: MOCK_MODELS.ohMyPi,
        alternateModelID: OH_MY_PI_ALT_MODEL_WIRE_ID,
        mcpEchoServer,
      }),
      ...createCopilotEnvironment({
        homeDir,
        origin,
        modelKey: MODEL_KEY,
        githubToken: MOCK_COPILOT_GITHUB_TOKEN,
        runDirectory: runDir,
      }),
      ...createGrokEnvironment({
        runDirectory: runDir,
        homeDir,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        modelID: MOCK_MODELS.grok,
        alternateModelID: GROK_ALT_MODEL_ID,
        reasoningModelID: GROK_REASONING_MODEL_ID,
      }),
      ...createZcodeEnvironment({
        runDirectory: runDir,
        homeDir,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        providerID: MOCK_PROVIDER_IDS.zcode,
        modelID: MOCK_MODELS.zai,
        alternateModelID: MOCK_MODELS.pi,
        plainModelID: ZCODE_PLAIN_MODEL_WIRE_ID,
      }),
      ...createQoderEnvironment({
        homeDir,
        ...(options.modelTLS
          ? { centerOrigin: options.modelTLS.url }
          : {}),
        identityToken: MOCK_IDENTITY_TOKEN,
        origin,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        modelID: MOCK_MODELS.deepseek,
        alternateModelID: MOCK_MODELS.qoder,
        reasoningModelID: MOCK_MODELS.qoderReasoning,
      }),
      ...createCommandCodeEnvironment({
        runDirectory: runDir,
        modelURL: origin,
        modelKey: MODEL_KEY,
        modelID: COMMAND_CODE_MODEL_ID,
        alternateModelID: COMMAND_CODE_ALT_MODEL_ID,
        reasoningModelID: COMMAND_CODE_REASONING_MODEL_ID,
        mcpServers,
      }),
      // Muse's shared settings stay MCP-free: a live MCP server in the run-level
      // settings blocks the host's asynchronous compaction path, so the Muse MCP
      // spec registers its server for its own agent instead.
      ...createMuseEnvironment({
        runDirectory: runDir,
        homeDir,
        shimsDirectory: cliShimsDir,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        modelID: MOCK_MODELS.muse,
        alternateModelID: MOCK_MODELS.museAlt,
        searchPath: searchPathEnv.PATH ?? process.env.PATH ?? '',
      }),
      ...createDeepseekHarnessEnvironment({
        runDirectory: runDir,
        modelURL: origin,
        modelKey: MODEL_KEY,
        mcpServers,
      }),
      ...createHermesEnvironment({
        homeDir,
        baseURL: openAIBaseURL,
        modelKey: MODEL_KEY,
        modelID: MOCK_MODELS.hermes,
        plainModelID: MOCK_MODELS.hermesPlain,
        mcpServers,
      }),
      // Antigravity reads Google model credentials directly. Keep those requests on the mock.
      GEMINI_API_KEY: MODEL_KEY,
      GOOGLE_GEMINI_BASE_URL: origin,
      GOOGLE_API_KEY: '',
      GOOGLE_APPLICATION_CREDENTIALS: join(homeDir, 'unused-application-credentials.json'),
      GOOGLE_GENAI_USE_VERTEXAI: 'false',
      GOOGLE_CLOUD_PROJECT: '',
      GOOGLE_CLOUD_LOCATION: '',
      LEAPMUX_ANTIGRAVITY_DEFAULT_MODEL: MOCK_MODELS.antigravity,
      ...credentialStoreShimEnv(cliShimsDir, searchPathEnv.PATH ?? process.env.PATH),
    },
  }
}

/** The XDG base directories that the isolated HOME implies. */
export function xdgBaseDirectories(homeDir: string): Record<'XDG_CONFIG_HOME' | 'XDG_DATA_HOME' | 'XDG_CACHE_HOME' | 'XDG_STATE_HOME', string> {
  return {
    XDG_CONFIG_HOME: join(homeDir, '.config'),
    XDG_DATA_HOME: join(homeDir, '.local', 'share'),
    XDG_CACHE_HOME: join(homeDir, '.cache'),
    XDG_STATE_HOME: join(homeDir, '.local', 'state'),
  }
}

/**
 * Prevent native credential-store calls through private PATH wrappers.
 *
 * The security wrapper refuses every keychain request.
 * Linux uses the same mechanism with secret-tool.
 * Windows uses the Win32 credential manager, which PATH cannot replace.
 *
 * macOS zsh rebuilds PATH in its system login profile.
 * Private zsh startup files restore the wrapper directory after that profile.
 */
export const CREDENTIAL_STORE_SHIM_LOG = 'credential-store-attempts.log'

function credentialStoreShimEnv(shimsDir: string, searchPath: string | undefined): Record<string, string> {
  if (process.platform === 'win32')
    return {}
  const stubbed = process.platform === 'darwin'
    ? ['security']
    : ['secret-tool']
  const logPath = join(shimsDir, CREDENTIAL_STORE_SHIM_LOG)
  for (const name of stubbed) {
    const stub = join(shimsDir, name)
    writeFileSync(stub, `#!/bin/sh\nprintf '%s\\n' ${quotePosixShellArgument(name)} >> ${quotePosixShellArgument(logPath)}\necho "leapmux e2e: refusing to touch the system credential store" >&2\nexit 1\n`, { mode: 0o755 })
  }
  return {
    PATH: [shimsDir, searchPath ?? process.env.PATH ?? ''].join(delimiter),
  }
}
