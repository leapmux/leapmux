import type { ExecFileSyncOptions } from 'node:child_process'
import { Buffer } from 'node:buffer'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, readlinkSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { basename, delimiter, dirname, isAbsolute, join, resolve, sep } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { agentSearchPathEnv, exeExtensionOnPath, findBinary } from './binaryOnPath'
import { KIMI_CODE_SERVICE_PATH } from './kimiCodeSurface'
import { KIMI_ACCOUNT_PROVIDER, kimiAccountCredentialKey } from './kimiEnvironment'
import { CLINE_PROVIDER_ID, CODEBUDDY_ALT_MODEL_ID, CODEBUDDY_ALT_MODEL_WIRE_ID, CODEBUDDY_MODEL_ID, CODEWHALE_VISION_MODEL_ID, COMMAND_CODE_ALT_MODEL_ID, COMMAND_CODE_MODEL_ID, COMMAND_CODE_REASONING_MODEL_ID, createMockAgentEnvironment, DROID_MOCK_MODEL_IDS, GROK_ALT_MODEL_ID, GROK_REASONING_MODEL_ID, JUNIE_MOCK_MODEL, JUNIE_NATIVE_EFFORT_MODEL, JUNIE_PROXY_PROVIDER, JUNIE_RESPONSES_MODEL, KIMI_MOCK_MODELS, KIRO_E2E_API_KEY, LETTA_MODEL_ID, LETTA_REASONING_MODEL_ID, LETTA_VISION_MODEL_ID, MOCK_IDENTITY_TOKEN, MOCK_MODEL_IDS, MOCK_MODELS, MOCK_PROVIDER_IDS, OH_MY_PI_ALT_MODEL_ID, OH_MY_PI_ALT_MODEL_WIRE_ID, OH_MY_PI_PROFILE, OPENCODE_FAMILY_PLAIN_MODEL_ID, OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID, PI_PLAIN_MODEL_ID, QODER_ALTERNATE_MODEL_ID, QODER_MODEL_ID, QODER_REASONING_MODEL_ID, QWEN_ALT_MODEL_ID, QWEN_ALT_MODEL_WIRE_ID, QWEN_MODEL_ID, QWEN_PLAIN_MODEL_ID, QWEN_PLAIN_MODEL_WIRE_ID, REASONIX_ALT_MODEL_ID, REASONIX_ALT_PROVIDER_ID, REASONIX_PLAIN_MODEL_ID, REASONIX_PLAIN_PROVIDER_ID, ZCODE_PLAIN_MODEL_WIRE_ID } from './mockAgentEnvironment'
import { privateDirectoryMode, privateFileMode } from './privateConfigFile'

const setupBoundary = vi.hoisted(() => {
  const original: { execute?: typeof import('node:child_process').execFileSync } = {}
  return {
    execute: vi.fn<typeof import('node:child_process').execFileSync>(),
    original,
  }
})

/**
 * Run real subprocesses, but answer the installed Letta setup commands with no output.
 * A real `letta` spawn depends on the installed CLI and on the machine load, and these tests check the environment only.
 * The Letta setup test supplies its own controlled binary through mockImplementationOnce.
 */
function executeWithoutInstalledLetta(actual: typeof import('node:child_process').execFileSync) {
  return (file: string, args?: readonly string[], options?: ExecFileSyncOptions) => /^letta(?:\.cmd|\.exe)?$/i.test(basename(file))
    ? Buffer.alloc(0)
    : actual(file, args, options)
}

vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>()
  setupBoundary.original.execute = actual.execFileSync
  setupBoundary.execute.mockImplementation(executeWithoutInstalledLetta(actual.execFileSync))
  return {
    ...actual,
    execFileSync: setupBoundary.execute,
    execFile: (file: string, args: readonly string[], options: ExecFileSyncOptions, callback: (error: Error | null, stdout: string, stderr: string) => void) => {
      if (!/^letta(?:\.cmd|\.exe)?$/i.test(basename(file)))
        return Reflect.apply(actual.execFile, undefined, [file, args, options, callback])
      queueMicrotask(() => {
        try {
          callback(null, setupBoundary.execute(file, args, options).toString(), '')
        }
        catch (error) {
          callback(error instanceof Error
            ? error
            : new Error(String(error)), '', '')
        }
      })
      return new actual.ChildProcess()
    },
  }
})

let directory: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'mock-agent-env-test-'))
})

afterEach(() => {
  const original = setupBoundary.original.execute
  setupBoundary.execute.mockReset()
  if (original)
    setupBoundary.execute.mockImplementation(executeWithoutInstalledLetta(original))
  rmSync(directory, { recursive: true, force: true })
})

