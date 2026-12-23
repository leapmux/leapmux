import type { SeparateServerInfo } from './process-control-fixtures'
import { mkdirSync, mkdtempSync, readdirSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { Writable } from 'node:stream'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createProcessStub } from '~/test-support/childProcess'
import { callHub, listOnlineWorkerIDsViaAPI, listWorkersViaAPI, loginViaAPI, waitForNewOnlineWorkerViaAPI } from './helpers/api'
import { modelScriptFixtures } from './helpers/modelScriptFixture'
import { stopProcess, stopProcesses } from './helpers/process'
import { spawnTestProcess } from './helpers/processRegistry'
import { findFreePort, hubEndpointsFilePath, waitForHubStart, waitForServer } from './helpers/server'
import { reportStartupFailure } from './helpers/serverOutput'
import { loginViaToken, openWorkspace, useQueuedSendByDefault } from './helpers/ui'
import { ensureWorkerOnline, restartHub, restartWorker, SEPARATE_WORKER_NAME } from './process-control-fixtures'

const startup = vi.hoisted(() => ({
  root: '',
  fixtures: new Map<string, unknown>(),
}))

vi.mock('@playwright/test', async (original) => {
  const actual = await original<typeof import('@playwright/test')>()
  const test = new Proxy(actual.test, {
    get: (target, property, receiver) => property === 'extend'
      ? (fixtures: Record<string, unknown>) => {
          for (const [name, fixture] of Object.entries(fixtures))
            startup.fixtures.set(name, fixture)
          return target
        }
      : Reflect.get(target, property, receiver),
  })
  return { ...actual, test }
})

vi.mock('./helpers/api', () => ({
  API_POLL_INTERVAL_MS: 150,
  callHub: vi.fn(async () => ({})),
  listOnlineWorkerIDsViaAPI: vi.fn(),
  listWorkersViaAPI: vi.fn(),
  loginViaAPI: vi.fn(),
  signUpViaAPI: vi.fn(async () => 'private-session'),
  elevateSessionViaAPI: vi.fn(async () => {}),
  enableSignupViaAPI: vi.fn(async () => {}),
  mintRegistrationKeyViaAPI: vi.fn(async () => 'private-registration'),
  waitForNewOnlineWorkerViaAPI: vi.fn(),
  closeTestChannels: vi.fn(async () => {}),
  TEST_ADMIN_USERNAME: 'admin',
  TEST_ADMIN_PASSWORD: 'password',
  TEST_ADMIN_DISPLAY_NAME: 'Administrator',
}))
vi.mock('./helpers/layoutSync', () => ({
  closeAllUserEventsSubscriptions: vi.fn(),
}))
vi.mock('./helpers/process', () => ({
  stopProcess: vi.fn(),
  stopProcesses: vi.fn(async () => {}),
}))
vi.mock('./helpers/processRegistry', () => ({
  spawnTestProcess: vi.fn(),
}))
vi.mock('./helpers/server', async original => ({
  ...await original<typeof import('./helpers/server')>(),
  getGlobalState: () => ({ binaryPath: 'private-leapmux', tmpDir: startup.root }),
  mockAgentEnv: () => ({ HERMES_HOME: '/private/native-hermes' }),
  findFreePort: vi.fn(async () => 12345),
  waitForServer: vi.fn(),
  waitForHubStart: vi.fn(),
  hubSpawnEnv: (env: unknown) => env,
}))
vi.mock('./helpers/serverOutput', async original => ({
  ...await original<typeof import('./helpers/serverOutput')>(),
  reportStartupFailure: vi.fn((_output: unknown, _what: string, error: unknown): never => { throw error }),
}))
vi.mock('./helpers/ui', () => ({
  loginViaToken: vi.fn(async () => {}),
  useQueuedSendByDefault: vi.fn(async () => {}),
  openWorkspace: vi.fn(async () => {}),
}))
vi.mock('./agentSettings', () => ({
  agentDefaultsEnv: () => ({}),
}))

let server: SeparateServerInfo
let replacement: ReturnType<typeof createProcessStub>['proc']

beforeEach(() => {
  vi.resetAllMocks()
  replacement = Object.assign(createProcessStub({ pid: 456 }).proc, {
    unref: vi.fn(),
  })
  server = {
    agentEnv: { HERMES_HOME: '/private/native-hermes' },
    hubUrl: 'http://localhost:12345',
    adminToken: 'session',
    workerId: 'worker',
    newuserToken: 'other-session',
    hubProc: createProcessStub({ pid: 123 }).proc,
    workerProc: createProcessStub({ pid: 124 }).proc,
    dataDir: '/test-data',
    hubPort: 12345,
    output: {
      mark: () => 0,
      since: () => '',
      capture: vi.fn(),
    },
  }
  vi.mocked(stopProcess).mockResolvedValue(undefined)
  vi.mocked(spawnTestProcess).mockReturnValue(replacement)
  vi.mocked(waitForServer).mockResolvedValue(undefined)
  vi.mocked(loginViaAPI).mockResolvedValue('new-session')
  vi.mocked(listOnlineWorkerIDsViaAPI).mockResolvedValueOnce([]).mockResolvedValue(['worker'])
})

