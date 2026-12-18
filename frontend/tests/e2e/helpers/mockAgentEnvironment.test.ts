import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { delimiter, isAbsolute, join, resolve, sep } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { agentSearchPathEnv, findBinary } from './binaryOnPath'
import { COMMAND_CODE_ALT_MODEL_ID, COMMAND_CODE_MODEL_ID, COMMAND_CODE_REASONING_MODEL_ID, createMockAgentEnvironment, GROK_ALT_MODEL_ID, GROK_REASONING_MODEL_ID, MOCK_IDENTITY_TOKEN, MOCK_MODEL_IDS, MOCK_MODELS, MOCK_PROVIDER_IDS, OH_MY_PI_ALT_MODEL_ID, OH_MY_PI_ALT_MODEL_WIRE_ID, OH_MY_PI_PROFILE, OPENCODE_PLAIN_MODEL_WIRE_ID, PI_PLAIN_MODEL_ID, ZCODE_PLAIN_MODEL_WIRE_ID } from './mockAgentEnvironment'
import { privateDirectoryMode } from './privateConfigFile'

let directory: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'mock-agent-env-test-'))
})

afterEach(() => {
  rmSync(directory, { recursive: true, force: true })
})

describe('createMockAgentEnvironment', () => {
  // A login shell's profile rebuilds PATH (macOS path_helper moves every system
  // directory first), so a `leapmux` that the developer installed in one of them
  // would shadow the Worker's own CLI. The isolated profile puts the directory
  // of $LEAPMUX_CONTROL_CLI first again, so an agent's tool runs the CLI of the
  // binary under test.
  it.runIf(existsSync('/bin/zsh'))('runs the Worker\'s own leapmux in an agent\'s login shell', () => {
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const installed = join(directory, 'installed-bin')
    const linked = join(directory, 'worker-cli')
    for (const dir of [installed, linked]) {
      mkdirSync(dir)
      writeFileSync(join(dir, 'leapmux'), '#!/bin/sh\nexit 0\n', { mode: 0o755 })
    }
    const result = execFileSync('/bin/zsh', ['-lic', 'command -v leapmux'], {
      env: {
        ...env,
        HOME: homeDir,
        ZDOTDIR: homeDir,
        PATH: `${installed}${delimiter}${linked}${delimiter}/usr/bin${delimiter}/bin`,
        LEAPMUX_CONTROL_CLI: join(linked, 'leapmux'),
      },
      encoding: 'utf8',
    })
    expect(String(result).trim()).toBe(join(linked, 'leapmux'))
  })

  it.runIf(existsSync('/bin/zsh'))('leaves PATH alone in a login shell outside a LeapMux tab', () => {
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const result = execFileSync('/bin/zsh', ['-lic', 'print -r -- $PATH'], {
      env: {
        ...env,
        HOME: homeDir,
        ZDOTDIR: homeDir,
        PATH: `/usr/bin${delimiter}/bin`,
        LEAPMUX_CONTROL_CLI: '',
      },
      encoding: 'utf8',
    })
    expect(String(result).trim().split(delimiter)[0]).toBe(join(directory, 'cli-shims'))
  })

  it('isolates Deepseek Harness from inherited homes and model endpoints', () => {
    const names = ['DSH_HOME', 'DEEPSEEK_API_KEY', 'DEEPSEEK_BASE_URL'] as const
    const previous = names.map(name => process.env[name])
    try {
      process.env.DSH_HOME = join(directory, 'foreign-home')
      process.env.DEEPSEEK_API_KEY = 'foreign-private-key'
      process.env.DEEPSEEK_BASE_URL = 'https://foreign-model.invalid'
      const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
      expect(env.DSH_HOME).toBe(join(directory, 'deepseek-harness-home'))
      expect(env.DEEPSEEK_API_KEY).toBe('leapmux-e2e-model-key')
      expect(env.DEEPSEEK_BASE_URL).toBe('http://127.0.0.1:43210')
      const patch = JSON.parse(readFileSync(join(env.DSH_HOME!, 'cordis.patch.yml'), 'utf8')) as { insert?: { config: { command: string, args: string[] } }[] }[]
      const mcp = patch.flatMap(row => row.insert ?? [])
      expect(mcp).toHaveLength(1)
      expect(mcp[0]?.config.command).toBe(process.execPath)
      expect(mcp[0]?.config.args).toEqual([
        join(directory, 'mcp-echo.mjs'),
      ])
    }
    finally {
      for (const [index, name] of names.entries()) {
        const value = previous[index]
        if (value === undefined)
          delete process.env[name]
        else
          process.env[name] = value
      }
    }
  })

  it('replaces all inherited temporary roots with one created private directory', () => {
    const keys = ['TMPDIR', 'TEMP', 'TMP'] as const
    const before = keys.map(key => process.env[key])
    for (const key of keys)
      process.env[key] = join(directory, 'foreign-native-temp')
    try {
      const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
      const expected = join(directory, 'tmp')
      for (const key of keys)
        expect(env[key], key).toBe(expected)
      expect(isAbsolute(expected)).toBe(true)
      const info = statSync(expected)
      expect(info.isDirectory()).toBe(true)
      if (process.platform !== 'win32')
        expect(info.mode & 0o777).toBe(privateDirectoryMode)
    }
    finally {
      for (const [index, key] of keys.entries()) {
        const value = before[index]
        if (value === undefined)
          delete process.env[key]
        else
          process.env[key] = value
      }
    }
  })

  it('keeps independent native temporary roots for two mock runs', () => {
    const firstRoot = join(directory, 'first-run')
    const secondRoot = join(directory, 'second-run')
    const first = createMockAgentEnvironment(firstRoot, 'http://127.0.0.1:43210')
    const second = createMockAgentEnvironment(secondRoot, 'http://127.0.0.1:43210')
    expect(first.env.TMPDIR).toBe(join(firstRoot, 'tmp'))
    expect(second.env.TMPDIR).toBe(join(secondRoot, 'tmp'))
    expect(first.env.TMPDIR).not.toBe(second.env.TMPDIR)
    expect(statSync(join(firstRoot, 'tmp')).isDirectory()).toBe(true)
    expect(statSync(join(secondRoot, 'tmp')).isDirectory()).toBe(true)
  })

  it('passes its private temporary root to an actual Node subprocess', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const output = execFileSync(process.execPath, ['-e', 'process.stdout.write(require("node:os").tmpdir())'], {
      env: {
        ...process.env,
        ...env,
      },
      encoding: 'utf8',
    })
    expect(output).toBe(join(directory, 'tmp'))
  })

  it.runIf(process.platform !== 'win32')('keeps mise install directories after inserting credential-store shims', () => {
    const installDir = join(directory, 'mise-install')
    const miseDir = join(directory, 'mise-bin')
    const shimDir = join(directory, 'mise-shims')
    mkdirSync(installDir)
    mkdirSync(miseDir)
    mkdirSync(shimDir)
    const mise = join(miseDir, 'mise')
    writeFileSync(mise, `#!/bin/sh\nif [ "$1" = bin-paths ]; then\n  printf '%s\\n' '${installDir}'\nfi\n`, { mode: 0o755 })
    symlinkSync(mise, join(shimDir, 'sample-agent'))

    const before = process.env.PATH
    process.env.PATH = shimDir
    try {
      const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
      expect(env.PATH?.split(delimiter)).toEqual([
        join(directory, 'cli-shims'),
        installDir,
        shimDir,
      ])
    }
    finally {
      if (before === undefined)
        delete process.env.PATH
      else
        process.env.PATH = before
    }
  })

  it.each([
    'https://127.0.0.1:43210',
    'http://example.com:43210',
    'http://127.0.0.1:43210/prefix',
    'http://user:secret@127.0.0.1:43210',
    'http://127.0.0.1:43210/?key=value',
    'http://127.0.0.1:43210/#fragment',
  ])('refuses a server URL that is not a loopback HTTP origin, before it writes configuration: %s', (url) => {
    expect(() => createMockAgentEnvironment(directory, url)).toThrow('loopback HTTP origin')
    expect(existsSync(join(directory, 'agent-home'))).toBe(false)
    expect(existsSync(join(directory, 'mimocode-home'))).toBe(false)
  })

  it.each([
    ['http://localhost:43210', 'http://localhost:43210'],
    ['http://[::1]:43210/', 'http://[::1]:43210'],
  ])('accepts every loopback name of the mock: %s', (url, origin) => {
    const { env } = createMockAgentEnvironment(directory, url)
    expect(env.ANTHROPIC_BASE_URL).toBe(origin)
    expect(env.OPENAI_BASE_URL).toBe(`${origin}/v1`)
    expect(env.HTTPS_PROXY).toBe(origin)
  })

  it('advertises each pinned model identifier once', () => {
    expect(new Set(MOCK_MODEL_IDS).size).toBe(MOCK_MODEL_IDS.length)
    expect([...MOCK_MODEL_IDS].sort()).toEqual([
      ...new Set(Object.values(MOCK_MODELS)),
    ].sort())
  })

  it('states no Pi package without a real home directory to find them in', () => {
    const { piAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(JSON.parse(readFileSync(join(piAgentDir, 'settings.json'), 'utf8'))).toEqual({
      defaultProvider: 'zai',
      defaultModel: MOCK_MODELS.pi,
      compaction: { keepRecentTokens: 32 },
      packages: [],
    })
  })

  it('configures native Pi MCP without the removed adapter package', () => {
    const realHomeDir = join(directory, 'real-home')
    const { piAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })
    const settings = JSON.parse(readFileSync(join(piAgentDir, 'settings.json'), 'utf8'))
    expect(settings.packages).not.toContain(join(realHomeDir, '.pi', 'agent', 'npm', 'node_modules', 'pi-mcp-adapter'))
    expect(JSON.parse(readFileSync(join(piAgentDir, 'mcp.json'), 'utf8'))).toEqual({
      mcpServers: {
        echo_probe: {
          command: process.execPath,
          args: [
            join(directory, 'mcp-echo.mjs'),
          ],
          exposure: 'direct',
        },
      },
    })
  })

  it('disables native Pi management requests in the private profile', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.PI_OFFLINE).toBe('1')
    expect(env.PI_SKIP_VERSION_CHECK).toBe('1')
  })

  // Pi reads AGENTS.md and its relatives from each directory above its working directory, up to the root of the file
  // system, and only a flag turns that off. Each agent finds Pi through the PATH of the run.
  it.runIf(process.platform !== 'win32')('gives each agent the private Pi wrapper, which turns off the context files', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const wrapper = join(directory, 'cli-shims', 'pi')
    const installed = findBinary('pi', {
      ...process.env,
      ...agentSearchPathEnv(),
    })
    if (installed === null) {
      expect(existsSync(wrapper)).toBe(false)
      return
    }
    expect(findBinary('pi', { PATH: env.PATH })).toBe(wrapper)
    expect(readFileSync(wrapper, 'utf8')).toContain(`exec '${installed}' --no-context-files "$@"`)
  })

  it('routes direct endpoint providers to the mock server', () => {
    const { env, homeDir, piAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env).toMatchObject({
      HOME: homeDir,
      ANTHROPIC_BASE_URL: 'http://127.0.0.1:43210',
      OPENAI_BASE_URL: 'http://127.0.0.1:43210/v1',
      COPILOT_API_URL: 'http://127.0.0.1:43210',
      COPILOT_GITHUB_TOKEN: 'github_pat_leapmuxe2e000000000000000000000000000000000000000000',
      GITHUB_COPILOT_API_TOKEN: 'leapmux-e2e-model-key',
    })
    expect(env.PI_CODING_AGENT_DIR).toBe(piAgentDir)
    expect(MOCK_MODELS.copilotPlain).toBe('gpt-4o')
    expect(MOCK_MODELS.copilotReasoning).toBe('gpt-5.4')
    expect(MOCK_MODEL_IDS).toContain(MOCK_MODELS.copilotReasoning)
  })

  it('creates each directory that a variable of the run gives', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    // A spec that asserts a private path needs the directory before the agent writes to it.
    // A spec that runs first on a shard sees no earlier agent write. The Claude Code credential spec failed that way.
    const directoryVariables = Object.entries(env).filter(([name]) => /^HOME$|_DIR$|_HOME$|_ROOT$|_OVERRIDE$/.test(name))
    for (const name of [
      'CLAUDE_CONFIG_DIR',
      'ZCODE_STORAGE_DIR',
      'GROK_FILE_LOCK_SLOT_DIR',
      'XDG_DATA_HOME',
    ])
      expect(directoryVariables.map(([variable]) => variable), `${name} is a directory variable of the run`).toContain(name)
    for (const [name, path] of directoryVariables) {
      if (!path?.startsWith(`${directory}${sep}`))
        continue
      expect(existsSync(path) && statSync(path).isDirectory(), `${name} exists as a directory`).toBe(true)
    }
  })

  it('writes Codex, Pi, and ZCode provider files', () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    const codex = readFileSync(join(env.CODEX_HOME!, 'config.toml'), 'utf8')
    expect(codex).toContain('model_provider = "leapmux-e2e"')
    expect(codex).toContain('base_url = "http://127.0.0.1:43210/v1"')
    expect(codex).toContain('wire_api = "responses"')
    expect(codex).toContain('[mcp_servers.form_probe]')
    expect(codex).toContain(`args = [${JSON.stringify(join(env.CODEX_HOME!, 'form-server.mjs'))}]`)
    expect(readFileSync(join(env.CODEX_HOME!, 'form-server.mjs'), 'utf8')).toContain('elicitation/create')

    const pi = JSON.parse(readFileSync(join(env.PI_CODING_AGENT_DIR!, 'models.json'), 'utf8'))
    expect(pi.providers.zai).toMatchObject({
      baseUrl: 'http://127.0.0.1:43210/v1',
      api: 'openai-completions',
      apiKey: 'leapmux-e2e-model-key',
    })
    expect(pi.providers.zai.models[0].id).toBe('glm-5.3')
    expect(pi.providers.zai.models[0].input).toEqual(['text', 'image'])
    expect(pi.providers.zai.models[1].id).toBe(MOCK_MODELS.zai)
    expect(pi.providers.zai.models[1].compat.supportsReasoningEffort).toBe(true)
    expect(pi.providers.zai.models[2]).toMatchObject({ id: PI_PLAIN_MODEL_ID, reasoning: false })
    expect(JSON.parse(readFileSync(join(env.PI_CODING_AGENT_DIR!, 'settings.json'), 'utf8')).packages).toContain(
      join(realHomeDir, '.pi', 'agent', 'npm', 'node_modules', 'pi-goal-x'),
    )

    const zcodePath = join(homeDir, '.zcode', 'v2', 'config.json')
    const zcodePersonalPath = join(homeDir, '.zcode', 'v2', 'provider_config.json')
    expect(env.ZCODE_PERSONAL_PROVIDER_CONFIG_FILE).toBe(zcodePersonalPath)
    const zcode = JSON.parse(readFileSync(zcodePath, 'utf8'))
    expect(zcode.provider[MOCK_PROVIDER_IDS.zcode].options).toEqual({
      apiKey: 'leapmux-e2e-model-key',
      baseURL: 'http://127.0.0.1:43210/v1',
    })
    expect(Object.keys(zcode.provider[MOCK_PROVIDER_IDS.zcode].models)).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, ZCODE_PLAIN_MODEL_WIRE_ID])
    const zcodePersonal = JSON.parse(readFileSync(zcodePersonalPath, 'utf8'))
    expect(zcodePersonal).toMatchObject({
      schemaVersion: 1,
      config: {
        defaultModelSelection: { providerId: MOCK_PROVIDER_IDS.zcode, modelId: MOCK_MODELS.zai },
      },
    })
    const personalProvider = zcodePersonal.config.providerConfigRules.providerRules[0]
    expect(personalProvider.config.personalModelIds).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, ZCODE_PLAIN_MODEL_WIRE_ID])
    expect(personalProvider.config.modelOrder).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, ZCODE_PLAIN_MODEL_WIRE_ID])
    expect(zcodePersonal.config.modelConfigRules.providerModelRules.map((rule: { modelId: string }) => rule.modelId)).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, ZCODE_PLAIN_MODEL_WIRE_ID])
  })

  it('points the Devin account at the mock and registers the echo server', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const credentials = readFileSync(join(env.XDG_DATA_HOME!, 'devin', 'credentials.toml'), 'utf8')
    expect(credentials).toContain('api_server_url = "http://127.0.0.1:43210"')
    expect(credentials).not.toContain('windsurf.com')
    const servers = JSON.parse(readFileSync(join(env.XDG_CONFIG_HOME!, 'devin', 'mcp_config.json'), 'utf8')) as { mcpServers: Record<string, unknown> }
    expect(Object.keys(servers.mcpServers)).toEqual(['echo_probe'])
  })

  it('isolates Oh My Pi in its own profile, which Pi\'s variables cannot reach', () => {
    const { env, homeDir, ohMyPiAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(ohMyPiAgentDir).toBe(join(homeDir, '.omp', 'profiles', OH_MY_PI_PROFILE, 'agent'))
    expect(env.OMP_PROFILE).toBe(OH_MY_PI_PROFILE)
    // Both CLIs read this name, and an empty value is unset for each of them.
    expect(env.PI_CODING_AGENT_SESSION_DIR).toBe('')
    // Only omp reads its proxy variable. It points at the refusing mock, which
    // records each host that omp tries to reach.
    expect(env.PI_PROXY).toBe('http://127.0.0.1:43210')
    // omp reads an empty value as unset, so the developer's own value cannot reach it.
    for (const name of [
      'PI_CONFIG_FILES',
      'PI_CONFIG_DIR',
      'OMP_AUTH_BROKER_URL',
      'OMP_AUTH_BROKER_TOKEN',
    ])
      expect(env[name], name).toBe('')

    const models = JSON.parse(readFileSync(join(ohMyPiAgentDir, 'models.yml'), 'utf8'))
    expect(models.providers[MOCK_PROVIDER_IDS.ohMyPi]).toMatchObject({
      baseUrl: 'http://127.0.0.1:43210/v1',
      api: 'openai-completions',
      apiKey: 'LEAPMUX_E2E_MODEL_API_KEY',
    })
    expect(models.providers[MOCK_PROVIDER_IDS.ohMyPi].models[0].id).toBe(MOCK_MODELS.ohMyPi)
    expect(models.providers[MOCK_PROVIDER_IDS.ohMyPi].models[1].id).toBe(OH_MY_PI_ALT_MODEL_WIRE_ID)
    expect(OH_MY_PI_ALT_MODEL_ID).toBe(`${MOCK_PROVIDER_IDS.ohMyPi}/${OH_MY_PI_ALT_MODEL_WIRE_ID}`)
    expect(JSON.parse(readFileSync(join(ohMyPiAgentDir, 'mcp.json'), 'utf8'))).toEqual({
      mcpServers: {
        echo_probe: {
          type: 'stdio',
          command: process.execPath,
          args: [
            join(directory, 'mcp-echo.mjs'),
          ],
        },
      },
    })
  })

  it('stops every Oh My Pi request that no test scripts', () => {
    const { ohMyPiAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const config = JSON.parse(readFileSync(join(ohMyPiAgentDir, 'config.yml'), 'utf8'))
    const model = `${MOCK_PROVIDER_IDS.ohMyPi}/${MOCK_MODELS.ohMyPi}`

    expect(config.modelRoles).toEqual({ default: model, task: `${model}:off` })
    expect(config.disabledProviders).toEqual(expect.arrayContaining([
      'anthropic',
      'openai',
      'ollama',
      'lm-studio',
      'llama.cpp',
      'web',
    ]))
    expect(config.disabledProviders).not.toContain(MOCK_PROVIDER_IDS.ohMyPi)
    expect(config).toMatchObject({
      todo: { reminders: false },
      retry: { enabled: false },
      compaction: { asyncEnabled: false, keepRecentTokens: 128 },
      edit: { mode: 'replace' },
    })
  })

  it('restricts OpenCode to the isolated catalog and the mock endpoint', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const openCode = JSON.parse(env.OPENCODE_CONFIG_CONTENT!)
    const nativeProvider = openCode.providers[MOCK_PROVIDER_IDS.openCode]

    expect(nativeProvider.settings).toEqual({ apiKey: 'leapmux-e2e-model-key', baseURL: 'http://127.0.0.1:43210/v1' })
    expect(nativeProvider.models[MOCK_MODELS.zai].variants.find((variant: { id: string }) => variant.id === 'low')).toEqual({
      id: 'low',
      settings: { reasoningEffort: 'low' },
    })
    expect(nativeProvider.models[OPENCODE_PLAIN_MODEL_WIRE_ID].variants).toEqual([])
    expect(openCode.model).toEqual({ providerID: MOCK_PROVIDER_IDS.openCode, model: MOCK_MODELS.zai })
    expect(openCode.policies).toEqual([
      { action: 'provider.use', resource: '*', effect: 'deny' },
      { action: 'provider.use', resource: MOCK_PROVIDER_IDS.openCode, effect: 'allow' },
    ])
    expect(openCode.compaction).toEqual({
      keep: { tokens: 0 },
    })
    expect(openCode.mcp.servers.echo_probe).toEqual({
      type: 'local',
      command: [
        process.execPath,
        join(directory, 'mcp-echo.mjs'),
      ],
    })
  })

  it('uses a provider id that no public catalog holds', () => {
    expect(MOCK_PROVIDER_IDS.openCode).toBe('leapmux-e2e')
    for (const id of Object.values(MOCK_PROVIDER_IDS))
      expect(id).toContain('leapmux-e2e')
  })

  it('writes the Codex memory switches and enables update_plan', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const codex = readFileSync(join(env.CODEX_HOME!, 'config.toml'), 'utf8')
    expect(codex).toContain('[memories]')
    expect(codex).toContain('generate_memories = false')
    expect(codex).toContain('use_memories = false')
    expect(codex).toContain('[tools.update_plan]\nenabled = true')
  })

  // Grok answers from its own `config.toml`, and every model request it makes
  // outside a scripted turn -- a turn summary, a title refresh, a recap, a memory
  // pass, a prompt suggestion -- would reach the mock with no test to answer it.
  it('points Grok Build at the mock and turns off its own model calls', () => {
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env.GROK_HOME).toBe(join(homeDir, '.grok'))
    const grok = readFileSync(join(env.GROK_HOME!, 'config.toml'), 'utf8')
    expect(grok).toContain('remote_fetch = false')
    expect(grok).toContain(`default = "${MOCK_MODELS.grok}"`)
    expect(grok).toContain(`session_summary = "${MOCK_MODELS.grok}"`)
    expect(grok).toContain('base_url = "http://127.0.0.1:43210/v1"')
    expect(grok).toContain('api_backend = "chat_completions"')
    expect(grok).toContain('[model."grok-4.6"]\nhidden = true')
    expect(grok).toContain(`[model."${GROK_ALT_MODEL_ID}"]\nmodel = "${GROK_ALT_MODEL_ID}"`)
    expect(grok).toContain(`[model."${GROK_REASONING_MODEL_ID}"]\nmodel = "${GROK_REASONING_MODEL_ID}"`)
    expect(env).toMatchObject({
      GROK_DISABLE_AUTOUPDATER: '1',
      GROK_TELEMETRY_ENABLED: 'false',
      GROK_TURN_SUMMARY: '0',
      GROK_TITLE_REFRESH: '0',
      GROK_SESSION_RECAP: '0',
      GROK_PROMPT_SUGGESTIONS: '0',
      GROK_MEMORY: '0',
      GROK_LOGIN_ENV: '0',
    })
    expect(env.GROK_FILE_LOCK_SLOT_DIR!.startsWith(directory)).toBe(true)
  })

  // The effort specs switch among the three models: one without an effort, and two whose ladders share a level.
  it('lists the three Command Code models of the effort specs in its private catalog', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const providers = JSON.parse(readFileSync(join(env.HOME!, '.commandcode', 'providers.json'), 'utf8'))
    const modelName = (id: string) => id.split('/')[1]!
    expect(providers.provider['leapmux-e2e'].models).toEqual({
      [modelName(COMMAND_CODE_MODEL_ID)]: {
        contextWindow: 131072,
        reasoning: true,
        reasoningEfforts: ['low', 'high'],
      },
      [modelName(COMMAND_CODE_ALT_MODEL_ID)]: { contextWindow: 131072 },
      [modelName(COMMAND_CODE_REASONING_MODEL_ID)]: {
        contextWindow: 131072,
        reasoning: true,
        reasoningEfforts: ['low', 'medium', 'high'],
      },
    })
  })

  // The mock's own origin is plain HTTP. An agent's HTTP client can read HTTP_PROXY for an
  // `http:` URL and never read NO_PROXY, so a plain-HTTP proxy would carry even the
  // calls to the mock into the refusing proxy, and every turn of that agent would
  // fail. Every real host is HTTPS, so the HTTPS proxy alone keeps each of them
  // closed.
  it('routes HTTPS alone through the refusing proxy, and keeps loopback direct', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env.HTTPS_PROXY).toBe('http://127.0.0.1:43210')
    expect(env.https_proxy).toBe('http://127.0.0.1:43210')
    for (const name of ['HTTP_PROXY', 'http_proxy'])
      expect(env[name], name).toBeUndefined()
    for (const name of ['NO_PROXY', 'no_proxy'])
      expect(env[name]!.split(','), name).toEqual(['127.0.0.1', 'localhost', '::1'])
  })

  it.runIf(process.platform === 'darwin' && existsSync('/bin/zsh'))('keeps the credential stub ahead of the keychain after shell startup', () => {
    const hostileStartup = join(directory, 'hostile-zdotdir')
    mkdirSync(hostileStartup)
    writeFileSync(join(hostileStartup, '.zshenv'), 'export PATH=/usr/bin:/bin\n')
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const shimDir = env.PATH?.split(delimiter)[0]
    expect(shimDir).toBeTruthy()
    for (const flags of ['-lic', '-ic']) {
      const resolved = execFileSync('/bin/zsh', [flags, 'command -v security || true'], {
        cwd: directory,
        env: {
          ...process.env,
          ZDOTDIR: hostileStartup,
          ...env,
        },
        encoding: 'utf8',
      }).trim().split('\n')
      expect(resolved[0]).toBe(join(shimDir!, 'security'))
    }
    expect(env.ZDOTDIR).toBe(homeDir)
  })

  it('opens the Qoder headless gate with a mocked account and pre-seeded endpoints', () => {
    // The job credential and native center endpoint keep authentication and
    // endpoint election inside the mock before the first model call.
    const { env, homeDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const origin = 'http://127.0.0.1:43210'

    expect(env).toMatchObject({
      QODER_SITE: 'GLOBAL',
      QODER_ENV: 'prod',
      QODER_HTTPDNS: '0',
      QODER_FORCE_FILE_STORAGE: '1',
      QODER_CONFIG_SERVICE_URL: origin,
      QODER_CENTER_ENDPOINT: origin,
      QODER_SERVER_ENDPOINT: '',
      // Empty, not unset: a developer's own PAT must not reach the E2E Qoder.
      QODER_PERSONAL_ACCESS_TOKEN: '',
    })
    const payload = JSON.parse(env.QODER_JOB_TOKEN!)
    expect(payload).toEqual({ token: MOCK_IDENTITY_TOKEN })
    expect(env.QODER_AGENT_SDK_ENTRYPOINT).toBeUndefined()
    expect(env.QODER_SDK_AUTH_PAYLOAD_FILE).toBeUndefined()

    const qoderHome = join(homeDir, '.qoder')
    // One registration only: a `modelConfigs.customModels` key beside the
    // `providers` entry makes Qoder drop the provider as a catalog conflict,
    // and the model call escapes to the real API.
    const settings = JSON.parse(readFileSync(join(qoderHome, 'settings.json'), 'utf8'))
    expect(Object.keys(settings.providers)).toEqual(['mockprov'])
    const reasoningCapabilities = {
      vision: true,
      thinking: {
        modes: ['adaptive', 'enabled'],
        preferredMode: 'adaptive',
        supportsEffort: true,
        supportedEffortLevels: [
          'low',
          'medium',
          'high',
          'xhigh',
          'max',
        ],
      },
    }
    expect(settings.providers.mockprov.models).toEqual([
      {
        model: MOCK_MODELS.deepseek,
        displayName: 'Mock Model',
        capabilities: reasoningCapabilities,
      },
      {
        model: MOCK_MODELS.qoder,
        displayName: 'Alternate Mock Model',
        capabilities: { vision: true },
      },
      {
        model: MOCK_MODELS.qoderReasoning,
        displayName: 'Reasoning Mock Model',
        capabilities: reasoningCapabilities,
      },
    ])
    expect(settings.mcpServers.form_probe).toEqual({
      command: process.execPath,
      args: [
        join(qoderHome, 'form-server.mjs'),
      ],
    })
    expect(existsSync(settings.mcpServers.form_probe.args[0])).toBe(true)
    expect(settings.modelConfigs).toBeUndefined()

    expect(existsSync(join(directory, 'cli-shims', 'qodercli'))).toBe(false)
    expect(existsSync(join(qoderHome, 'qoder-sdk-auth.json'))).toBe(false)
  })
})

