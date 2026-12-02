import { EventEmitter } from 'node:events'
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { PassThrough } from 'node:stream'
import { afterEach, describe, expect, it, vi } from 'vitest'

const events: string[] = []
let currentWorkDir = ''
let stopDevServerError: Error | undefined

const execFileSyncMock = vi.fn((file: string, args: readonly string[] = []) => {
  if (args[0] === 'daemon' && args[1] === 'worker' && args[2] === 'stop') {
    events.push(`stop-remote-worker:${args[4]}`)
    return ''
  }
  return ''
})

const stopDevServerMock = vi.fn(async () => {
  events.push('stop-dev-server')
  if (stopDevServerError)
    throw stopDevServerError
})

const stopProcessMock = vi.fn(async () => {
  events.push('stop-sshtestd')
})

vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>()
  return {
    ...actual,
    execFileSync: (file: string, args?: readonly string[]) =>
      execFileSyncMock(file, args),
  }
})

vi.mock('./api', () => ({
  API_POLL_INTERVAL_MS: 1,
  getTestChannel: async () => ({
    callWorker: async () => ({ sshHostsEnabled: true }),
  }),
}))

vi.mock('./devServer', () => ({
  startDevServer: async () => ({
    hubUrl: 'http://127.0.0.1:18080',
    adminToken: 'tok',
    workerId: 'wrk-gateway',
    dataDir: join(currentWorkDir, 'dev-data'),
    process: new EventEmitter(),
  }),
  stopDevServer: () => stopDevServerMock(),
}))

vi.mock('./process', () => ({
  stopProcess: () => stopProcessMock(),
}))

vi.mock('./processRegistry', () => ({
  spawnTestProcess: () => {
    const proc = new EventEmitter() as EventEmitter & {
      stdout: PassThrough
      stderr: PassThrough
    }
    proc.stdout = new PassThrough()
    proc.stderr = new PassThrough()
    queueMicrotask(() => {
      proc.stdout.write(`${JSON.stringify({
        addr: '127.0.0.1:2222',
        control_url: 'http://127.0.0.1:2223',
        host_key_fingerprint: 'SHA256:testfp',
        key_path: join(currentWorkDir, 'id_ed25519'),
        remote_home: join(currentWorkDir, 'remote-home'),
        user: 'testuser',
      })}\n`)
    })
    return proc
  },
}))

vi.mock('./runDirectory', () => ({
  createTestDirectory: () => currentWorkDir,
}))

vi.mock('./server', () => ({
  getGlobalState: () => ({
    binaryPath: '/fake/leapmux',
    agentEnv: {},
  }),
}))

vi.mock('./worktree', () => ({
  initGitRepo: () => {},
}))

const { startSshFixture, startSshTestDaemon } = await import('./sshFixture')

const roots: string[] = []

afterEach(() => {
  events.length = 0
  stopDevServerError = undefined
  execFileSyncMock.mockClear()
  stopDevServerMock.mockClear()
  stopProcessMock.mockClear()
  vi.unstubAllGlobals()
  for (const root of roots.splice(0))
    rmSync(root, { recursive: true, force: true })
})

function prepareScratchDir(): string {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  const dir = mkdtempSync(join(scratch, 'ssh-fixture-test-'))
  roots.push(dir)
  currentWorkDir = dir
  return dir
}

describe('startSshFixture', () => {
  it('stops the dev server and sshtestd before stopping detached remote workers and removing workDir', async () => {
    const workDir = prepareScratchDir()
    const fixture = await startSshFixture()

    const remoteWorkerDir = join(fixture.remoteHome, '.local', 'share', 'leapmux', 'worker-a')
    mkdirSync(remoteWorkerDir, { recursive: true })
    writeFileSync(join(remoteWorkerDir, 'runtime.lock'), '12345')

    await fixture.stop()

    const stopRemoteIdx = events.indexOf(`stop-remote-worker:${remoteWorkerDir}`)
    const stopDevIdx = events.indexOf('stop-dev-server')
    const stopDaemonIdx = events.indexOf('stop-sshtestd')
    expect(stopDevIdx).toBeGreaterThanOrEqual(0)
    expect(stopDaemonIdx).toBeGreaterThanOrEqual(0)
    expect(stopRemoteIdx).toBeGreaterThan(stopDevIdx)
    expect(stopRemoteIdx).toBeGreaterThan(stopDaemonIdx)
    expect(existsSync(workDir)).toBe(false)
  })

  it('still stops detached remote workers and removes workDir when stopping the dev server fails', async () => {
    const workDir = prepareScratchDir()
    const fixture = await startSshFixture()

    const remoteWorkerDir = join(fixture.remoteHome, '.local', 'share', 'leapmux', 'worker-b')
    mkdirSync(remoteWorkerDir, { recursive: true })
    writeFileSync(join(remoteWorkerDir, 'runtime.lock'), '67890')
    stopDevServerError = new Error('dev server failed to exit')

    await expect(fixture.stop()).rejects.toThrow('Test cleanup failed')
    expect(events).toContain(`stop-remote-worker:${remoteWorkerDir}`)
    expect(existsSync(workDir)).toBe(false)
  })
})

describe('startSshTestDaemon', () => {
  it('posts pacing and disconnect-all control requests and clears cached remote binaries', async () => {
    const workDir = prepareScratchDir()
    const fetchMock = vi.fn(async () => new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)

    const daemon = await startSshTestDaemon({
      workDir,
      binaryPath: '/fake/leapmux',
    })

    await daemon.setPacing({ handshakeDelayMs: -10, execDelayMs: 425.6 })
    expect(fetchMock).toHaveBeenNthCalledWith(1, 'http://127.0.0.1:2223/pacing', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ handshake_delay_ms: 0, exec_delay_ms: 426 }),
    })

    await daemon.disconnectAll()
    expect(fetchMock).toHaveBeenNthCalledWith(2, 'http://127.0.0.1:2223/disconnect-all', {
      method: 'POST',
    })

    const cachedBinDir = join(daemon.remoteHome, '.local', 'share', 'leapmux', 'ssh-worker', 'bin')
    mkdirSync(cachedBinDir, { recursive: true })
    writeFileSync(join(cachedBinDir, 'leapmux'), 'stub')
    expect(existsSync(cachedBinDir)).toBe(true)

    daemon.clearRemoteBinaryCache()
    expect(existsSync(cachedBinDir)).toBe(false)

    await daemon.stop()
  })

  it('throws when pacing or disconnect-all control requests fail', async () => {
    const workDir = prepareScratchDir()
    const fetchMock = vi.fn(async () => new Response('bad request', { status: 400 }))
    vi.stubGlobal('fetch', fetchMock)

    const daemon = await startSshTestDaemon({
      workDir,
      binaryPath: '/fake/leapmux',
    })

    await expect(daemon.setPacing({ handshakeDelayMs: 100 })).rejects.toThrow('POST /pacing failed with HTTP 400: bad request')
    await expect(daemon.disconnectAll()).rejects.toThrow('POST /disconnect-all failed with HTTP 400: bad request')

    await daemon.stop()
  })
})
