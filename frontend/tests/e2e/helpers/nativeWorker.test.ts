import { Buffer } from 'node:buffer'
import { ChildProcess } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { PassThrough } from 'node:stream'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '../../../src/test-support/async'
import { createClaudeEnvironment } from './claudeEnvironment'
import { spawnRegisteredWorker, spawnWorkerProcess, withNativeWorker } from './nativeWorker'
import { createServerOutput } from './serverOutput'
import { createTimingLogReceiver } from './timingFixture'

const calls = vi.hoisted(() => ({
  mint: vi.fn(),
  list: vi.fn(),
  online: vi.fn(),
  deregister: vi.fn(),
  spawn: vi.fn(),
  stop: vi.fn(),
  directory: vi.fn(),
  environment: vi.fn(),
  alive: vi.fn(),
  globalState: vi.fn(),
  verifyFixtureRoots: vi.fn(),
}))
vi.mock('./api', () => ({
  mintRegistrationKeyViaAPI: calls.mint,
  listOnlineWorkerIDsViaAPI: calls.list,
  waitForNewOnlineWorkerViaAPI: calls.online,
  deregisterWorkerViaAPI: calls.deregister,
}))
vi.mock('./processRegistry', () => ({ spawnTestProcess: calls.spawn }))
vi.mock('./process', () => ({ stopProcess: calls.stop }))
// The fake Worker holds a made-up process ID, which a real process on the host can hold also.
vi.mock('./processTree', () => ({ isAlive: calls.alive }))
vi.mock('./runDirectory', () => ({ createTestDirectory: calls.directory }))
vi.mock('./server', () => ({
  getGlobalState: calls.globalState,
  hubSpawnEnv: calls.environment,
}))

vi.mock('./setupFixture', async importOriginal => ({
  ...await importOriginal<typeof import('./setupFixture')>(),
  verifyFixtureRoots: calls.verifyFixtureRoots,
}))

const scratchRoot = resolve(process.cwd(), '../.tmp')
const server = {
  hubUrl: 'http://localhost:32100',
  adminToken: 'private-token',
  workerId: 'suite-worker',
  agentEnv: { HOME: '/private/native-home', MODEL_TOKEN: 'mock-token' },
}
const options = { dataDirPrefix: 'native-worker-unit', workerName: 'Private unit Worker' }
let directory: string
let proc: ChildProcess

/**
 * Route spawn calls the way the real helper does: the registration
 * command is its own short-lived process that exits 0 once its
 * listener is attached; every other spawn is the current worker
 * process the test controls.
 */
function routeSpawnToProc(current: () => ChildProcess) {
  return (_command: string, args: readonly string[]) => {
    if (args[0] === 'daemon' && args[1] === 'worker' && args[2] === 'register') {
      const registerProc = Object.assign(new ChildProcess(), {
        stdin: new PassThrough(),
        stdout: new PassThrough(),
        stderr: new PassThrough(),
        pid: 31233,
      })
      queueMicrotask(() => {
        Object.assign(registerProc, { exitCode: 0 })
        registerProc.emit('exit', 0, null)
      })
      return registerProc
    }
    return current()
  }
}

beforeEach(() => {
  vi.resetAllMocks()
  mkdirSync(scratchRoot, { recursive: true })
  directory = mkdtempSync(join(scratchRoot, 'native-worker-unit-'))
  proc = Object.assign(new ChildProcess(), {
    stdout: new PassThrough(),
    stderr: new PassThrough(),
    pid: 31234,
  })
  calls.globalState.mockReturnValue({ binaryPath: '/isolated/leapmux' })
  calls.mint.mockResolvedValue('private-registration-key')
  calls.list.mockResolvedValue(['suite-worker'])
  calls.online.mockResolvedValue('private-worker')
  calls.deregister.mockResolvedValue(undefined)
  calls.directory.mockReturnValue(directory)
  // The registration command is its own short-lived process that exits
  // 0 once its listener is attached; every other spawn -- the worker
  // itself -- is the shared `proc` the tests control.
  calls.spawn.mockImplementation(routeSpawnToProc(() => proc))
  calls.environment.mockImplementation(value => ({ ...value, PRIVATE_ENV_FILTERED: 'true' }))
  calls.alive.mockReturnValue(false)
  calls.stop.mockImplementation(async (child: ChildProcess) => {
    Object.assign(child, { exitCode: 0 })
    child.emit('exit', 0, null)
    child.emit('close', 0)
  })
})
afterEach(() => rmSync(directory, { recursive: true, force: true }))