describe('createMockAgentEnvironment updater switches', () => {
  /**
   * The switch of each CLI that updates its own install, with the value that the CLI
   * reads as "off". An update replaces the files of a running CLI, and the global
   * install of the operator, in the middle of a run. A switch can sit in the
   * environment only when the CLI reads an environment variable; the others live in
   * a configuration file that the next test checks.
   */
  const UPDATER_SWITCHES: Record<string, string> = {
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
    DISABLE_AUTOUPDATER: '1',
    // Copilot CLI accepts only `false`, in any case. It replaces its own executable.
    COPILOT_AUTO_UPDATE: 'false',
    OPENCODE_DISABLE_AUTOUPDATE: 'true',
    GROK_DISABLE_AUTOUPDATER: '1',
    PI_OFFLINE: '1',
  }

  it('states the updater switch of every CLI that reads an environment variable', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(Object.fromEntries(Object.keys(UPDATER_SWITCHES).map(name => [name, env[name]]))).toEqual(UPDATER_SWITCHES)
  })

  it('turns the updater off in the configuration file of each CLI that reads no variable for it', () => {
    const { homeDir, ohMyPiAgentDir } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const json = (...path: string[]) => JSON.parse(readFileSync(join(...path), 'utf8')) as Record<string, Record<string, unknown>>
    const text = (...path: string[]) => readFileSync(join(...path), 'utf8')

    // omp's update notice and its plugin auto-update: no variable or flag names either key.
    expect(json(ohMyPiAgentDir, 'config.yml')).toMatchObject({
      startup: { checkUpdate: false },
      marketplace: { autoUpdate: 'off' },
    })
    expect(text(homeDir, '.grok', 'config.toml')).toMatch(/^\[cli\]\nauto_update = false$/m)
    expect(text(homeDir, '.codex', 'config.toml')).toMatch(/^check_for_update_on_startup = false$/m)
  })

  it('stops the Qoder security plugin from downloading and running its own binaries', () => {
    // The plugin loads in `-p` mode unless each of its four checks is explicitly
    // false, and then downloads `qodersec` and a pinned `qodercli` under $HOME. SDK
    // mode, which the fixture selects, defaults them off; the explicit value does
    // not depend on that default.
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(JSON.parse(env.QODER_SECURITY_SCAN_SETTINGS_JSON!)).toEqual({
      l1StaticCheck: false,
      l2LightweightScan: false,
      l3DeepScan: false,
      gitPushScanHook: false,
    })
    expect(env.QODERSEC_SKIP_ASYNC_UPDATE).toBe('1')
  })
})

describe('the Antigravity CLI mock environment', () => {
  it('supplies API-key auth and the pinned catalog model', () => {
    const { env } = createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.GEMINI_API_KEY).toBe('leapmux-e2e-model-key')
    expect(env.GOOGLE_GEMINI_BASE_URL).toBe('http://127.0.0.1:43210')
    expect(env.GOOGLE_API_KEY).toBe('')
    expect(env.GOOGLE_GENAI_USE_VERTEXAI).toBe('false')
    expect(env.LEAPMUX_ANTIGRAVITY_DEFAULT_MODEL).toBe(MOCK_MODELS.antigravity)
  })
})
