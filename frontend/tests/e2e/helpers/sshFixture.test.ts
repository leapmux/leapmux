import type { ChildProcess } from 'node:child_process'
import { spawn } from 'node:child_process'
import { EventEmitter } from 'node:events'
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { PassThrough } from 'node:stream'
import { afterEach, describe, expect, it, vi } from 'vitest'

const events: string[] = []
const stopCommands: string[][] = []
let currentWorkDir = ''
/** The remote home records that existed when the fixture spawned sshtestd. */
let remoteHomeRecordsAtSpawn: string[] = []
let stopDevServerError: Error | undefined
/** What `daemon worker stop` does for a data directory: an error fails the command. */
let stopRemoteWorker: (dataDir: string) => Error | undefined = () => undefined

function isRemoteWorkerStop(args: readonly string[]): boolean {
  return args[0] === 'daemon' && args[1] === 'worker' && args[2] === 'stop'
}

function argumentOf(args: readonly string[], flag: string): string | undefined {
  const index = args.indexOf(flag)
  return index < 0
    ? undefined
    : args[index + 1]
}

function recordRemoteWorkerStop(args: readonly string[]): Error | undefined {
  const dataDir = argumentOf(args, '--data-dir') ?? ''
  events.push(`stop-remote-worker:${dataDir}`)
  stopCommands.push([...args])
  return stopRemoteWorker(dataDir)
}

const execFileSyncMock = vi.fn((_file: string, args: readonly string[] = []) => {
  if (isRemoteWorkerStop(args)) {
    const error = recordRemoteWorkerStop(args)
    if (error)
      throw error
  }
  return ''
})