describe('withNativeWorker', () => {
  it('keeps registration EOF separate from the runtime timing streams', async () => {
    const registration = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31233,
    })
    calls.spawn.mockImplementation((_command: string, args: readonly string[]) => {
      if (args[2] !== 'register')
        return proc
      queueMicrotask(() => {
        registration.stderr.emit('data', Buffer.from('registration diagnostic\n'))
        registration.stdout.emit('end')
        registration.stderr.emit('end')
        Object.assign(registration, { exitCode: 0 })
        registration.emit('exit', 0, null)
        registration.emit('close', 0, null)
      })
      return registration
    })
    const receiver = createTimingLogReceiver(() => 123)
    await withNativeWorker(server, {
      ...options,
      onStdio: receiver.receive,
      onStdioEnd: receiver.end,
    }, async (worker) => {
      expect(() => proc.stderr?.emit('data', Buffer.from('{"phase":"ready"}\n'))).not.toThrow()
      expect(receiver.logLines.map(line => line.json)).toEqual([
        { phase: 'ready' },
      ])
      expect(worker.output.since(0)).toContain('registration diagnostic')
    })
  })

  it('captures an asynchronous spawn error before online registration', async () => {
    let entered!: () => void
    let cancelOnline!: (error: Error) => void
    const onlineStarted = new Promise<void>((resolve) => {
      entered = resolve
    })
    calls.online.mockImplementation(() => {
      entered()
      return new Promise<string>((_, reject) => {
        cancelOnline = reject
      })
    })
    const operation = withNativeWorker(server, options, async () => {})
      .then(() => undefined, (error: unknown) => error)
    const spawnError = new Error('The native Worker failed to spawn asynchronously.')
    try {
      await onlineStarted
      expect(() => proc.emit('error', spawnError)).not.toThrow()
      await expect(operation).resolves.toMatchObject({ cause: spawnError })
      expect(calls.stop).toHaveBeenCalledWith(proc)
      expect(calls.deregister).not.toHaveBeenCalled()
      expect(onlineSignal().aborted).toBe(true)
      expect(proc.listenerCount('error')).toBe(0)
      expect(proc.listenerCount('exit')).toBe(0)
    }
    finally {
      cancelOnline(spawnError)
      await operation
    }
  })

  it('uses private native settings and returns the registered Worker identity', async () => {
    await withNativeWorker(server, {
      ...options,
      env: { PRIVATE_MODEL: 'mock', REMOVED_VALUE: undefined },
    }, async (worker) => {
      expect(worker.server.workerId).toBe('private-worker')
      expect(worker.workerId).toBe('private-worker')
      expect(worker.server.agentEnv).toEqual({ ...server.agentEnv, PRIVATE_MODEL: 'mock' })
      expect(worker.dataDir).toBe(directory)
      expect(existsSync(directory)).toBe(true)
    })
    expect(calls.environment).toHaveBeenCalledWith({
      ...server.agentEnv,
      PRIVATE_MODEL: 'mock',
      REMOVED_VALUE: undefined,
      LEAPMUX_WORKER_NAME: options.workerName,
    })
    expect(calls.spawn).toHaveBeenNthCalledWith(1, '/isolated/leapmux', [
      'daemon',
      'worker',
      'register',
      '--hub',
      server.hubUrl,
      '--registration-key-stdin',
      '--data-dir',
      directory,
    ], expect.objectContaining({
      env: expect.objectContaining({ HOME: server.agentEnv.HOME, PRIVATE_ENV_FILTERED: 'true' }),
    }))
    expect(calls.spawn).toHaveBeenNthCalledWith(2, '/isolated/leapmux', [
      'daemon',
      'worker',
      'run',
      '--data-dir',
      directory,
    ], expect.objectContaining({
      env: expect.objectContaining({ HOME: server.agentEnv.HOME, PRIVATE_ENV_FILTERED: 'true' }),
    }))
    expect(calls.online).toHaveBeenCalledWith(server.hubUrl, server.adminToken, new Set(['suite-worker']), undefined, expect.any(AbortSignal))
    expect(onlineSignal().aborted).toBe(true)
    expect(proc.listenerCount('error')).toBe(0)
    expect(proc.listenerCount('exit')).toBe(0)
    expect(calls.stop).toHaveBeenCalledWith(proc)
    expect(calls.deregister).toHaveBeenCalledWith(server.hubUrl, server.adminToken, 'private-worker', { acceptLastCopy: true })
    expect(existsSync(directory)).toBe(false)
  })

  it('keeps independent stream callbacks and captured failure output', async () => {
    const chunks: Array<{ text: string, stream: string }> = []
    const ends = new Set<string>()
    await expect(withNativeWorker(server, {
      ...options,
      onStdio: (chunk, stream) => {
        chunks.push({
          text: chunk.toString(),
          stream,
        })
      },
      onStdioEnd: (stream) => { ends.add(stream) },
    }, async () => {
      proc.stdout?.emit('data', Buffer.from('stdout-part'))
      proc.stderr?.emit('data', Buffer.from('stderr-part'))
      throw new Error('The native test failed.')
    })).rejects.toThrow(/stdout-part\n.*stderr-part/)
    expect(chunks).toEqual([
      { text: 'stdout-part', stream: 'stdout' },
      { text: 'stderr-part', stream: 'stderr' },
    ])
    expect(ends).toEqual(new Set(['stdout', 'stderr']))
    expect(calls.stop).toHaveBeenCalledOnce()
    expect(calls.deregister).toHaveBeenCalledOnce()
    expect(calls.alive).toHaveBeenCalledWith(proc.pid)
    expect(onlineSignal().aborted).toBe(true)
  })

  it('does not start a Worker when registration fails', async () => {
    calls.mint.mockRejectedValue(new Error('Registration refused.'))
    await expect(withNativeWorker(server, options, async () => {})).rejects.toMatchObject({
      message: expect.stringContaining('The private Worker failed'),
      cause: { message: 'Registration refused.' },
    })
    expect(calls.spawn).not.toHaveBeenCalled()
    expect(calls.stop).not.toHaveBeenCalled()
    expect(existsSync(directory), 'the private data directory goes away with the failed registration').toBe(false)
  })

  it('fails the scenario when the Worker exits during it, and removes the listeners', async () => {
    let scenarioEntered!: () => void
    const entered = new Promise<void>((resolve) => {
      scenarioEntered = resolve
    })
    const operation = withNativeWorker(server, options, async () => {
      scenarioEntered()
      await new Promise(() => {})
    }).then(() => undefined, (error: unknown) => error)
    await entered
    Object.assign(proc, { exitCode: 3 })
    proc.emit('exit', 3, null)
    await expect(operation).resolves.toMatchObject({
      cause: { message: 'The private Worker exited: code 3, signal null.' },
    })
    expect(calls.deregister).toHaveBeenCalledWith(server.hubUrl, server.adminToken, 'private-worker', { acceptLastCopy: true })
    expect(proc.listenerCount('error')).toBe(0)
    expect(proc.listenerCount('exit')).toBe(0)
    expect(existsSync(directory)).toBe(false)
  })

  it.each([
    { hub_url: 'http://foreign.invalid', worker_id: 'foreign' },
    { hub_url: server.hubUrl, worker_id: '' },
  ])('refuses an invalid saved identity on failed startup (%j)', async (record) => {
    calls.online.mockImplementation(async () => {
      writeFileSync(join(directory, 'credentials.json'), JSON.stringify(record))
      throw new Error('online wait failed')
    })
    const use = vi.fn()
    await expect(withNativeWorker(server, options, use)).rejects.toMatchObject({
      cause: {
        errors: [
          expect.objectContaining({ message: 'online wait failed' }),
          expect.objectContaining({
            errors: [
              expect.objectContaining({
                message: expect.stringContaining('invalid identity'),
              }),
            ],
          }),
        ],
      },
    })
    expect(use).not.toHaveBeenCalled()
    expect(calls.deregister).not.toHaveBeenCalled()
    expect(existsSync(directory)).toBe(false)
  })

  it('deregisters the private identity on exit before the online reply', async () => {
    calls.online.mockImplementation(async () => {
      writeFileSync(join(directory, 'credentials.json'), JSON.stringify({
        hub_url: server.hubUrl,
        worker_id: 'early-exit',
      }))
      Object.assign(proc, { exitCode: 2 })
      proc.emit('exit', 2, null)
      return new Promise(() => {})
    })
    const use = vi.fn()
    await expect(withNativeWorker(server, options, use)).rejects.toMatchObject({
      cause: {
        message: expect.stringContaining('exited: code 2'),
      },
    })
    expect(use).not.toHaveBeenCalled()
    expect(calls.deregister).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken, 'early-exit', { acceptLastCopy: true })
    expect(existsSync(directory)).toBe(false)
  })

  it('deregisters even when a planned disconnect fails and retains live files', async () => {
    calls.stop.mockRejectedValue(new Error('stop failed'))
    await expect(withNativeWorker(server, options, async (_worker, stop) => stop())).rejects.toThrow('private Worker failed')
    expect(calls.stop).toHaveBeenCalledOnce()
    expect(calls.deregister).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken, 'private-worker', { acceptLastCopy: true })
    expect(existsSync(directory)).toBe(true)
  })

  it('keeps an intentionally stopped Worker registered until cleanup', async () => {
    await withNativeWorker(server, options, async (_worker, stop) => {
      await Promise.all([
        stop(),
        stop(),
      ])
      expect(calls.deregister).not.toHaveBeenCalled()
      expect(proc.exitCode).toBe(0)
    })
    expect(calls.stop).toHaveBeenCalledOnce()
    expect(calls.deregister).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken, 'private-worker', { acceptLastCopy: true })
  })

  it('stops a Worker whose registration never reaches online state', async () => {
    calls.online.mockRejectedValue(new Error('No new Worker reached online state.'))
    await expect(withNativeWorker(server, options, async () => {})).rejects.toThrow('The private Worker failed')
    expect(calls.stop).toHaveBeenCalledWith(proc)
    expect(calls.deregister).not.toHaveBeenCalled()
    expect(existsSync(directory)).toBe(false)
    expect(onlineSignal().aborted).toBe(true)
  })

  it('removes its private data directory when process creation throws', async () => {
    calls.spawn.mockImplementation(() => {
      throw new Error('Process creation failed.')
    })
    await expect(withNativeWorker(server, options, async () => {})).rejects.toThrow('The private Worker failed')
    expect(existsSync(directory)).toBe(false)
    expect(calls.stop).not.toHaveBeenCalled()
  })

  it('rejects an already-finished Worker before accepting a registration identity', async () => {
    Object.assign(proc, { exitCode: 1 })
    const use = vi.fn(async () => {})
    await expect(withNativeWorker(server, options, use)).rejects.toThrow('The private Worker failed')
    expect(use).not.toHaveBeenCalled()
    expect(calls.deregister).not.toHaveBeenCalled()
  })

  it('attempts stop and deregistration even when both cleanup operations fail', async () => {
    const stopError = new Error('Stop failed.')
    const deregisterError = new Error('Deregistration failed.')
    calls.stop.mockRejectedValue(stopError)
    calls.deregister.mockRejectedValue(deregisterError)
    await expect(withNativeWorker(server, options, async () => {})).rejects.toMatchObject({
      cause: {
        errors: [stopError, deregisterError],
      },
    })
    expect(calls.stop).toHaveBeenCalledOnce()
    expect(calls.deregister).toHaveBeenCalledOnce()
    expect(existsSync(directory), 'a live Worker keeps its files after stop fails').toBe(true)
  })

  it('checks the process ID after the stop, on success and on a registration failure', async () => {
    calls.alive.mockImplementation((pid: number) => {
      expect(pid).toBe(proc.pid)
      expect(calls.stop).toHaveBeenCalledWith(proc)
      expect(proc.exitCode).toBe(0)
      return false
    })
    await withNativeWorker(server, options, async () => {})
    expect(calls.alive).toHaveBeenCalled()
    calls.alive.mockClear()
    calls.online.mockRejectedValueOnce(new Error('The next Worker did not reach online state.'))
    mkdirSync(directory)
    proc = Object.assign(new ChildProcess(), {
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
    })
    calls.spawn.mockImplementation(routeSpawnToProc(() => proc))
    await expect(withNativeWorker(server, options, async () => {})).rejects.toThrow('The private Worker failed')
    expect(calls.alive).toHaveBeenCalledWith(31235)
  })

  it('fails a stopped Worker whose process ID still exists, still deregisters it, and keeps its files', async () => {
    calls.alive.mockReturnValue(true)
    const privateDirectory = mkdtempSync(join(scratchRoot, 'native-worker-private-'))
    try {
      await expect(withNativeWorker(server, {
        ...options,
        privateDirectories: [privateDirectory],
      }, async () => {}))
        .rejects
        .toMatchObject({
          cause: {
            errors: [
              { message: 'The private Worker 31234 did not physically exit.' },
            ],
          },
        })
      expect(calls.deregister).toHaveBeenCalledWith(server.hubUrl, server.adminToken, 'private-worker', { acceptLastCopy: true })
      expect(existsSync(directory), 'a Worker that still runs keeps its data directory').toBe(true)
      expect(existsSync(privateDirectory), 'a Worker that still runs keeps its private files').toBe(true)
    }
    finally {
      rmSync(privateDirectory, { recursive: true, force: true })
    }
  })

  it('does not check the process ID when the stop itself fails', async () => {
    calls.stop.mockRejectedValueOnce(new Error('The private Worker did not stop.'))
    await expect(withNativeWorker(server, options, async () => {})).rejects.toThrow('The private Worker failed')
    expect(calls.alive).not.toHaveBeenCalled()
    expect(calls.deregister).toHaveBeenCalledOnce()
  })

  it('removes its private directories with its data directory after the Worker exits', async () => {
    const privateDirectory = mkdtempSync(join(scratchRoot, 'native-worker-private-'))
    await withNativeWorker(server, {
      ...options,
      privateDirectories: [privateDirectory],
    }, async () => {
      expect(existsSync(privateDirectory)).toBe(true)
    })
    expect(existsSync(directory)).toBe(false)
    expect(existsSync(privateDirectory)).toBe(false)
  })

  it('removes its private directories when no Worker process started', async () => {
    const privateDirectory = mkdtempSync(join(scratchRoot, 'native-worker-private-'))
    calls.mint.mockRejectedValue(new Error('Registration refused.'))
    await expect(withNativeWorker(server, {
      ...options,
      privateDirectories: [privateDirectory],
    }, async () => {})).rejects.toThrow('The private Worker failed')
    expect(existsSync(privateDirectory)).toBe(false)
  })

  it('keeps its private directories after a failed stop, because the Worker can still read them', async () => {
    const privateDirectory = mkdtempSync(join(scratchRoot, 'native-worker-private-'))
    try {
      calls.stop.mockRejectedValue(new Error('The private Worker did not stop.'))
      await expect(withNativeWorker(server, {
        ...options,
        privateDirectories: [privateDirectory],
      }, async () => {})).rejects.toThrow('The private Worker failed')
      expect(existsSync(privateDirectory)).toBe(true)
    }
    finally {
      rmSync(privateDirectory, { recursive: true, force: true })
    }
  })

  it('removes its private directories when it refuses its options before a Worker starts', async () => {
    const privateDirectory = mkdtempSync(join(scratchRoot, 'native-worker-private-'))
    await expect(withNativeWorker({ ...server, agentEnv: {} }, {
      ...options,
      privateDirectories: [privateDirectory],
    }, async () => {})).rejects.toThrow('isolated agent environment')
    expect(existsSync(privateDirectory)).toBe(false)
    expect(calls.directory).not.toHaveBeenCalled()
  })

  it('rejects absent or empty private homes before registration', async () => {
    const withoutAgentEnv = { hubUrl: server.hubUrl, adminToken: server.adminToken, workerId: server.workerId }
    for (const value of [
      withoutAgentEnv,
      { ...server, agentEnv: {} },
      {
        ...server,
        agentEnv: { HOME: '' },
      },
    ])
      await expect(withNativeWorker(value, options, async () => {})).rejects.toThrow('isolated agent environment')
    for (const HOME of ['', ' ', undefined]) {
      await expect(withNativeWorker(server, {
        ...options,
        env: { HOME },
      }, async () => {})).rejects.toThrow('nonempty isolated HOME')
    }
    expect(calls.mint).not.toHaveBeenCalled()
  })
})

