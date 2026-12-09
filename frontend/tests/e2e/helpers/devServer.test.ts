import type { ChildProcess } from 'node:child_process'
import type { DevServerHandle } from './devServer'
import { Buffer } from 'node:buffer'
import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mintCLITokenForAdmin } from './cli'
import { startSoloServer, startUnseededDevServer, withAdminConfiguredDevServer } from './devServer'
import { stopProcess } from './process'

const state = vi.hoisted(() => ({
  tmpDir: '',
  args: [] as string[],
  waitedURL: '',
  missingStreams: false,
  streams: undefined as Pick<ChildProcess, 'stdout' | 'stderr'> | undefined,
  onReadiness: undefined as ((proc: ChildProcess) => void) | undefined,
}))

vi.mock('./server', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./server')>()
  return {
    ...actual,
    getGlobalState: () => ({ binaryPath: 'mock-leapmux', tmpDir: state.tmpDir }),
    hubSpawnEnv: (extra: Record<string, string | undefined> = {}) => ({
      LEAPMUX_RUNTIME_DIR: join(state.tmpDir, 'r'),
      ...extra,
    }),
    findFreePort: () => { throw new Error('the hub must assign its own port') },
    // The state file is real. No server answers the readiness request, so the mock records its URL instead.
    waitForHubStart: async (statePath: string, proc: ChildProcess, browserHost?: string) => {
      state.onReadiness?.(proc)
      const raw = await actual.waitForHubStateFile(statePath, proc)
      const started = actual.startedHubFromStateJson(raw, browserHost)
      const { hubUrl } = started
      state.waitedURL = hubUrl
      return started
    },
  }
})

vi.mock('./api', async importOriginal => ({
  ...await importOriginal<typeof import('./api')>(),
  closeTestChannels: vi.fn(async () => {}),
  getUserId: vi.fn(async () => 'admin-user'),
  getWorkerId: vi.fn(async () => 'worker-1'),
  signUpViaAPI: vi.fn(async () => 'leapmux-session=admin'),
}))

vi.mock('./cli', () => ({
  mintCLITokenForAdmin: vi.fn(),
}))

vi.mock('./process', () => ({
  stopProcess: vi.fn(async () => {}),
}))

vi.mock('./processRegistry', async (importOriginal) => {
  const { EventEmitter } = await import('node:events')
  const { PassThrough } = await import('node:stream')
  const { mkdirSync, writeFileSync } = await import('node:fs')
  const { dirname, join } = await import('node:path')
  const { hubEndpointsFilePath } = await import('./server')
  return {
    ...await importOriginal<typeof import('./processRegistry')>(),
    spawnTestProcess: (_binary: string, args: string[], options?: { env?: NodeJS.ProcessEnv }) => {
      state.args = args
      const dataDir = args[args.indexOf('--data-dir') + 1]
      if (!dataDir)
        throw new Error('the hub needs its data directory')
      const hubDir = join(dataDir, 'hub')
      mkdirSync(hubDir, { recursive: true })
      const endpointsPath = hubEndpointsFilePath(hubDir, options?.env)
      mkdirSync(dirname(endpointsPath), { recursive: true })
      const requested = args[args.indexOf('--listen') + 1] ?? ''
      const host = requested.slice(0, requested.lastIndexOf(':'))
      writeFileSync(endpointsPath, JSON.stringify({
        listen: [`${host}:49123`],
      }))
      const proc = Object.assign(new EventEmitter(), {
        stdout: state.missingStreams
          ? null
          : new PassThrough(),
        stderr: state.missingStreams
          ? null
          : new PassThrough(),
        exitCode: null,
        signalCode: null,
      })
      state.streams = proc
      return proc
    },
  }
})

const roots: string[] = []

function createScratchRoot(): void {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  state.tmpDir = mkdtempSync(join(scratch, 'dev-server-test-'))
  roots.push(state.tmpDir)
}

afterEach(() => {
  for (const root of roots.splice(0))
    rmSync(root, { recursive: true, force: true })
  state.tmpDir = ''
  state.args = []
  state.waitedURL = ''
  state.streams?.stdout?.destroy()
  state.streams?.stderr?.destroy()
  state.streams = undefined
  state.missingStreams = false
  state.onReadiness = undefined
})