describe('processTest', () => {
  it('registers the model script and the test deadline that the suite test base also uses', () => {
    expect(startup.fixtures.get('testStartedAt')).toBe(modelScriptFixtures.testStartedAt)
    expect(startup.fixtures.get('modelScript')).toBe(modelScriptFixtures.modelScript)
  })
})

describe('process restart cleanup', () => {
  it.each([
    { label: 'hub', restart: restartHub, field: 'hubProc' as const },
    { label: 'worker', restart: restartWorker, field: 'workerProc' as const },
  ])('retains the ready replacement $label for fixture teardown', async ({ restart, field }) => {
    const previous = server[field]
    await restart(server)
    expect(stopProcess).toHaveBeenCalledExactlyOnceWith(previous)
    expect(server[field]).toBe(replacement)
    expect(server.output.capture).toHaveBeenCalledWith(replacement, field === 'hubProc'
      ? 'hub'
      : SEPARATE_WORKER_NAME)
    expect(replacement.unref).toHaveBeenCalledOnce()
    expect(reportStartupFailure).not.toHaveBeenCalled()
    if (field === 'hubProc') {
      expect(spawnTestProcess).toHaveBeenCalledWith('private-leapmux', [
        'daemon',
        'hub',
        'run',
        '--listen',
        ':12345',
        '--data-dir',
        join(server.dataDir, 'hub'),
      ], expect.objectContaining({ detached: true }))
      expect(loginViaAPI).toHaveBeenCalledWith(server.hubUrl, 'admin', 'password')
    }
    else {
      // The restarted Worker keeps the registration in its data directory; the run process takes no endpoint flag.
      expect(spawnTestProcess).toHaveBeenCalledWith('private-leapmux', [
        'daemon',
        'worker',
        'run',
        '--data-dir',
        join(server.dataDir, 'worker'),
      ], expect.objectContaining({
        detached: true,
        env: { LEAPMUX_WORKER_NAME: SEPARATE_WORKER_NAME },
      }))
      expect(listOnlineWorkerIDsViaAPI).toHaveBeenCalledTimes(2)
    }
  })

  describe.each(['hub readiness', 'hub login', 'worker registration'])('%s failure', (stage) => {
    it.each([false, true])('preserves the startup error when cleanup also fails: %s', async (cleanupFails) => {
      const startupError = new Error(`${stage} failed`)
      const cleanupError = new Error('Cannot stop the replacement')
      if (stage === 'hub readiness')
        vi.mocked(waitForServer).mockRejectedValueOnce(startupError)
      else if (stage === 'hub login')
        vi.mocked(loginViaAPI).mockRejectedValueOnce(startupError)
      else
        vi.mocked(listOnlineWorkerIDsViaAPI).mockReset().mockResolvedValueOnce([]).mockRejectedValueOnce(startupError)
      if (cleanupFails)
        vi.mocked(stopProcess).mockResolvedValueOnce(undefined).mockRejectedValueOnce(cleanupError)
      const restart = stage.startsWith('hub')
        ? restartHub
        : restartWorker
      const result = await restart(server).then(() => null, (error: unknown) => error)
      if (cleanupFails) {
        expect(result).toBeInstanceOf(AggregateError)
        expect((result as AggregateError).errors).toEqual([startupError, cleanupError])
      }
      else {
        expect(result).toBe(startupError)
      }
      expect(stopProcess).toHaveBeenCalledTimes(2)
      expect(stopProcess).toHaveBeenLastCalledWith(replacement)
      expect(reportStartupFailure).toHaveBeenCalledWith(server.output, expect.any(String), result)
    })
  })
})

