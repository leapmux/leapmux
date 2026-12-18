import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createMuseEnvironment, MUSE_CONFIGURED_EFFORT, MUSE_MODEL_EFFORTS } from './museEnvironment'
import { writeNodeLauncher } from './nodeLauncher'
import { privateFileMode } from './privateConfigFile'

let directory: string
let home: string
beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'muse-environment-test-'))
  home = join(directory, 'home')
  mkdirSync(home)
})
afterEach(() => rmSync(directory, { recursive: true, force: true }))

function options() {
  return {
    runDirectory: directory,
    homeDir: home,
    shimsDirectory: join(directory, 'shims'),
    baseURL: 'http://127.0.0.1:4567/v1',
    modelKey: 'mock-key',
    modelID: 'muse-spark-1.2',
    searchPath: '',
  }
}

describe('createMuseEnvironment', () => {
  it('writes current native compaction settings and keeps ordinary turns below the thresholds', () => {
    createMuseEnvironment({
      ...options(),
      alternateModelID: 'muse-spark-fixture-alt',
    })
    const settings = JSON.parse(readFileSync(join(home, '.config/muse/settings.json'), 'utf8'))
    expect(settings.model_catalog.map((model: { context_limit: number }) => model.context_limit)).toEqual([128000, 128000])
    expect(settings.context_compaction).toEqual({ strategy: 'summary-preserved-suffix/v1', soft_threshold: 0.5, hard_threshold: 0.8 })
    expect(settings).not.toHaveProperty('compaction_strategy')
    expect(settings).not.toHaveProperty('context_compaction_soft_threshold')
    expect(settings).not.toHaveProperty('context_compaction_hard_threshold')
  })

  it('selects no permission profile, so the specs see the profile that LeapMux selects', () => {
    createMuseEnvironment(options())
    const settings = JSON.parse(readFileSync(join(home, '.config/muse/settings.json'), 'utf8'))
    expect(settings).not.toHaveProperty('permissions')
  })

  it('writes the effort tiers under the key that Muse reads, and a configured effort outside each default', () => {
    createMuseEnvironment({
      ...options(),
      alternateModelID: 'muse-spark-fixture-alt',
    })
    const settings = JSON.parse(readFileSync(join(home, '.config/muse/settings.json'), 'utf8'))
    const tiers = (model: { reasoning_effort_variants: { tier: string }[] }) => model.reasoning_effort_variants.map(variant => variant.tier)
    expect(settings.model_catalog.map(tiers)).toEqual([
      [...MUSE_MODEL_EFFORTS.primary.tiers],
      [...MUSE_MODEL_EFFORTS.alternate.tiers],
    ])
    for (const model of settings.model_catalog) {
      expect(model).not.toHaveProperty('variants')
      expect(model).not.toHaveProperty('default_reasoning_effort')
    }
    expect(settings.reasoning_effort).toBe(MUSE_CONFIGURED_EFFORT)
    expect([MUSE_MODEL_EFFORTS.primary.catalogDefault, MUSE_MODEL_EFFORTS.alternate.catalogDefault]).not.toContain(MUSE_CONFIGURED_EFFORT)
    expect(MUSE_MODEL_EFFORTS.alternate.tiers).not.toContain(MUSE_MODEL_EFFORTS.primary.catalogDefault)
  })

  it.each([
    {
      sandbox: '1',
      input: ['serve', '--trust-workspace'],
      expected: ['serve', '--trust-workspace'],
    },
    {
      sandbox: '1',
      input: ['--version'],
      expected: ['--version'],
    },
    {
      sandbox: undefined,
      input: ['serve', '--trust-workspace'],
      expected: ['serve', '--trust-workspace', '--disable-sandbox'],
    },
    {
      sandbox: undefined,
      input: ['--version'],
      expected: ['--version'],
    },
  ])('preserves native arguments and adds only a supported test sandbox option: $input with sandbox $sandbox', ({ input, expected, sandbox }) => {
    const nativeDirectory = join(directory, 'native')
    mkdirSync(nativeDirectory)
    const script = join(nativeDirectory, 'arguments.mjs')
    writeFileSync(script, 'process.stdout.write(JSON.stringify({ args: process.argv.slice(2), flag: process.env.LEAPMUX_E2E_MUSE_SANDBOX }))\n')
    const nativeBinary = writeNodeLauncher(nativeDirectory, 'native-muse', { node: process.execPath, script })
    createMuseEnvironment({
      ...options(),
      nativeBinary,
    })
    const result = spawnSync(join(directory, 'shims', process.platform === 'win32'
      ? 'muse.cmd'
      : 'muse'), input, {
      encoding: 'utf8',
      timeout: 30000,
      env: { ...process.env, LEAPMUX_E2E_MUSE_SANDBOX: sandbox },
      shell: process.platform === 'win32',
    })
    expect(result.error).toBeUndefined()
    expect(result.status, result.stderr).toBe(0)
    expect(JSON.parse(result.stdout)).toEqual({ args: expected })
  })

  it.each([true, false])('imports the private writer and mock server in a fresh Bun process with writer first: %s', (writerFirst) => {
    const writer = pathToFileURL(join(import.meta.dirname, 'museEnvironment.ts')).href
    const server = pathToFileURL(join(import.meta.dirname, 'mockModelServer.ts')).href
    const imports = writerFirst
      ? [writer, server]
      : [server, writer]
    const script = imports.map(path => `await import(${JSON.stringify(path)})`).join('\n')
    const result = spawnSync('bun', ['--eval', script], {
      cwd: resolve(import.meta.dirname, '../../..'),
      encoding: 'utf8',
      timeout: 30000,
    })
    expect(result.error).toBeUndefined()
    expect(result.stderr).not.toContain('ENOENT reading')
    expect(result.status, result.stderr).toBe(0)
  })
  it('pins the exact private endpoint and keeps the mock key outside the settings file', () => {
    expect(createMuseEnvironment(options())).toEqual({ META_API_KEY: 'mock-key', MUSE_NO_AUTO_UPDATE: '1' })
    const path = join(home, '.config/muse/settings.json')
    const settings = JSON.parse(readFileSync(path, 'utf8'))
    expect(settings.endpoint_transport).toEqual({ base_url: 'http://127.0.0.1:4567/v1', auth: 'bearer' })
    expect(settings.context).toEqual({ foreign_personal_rules: false, foreign_personal_skills: false })
    expect(settings.run.reminder_roster.agents).toEqual([])
    expect(settings.telemetry.enabled).toBe(false)
    expect(readFileSync(path, 'utf8')).not.toContain('mock-key')
    expect(statSync(path).mode & 0o777).toBe(privateFileMode)
  })

  it.each([
    'https://example.com/v1',
    'http://user:pass@127.0.0.1/v1',
    'http://127.0.0.1/v1?key=x',
    'http://127.0.0.1/not-v1',
  ])('refuses an invalid endpoint before any write %s', (baseURL) => {
    expect(() => createMuseEnvironment({
      ...options(),
      baseURL,
    })).toThrow(/must be a loopback HTTP URL\.|must end with \/v1\./)
    expect(existsSync(join(home, '.config'))).toBe(false)
  })

  it('writes the actual standard MCP settings shape', () => {
    createMuseEnvironment({
      ...options(),
      mcpServers: [
        {
          name: 'echo_probe',
          command: '/private/node',
          args: ['/private/server.mjs'],
        },
      ],
    })
    const settings = JSON.parse(readFileSync(join(home, '.config/muse/settings.json'), 'utf8'))
    expect(settings.mcpServers).toEqual({
      echo_probe: {
        command: '/private/node',
        args: ['/private/server.mjs'],
      },
    })
  })

  it('refuses a configuration link outside the private run', () => {
    const foreign = mkdtempSync(join(resolve(import.meta.dirname, '../../../../.tmp'), 'muse-foreign-home-'))
    try {
      symlinkSync(foreign, join(home, '.config'), 'dir')
      expect(() => createMuseEnvironment(options())).toThrow('The private native path resolves outside the E2E run.')
      expect(existsSync(join(foreign, 'muse'))).toBe(false)
    }
    finally {
      rmSync(foreign, { recursive: true, force: true })
    }
  })
})