describe('startUnseededDevServer', () => {
  it('uses a kernel-assigned port and the resolved address from the hub state file', async () => {
    createScratchRoot()

    const server = await startUnseededDevServer()

    expect(state.args.slice(0, 5)).toEqual([
      'daemon',
      'dev',
      'run',
      '--listen',
      '127.0.0.1:0',
    ])
    expect(server.hubUrl).toBe('http://localhost:49123')
    expect(state.waitedURL).toBe(server.hubUrl)
  })

  it('uses the resolved Solo bind address while the browser stays on loopback', async () => {
    createScratchRoot()

    const server = await startSoloServer({ listenHost: '0.0.0.0' })

    expect(state.args.slice(0, 5)).toEqual([
      'daemon',
      'solo',
      'run',
      '--listen',
      '0.0.0.0:0',
    ])
    expect(server.listen).toBe('0.0.0.0:49123')
    expect(server.hubUrl).toBe('http://127.0.0.1:49123')
    expect(state.waitedURL).toBe(server.hubUrl)
  })
})

describe('withAdminConfiguredDevServer', () => {
  /** Mint a CLI credential directory that exists on disk, as the real mint writes one. */
  function mintCredentialDirectory(): string {
    const path = join(state.tmpDir, 'cli-credentials')
    mkdirSync(path, { recursive: true })
    vi.mocked(mintCLITokenForAdmin).mockResolvedValue({ path, hubURL: 'http://localhost:49123' } as Awaited<ReturnType<typeof mintCLITokenForAdmin>>)
    return path
  }

  it('configures the seeded server through the CLI, runs the test, then stops the server and removes the credentials', async () => {
    createScratchRoot()
    vi.mocked(stopProcess).mockClear()
    const credentials = mintCredentialDirectory()
    const steps: string[] = []
    let served: DevServerHandle | undefined
    await withAdminConfiguredDevServer('captcha-test', async (cli, server) => {
      steps.push(`configure ${cli.path === credentials} ${server.adminToken}`)
    }, async (server) => {
      served = server
      steps.push(`use ${server.hubUrl}`)
      expect(stopProcess).not.toHaveBeenCalled()
    })
    expect(steps).toEqual(['configure true leapmux-session=admin', 'use http://localhost:49123'])
    expect(stopProcess).toHaveBeenCalledTimes(1)
    expect(existsSync(credentials)).toBe(false)
    expect(existsSync(served!.dataDir)).toBe(false)
  })

  it('stops the server and removes the credentials when the configuration fails, and never runs the test', async () => {
    createScratchRoot()
    vi.mocked(stopProcess).mockClear()
    const credentials = mintCredentialDirectory()
    const failure = new Error('The captcha setting was refused.')
    const use = vi.fn(async () => {})
    await expect(withAdminConfiguredDevServer('captcha-test', async () => {
      throw failure
    }, use)).rejects.toBe(failure)
    expect(use).not.toHaveBeenCalled()
    expect(stopProcess).toHaveBeenCalledTimes(1)
    expect(existsSync(credentials)).toBe(false)
  })

  it('stops the server when the CLI credential cannot be minted', async () => {
    createScratchRoot()
    vi.mocked(stopProcess).mockClear()
    vi.mocked(mintCLITokenForAdmin).mockRejectedValue(new Error('The mint was refused.'))
    await expect(withAdminConfiguredDevServer('captcha-test', async () => {}, async () => {})).rejects.toThrow('The mint was refused.')
    expect(stopProcess).toHaveBeenCalledTimes(1)
  })
})

describe('consumes server output', () => {
  for (const [mode, start] of [
    ['dev', startUnseededDevServer],
    ['solo', startSoloServer],
  ] as const) {
    it(`forwards both ${mode} streams before readiness`, async () => {
      createScratchRoot()
      const output: [Buffer, string][] = []
      const stdout = Buffer.from('startup stdout')
      const stderr = Buffer.from('startup stderr')
      state.onReadiness = (proc) => {
        proc.stdout?.emit('data', stdout)
        proc.stderr?.emit('data', stderr)
      }
      await start({
        onStdio: (chunk, stream) => output.push([chunk, stream]),
      })
      expect(output).toEqual([
        [stdout, 'stdout'],
        [stderr, 'stderr'],
      ])
      expect(output[0]?.[0]).toBe(stdout)
      expect(output[1]?.[0]).toBe(stderr)
    })

    it(`drains both ${mode} streams without a receiver`, async () => {
      createScratchRoot()
      state.onReadiness = (proc) => {
        expect(proc.stdout?.readableFlowing).toBe(true)
        expect(proc.stderr?.readableFlowing).toBe(true)
      }
      await start()
    })

    it(`accepts absent ${mode} streams with and without a receiver`, async () => {
      createScratchRoot()
      state.missingStreams = true
      await start({
        onStdio: () => { throw new Error('absent streams cannot emit data') },
      })
      await start()
    })
  }
})