describe('ensureWorkerOnline', () => {
  it('keeps a Worker that the hub lists as online, with no restart', async () => {
    vi.mocked(listWorkersViaAPI).mockResolvedValue([
      { id: 'other-worker', online: false },
      { id: 'worker', online: true },
    ])
    const previous = server.workerProc
    await ensureWorkerOnline(server)
    expect(stopProcess).not.toHaveBeenCalled()
    expect(spawnTestProcess).not.toHaveBeenCalled()
    expect(server.workerProc).toBe(previous)
  })

  it.each([
    {
      label: 'offline',
      arrange: () => vi.mocked(listWorkersViaAPI).mockResolvedValue([
        { id: 'worker', online: false },
      ]),
    },
    {
      label: 'absent',
      arrange: () => vi.mocked(listWorkersViaAPI).mockResolvedValue([
        { id: 'other-worker', online: true },
      ]),
    },
    {
      label: 'unreadable',
      arrange: () => vi.mocked(listWorkersViaAPI).mockRejectedValue(new Error('The hub refused ListWorkers.')),
    },
  ])('restarts a Worker that the hub reports as $label', async ({ arrange }) => {
    arrange()
    const previous = server.workerProc
    await ensureWorkerOnline(server)
    expect(stopProcess).toHaveBeenCalledExactlyOnceWith(previous)
    expect(server.workerProc).toBe(replacement)
  })
})

async function runInitialFixture(use: (server: SeparateServerInfo) => Promise<void>): Promise<void> {
  const fixture = startup.fixtures.get('separateHubWorker')
  const run = Array.isArray(fixture)
    ? fixture[0]
    : undefined
  if (typeof run !== 'function')
    throw new TypeError('The separate Hub and Worker fixture callback is absent.')
  await run({}, use)
}

afterEach(() => {
  if (startup.root) {
    rmSync(startup.root, { recursive: true, force: true })
    startup.root = ''
  }
})

describe('initial process fixture port ownership', () => {
  let registerInput: string
  let children: ReturnType<typeof createProcessStub>[]
  beforeEach(() => {
    const scratch = resolve(import.meta.dirname, '../../..', '.tmp')
    mkdirSync(scratch, { recursive: true })
    startup.root = mkdtempSync(join(scratch, 'process-fixture-startup-'))
    children = []
    registerInput = ''
    vi.mocked(findFreePort).mockResolvedValue(12345)
    vi.mocked(waitForHubStart).mockResolvedValue({
      hubUrl: 'http://localhost:24680',
      listen: '127.0.0.1:24680',
      tcp: ['127.0.0.1:24680'],
      local: ['unix:/run/hub.sock'],
    })
    vi.mocked(waitForNewOnlineWorkerViaAPI).mockResolvedValue('assigned-worker')
    vi.mocked(spawnTestProcess).mockImplementation((_command, args) => {
      // The registration command is its own short-lived process.
      if (args[0] === 'daemon' && args[1] === 'worker' && args[2] === 'register') {
        const registerStub = createProcessStub({ pid: 9000 + children.length })
        queueMicrotask(() => {
          registerStub.emitter.exitCode = 0
          registerStub.emitter.emit('exit', 0, null)
        })
        return Object.assign(registerStub.proc, {
          stdin: new Writable({
            write(chunk, _, callback) {
              registerInput += String(chunk)
              callback()
            },
          }),
          unref: vi.fn(),
        })
      }
      const stub = createProcessStub({ pid: 1000 + children.length })
      children.push(stub)
      return Object.assign(stub.proc, {
        unref: vi.fn(),
      })
    })
    // Another process takes the old provisional port before the Hub can bind it.
    vi.mocked(waitForServer).mockImplementation(async (url) => {
      if (url === 'http://localhost:12345')
        throw new Error('The provisional port belongs to another shard.')
    })
  })

  it('starts the Hub on its assigned port while the old provisional port is occupied', async () => {
    const use = vi.fn<(server: SeparateServerInfo) => Promise<void>>(async () => {})
    await runInitialFixture(use)
    expect(findFreePort).not.toHaveBeenCalled()
    expect(spawnTestProcess).toHaveBeenNthCalledWith(1, 'private-leapmux', [
      'daemon',
      'hub',
      'run',
      '--listen',
      '127.0.0.1:0',
      '--data-dir',
      expect.any(String),
    ], expect.any(Object))
    const hubDataDir = vi.mocked(spawnTestProcess).mock.calls[0]?.[1]?.[6]
    expect(hubDataDir).toMatch(/[/\\]hub$/)
    expect(waitForHubStart).toHaveBeenCalledWith(hubEndpointsFilePath(hubDataDir!, {}), children[0]?.proc)
    expect(use).toHaveBeenCalledWith(expect.objectContaining({
      agentEnv: { HERMES_HOME: '/private/native-hermes' },
      hubUrl: 'http://localhost:24680',
      hubPort: 24680,
      workerId: 'assigned-worker',
      workerProc: children[1]?.proc,
    }))
    expect(registerInput).toBe('private-registration')
    expect(vi.mocked(spawnTestProcess).mock.calls[1]?.[1]).not.toContain('private-registration')
    expect(spawnTestProcess).toHaveBeenNthCalledWith(2, 'private-leapmux', expect.arrayContaining([
      'daemon',
      'worker',
      'register',
      '--hub',
      'http://localhost:24680',
      '--registration-key-stdin',
    ]), expect.objectContaining({
      stdio: ['pipe', 'pipe', 'pipe'],
    }))
    expect(spawnTestProcess).toHaveBeenNthCalledWith(3, 'private-leapmux', expect.arrayContaining([
      'daemon',
      'worker',
      'run',
    ]), expect.objectContaining({
      detached: true,
      env: { LEAPMUX_WORKER_NAME: SEPARATE_WORKER_NAME },
    }))
    for (const child of children)
      expect(child.proc.unref).toHaveBeenCalledOnce()
    expect(stopProcesses).toHaveBeenCalledWith([...children].reverse().map(child => child.proc))
    expect(readdirSync(startup.root)).toEqual([])
  })

  it.each(['hub start', 'registration', 'spawn'])('cleans partial initial startup after %s fails', async (stage) => {
    const failed = new Error(`The controlled ${stage} failed.`)
    if (stage === 'hub start') {
      vi.mocked(waitForHubStart).mockRejectedValueOnce(failed)
    }
    else if (stage === 'registration') {
      vi.mocked(waitForNewOnlineWorkerViaAPI).mockRejectedValueOnce(failed)
    }
    else {
      vi.mocked(spawnTestProcess).mockImplementationOnce(() => {
        throw failed
      })
    }
    await expect(runInitialFixture(async () => {})).rejects.toBe(failed)
    expect(stopProcesses).toHaveBeenCalledWith(children.map(child => child.proc))
    expect(readdirSync(startup.root)).toEqual([])
  })

  it('preserves the initial startup failure when process cleanup fails too', async () => {
    const failed = new Error('The controlled initial state file failed.')
    const cleanupFailed = new Error('The controlled initial process cleanup failed.')
    vi.mocked(waitForHubStart).mockRejectedValueOnce(failed)
    vi.mocked(stopProcesses).mockRejectedValueOnce(cleanupFailed)
    const result: unknown = await runInitialFixture(async () => {}).then(() => null, (error: unknown) => error)
    expect(result).toBeInstanceOf(AggregateError)
    if (!(result instanceof AggregateError))
      throw new Error('The initial fixture did not preserve both failures.')
    expect(result.errors[0]).toBe(failed)
    expect(result.errors[1]).toMatchObject({
      errors: [cleanupFailed],
    })
  })
})