const execFileMock = vi.fn((_file: string, args: readonly string[], _options: unknown, callback: (error: Error | null, stdout: string, stderr: string) => void) => {
  const error = isRemoteWorkerStop(args)
    ? recordRemoteWorkerStop(args)
    : undefined
  queueMicrotask(() => callback(error ?? null, '', ''))
  return new EventEmitter()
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
    execFile: (file: string, args: readonly string[], options: unknown, callback: (error: Error | null, stdout: string, stderr: string) => void) =>
      execFileMock(file, args, options, callback),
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

vi.mock('./process', async importOriginal => ({
  ...await importOriginal<typeof import('./process')>(),
  stopProcess: () => stopProcessMock(),
}))

vi.mock('./processRegistry', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./processRegistry')>()
  return {
    ...actual,
    spawnTestProcess: () => {
      remoteHomeRecordsAtSpawn = existsSync(join(currentWorkDir, 'remote-homes'))
        ? readdirSync(join(currentWorkDir, 'remote-homes'))
        : []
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
  }
})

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
const { REMOTE_WORKER_EXIT_TIMEOUT_MS } = await import('./remoteWorkers')

const roots: string[] = []
const children: ChildProcess[] = []

afterEach(() => {
  vi.useRealTimers()
  events.length = 0
  stopCommands.length = 0
  stopDevServerError = undefined
  stopRemoteWorker = () => undefined
  execFileSyncMock.mockClear()
  execFileMock.mockClear()
  stopDevServerMock.mockClear()
  stopProcessMock.mockClear()
  vi.unstubAllGlobals()
  for (const child of children.splice(0))
    child.kill('SIGKILL')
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

/**
 * Lay out one remote Worker as the gateway's SSH bootstrap and the binary do:
 * `<remoteHome>/.local/share/leapmux/<remote dir>/hubs/<hub>` is the data directory, and
 * `<data dir>/lifecycle/` holds `runtime.lock` and the runtime record (backend/lifecycle/paths.go).
 * Return the data directory.
 */
function layOutRemoteWorker(remoteHome: string, remoteDir: string, hub: string, runtimeRecord?: string): string {
  const dataDir = join(remoteHome, '.local', 'share', 'leapmux', remoteDir, 'hubs', hub)
  const lifecycleDir = join(dataDir, 'lifecycle')
  mkdirSync(lifecycleDir, { recursive: true })
  writeFileSync(join(lifecycleDir, 'runtime.lock'), '')
  if (runtimeRecord !== undefined)
    writeFileSync(join(lifecycleDir, 'runtime.yaml'), runtimeRecord)
  return dataDir
}

/** A runtime record as the binary writes it: the nested status repeats the pid. */
function runtimeRecordFor(dataDir: string, pid: number): string {
  return [
    'instance_id: 7f601026f4e4c00d',
    'mode: worker',
    'execution: foreground',
    `data_dir: ${dataDir}`,
    `pid: ${pid}`,
    'status:',
    '    process:',
    '        state: running',
    `        pid: ${pid}`,
    '',
  ].join('\n')
}

/** Start a real process that runs until a test kills it, as a detached remote Worker does. */
function startLongLivedProcess(): ChildProcess {
  const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' })
  children.push(child)
  return child
}

function processRuns(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  }
  catch {
    return false
  }
}

describe('startSshFixture', () => {
  it('stops the dev server and sshtestd before stopping detached remote workers and removing workDir', async () => {
    const workDir = prepareScratchDir()
    const fixture = await startSshFixture()
    const dataDir = layOutRemoteWorker(fixture.remoteHome, 'ssh-worker', 'aaaa')

    await fixture.stop()

    const stopRemoteIdx = events.indexOf(`stop-remote-worker:${dataDir}`)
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
    const dataDir = layOutRemoteWorker(fixture.remoteHome, 'ssh-worker', 'bbbb')
    stopDevServerError = new Error('dev server failed to exit')

    await expect(fixture.stop()).rejects.toThrow('Test cleanup failed')
    expect(events).toContain(`stop-remote-worker:${dataDir}`)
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

describe('stopping detached remote Workers', () => {
  it('stops each remote Worker by its data directory, the parent of its lifecycle directory, without the developer config', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const first = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa')
    const second = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker-staging', 'bbbb')

    await daemon.stopDetachedWorkers()

    expect(stopCommands.map(args => argumentOf(args, '--data-dir')).sort()).toEqual([first, second].sort())
    for (const args of stopCommands) {
      // `daemon worker stop` reads ~/.config/leapmux/worker/worker.yaml unless --config gives another file.
      const config = argumentOf(args, '--config')
      expect(config).toBeDefined()
      expect(dirname(config!)).toBe(workDir)
      expect(existsSync(config!)).toBe(true)
    }
    await daemon.stopDaemon()
  })

  it('records its remote home in the run directory before it spawns sshtestd', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, trackDir: workDir, binaryPath: '/fake/leapmux' })

    expect(remoteHomeRecordsAtSpawn).toHaveLength(1)
    const record = JSON.parse(readFileSync(join(workDir, 'remote-homes', remoteHomeRecordsAtSpawn[0]!), 'utf8'))
    expect(record).toEqual({
      binaryPath: '/fake/leapmux',
      remoteHome: daemon.remoteHome,
      configPath: join(workDir, 'remote-worker-stop.yaml'),
    })
    await daemon.stopDaemon()
  })

  it('stops nothing when no remote Worker ever ran', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })

    await daemon.stopDetachedWorkers()

    expect(stopCommands).toEqual([])
    await daemon.stopDaemon()
  })

  it('waits until a recorded remote Worker process exits after its stop', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const worker = startLongLivedProcess()
    const dataDir = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa', '')
    writeFileSync(join(dataDir, 'lifecycle', 'runtime.yaml'), runtimeRecordFor(dataDir, worker.pid!))
    // The real stop returns once the shutdown completes. The process can exit a moment later.
    stopRemoteWorker = () => {
      setTimeout(() => worker.kill('SIGKILL'), 100)
      return undefined
    }

    await daemon.stopDetachedWorkers()

    expect(processRuns(worker.pid!)).toBe(false)
    await daemon.stopDaemon()
  })

  it('fails when a recorded remote Worker process still runs after its stop', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const worker = startLongLivedProcess()
    const dataDir = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa', '')
    writeFileSync(join(dataDir, 'lifecycle', 'runtime.yaml'), runtimeRecordFor(dataDir, worker.pid!))

    // The stop succeeds while the recorded process keeps running, as a stop that reaches another instance would.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    const outcome = daemon.stopDetachedWorkers().then(() => null, (error: unknown) => error)
    await vi.advanceTimersByTimeAsync(REMOTE_WORKER_EXIT_TIMEOUT_MS + 1000)
    const error = await outcome

    expect(error).toBeInstanceOf(AggregateError)
    expect(String((error as AggregateError).errors[0])).toContain(`process ${worker.pid} of ${dataDir} still runs`)
    expect(processRuns(worker.pid!)).toBe(true)
    vi.useRealTimers()
    await daemon.stopDaemon()
  })

  it('does not wait for a recorded process that had already exited before the stop', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const exited = startLongLivedProcess()
    const exit = new Promise(resolveExit => exited.once('exit', resolveExit))
    exited.kill('SIGKILL')
    await exit
    const dataDir = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa', '')
    writeFileSync(join(dataDir, 'lifecycle', 'runtime.yaml'), runtimeRecordFor(dataDir, exited.pid!))

    await daemon.stopDetachedWorkers()

    expect(stopCommands.map(args => argumentOf(args, '--data-dir'))).toEqual([dataDir])
    await daemon.stopDaemon()
  })

  it('reports a failed stop and still stops every other remote Worker', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const failing = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa')
    const other = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker-edit', 'bbbb')
    const failure = new Error('stop failed')
    stopRemoteWorker = dataDir => dataDir === failing
      ? failure
      : undefined

    const error = await daemon.stopDetachedWorkers().then(() => null, (reason: unknown) => reason)

    expect((error as AggregateError).errors).toEqual([failure])
    expect(stopCommands.map(args => argumentOf(args, '--data-dir')).sort()).toEqual([failing, other].sort())
    await daemon.stopDaemon()
  })

  it('fails instead of guessing when runtime.lock lies outside a lifecycle directory', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const strayDir = join(daemon.remoteHome, '.local', 'share', 'leapmux', 'ssh-worker', 'hubs', 'aaaa')
    mkdirSync(strayDir, { recursive: true })
    writeFileSync(join(strayDir, 'runtime.lock'), '')

    const error = await daemon.stopDetachedWorkers().then(() => null, (reason: unknown) => reason)

    expect(String((error as AggregateError).errors[0])).toContain('lies outside a lifecycle directory')
    expect(stopCommands).toEqual([])
    await daemon.stopDaemon()
  })

  // PID 1 belongs to root, so the existence probe fails with EPERM for any other user.
  it.skipIf(process.platform === 'win32' || process.getuid?.() === 0)('still stops a remote Worker when the probe of its recorded process fails, and then fails', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const dataDir = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa', '')
    writeFileSync(join(dataDir, 'lifecycle', 'runtime.yaml'), runtimeRecordFor(dataDir, 1))

    const error = await daemon.stopDetachedWorkers().then(() => null, (reason: unknown) => reason)

    expect(((error as AggregateError).errors[0] as NodeJS.ErrnoException).code).toBe('EPERM')
    expect(stopCommands.map(args => argumentOf(args, '--data-dir'))).toEqual([dataDir])
    await daemon.stopDaemon()
  })

  it('still stops a remote Worker whose runtime record gives no pid, and then fails', async () => {
    const workDir = prepareScratchDir()
    const daemon = await startSshTestDaemon({ workDir, binaryPath: '/fake/leapmux' })
    const dataDir = layOutRemoteWorker(daemon.remoteHome, 'ssh-worker', 'aaaa', 'instance_id: abc\nmode: worker\n')

    const error = await daemon.stopDetachedWorkers().then(() => null, (reason: unknown) => reason)

    expect(String((error as AggregateError).errors[0])).toContain(`runtime record of ${dataDir} gives no pid`)
    expect(stopCommands.map(args => argumentOf(args, '--data-dir'))).toEqual([dataDir])
    await daemon.stopDaemon()
  })
})