describe('createMockAgentEnvironment', () => {
  // A login shell's profile rebuilds PATH (macOS path_helper moves every system
  // directory first), so a `leapmux` that the developer installed in one of them
  // would shadow the Worker's own CLI. The isolated profile puts the directory
  // of $LEAPMUX_CONTROL_CLI first again, so an agent's tool runs the CLI of the
  // binary under test.
  it.runIf(existsSync('/bin/zsh'))('runs the Worker\'s own leapmux in an agent\'s login shell', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const installed = join(directory, 'installed-bin')
    const linked = join(directory, 'worker-cli')
    for (const dir of [installed, linked]) {
      mkdirSync(dir)
      writeFileSync(join(dir, 'leapmux'), '#!/bin/sh\nexit 0\n', { mode: 0o755 })
    }
    const result = setupBoundary.execute('/bin/zsh', ['-lic', 'command -v leapmux'], {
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

  it.runIf(existsSync('/bin/zsh'))('leaves PATH alone in a login shell outside a LeapMux tab', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const result = setupBoundary.execute('/bin/zsh', ['-lic', 'print -r -- $PATH'], {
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

  it('isolates Deepseek Harness from inherited homes and model endpoints', async () => {
    const names = ['DSH_HOME', 'DEEPSEEK_API_KEY', 'DEEPSEEK_BASE_URL'] as const
    const previous = names.map(name => process.env[name])
    try {
      process.env.DSH_HOME = join(directory, 'foreign-home')
      process.env.DEEPSEEK_API_KEY = 'foreign-private-key'
      process.env.DEEPSEEK_BASE_URL = 'https://foreign-model.invalid'
      const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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

  it('replaces all inherited temporary roots with one created private directory', async () => {
    const keys = ['TMPDIR', 'TEMP', 'TMP'] as const
    const before = keys.map(key => process.env[key])
    for (const key of keys)
      process.env[key] = join(directory, 'foreign-native-temp')
    try {
      const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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

  it('keeps independent native temporary roots for two mock runs', async () => {
    const firstRoot = join(directory, 'first-run')
    const secondRoot = join(directory, 'second-run')
    const [first, second] = await Promise.all([
      createMockAgentEnvironment(firstRoot, 'http://127.0.0.1:43210'),
      createMockAgentEnvironment(secondRoot, 'http://127.0.0.1:43210'),
    ])
    expect(first.env.TMPDIR).toBe(join(firstRoot, 'tmp'))
    expect(second.env.TMPDIR).toBe(join(secondRoot, 'tmp'))
    expect(first.env.TMPDIR).not.toBe(second.env.TMPDIR)
    expect(statSync(join(firstRoot, 'tmp')).isDirectory()).toBe(true)
    expect(statSync(join(secondRoot, 'tmp')).isDirectory()).toBe(true)
  })

  it('passes the private temporary root to both Letta setup commands before it returns', async () => {
    const binaries = join(directory, 'controlled-binaries')
    mkdirSync(binaries)
    const letta = join(binaries, process.platform === 'win32'
      ? `letta${exeExtensionOnPath()}`
      : 'letta')
    writeFileSync(letta, 'controlled setup boundary', { mode: 0o755 })
    const beforePath = process.env.PATH
    const calls: Array<{ args: readonly string[], env: NodeJS.ProcessEnv | undefined }> = []
    const capture = (file: string, args?: readonly string[], options?: ExecFileSyncOptions) => {
      expect(file).toBe(letta)
      calls.push({ args: args ?? [], env: options?.env })
      return Buffer.alloc(0)
    }
    process.env.PATH = binaries
    setupBoundary.execute.mockImplementationOnce(capture).mockImplementationOnce(capture)
    try {
      const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
      expect(calls.map(call => call.args.slice(0, 2))).toEqual([
        ['backend', 'local'],
        ['connect', 'openai-compatible'],
      ])
      for (const call of calls) {
        for (const key of ['TMPDIR', 'TEMP', 'TMP'] as const)
          expect(call.env?.[key], key).toBe(join(directory, 'tmp'))
      }
      expect(env.TMPDIR).toBe(join(directory, 'tmp'))
    }
    finally {
      if (beforePath === undefined)
        delete process.env.PATH
      else
        process.env.PATH = beforePath
    }
  })

  // Letta Code runs `npm install -g` of its newest release from its startup path
  // unless DISABLE_AUTOUPDATER is exactly "1". Both setup commands are subcommands,
  // which exit before that path today. They run outside the worker, which pins the
  // switch for each agent, and without the refusing proxy, so the switch is the
  // only guard if a later release moves the update before the subcommands.
  it('turns the Letta Code updater off for both setup commands, whatever the run inherits', async () => {
    const binaries = join(directory, 'controlled-binaries')
    mkdirSync(binaries)
    const letta = join(binaries, process.platform === 'win32'
      ? `letta${exeExtensionOnPath()}`
      : 'letta')
    writeFileSync(letta, 'controlled setup boundary', { mode: 0o755 })
    const beforePath = process.env.PATH
    const beforeSwitch = process.env.DISABLE_AUTOUPDATER
    const updaterSwitches: Array<string | undefined> = []
    const capture = (_file: string, _args?: readonly string[], options?: ExecFileSyncOptions) => {
      updaterSwitches.push(options?.env?.DISABLE_AUTOUPDATER)
      return Buffer.alloc(0)
    }
    process.env.PATH = binaries
    process.env.DISABLE_AUTOUPDATER = '0'
    setupBoundary.execute.mockImplementationOnce(capture).mockImplementationOnce(capture)
    try {
      const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
      expect(updaterSwitches).toEqual(['1', '1'])
      expect(env.DISABLE_AUTOUPDATER).toBe('1')
    }
    finally {
      if (beforePath === undefined)
        delete process.env.PATH
      else
        process.env.PATH = beforePath
      if (beforeSwitch === undefined)
        delete process.env.DISABLE_AUTOUPDATER
      else
        process.env.DISABLE_AUTOUPDATER = beforeSwitch
    }
  })

  it('passes its private temporary root to an actual Node subprocess', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const output = execFileSync(process.execPath, ['-e', 'process.stdout.write(require("node:os").tmpdir())'], {
      env: {
        ...process.env,
        ...env,
      },
      encoding: 'utf8',
    })
    expect(output).toBe(join(directory, 'tmp'))
  })

  it.runIf(process.platform !== 'win32')('keeps mise install directories after inserting credential-store shims', async () => {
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
      const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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
  ])('refuses a server URL that is not a loopback HTTP origin, before it writes configuration: %s', async (url) => {
    await expect(createMockAgentEnvironment(directory, url)).rejects.toThrow('loopback HTTP origin')
    expect(existsSync(join(directory, 'agent-home'))).toBe(false)
    expect(existsSync(join(directory, 'mimocode-home'))).toBe(false)
  })

  it.each([
    ['http://localhost:43210', 'http://localhost:43210'],
    ['http://[::1]:43210/', 'http://[::1]:43210'],
  ])('accepts every loopback name of the mock: %s', async (url, origin) => {
    const { env } = await createMockAgentEnvironment(directory, url)
    expect(env.ANTHROPIC_BASE_URL).toBe(origin)
    expect(env.OPENAI_BASE_URL).toBe(`${origin}/v1`)
    expect(env.HTTPS_PROXY).toBe(origin)
  })

  it('advertises each pinned model identifier once', async () => {
    expect(new Set(MOCK_MODEL_IDS).size).toBe(MOCK_MODEL_IDS.length)
    expect([...MOCK_MODEL_IDS].sort()).toEqual([
      ...new Set(Object.values(MOCK_MODELS)),
    ].sort())
  })

  it('states no Pi package without a real home directory to find them in', async () => {
    const { piAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(JSON.parse(readFileSync(join(piAgentDir, 'settings.json'), 'utf8'))).toEqual({
      defaultProvider: 'zai',
      defaultModel: MOCK_MODELS.pi,
      compaction: { keepRecentTokens: 32 },
      packages: [],
    })
  })

  it('configures native Pi MCP without the removed adapter package', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { piAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })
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

  it('disables native Pi management requests in the private profile', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.PI_OFFLINE).toBe('1')
    expect(env.PI_SKIP_VERSION_CHECK).toBe('1')
  })

  // Pi reads AGENTS.md and its relatives from each directory above its working directory, up to the root of the file
  // system, and only a flag turns that off. Each agent finds Pi through the PATH of the run.
  it.runIf(process.platform !== 'win32')('gives each agent the private Pi wrapper, which turns off the context files', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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

  it('routes direct endpoint providers to the mock server', async () => {
    const { env, homeDir, piAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env).toMatchObject({
      HOME: homeDir,
      ANTHROPIC_BASE_URL: 'http://127.0.0.1:43210',
      OPENAI_BASE_URL: 'http://127.0.0.1:43210/v1',
      COPILOT_API_URL: 'http://127.0.0.1:43210',
      COPILOT_GITHUB_TOKEN: 'github_pat_leapmuxe2e000000000000000000000000000000000000000000',
      GITHUB_COPILOT_API_TOKEN: 'leapmux-e2e-model-key',
    })
    expect(env.PI_CODING_AGENT_DIR).toBe(piAgentDir)
    expect(MOCK_MODELS.goose).toBe('gpt-4o')
    expect(MOCK_MODELS.gooseReasoning).toBe('gpt-5.4')
    expect(env.GOOSE_MODEL).toBe(MOCK_MODELS.goose)
    expect(MOCK_MODEL_IDS).toContain(MOCK_MODELS.gooseReasoning)
    expect(env.GOOSE_PATH_ROOT).toBe(join(homeDir, '.goose'))
    const gooseConfig = readFileSync(join(env.GOOSE_PATH_ROOT!, 'config', 'config.yaml'), 'utf8')
    expect(gooseConfig).toContain('todo:\n    enabled: true\n    type: platform\n    name: todo')
    const gooseFormServer = join(env.GOOSE_PATH_ROOT!, 'form-server.mjs')
    expect(gooseConfig).toContain('form_probe:\n    enabled: true\n    type: stdio\n    name: form_probe')
    expect(gooseConfig).toContain(`cmd: ${JSON.stringify(process.execPath)}`)
    expect(gooseConfig).toContain(`- ${JSON.stringify(gooseFormServer)}`)
    expect(readFileSync(gooseFormServer, 'utf8')).toContain('elicitation/create')
  })

  it('routes Fast Agent reasoning models through an isolated ZAI endpoint', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const config = readFileSync(join(env.FAST_AGENT_HOME!, 'fast-agent.yaml'), 'utf8')

    expect(MOCK_MODELS.zai).toBe('glm-5.3-flash')
    expect(config).toContain('default_model: "gpt-4o"')
    expect(config).toContain('zai:\n  api_key: "leapmux-e2e-model-key"\n  base_url: "http://127.0.0.1:43210/v1"')
  })

  // Cursor's configuration used to live in the REAL home directory, because it
  // was the one provider that still needed a live account. It answers to the
  // mock now, so a run must neither read nor write the developer's own Cursor
  // configuration -- and must never reach for the macOS keychain, which raises
  // a modal dialog that nothing on a test machine answers.
  it('isolates Cursor from the real home directory and the keychain', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    expect(env.CURSOR_CONFIG_DIR).toBe(join(homeDir, '.cursor'))
    expect(env.CURSOR_CONFIG_DIR!.startsWith(realHomeDir)).toBe(false)
    expect(env.CURSOR_API_ENDPOINT).toBe('http://127.0.0.1:43210')
    expect(env.CURSOR_AUTH_TOKEN).toBe('leapmux-e2e-model-key')
    expect(env.AGENT_CLI_CREDENTIAL_STORE).toBe('memory')
  })

  it('creates each directory that a variable of the run gives', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    // A spec that asserts a private path needs the directory before the agent writes to it.
    // A spec that runs first on a shard sees no earlier agent write. The Claude Code credential spec failed that way.
    const directoryVariables = Object.entries(env).filter(([name]) => /^HOME$|_DIR$|_HOME$|_ROOT$|_OVERRIDE$/.test(name))
    for (const name of [
      'CLAUDE_CONFIG_DIR',
      'ZCODE_STORAGE_DIR',
      'KIRO_DATA_DIR',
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

  it('writes Codex, Pi, Reasonix, and ZCode provider files', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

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

    const reasonix = readFileSync(join(env.REASONIX_HOME!, 'config.toml'), 'utf8')
    expect(reasonix).toContain('base_url = "http://127.0.0.1:43210/v1"')
    expect(reasonix).toContain('api_key_env = "LEAPMUX_E2E_MODEL_API_KEY"')
    const reasonixCredentials = join(env.REASONIX_HOME!, '.env')
    expect(readFileSync(reasonixCredentials, 'utf8')).toBe('LEAPMUX_E2E_MODEL_API_KEY=leapmux-e2e-model-key\n')
    expect(statSync(reasonixCredentials).mode & 0o777).toBe(privateFileMode)
    expect(reasonix).toContain(`vision_models = ["${MOCK_MODELS.deepseek}"]`)
    expect(reasonix).toContain(`default_model = "deepseek/${MOCK_MODELS.deepseek}"`)
    expect(reasonix).toContain(`name = "${REASONIX_ALT_PROVIDER_ID}"\nkind = "openai"\nbase_url = "http://127.0.0.1:43210/v1"\nmodel = "${MOCK_MODELS.pi}"`)
    expect(REASONIX_ALT_MODEL_ID).toBe(`${REASONIX_ALT_PROVIDER_ID}/${MOCK_MODELS.pi}`)
    expect(reasonix).toContain(`name = "${REASONIX_PLAIN_PROVIDER_ID}"\nkind = "openai"\nbase_url = "http://127.0.0.1:43210/v1"\nmodel = "${MOCK_MODELS.zai}"`)
    expect(REASONIX_PLAIN_MODEL_ID).toBe(`${REASONIX_PLAIN_PROVIDER_ID}/${MOCK_MODELS.zai}`)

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

  it('writes a Codewhale configuration that reaches the mock and nothing else', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env).toMatchObject({
      CODEWHALE_HOME: join(directory, 'cw'),
      CODEWHALE_TELEMETRY: '0',
      CODEWHALE_NO_UPDATE_CHECK: '1',
      CODEWHALE_ALLOW_SHELL: '1',
    })
    const codewhale = readFileSync(join(env.CODEWHALE_HOME!, 'config.toml'), 'utf8')
    expect(codewhale).toContain('provider = "deepseek"')
    expect(codewhale).toContain(`default_text_model = "${MOCK_MODELS.deepseek}"`)
    expect(codewhale).toContain('[providers.deepseek]\nbase_url = "http://127.0.0.1:43210/v1"\napi_key = "leapmux-e2e-model-key"')
    expect(codewhale).toContain('model = "deepseek-v4-flash-vision-exp"')
    expect(codewhale).toContain('auth_mode = "api-key"')
    expect(codewhale).toContain('telemetry = false')
    // Each of these stops a model request that no test scripts, or a wait that
    // would deny an approval on its own.
    expect(codewhale).toContain('[retry]\nenabled = false')
    expect(codewhale).toContain('[reasoning_only]\nmax_reprompts = 0')
    expect(codewhale).toContain('[update]\ncheck_for_updates = false')
    expect(codewhale).toContain('[snapshots]\nenabled = false')
    expect(codewhale).toContain('[tools]\nuser_input_timeout_seconds = 0')
    const echoServer = join(directory, 'mcp-echo.mjs')
    expect(JSON.parse(readFileSync(join(env.CODEWHALE_HOME!, 'mcp.json'), 'utf8'))).toEqual({
      servers: {
        echo_probe: {
          command: process.execPath,
          args: [echoServer],
        },
      },
    })
    expect(readFileSync(echoServer, 'utf8')).toContain('MCP_ECHO:')
  })

  it('pins Codewhale image capability to the exact mock endpoint', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const catalog = JSON.parse(readFileSync(join(env.CODEWHALE_HOME!, 'catalog', 'provider-catalogs.json'), 'utf8'))
    const fingerprint = createHash('sha256').update('http://127.0.0.1:43210/v1').digest('hex')
    const entry = catalog.cache.entries[`deepseek:deepseek\x1F${fingerprint}`]

    expect(catalog.schema_version).toBe(2)
    expect(entry).toMatchObject({
      provider: 'deepseek:deepseek',
      base_url_fingerprint: fingerprint,
      status: { state: 'fresh' },
    })
    expect(entry.offerings).toEqual(expect.arrayContaining([
      expect.objectContaining({
        provider: 'deepseek',
        wire_model_id: CODEWHALE_VISION_MODEL_ID,
        endpoint_key: 'chat',
        modalities: {
          input: ['text', 'image'],
          output: ['text'],
        },
        source: { kind: 'live', base_url_fingerprint: fingerprint, fetched_at: entry.fetched_at },
      }),
    ]))
  })

  it('writes a Kimi Code configuration that reaches only the mock', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env).toMatchObject({
      KIMI_CODE_HOME: join(homeDir, '.kimi-code'),
      KIMI_DISABLE_TELEMETRY: '1',
      KIMI_CODE_NO_AUTO_UPDATE: '1',
    })
    const kimi = readFileSync(join(env.KIMI_CODE_HOME!, 'config.toml'), 'utf8')
    expect(kimi).toContain(`default_model = "${KIMI_MOCK_MODELS.thinking}"`)
    expect(kimi).toContain('telemetry = false')
    // A model-written title would be a request with no scenario marker.
    expect(kimi).toContain('auto_session_title = false')
    expect(kimi).toContain(`[providers.${MOCK_PROVIDER_IDS.kimi}]`)
    expect(kimi).toContain('base_url = "http://127.0.0.1:43210/v1"')
    expect(kimi).toContain('api_key_env = "LEAPMUX_E2E_MODEL_API_KEY"')
    // The key stays out of the file, as it does for every other provider that
    // can read it from the environment.
    expect(kimi).not.toContain('leapmux-e2e-model-key')
    expect(kimi).toContain(`[models."${KIMI_MOCK_MODELS.thinking}"]`)
    expect(kimi).toContain('support_efforts = ["low", "medium", "high"]')
    expect(kimi).toContain(`[models."${KIMI_MOCK_MODELS.plain}"]`)
    expect(kimi).toContain(`[models."${KIMI_MOCK_MODELS.alternateThinking}"]\nprovider = "${MOCK_PROVIDER_IDS.kimi}"\nmodel = "${MOCK_MODELS.deepseek}"`)
    expect(JSON.parse(readFileSync(join(env.KIMI_CODE_HOME!, 'mcp.json'), 'utf8'))).toEqual({
      mcpServers: {
        echo_probe: {
          command: process.execPath,
          args: [
            join(directory, 'mcp-echo.mjs'),
          ],
        },
      },
    })
  })

  it('maps each Kimi Code alias onto a model the catalog route already lists', async () => {
    // A new identifier would change the catalog every provider reads.
    for (const [name, alias] of Object.entries(KIMI_MOCK_MODELS)) {
      const [provider, model] = alias.split('/')
      expect(provider, name).toBe(name === 'account'
        ? 'kimi-code'
        : MOCK_PROVIDER_IDS.kimi)
      expect(MOCK_MODEL_IDS).toContain(model)
    }
  })

  it('signs Kimi Code in to the mocked account, whose model and service are the mock', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.KIMI_CODE_BASE_URL).toBe(`http://127.0.0.1:43210${KIMI_CODE_SERVICE_PATH}`)
    expect(env.KIMI_CODE_OAUTH_HOST).toBe('http://127.0.0.1:43210/kimi/oauth')
    const key = kimiAccountCredentialKey(env.KIMI_CODE_OAUTH_HOST!, env.KIMI_CODE_BASE_URL!)
    expect(JSON.parse(readFileSync(join(env.KIMI_CODE_HOME!, 'credentials', `${key}.json`), 'utf8'))).toMatchObject({ access_token: MOCK_IDENTITY_TOKEN, expires_at: 0 })
    const kimi = readFileSync(join(env.KIMI_CODE_HOME!, 'config.toml'), 'utf8')
    expect(kimi).toContain(`[providers."${KIMI_ACCOUNT_PROVIDER}"]\ntype = "openai"\nbase_url = "http://127.0.0.1:43210/v1"\napi_key_env = "LEAPMUX_E2E_MODEL_API_KEY"`)
    expect(kimi).toContain(`[models."${KIMI_MOCK_MODELS.account}"]\nprovider = "${KIMI_ACCOUNT_PROVIDER}"\nmodel = "${MOCK_MODELS.zai}"`)
    expect(kimi).toContain(`default_model = "${KIMI_MOCK_MODELS.thinking}"`)
  })

  it('isolates Oh My Pi in its own profile, which Pi\'s variables cannot reach', async () => {
    const { env, homeDir, ohMyPiAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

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

  it('stops every Oh My Pi request that no test scripts', async () => {
    const { ohMyPiAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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
      async: { enabled: false },
      compaction: { asyncEnabled: false, keepRecentTokens: 128 },
      edit: { mode: 'replace' },
    })
  })

  // The mock refuses the request anyway. The run must not depend on that.
  it('turns off Kilo telemetry', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.KILO_TELEMETRY_LEVEL).toBe('off')
  })

  it('supplies format-specific OpenCode and Kilo configurations', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const openCode = JSON.parse(env.OPENCODE_CONFIG_CONTENT!)
    const kilo = JSON.parse(env.KILO_CONFIG_CONTENT!)
    const nativeProvider = openCode.providers[MOCK_PROVIDER_IDS.openCode]
    const legacyProvider = kilo.provider[MOCK_PROVIDER_IDS.openCode]

    expect(nativeProvider.settings).toEqual({ apiKey: 'leapmux-e2e-model-key', baseURL: 'http://127.0.0.1:43210/v1' })
    expect(legacyProvider.options).toEqual(nativeProvider.settings)
    expect(Object.keys(nativeProvider.models)).toEqual(Object.keys(legacyProvider.models))
    expect(nativeProvider.models[MOCK_MODELS.zai].variants.find((variant: { id: string }) => variant.id === 'low')).toEqual({
      id: 'low',
      settings: { reasoningEffort: 'low' },
    })
    expect(nativeProvider.models[OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID].variants).toEqual([])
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
    expect(legacyProvider.models[MOCK_MODELS.zai]).toBeDefined()
    expect(legacyProvider.models[MOCK_MODELS.pi]).toBeDefined()
    expect(legacyProvider.models[MOCK_MODELS.zai].variants.low).toEqual({ reasoningEffort: 'low' })
    expect(kilo.model).toBe(`${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.zai}`)
    expect(kilo.enabled_providers).toEqual([MOCK_PROVIDER_IDS.openCode])
    expect(kilo.compaction).toEqual({ tail_turns: 2 })
    expect(kilo.mcp.echo_probe).toEqual(openCode.mcp.servers.echo_probe)
  })

  // MiMo takes the OpenCode family's provider block under its own variable names.
  // Each switch below stops a request that no test scripts.
  it('points MiMo Code at the same inline provider and closes its other requests', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const mimo = JSON.parse(env.MIMOCODE_CONFIG_CONTENT!)

    const legacyProvider = JSON.parse(env.KILO_CONFIG_CONTENT!).provider[MOCK_PROVIDER_IDS.openCode]
    const provider = mimo.provider[MOCK_PROVIDER_IDS.openCode]
    expect(provider.options).toEqual(legacyProvider.options)
    // Both configurations send the selected effort to the mock model. The third model does not reason, so it offers no
    // effort in either.
    expect(Object.keys(provider.models)).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID])
    expect(Object.keys(legacyProvider.models)).toEqual([MOCK_MODELS.zai, MOCK_MODELS.pi, OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID])
    expect(provider.models[MOCK_MODELS.pi].variants.low).toEqual({ reasoningEffort: 'low' })
    expect(legacyProvider.models[MOCK_MODELS.zai].variants.low).toEqual({ reasoningEffort: 'low' })
    expect(Object.keys(provider.models[MOCK_MODELS.zai].variants)).toEqual(Object.keys(legacyProvider.models[MOCK_MODELS.zai].variants))
    for (const plain of [provider.models[OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID], legacyProvider.models[OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID]])
      expect(plain).toMatchObject({ reasoning: false, variants: {} })
    expect(OPENCODE_FAMILY_PLAIN_MODEL_ID).toBe(`${MOCK_PROVIDER_IDS.openCode}/${OPENCODE_FAMILY_PLAIN_MODEL_WIRE_ID}`)
    expect(mimo.model).toBe(`${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.zai}`)
    expect(mimo.enabled_providers).toEqual([MOCK_PROVIDER_IDS.openCode])
    const confirmationServer = join(env.MIMOCODE_HOME!, 'mcp-confirmation.mjs')
    expect(mimo.mcp.form_probe).toEqual({
      type: 'local',
      command: [process.execPath, confirmationServer],
    })
    expect(mimo.mcp.echo_probe).toEqual({
      type: 'local',
      command: [
        process.execPath,
        join(directory, 'mcp-echo.mjs'),
      ],
    })
    expect(readFileSync(confirmationServer, 'utf8')).toContain('elicitation/create')
    expect(mimo.agent.title).toEqual({ disable: true })
    for (const retry of Object.values(mimo.retry))
      expect(retry).toEqual({ mode: 'bounded', maxRetries: 0 })
    expect(env.MIMOCODE_HOME).toBe(join(directory, 'mimocode-home'))
    expect(env).toMatchObject({
      MIMOCODE_DISABLE_PROJECT_CONFIG: 'true',
      MIMOCODE_ENABLE_QUESTION_TOOL: '1',
      MIMOCODE_ENABLE_ANALYSIS: 'false',
      MIMOCODE_DISABLE_MODELS_FETCH: 'true',
      MIMOCODE_EXPERIMENTAL_CRON: 'false',
      MIMOCODE_EXPERIMENTAL_WORKFLOW_TOOL: 'true',
      MIMOCODE_DISABLE_CHECKPOINT: 'true',
      MIMOCODE_DISABLE_CLAUDE_CODE: 'true',
      MIMOCODE_DISABLE_PROVIDER_ENV: 'true',
    })
  })

  /**
   * OpenCode and Kilo merge configured providers into built-in entries with the same ID.
   * Kilo then retains its real gateway URL.
   * A correct answer alone cannot prove that a model request reached the mock.
   */
  it('uses a provider id that no public catalog holds', async () => {
    expect(MOCK_PROVIDER_IDS.openCode).toBe('leapmux-e2e')
    for (const id of Object.values(MOCK_PROVIDER_IDS))
      expect(id).toContain('leapmux-e2e')
  })

  it('writes the Codex memory switches and enables update_plan', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const codex = readFileSync(join(env.CODEX_HOME!, 'config.toml'), 'utf8')
    expect(codex).toContain('[memories]')
    expect(codex).toContain('generate_memories = false')
    expect(codex).toContain('use_memories = false')
    expect(codex).toContain('[tools.update_plan]\nenabled = true')
  })

  // Grok answers from its own `config.toml`, and every model request it makes
  // outside a scripted turn -- a turn summary, a title refresh, a recap, a memory
  // pass, a prompt suggestion -- would reach the mock with no test to answer it.
  it('points Grok Build at the mock and turns off its own model calls', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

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
  it('lists the three Command Code models of the effort specs in its private catalog', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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

  // The mock's own origin is plain HTTP. Cursor's HTTP/2 pool reads HTTP_PROXY for an
  // `http:` URL and never reads NO_PROXY, so a plain-HTTP proxy would carry even
  // Cursor's calls to the mock into the refusing proxy, and every Cursor turn would
  // fail. Every real host is HTTPS, so the HTTPS proxy alone keeps each of them
  // closed.
  it('routes HTTPS alone through the refusing proxy, and keeps loopback direct', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env.HTTPS_PROXY).toBe('http://127.0.0.1:43210')
    expect(env.https_proxy).toBe('http://127.0.0.1:43210')
    for (const name of ['HTTP_PROXY', 'http_proxy'])
      expect(env[name], name).toBeUndefined()
    for (const name of ['NO_PROXY', 'no_proxy'])
      expect(env[name]!.split(','), name).toEqual(['127.0.0.1', 'localhost', '::1'])
  })

  // Kiro reads its model endpoints from cli.json and its remote endpoint from the environment.
  // The proxy refuses every real host if a native endpoint lacks an override.
  it('points Kiro at the mock, closes every other host, and turns off its own model calls', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env.KIRO_HOME).toBe(join(homeDir, '.kiro'))
    expect(env.KIRO_DATA_DIR!.startsWith(directory)).toBe(true)
    expect(env.KIRO_API_KEY).toMatch(/^ksk_/)
    // The mock refuses any other bearer, so the key that the agent sends is the one
    // key that the mock takes.
    expect(env.KIRO_API_KEY).toBe(KIRO_E2E_API_KEY)
    // No AWS profile or credential of the developer reaches the agent.
    expect(env).toMatchObject({
      AWS_PROFILE: 'default',
      AWS_CONFIG_FILE: join(homeDir, '.aws', 'config'),
      AWS_SHARED_CREDENTIALS_FILE: join(homeDir, '.aws', 'credentials'),
      AWS_ACCESS_KEY_ID: '',
      AWS_SECRET_ACCESS_KEY: '',
      AWS_SESSION_TOKEN: '',
    })
    const settings = JSON.parse(readFileSync(join(env.KIRO_HOME!, 'settings', 'cli.json'), 'utf8'))
    const service = { endpoint: 'http://127.0.0.1:43210', region: 'us-east-1' }
    expect(settings).toEqual({
      'api.krs.service': service,
      'api.cps.service': service,
      'api.codewhisperer.service': service,
      'api.q.service': 'http://127.0.0.1:43210',
      'api.kiroauth.service': 'http://127.0.0.1:43210',
      'telemetry.enabled': false,
      'app.disableAutoupdates': true,
    })
    expect(env).toMatchObject({
      HTTPS_PROXY: 'http://127.0.0.1:43210',
      https_proxy: 'http://127.0.0.1:43210',
      KIRO_DISABLE_SESSION_TITLE_LLM: 'true',
      KIRO_DISABLE_RECAP: 'true',
      KIRO_DISABLE_EXPERIMENT_CONFIG: 'true',
      KIRO_DISABLE_TELEMETRY: '1',
      KIRO_NO_AUTO_UPDATE: '1',
      KIRO_NO_REMOTE_CHANGELOG: '1',
    })
  })

  it('points the native KAS remote-session service at the isolated mock origin', async () => {
    const origin = 'http://127.0.0.1:43210'
    const { env } = await createMockAgentEnvironment(directory, origin)
    expect(env.KIRO_REMOTE_SESSIONS_ENDPOINT).toBe(origin)
  })

  it('points the native KAS cloud-configuration service at the isolated mock origin', async () => {
    const origin = 'http://127.0.0.1:43210'
    const { env } = await createMockAgentEnvironment(directory, origin)
    expect(env.CLOUD_CONFIG_ENDPOINT).toBe(origin)
  })

  it('points Amp at the mock\'s own service with a fake key, and keeps its data in the isolated home', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    expect(env).toMatchObject({
      AMP_URL: 'http://127.0.0.1:43210',
      AMP_API_KEY: 'leapmux-e2e-model-key',
      RIVET_PUBLIC_ENDPOINT: 'http://127.0.0.1:43210/actors',
      RIVET_POOL: '',
      AMP_SETTINGS_FILE: '',
      AMP_SKIP_UPDATE_CHECK: '1',
      XDG_CONFIG_HOME: join(homeDir, '.config'),
      XDG_DATA_HOME: join(homeDir, '.local', 'share'),
      XDG_CACHE_HOME: join(homeDir, '.cache'),
      XDG_STATE_HOME: join(homeDir, '.local', 'state'),
    })
    for (const key of [
      'XDG_CONFIG_HOME',
      'XDG_DATA_HOME',
      'XDG_CACHE_HOME',
      'XDG_STATE_HOME',
    ])
      expect(env[key]!.startsWith(realHomeDir), key).toBe(false)
  })

  it('points Cline at the mock through settings in the isolated home, with telemetry off', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    const clineDir = join(homeDir, '.cline')
    const dataDir = join(clineDir, 'data')
    expect(env).toMatchObject({
      CLINE_DIR: clineDir,
      CLINE_DATA_DIR: dataDir,
      CLINE_PROVIDER_SETTINGS_PATH: '',
      CLINE_GLOBAL_SETTINGS_PATH: '',
      CLINE_DB_DATA_DIR: '',
      CLINE_SESSION_DATA_DIR: '',
      CLINE_TEAM_DATA_DIR: '',
      CLINE_MCP_SETTINGS_PATH: '',
      CLINE_API_KEY: '',
      CLINE_NO_AUTO_UPDATE: '1',
    })
    expect(env.CLINE_DIR!.startsWith(realHomeDir)).toBe(false)
    // Cline reads these two with `??`, where an empty value is a value.
    expect(env).not.toHaveProperty('CLINE_PROVIDER')
    expect(env).not.toHaveProperty('CLINE_MODEL')

    const providers = JSON.parse(readFileSync(join(dataDir, 'settings', 'providers.json'), 'utf8'))
    expect(CLINE_PROVIDER_ID).toBe('deepseek')
    expect(providers).toEqual({
      version: 1,
      lastUsedProvider: CLINE_PROVIDER_ID,
      modes: {},
      providers: {
        [CLINE_PROVIDER_ID]: {
          settings: {
            provider: CLINE_PROVIDER_ID,
            apiKey: 'leapmux-e2e-model-key',
            model: MOCK_MODELS.cline,
            baseUrl: 'http://127.0.0.1:43210/v1',
          },
          // Cline ignores a file whose entry states no UTC update time.
          updatedAt: expect.stringMatching(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/),
          tokenSource: 'manual',
        },
      },
    })
    expect(MOCK_MODEL_IDS).toContain(MOCK_MODELS.cline)
    expect(JSON.parse(readFileSync(join(dataDir, 'settings', 'global-settings.json'), 'utf8'))).toEqual({ telemetryOptOut: true, autoUpdateEnabled: false })
    expect(JSON.parse(readFileSync(join(dataDir, 'settings', 'cline_mcp_settings.json'), 'utf8'))).toEqual({
      mcpServers: {
        echo_probe: {
          transport: {
            type: 'stdio',
            command: process.execPath,
            args: [
              join(directory, 'mcp-echo.mjs'),
            ],
          },
        },
      },
    })
    const flags = JSON.parse(readFileSync(join(dataDir, 'cache', 'feature-flags.json'), 'utf8'))
    expect(flags).toMatchObject({
      version: 2,
      userId: null,
      flagsPayload: { featureFlags: {}, featureFlagPayloads: {} },
    })
    expect(flags.updatedAt).toBeGreaterThan(0)
  })

  it('states every Cline variable that moves one part of the data, so no developer value reaches a daemon', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    // Every `CLINE_*_DIR` and `CLINE_*_PATH` that sdk/packages/shared/src/storage/paths.ts
    // of Cline 3.0.64 reads, the hook and log files, and the build environment,
    // which decides the owner of the shared stores.
    const moved = [
      'CLINE_DIR',
      'CLINE_DATA_DIR',
      'CLINE_SESSION_DATA_DIR',
      'CLINE_TEAM_DATA_DIR',
      'CLINE_CONNECTOR_DATA_DIR',
      'CLINE_CONNECTOR_SETTINGS_PATH',
      'CLINE_DB_DATA_DIR',
      'CLINE_CONNECTORS_DB_PATH',
      'CLINE_CRON_DB_PATH',
      'CLINE_TASKS_DB_PATH',
      'CLINE_PROVIDER_SETTINGS_PATH',
      'CLINE_GLOBAL_SETTINGS_PATH',
      'CLINE_MCP_SETTINGS_PATH',
      'CLINE_HOOKS_DIR',
      'CLINE_HOOKS_LOG_PATH',
      'CLINE_LOG_PATH',
      'CLINE_CAPTURE_DIR',
      'CLINE_TOOL_APPROVAL_DIR',
    ]
    for (const key of moved)
      expect(env, key).toHaveProperty(key)
    for (const key of moved.filter(key => key !== 'CLINE_DIR' && key !== 'CLINE_DATA_DIR'))
      expect(env[key], `${key} follows CLINE_DATA_DIR`).toBe('')
    // An explicit build environment wins over a developer's NODE_ENV, which would
    // otherwise move a daemon to Cline's development stores.
    expect(env.CLINE_BUILD_ENV).toBe('production')
  })

  it('points Junie at the mock profile, keeps its store isolated and its install root real', async () => {
    const realHomeDir = join(directory, 'real-home')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    const junieHome = join(homeDir, '.junie')
    expect(env).toMatchObject({
      JUNIE_HOME: junieHome,
      JUNIE_DATA: join(realHomeDir, '.local', 'share', 'junie'),
    })
    expect(env.JUNIE_HOME!.startsWith(realHomeDir)).toBe(false)
    const config = JSON.parse(readFileSync(env.JUNIE_CONFIG_LOCATION!, 'utf8'))
    const agentLocations = config['agent-locations']
    expect(agentLocations).toEqual([
      join(directory, 'junie-agents'),
    ])
    if (!Array.isArray(agentLocations) || typeof agentLocations[0] !== 'string')
      return
    const childProfile = readFileSync(join(agentLocations[0], 'leapmux-e2e-child.md'), 'utf8')
    expect(childProfile).toContain('name: leapmux-e2e-child')
    expect(childProfile).toContain('model: custom:mock-model')
    expect(childProfile).toContain('You are the LeapMux test subagent.')
    expect(agentLocations[0].startsWith(realHomeDir)).toBe(false)
    expect(config['model-locations']).toHaveLength(1)
    const profile = JSON.parse(readFileSync(join(config['model-locations'][0], 'mock-model.json'), 'utf8'))
    // The file name is the profile identifier (`custom:mock-model`); `id` is
    // the model name the endpoint receives.
    expect(profile).toMatchObject({
      id: MOCK_MODELS.junie,
      baseUrl: 'http://127.0.0.1:43210/v1/chat/completions',
      apiType: 'OpenAICompletion',
      apiKey: 'leapmux-e2e-model-key',
    })
    expect(JUNIE_MOCK_MODEL).toBe('custom:mock-model')
    const responses = JSON.parse(readFileSync(join(config['model-locations'][0], 'mock-responses.json'), 'utf8'))
    expect(responses).toMatchObject({
      id: MOCK_MODELS.junie,
      baseUrl: 'http://127.0.0.1:43210/v1/responses',
      apiType: 'OpenAIResponses',
      apiKey: 'leapmux-e2e-model-key',
    })
    expect(JUNIE_RESPONSES_MODEL).toBe('custom:mock-responses')
    expect(existsSync(join(config['model-locations'][0], 'mock-effort.json'))).toBe(false)
    expect(config.provider).toBe(JUNIE_PROXY_PROVIDER)
    expect(config.proxies).toEqual([
      {
        'name': JUNIE_PROXY_PROVIDER,
        'kind': 'OpenAI',
        'api-url': 'http://127.0.0.1:43210',
        'headers': ['Authorization: Bearer leapmux-e2e-model-key'],
      },
    ])
    expect(JUNIE_NATIVE_EFFORT_MODEL).toBe('gpt-5.3-codex')
  })

  it.runIf(process.platform === 'darwin' && existsSync('/bin/zsh'))('keeps the credential stub ahead of the keychain after shell startup', async () => {
    const hostileStartup = join(directory, 'hostile-zdotdir')
    mkdirSync(hostileStartup)
    writeFileSync(join(hostileStartup, '.zshenv'), 'export PATH=/usr/bin:/bin\n')
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const shimDir = env.PATH?.split(delimiter)[0]
    expect(shimDir).toBeTruthy()
    for (const flags of ['-lic', '-ic']) {
      const resolved = execFileSync('/bin/zsh', [flags, 'command -v security || true; command -v junie || true'], {
        cwd: directory,
        env: {
          ...process.env,
          ZDOTDIR: hostileStartup,
          ...env,
        },
        encoding: 'utf8',
      }).trim().split('\n')
      expect(resolved[0]).toBe(join(shimDir!, 'security'))
      if (findBinary('junie') !== null)
        expect(resolved[1]).toBe(join(shimDir!, 'junie'))
    }
    expect(env.ZDOTDIR).toBe(homeDir)
  })

  it('points CodeBuddy at the mock catalog under one config dir, with a qualified model', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    const configDir = join(homeDir, '.codebuddy')
    // The config dir holds models.json and settings.json. A nested
    // `.codebuddy/.codebuddy` leaves the agent with no catalog at all.
    expect(env.CODEBUDDY_CONFIG_DIR).toBe(configDir)
    const models = JSON.parse(readFileSync(join(configDir, 'models.json'), 'utf8'))
    expect(models.models[0]).toMatchObject({
      id: MOCK_MODELS.deepseek,
      url: 'http://127.0.0.1:43210/v1/chat/completions',
      supportsImages: true,
    })
    expect(models.models[1]).toMatchObject({ id: CODEBUDDY_ALT_MODEL_WIRE_ID, url: 'http://127.0.0.1:43210/v1/chat/completions' })
    expect(models.availableModels).toContain(CODEBUDDY_ALT_MODEL_WIRE_ID)
    const settings = JSON.parse(readFileSync(join(configDir, 'settings.json'), 'utf8'))
    expect(settings.model).toBe(CODEBUDDY_MODEL_ID)
    expect(CODEBUDDY_MODEL_ID).toBe(`custom-local:${MOCK_MODELS.deepseek}`)
    expect(CODEBUDDY_ALT_MODEL_ID).toBe(`custom-local:${CODEBUDDY_ALT_MODEL_WIRE_ID}`)
    expect(QODER_MODEL_ID).toBe(`mockprov/${MOCK_MODELS.deepseek}`)
    expect(QODER_ALTERNATE_MODEL_ID).toBe(`mockprov/${MOCK_MODELS.qoder}`)
    expect(QODER_REASONING_MODEL_ID).toBe(`mockprov/${MOCK_MODELS.qoderReasoning}`)
    expect(LETTA_MODEL_ID).toBe(`openai-compatible/${MOCK_MODELS.letta}`)
    expect(LETTA_VISION_MODEL_ID).toBe('openai/gpt-4o')
    expect(LETTA_REASONING_MODEL_ID).toBe('openai/gpt-5.4')
  })

  it('opens the Qoder headless gate with a mocked account and pre-seeded endpoints', async () => {
    // The job credential and native center endpoint keep authentication and
    // endpoint election inside the mock before the first model call.
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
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

  it('keeps Factory Droid under one override home and points its BYOK model at the mock', async () => {
    // FACTORY_HOME_OVERRIDE selects the directory that contains .factory, not
    // `.factory` itself. A value of `.factory` moves every session, log and
    // telemetry file one level too deep and the CLI finds no settings.
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const origin = 'http://127.0.0.1:43210'

    expect(env.FACTORY_HOME_OVERRIDE).toBe(homeDir)
    expect(env.FACTORY_HOME_OVERRIDE!.endsWith('.factory')).toBe(false)
    expect(env).toMatchObject({
      // Use the same OpenAI-compatible origin as the BYOK model. Factory's own
      // service calls to it are stopped by the airgap switches below, so only
      // the model path matters.
      FACTORY_API_BASE_URL: `${origin}/v1`,
      FACTORY_DROID_AUTO_UPDATE_ENABLED: '0',
      FACTORY_OTEL_ENABLED: '0',
      FACTORY_AIRGAP_ENABLED: '0',
      FACTORY_DISABLE_DYNAMIC_CONFIG: '1',
      FACTORY_DISABLE_KEYRING: '1',
    })
    // An unroutable sink: telemetry must not leave the machine.
    expect(env.FACTORY_TELEMETRY_INGEST_BASE_URL).toBe('http://127.0.0.1:9')

    const settings = JSON.parse(readFileSync(join(homeDir, '.factory', 'settings.json'), 'utf8'))
    expect(settings.customModels).toHaveLength(2)
    expect(settings.customModels[0]).toMatchObject({
      id: DROID_MOCK_MODEL_IDS.primary,
      model: MOCK_MODELS.droid,
      baseUrl: `${origin}/v1`,
      apiKey: 'leapmux-e2e-model-key',
      provider: 'generic-chat-completion-api',
      noImageSupport: false,
      reasoningEffort: 'high',
    })
    expect(settings.customModels[1]).toMatchObject({
      id: DROID_MOCK_MODEL_IDS.alternate,
      model: MOCK_MODELS.droidAlt,
      index: 1,
      baseUrl: `${origin}/v1`,
      apiKey: 'leapmux-e2e-model-key',
    })
    expect(settings.sessionDefaultSettings).toMatchObject({
      model: DROID_MOCK_MODEL_IDS.primary,
      autonomyMode: 'normal',
    })
  })

  it('routes Letta Code\'s built-in vision model to the isolated mock', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const auth = JSON.parse(readFileSync(join(env.LETTA_LOCAL_BACKEND_DIR!, 'providers', 'auth.json'), 'utf8'))
    expect(auth.providers.openai).toMatchObject({
      provider_type: 'openai',
      auth: { type: 'api', key: 'leapmux-e2e-model-key' },
      base_url: 'http://127.0.0.1:43210/v1',
    })
  })

  it('points Qwen Code at the mock with the safe approval mode and no background calls', async () => {
    const { env, homeDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')

    expect(env.QWEN_HOME).toBe(join(homeDir, '.qwen'))
    const qwen = JSON.parse(readFileSync(join(env.QWEN_HOME!, 'settings.json'), 'utf8'))
    expect(qwen.modelProviders.openai[0]).toMatchObject({
      id: MOCK_MODELS.qwen,
      baseUrl: 'http://127.0.0.1:43210/v1',
      envKey: 'LEAPMUX_E2E_MODEL_API_KEY',
      capabilities: { vision: true },
      generationConfig: {
        modalities: { image: true, pdf: true },
      },
    })
    expect(qwen.modelProviders.openai[1]).toMatchObject({
      id: QWEN_ALT_MODEL_WIRE_ID,
      generationConfig: {
        modalities: { image: true, pdf: true },
      },
    })
    expect(QWEN_ALT_MODEL_ID).toBe(`${QWEN_ALT_MODEL_WIRE_ID}(openai)`)
    expect(qwen.modelProviders.openai[2]).toMatchObject({
      id: QWEN_PLAIN_MODEL_WIRE_ID,
      capabilities: { vision: true },
    })
    expect(qwen.modelProviders.openai[2].capabilities.reasoning).toBeUndefined()
    expect(QWEN_PLAIN_MODEL_ID).toBe(`${QWEN_PLAIN_MODEL_WIRE_ID}(openai)`)
    expect(qwen.model.name).toBe(MOCK_MODELS.qwen)
    expect(qwen.mcpServers.echo_probe).toEqual({
      command: process.execPath,
      args: [
        join(directory, 'mcp-echo.mjs'),
      ],
    })
    expect(qwen.tools.approvalMode).toBe('default')
    expect(qwen.memory).toEqual({ enableManagedAutoMemory: false, enableManagedAutoDream: false })
    expect(qwen.ui.enableFollowupSuggestions).toBe(false)
    expect(qwen.privacy.usageStatisticsEnabled).toBe(false)
    expect(env).toMatchObject({ QWEN_DISABLE_AUTO_TITLE: '1', QWEN_USAGE_STATISTICS_ENABLED: 'false', LEAPMUX_E2E_MODEL_API_KEY: 'leapmux-e2e-model-key' })
    expect(QWEN_MODEL_ID).toBe(`${MOCK_MODELS.qwen}(openai)`)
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
    // Claude Code reads any of the two, and CodeBuddy Code and Letta Code read the
    // second. Letta Code accepts only the exact value 1.
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
    DISABLE_AUTOUPDATER: '1',
    // Copilot CLI accepts only `false`, in any case. It replaces its own executable.
    COPILOT_AUTO_UPDATE: 'false',
    OPENCODE_DISABLE_AUTOUPDATE: 'true',
    KILO_DISABLE_AUTOUPDATE: 'true',
    MIMOCODE_DISABLE_AUTOUPDATE: 'true',
    KIMI_CODE_NO_AUTO_UPDATE: '1',
    // Qwen Code accepts only the exact value `true`.
    QWEN_CODE_SKIP_UPDATE_CHECK_ONCE: 'true',
    GROK_DISABLE_AUTOUPDATER: '1',
    FACTORY_DROID_AUTO_UPDATE_ENABLED: '0',
    CLINE_NO_AUTO_UPDATE: '1',
    AMP_SKIP_UPDATE_CHECK: '1',
    DIRAC_NO_AUTO_UPDATE: '1',
    JUNIE_SKIP_UPDATE_CHECK: '1',
    KIRO_NO_AUTO_UPDATE: '1',
    CODEWHALE_NO_UPDATE_CHECK: '1',
    PI_OFFLINE: '1',
  }

  it('states the updater switch of every CLI that reads an environment variable', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(Object.fromEntries(Object.keys(UPDATER_SWITCHES).map(name => [name, env[name]]))).toEqual(UPDATER_SWITCHES)
  })

  it('turns the updater off in the configuration file of each CLI that reads no variable for it', async () => {
    const { env, homeDir, ohMyPiAgentDir } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    const json = (...path: string[]) => JSON.parse(readFileSync(join(...path), 'utf8')) as Record<string, Record<string, unknown>>
    const text = (...path: string[]) => readFileSync(join(...path), 'utf8')

    // omp's update notice and its plugin auto-update: no variable or flag names either key.
    expect(json(ohMyPiAgentDir, 'config.yml')).toMatchObject({
      startup: { checkUpdate: false },
      marketplace: { autoUpdate: 'off' },
    })
    // Qwen Code reads the key from the file that QWEN_HOME selects.
    expect(env.QWEN_HOME).toBe(join(homeDir, '.qwen'))
    expect(json(homeDir, '.qwen', 'settings.json').general).toMatchObject({ enableAutoUpdate: false })
    // Cline's key and Kiro's key. Kiro's desktop app and its terminal read the key, and
    // `acp` starts neither.
    expect(json(homeDir, '.cline', 'data', 'settings', 'global-settings.json')).toMatchObject({ autoUpdateEnabled: false })
    expect(json(homeDir, '.kiro', 'settings', 'cli.json')).toMatchObject({ 'app.disableAutoupdates': true })
    // Grok, Codewhale and Codex keep the key in TOML.
    expect(text(homeDir, '.grok', 'config.toml')).toMatch(/^\[cli\]\nauto_update = false$/m)
    expect(text(env.CODEWHALE_HOME!, 'config.toml')).toMatch(/^\[update\]\ncheck_for_updates = false$/m)
    expect(text(homeDir, '.codex', 'config.toml')).toMatch(/^check_for_update_on_startup = false$/m)
  })

  it.runIf(process.platform !== 'win32')('runs a private copy of the Junie launcher script, so the CLI cannot refresh the developer\'s own', async () => {
    // The CLI rewrites the launcher that JUNIE_SHIM_PATH names when the installed
    // version holds a newer one, and the launcher sets that variable to its own path.
    const installedDir = join(directory, 'junie-installed')
    mkdirSync(installedDir)
    const installed = join(installedDir, 'junie')
    const script = '#!/bin/bash\n# JUNIE_MANAGED_SHIM\nexit 0\n'
    writeFileSync(installed, script, { mode: 0o755 })
    const before = process.env.PATH
    process.env.PATH = installedDir
    try {
      await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    }
    finally {
      if (before === undefined)
        delete process.env.PATH
      else
        process.env.PATH = before
    }
    const shims = join(directory, 'cli-shims')
    const launcher = readFileSync(join(shims, 'junie'), 'utf8')
    expect(launcher).toContain(`exec '${join(shims, 'junie-launcher')}' "$@"`)
    expect(launcher).not.toContain(installed)
    expect(readFileSync(join(shims, 'junie-launcher'), 'utf8')).toBe(script)
    expect(statSync(join(shims, 'junie-launcher')).mode & 0o777).toBe(0o755)
  })

  it.runIf(process.platform !== 'win32')('runs an installed Junie that is not the launcher script in place', async () => {
    const installedDir = join(directory, 'junie-program')
    mkdirSync(installedDir)
    const installed = join(installedDir, 'junie')
    writeFileSync(installed, '#!/bin/sh\nexit 0\n', { mode: 0o755 })
    const before = process.env.PATH
    process.env.PATH = installedDir
    try {
      await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    }
    finally {
      if (before === undefined)
        delete process.env.PATH
      else
        process.env.PATH = before
    }
    const shims = join(directory, 'cli-shims')
    expect(readFileSync(join(shims, 'junie'), 'utf8')).toContain(`exec '${installed}' "$@"`)
    expect(existsSync(join(shims, 'junie-launcher'))).toBe(false)
  })

  it('stops the Qoder security plugin from downloading and running its own binaries', async () => {
    // The plugin loads in `-p` mode unless each of its four checks is explicitly
    // false, and then downloads `qodersec` and a pinned `qodercli` under $HOME. SDK
    // mode, which the fixture selects, defaults them off; the explicit value does
    // not depend on that default.
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(JSON.parse(env.QODER_SECURITY_SCAN_SETTINGS_JSON!)).toEqual({
      l1StaticCheck: false,
      l2LightweightScan: false,
      l3DeepScan: false,
      gitPushScanHook: false,
    })
    expect(env.QODERSEC_SKIP_ASYNC_UPDATE).toBe('1')
  })

  it.runIf(process.platform !== 'win32')('gives Junie a private data directory that holds the installed version and no staged update', async () => {
    // The Junie launcher applies `updates/pending-update.json` before it starts the
    // CLI, swaps `versions/<v>` and flips `current`. An interactive Junie stages that
    // file on its own, so a shared data directory lets the next test run replace the
    // operator's install.
    const realHomeDir = join(directory, 'real-home')
    const installRoot = join(realHomeDir, '.local', 'share', 'junie')
    const installed = join(installRoot, 'versions', '3419.7')
    mkdirSync(join(installed, 'shim'), { recursive: true })
    writeFileSync(join(installed, 'shim', 'junie.sh'), '#!/bin/bash\n# JUNIE_MANAGED_SHIM\n')
    symlinkSync(installed, join(installRoot, 'current'))
    mkdirSync(join(installRoot, 'updates'))
    writeFileSync(join(installRoot, 'updates', 'pending-update.json'), '{"version":"9999.1"}\n')

    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })

    const data = env.JUNIE_DATA!
    expect(data.startsWith(realHomeDir)).toBe(false)
    expect(readdirSync(join(data, 'updates'))).toEqual([])
    expect(realpathSync(join(data, 'versions', '3419.7'))).toBe(realpathSync(installed))
    // The link that the launcher flips lies inside the private directory.
    expect(dirname(readlinkSync(join(data, 'current')))).toBe(join(data, 'versions'))
    expect(realpathSync(join(data, 'current'))).toBe(realpathSync(installed))
    expect(readFileSync(join(installRoot, 'updates', 'pending-update.json'), 'utf8')).toBe('{"version":"9999.1"}\n')

    // A second environment for the same run directory builds the directory again,
    // and leaves the installed versions as they were.
    const again = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210', { realHomeDir })
    expect(again.env.JUNIE_DATA).toBe(data)
    expect(readdirSync(join(installed, 'shim'))).toEqual(['junie.sh'])
  })
})

describe('the Antigravity CLI mock environment', () => {
  it('supplies API-key auth and the pinned catalog model', async () => {
    const { env } = await createMockAgentEnvironment(directory, 'http://127.0.0.1:43210')
    expect(env.GEMINI_API_KEY).toBe('leapmux-e2e-model-key')
    expect(env.GOOGLE_GEMINI_BASE_URL).toBe('http://127.0.0.1:43210')
    expect(env.GOOGLE_API_KEY).toBe('')
    expect(env.GOOGLE_GENAI_USE_VERTEXAI).toBe('false')
    expect(env.LEAPMUX_ANTIGRAVITY_DEFAULT_MODEL).toBe(MOCK_MODELS.antigravity)
  })
})