describe('process workspace diagnostics', () => {
  async function runWorkspace(debugLogging: boolean, use: () => Promise<void>) {
    const run = startup.fixtures.get('authenticatedWorkspace')
    if (typeof run !== 'function')
      throw new TypeError('The authenticated process workspace fixture is absent.')
    await run({
      page: {},
      workspace: { workspaceId: 'private-workspace' },
      separateHubWorker: server,
      debugLogging,
    }, use)
  }

  it.each([false, true])('sets the requested logging state before login without changing worker scope: %s', async (debugLogging) => {
    const events: string[] = []
    vi.mocked(callHub).mockImplementation(async () => {
      events.push('setting')
      return {}
    })
    vi.mocked(loginViaToken).mockImplementation(async () => {
      events.push('login')
    })
    vi.mocked(useQueuedSendByDefault).mockImplementation(async () => {
      events.push('queued send')
    })
    vi.mocked(openWorkspace).mockImplementation(async () => {
      events.push('workspace')
    })
    await runWorkspace(debugLogging, async () => {
      events.push('use')
    })
    // The preference must reach storage before the app first loads.
    expect(events).toEqual([
      'setting',
      'login',
      'queued send',
      'workspace',
      'use',
    ])
    expect(useQueuedSendByDefault).toHaveBeenCalledExactlyOnceWith({}, server)
    expect(callHub).toHaveBeenCalledExactlyOnceWith(server.hubUrl, 'UserService/UpdateUserSetting', {
      key: 'debug_logging',
      partialJson: String(debugLogging),
    }, { cookie: server.adminToken, operation: 'Set private process diagnostics before the browser opens' })
  })

  it('keeps the browser closed when the diagnostic setting fails', async () => {
    const failure = new Error('The private setting write failed.')
    vi.mocked(callHub).mockRejectedValueOnce(failure)
    const use = vi.fn(async () => {})
    await expect(runWorkspace(true, use)).rejects.toBe(failure)
    expect(loginViaToken).not.toHaveBeenCalled()
    expect(useQueuedSendByDefault).not.toHaveBeenCalled()
    expect(openWorkspace).not.toHaveBeenCalled()
    expect(use).not.toHaveBeenCalled()
  })
})