describe('spawnWorkerProcess', async () => {
  it('starts the Worker for the hub and the data directory, with the name in the environment and the output label', async () => {
    const output = createServerOutput()
    expect(await spawnWorkerProcess({
      hubUrl: server.hubUrl,
      name: 'restart-worker',
      dataDir: directory,
      env: { HOME: '/private/home' },
      output,
    })).toBe(proc)
    expect(calls.spawn).toHaveBeenCalledWith('/isolated/leapmux', [
      'daemon',
      'worker',
      'run',
      '--data-dir',
      directory,
    ], {
      stdio: ['ignore', 'pipe', 'pipe'],
      detached: false,
      env: { HOME: '/private/home', LEAPMUX_WORKER_NAME: 'restart-worker', PRIVATE_ENV_FILTERED: 'true' },
    })
    proc.stdout?.emit('data', Buffer.from('connected\n'))
    expect(output.since(0)).toBe('[restart-worker] connected')
  })

  it('appends the extra arguments, and unreferences a detached Worker', async () => {
    const unref = vi.spyOn(proc, 'unref')
    await spawnWorkerProcess({
      hubUrl: server.hubUrl,
      name: 'detached-worker',
      dataDir: directory,
      extraArgs: ['--encryption-mode', 'post-quantum'],
      output: createServerOutput(),
      detached: true,
    })
    expect(calls.spawn).toHaveBeenCalledWith('/isolated/leapmux', [
      'daemon',
      'worker',
      'run',
      '--data-dir',
      directory,
      '--encryption-mode',
      'post-quantum',
    ], expect.objectContaining({ detached: true }))
    expect(unref).toHaveBeenCalledOnce()
  })

  it('keeps an attached Worker referenced', async () => {
    const unref = vi.spyOn(proc, 'unref')
    await spawnWorkerProcess({
      hubUrl: server.hubUrl,
      name: 'attached-worker',
      dataDir: directory,
      output: createServerOutput(),
    })
    expect(unref).not.toHaveBeenCalled()
  })
})

describe('spawnRegisteredWorker', () => {
  const hub = { hubUrl: server.hubUrl, adminToken: server.adminToken }

  it('cancels the fixture probe before minting a registration key', async () => {
    const controller = new AbortController()
    const dir = join(scratchRoot, 'setup-bin')
    calls.globalState.mockReturnValue({
      binaryPath: join(dir, 'leapmux'),
      runRoot: scratchRoot,
      setupEnv: {},
    })
    const ready = deferred<void>()
    const reason = new Error('The fixture stopped during its account check.')
    calls.verifyFixtureRoots.mockImplementationOnce(async (_binary, _root, _env, signal?: AbortSignal) => {
      ready.resolve()
      if (!signal)
        throw new Error('The probe has no cancellation signal.')
      await new Promise<void>((_resolve, reject) => signal.addEventListener('abort', () => reject(signal.reason), { once: true }))
    })
    const operation = spawnRegisteredWorker(hub, {
      name: 'Build',
      dataDir: directory,
      output: createServerOutput(),
      signal: controller.signal,
    })
    const rejected = expect(operation).rejects.toBe(reason)
    await ready.promise
    controller.abort(reason)
    await rejected
    expect(calls.mint).not.toHaveBeenCalled()
    expect(calls.spawn).not.toHaveBeenCalled()
  })

  it('probes a private fixture account before registering and starting a second tagged Worker', async () => {
    const suite = {
      HOME: join(scratchRoot, 'suite-home'),
      CLAUDE_CONFIG_DIR: join(scratchRoot, 'suite-home', '.claude'),
      LEAPMUX_SETUP_TEST_ACCOUNT: 'suite-account',
    }
    createClaudeEnvironment({ homeDir: suite.HOME, modelURL: 'http://127.0.0.1:1', modelKey: 'fixture' })
    const binary = join(scratchRoot, 'setup-bin', 'leapmux')
    calls.globalState.mockReturnValue({ binaryPath: binary, runRoot: scratchRoot, setupEnv: suite })
    await spawnRegisteredWorker(hub, {
      name: 'Build',
      dataDir: directory,
      env: suite,
      output: createServerOutput(),
    })
    const home = join(directory, 'home')
    const settings = join(home, '.claude', 'settings.json')
    expect(readFileSync(settings, 'utf8')).toBe(readFileSync(join(suite.CLAUDE_CONFIG_DIR, 'settings.json'), 'utf8'))
    const isolated = {
      HOME: home,
      CLAUDE_CONFIG_DIR: join(home, '.claude'),
      LEAPMUX_SETUP_TEST_DATA_DIR: directory,
      LEAPMUX_SETUP_TEST_HOME: home,
      LEAPMUX_SETUP_TEST_ACCOUNT: expect.not.stringMatching(/^suite-account$/),
    }
    expect(calls.verifyFixtureRoots).toHaveBeenCalledWith(binary, scratchRoot, expect.objectContaining(isolated), undefined)
    expect(calls.verifyFixtureRoots.mock.invocationCallOrder[0]).toBeLessThan(calls.spawn.mock.invocationCallOrder[0]!)
    for (const [actualBinary, , launch] of calls.spawn.mock.calls) {
      expect(actualBinary).toBe(binary)
      expect(launch.env).toMatchObject(isolated)
    }
    const saved = '{"fixture":"retained on restart"}'
    writeFileSync(settings, saved)
    await spawnWorkerProcess({
      name: 'Build',
      dataDir: directory,
      env: suite,
      hubUrl: hub.hubUrl,
      output: createServerOutput(),
    })
    expect(readFileSync(settings, 'utf8')).toBe(saved)
  })

  it('cancels pending registration and joins its child before rejecting', async () => {
    const registerProc = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
    })
    calls.spawn.mockReturnValue(registerProc)
    const controller = new AbortController()
    const failure = new Error('The fixture was cancelled.')
    const operation = spawnRegisteredWorker(hub, {
      name: 'cancelled-registration',
      dataDir: directory,
      output: createServerOutput(),
      signal: controller.signal,
      onRegistrationSpawn: () => controller.abort(failure),
    })
    await expect(operation).rejects.toBe(failure)
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(registerProc)
    expect(calls.spawn).toHaveBeenCalledOnce()
    expect(registerProc.listenerCount('error')).toBe(0)
    expect(registerProc.listenerCount('exit')).toBe(0)
  })

  it('preserves registration and cleanup failures together', async () => {
    const registerProc = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
    })
    const failure = new Error('Registration could not spawn.')
    const cleanupFailure = new Error('Registration cleanup failed.')
    calls.spawn.mockReturnValue(registerProc)
    calls.stop.mockRejectedValue(cleanupFailure)
    const operation = spawnRegisteredWorker(hub, {
      name: 'failed-registration-cleanup',
      dataDir: directory,
      output: createServerOutput(),
      onRegistrationSpawn: () => registerProc.emit('error', failure),
    })
    await expect(operation).rejects.toMatchObject({
      errors: [failure, cleanupFailure],
    })
    expect(calls.spawn).toHaveBeenCalledOnce()
    expect(registerProc.listenerCount('error')).toBe(0)
  })

  it('accepts a successful registration that exited before the watcher attached', async () => {
    const registerProc = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
      exitCode: 0,
    })
    calls.spawn.mockImplementation((_command: string, args: string[]) => args[2] === 'register'
      ? registerProc
      : proc)
    const registered = await spawnRegisteredWorker(hub, {
      name: 'already-registered',
      dataDir: directory,
      output: createServerOutput(),
    })
    expect(registered.proc).toBe(proc)
    expect(calls.spawn).toHaveBeenCalledTimes(2)
    expect(registerProc.listenerCount('exit')).toBe(0)
  })

  it('reports a registration spawn error and cleans only that process', async () => {
    const registerProc = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
    })
    let notifySpawned!: () => void
    const spawned = new Promise<void>((resolve) => {
      notifySpawned = resolve
    })
    calls.spawn.mockImplementation((_command: string, args: string[]) => {
      if (args[2] === 'register') {
        notifySpawned()
        return registerProc
      }
      return proc
    })
    const failure = new Error('Registration executable could not start.')
    const operation = spawnRegisteredWorker(hub, {
      name: 'spawn-failure',
      dataDir: directory,
      output: createServerOutput(),
    })
      .then(() => undefined, (error: unknown) => error)
    await spawned
    let unhandled: unknown
    try {
      registerProc.emit('error', failure)
    }
    catch (error) {
      unhandled = error
    }
    Object.assign(registerProc, { exitCode: 2 })
    registerProc.emit('exit', 2, null)
    const result = await operation
    expect(unhandled).toBeUndefined()
    expect(result).toBe(failure)
    expect(calls.spawn).toHaveBeenCalledOnce()
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(registerProc)
    expect(registerProc.listenerCount('error')).toBe(0)
    expect(registerProc.listenerCount('exit')).toBe(0)
  })

  it.each([
    { code: 3, signal: null },
    { code: null, signal: 'SIGTERM' },
  ])('cleans failed registration with code $code and signal $signal', async ({ code, signal }) => {
    const registerProc = Object.assign(new ChildProcess(), {
      stdin: new PassThrough(),
      stdout: new PassThrough(),
      stderr: new PassThrough(),
      pid: 31235,
    })
    calls.spawn.mockImplementation(() => {
      queueMicrotask(() => {
        Object.assign(registerProc, { exitCode: code, signalCode: signal })
        registerProc.emit('exit', code, signal)
      })
      return registerProc
    })
    const operation = spawnRegisteredWorker(hub, {
      name: 'registration-failure',
      dataDir: directory,
      output: createServerOutput(),
    })
    await expect(operation).rejects.toThrow(signal ?? '3')
    expect(calls.spawn).toHaveBeenCalledOnce()
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(registerProc)
    expect(registerProc.listenerCount('error')).toBe(0)
    expect(registerProc.listenerCount('exit')).toBe(0)
  })

  it('registers the Worker with a fresh key, gives the process to onSpawn before the online wait, and returns its ID', async () => {
    const onSpawn = vi.fn()
    const registered = await spawnRegisteredWorker(hub, {
      name: 'registered-worker',
      dataDir: directory,
      extraArgs: ['--encryption-mode', 'post-quantum'],
      output: createServerOutput(),
      onSpawn,
    })
    expect(registered).toEqual({ proc, workerId: 'private-worker' })
    expect(calls.spawn).toHaveBeenNthCalledWith(1, '/isolated/leapmux', [
      'daemon',
      'worker',
      'register',
      '--hub',
      server.hubUrl,
      '--registration-key-stdin',
      '--data-dir',
      directory,
    ], expect.objectContaining({
      env: expect.objectContaining({ PRIVATE_ENV_FILTERED: 'true' }),
    }))
    expect(calls.spawn).toHaveBeenNthCalledWith(2, '/isolated/leapmux', [
      'daemon',
      'worker',
      'run',
      '--data-dir',
      directory,
      '--encryption-mode',
      'post-quantum',
    ], expect.objectContaining({
      env: expect.objectContaining({ LEAPMUX_WORKER_NAME: 'registered-worker' }),
    }))
    const register = calls.spawn.mock.results[0]!.value as ChildProcess
    expect(register.stdin?.writableEnded).toBe(true)
    expect((register.stdin as PassThrough).read().toString()).toBe('private-registration-key')
    expect(calls.spawn.mock.calls[0]?.[2].stdio[0]).toBe('pipe')
    expect(onSpawn).toHaveBeenCalledExactlyOnceWith(proc)
    expect(onSpawn.mock.invocationCallOrder[0]).toBeLessThan(calls.online.mock.invocationCallOrder[0]!)
    expect(calls.list.mock.invocationCallOrder[0]).toBeLessThan(calls.spawn.mock.invocationCallOrder[0]!)
    expect(calls.online).toHaveBeenCalledWith(server.hubUrl, server.adminToken, new Set(['suite-worker']), undefined, expect.any(AbortSignal))
    expect(onlineSignal().aborted).toBe(true)
    expect(calls.stop).not.toHaveBeenCalled()
    expect(proc.listenerCount('error')).toBe(0)
    expect(proc.listenerCount('exit')).toBe(0)
  })

  it('fails at once when the Worker exits during the online wait, and stops it', async () => {
    calls.online.mockImplementation(() => new Promise<string>(() => {}))
    const registration = spawnRegisteredWorker(hub, {
      name: 'exiting-worker',
      dataDir: directory,
      output: createServerOutput(),
    })
    await vi.waitFor(() => expect(calls.online).toHaveBeenCalled())
    Object.assign(proc, { exitCode: 2 })
    proc.emit('exit', 2, null)
    await expect(registration).rejects.toThrow('The Worker exiting-worker exited: code 2, signal null.')
    expect(onlineSignal().aborted).toBe(true)
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(proc)
    expect(proc.listenerCount('exit')).toBe(0)
  })

  it('refuses a Worker that exited before the online wait', async () => {
    Object.assign(proc, { exitCode: 1 })
    await expect(spawnRegisteredWorker(hub, {
      name: 'finished-worker',
      dataDir: directory,
      output: createServerOutput(),
    }))
      .rejects
      .toThrow('The Worker finished-worker exited already: code 1, signal null.')
    expect(calls.online).not.toHaveBeenCalled()
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(proc)
  })

  it('stops the Worker when onSpawn fails', async () => {
    const failure = new Error('The caller could not track the Worker.')
    await expect(spawnRegisteredWorker(hub, {
      name: 'untracked-worker',
      dataDir: directory,
      output: createServerOutput(),
      onSpawn: () => {
        throw failure
      },
    })).rejects.toBe(failure)
    expect(calls.online).not.toHaveBeenCalled()
    expect(calls.stop).toHaveBeenCalledExactlyOnceWith(proc)
  })

  it('reports the registration failure and the stop failure together', async () => {
    const registrationFailure = new Error('No new Worker reached online state.')
    const stopFailure = new Error('The Worker did not stop.')
    calls.online.mockRejectedValue(registrationFailure)
    calls.stop.mockRejectedValue(stopFailure)
    await expect(spawnRegisteredWorker(hub, {
      name: 'stuck-worker',
      dataDir: directory,
      output: createServerOutput(),
    }))
      .rejects
      .toMatchObject({
        errors: [registrationFailure, stopFailure],
      })
  })

  it('spawns nothing when the hub refuses the registration key', async () => {
    calls.mint.mockRejectedValue(new Error('Registration refused.'))
    await expect(spawnRegisteredWorker(hub, {
      name: 'refused-worker',
      dataDir: directory,
      output: createServerOutput(),
    })).rejects.toThrow('Registration refused.')
    expect(calls.spawn).not.toHaveBeenCalled()
    expect(calls.stop).not.toHaveBeenCalled()
  })
})

function onlineSignal(): AbortSignal {
  const signal: unknown = calls.online.mock.calls[0]?.[4]
  if (!(signal instanceof AbortSignal))
    throw new TypeError('The private Worker online wait received no AbortSignal.')
  return signal
}
