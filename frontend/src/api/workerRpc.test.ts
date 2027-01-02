import type { DescService, MessageInitShape } from '@bufbuild/protobuf'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { ChannelManagerOpts, ChannelTransport } from '~/lib/channel'
import { create, getOption } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  MLKEM_PUBLIC_KEY_SIZE,
  P521_PUBLIC_KEY_SIZE,
  SLHDSA_PUBLIC_KEY_SIZE,
  WS_CHANNEL_MEDIA_ROUTE,
  WS_CHANNEL_ROUTE,
  WS_SUBPROTOCOL_CHANNEL_MEDIA_RELAY,
  WS_SUBPROTOCOL_CHANNEL_RELAY,
} from '~/generated/contracts/wire'
import { host, ServiceHost } from '~/generated/proto/leapmux/v1/access_pb'
import { AgentInputProcessRecoverySchema, AgentProvider, WorkerAgentInputService, WorkerAgentService } from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerArtifactService } from '~/generated/proto/leapmux/v1/artifact_pb'
import { WorkerAutomationService } from '~/generated/proto/leapmux/v1/automation_pb'
import { WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { ChannelClass, EncryptionMode, GetWorkerHandshakeParamsResponseSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerComputerService } from '~/generated/proto/leapmux/v1/computer_pb'
import { WorkerDevelopmentService } from '~/generated/proto/leapmux/v1/development_pb'
import { WorkerFileService } from '~/generated/proto/leapmux/v1/file_pb'
import { WorkerGitService } from '~/generated/proto/leapmux/v1/git_pb'
import { WorkerMemoryService } from '~/generated/proto/leapmux/v1/memory_pb'
import { WorkerNotificationChannelService } from '~/generated/proto/leapmux/v1/notification_channels_pb'
import { WorkerSearchService } from '~/generated/proto/leapmux/v1/search_pb'
import { SshHostService } from '~/generated/proto/leapmux/v1/ssh_pb'
import { WorkerTerminalService } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { WorkerTabService } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { testWorkerKeyBundle } from '~/test-support/keyPins'
import { TauriRelayWebSocket } from './tauriRelaySocket'

// The retry lives inside `callWorker`, which is private — so these drive it
// through a real client method and control the one seam beneath it.
const callWorkerMock = vi.hoisted(() => vi.fn())

// The channel transport the module hands its ChannelManager, and the Connect
// transport beneath the hub client that the channel transport calls.
const seams = vi.hoisted(() => ({
  channelTransport: undefined as unknown,
  channelOpts: undefined as unknown,
  unary: vi.fn(),
  readPin: vi.fn<typeof import('~/lib/keyPinStore')['readWorkerKeyPin']>(),
  ordinaryOpen: vi.fn(),
  reviewOpen: vi.fn(),
  firstContactOpen: vi.fn(),
}))

function trustScope(userId: string, generation: number, signal = new AbortController().signal): WorkerTrustScope {
  return {
    userId,
    storageAccount: storageAccountFor(TEST_HUB, userId),
    generation,
    signal,
  }
}

vi.mock('~/lib/channel', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/channel')>()
  return {
    ...actual,
    ChannelManager: class {
      callWorker = callWorkerMock
      openChannel = seams.ordinaryOpen
      openChannelForKeyReview = seams.reviewOpen
      openChannelForFirstContactReview = seams.firstContactOpen
      setConfirmKeyPin = () => () => {}
      readonly captureOpenScope: () => ReturnType<InstanceType<typeof actual.ChannelManager>['captureOpenScope']>

      constructor(transport: ChannelTransport, opts: ChannelManagerOpts) {
        const manager = new actual.ChannelManager(transport, { ...opts, installWakeListener: false })
        this.captureOpenScope = () => manager.captureOpenScope()
        seams.channelTransport = transport
        seams.channelOpts = opts
      }
    },
  }
})

vi.mock('~/lib/keyPinStore', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/keyPinStore')>(),
  readWorkerKeyPin: seams.readPin,
}))

vi.mock('~/api/transport', () => ({
  workspaceBootstrapTimeoutMs: () => 60000,
  channelTransport: { unary: seams.unary },
  apiLoadingTimeoutMs: () => 30_000,
}))

// Replace the bridge's relay operations. The real isTauriApp still chooses
// the transport from the test's Tauri flag.
const bridgeMocks = vi.hoisted(() => ({
  openChannelRelay: vi.fn<() => Promise<boolean>>(),
  closeChannelRelay: vi.fn<() => Promise<void>>(),
  sendChannelMessage: vi.fn(),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    platformBridge: {
      ...actual.platformBridge,
      openChannelRelay: bridgeMocks.openChannelRelay,
      closeChannelRelay: bridgeMocks.closeChannelRelay,
      sendChannelMessage: bridgeMocks.sendChannelMessage,
    },
  }
})

function unavailable() {
  return new ChannelError('rpc', 'provider scan did not finish; retry', { code: Code.Unavailable })
}

beforeEach(() => {
  callWorkerMock.mockReset()
  seams.readPin.mockReset()
  seams.ordinaryOpen.mockReset()
  seams.reviewOpen.mockReset()
  seams.firstContactOpen.mockReset()
  vi.useRealTimers()
})

describe('callWorker retries an Unavailable reply', () => {
  it('returns the first Unavailable reply when the caller turns the retry off', async () => {
    const { workerGit } = await import('./workerRpc')
    const refusal = unavailable()
    callWorkerMock.mockRejectedValueOnce(refusal).mockResolvedValue({})
    await expect(workerGit.removeReviewedWorktree('w-1', { path: '/wt' }, { retryUnavailable: false })).rejects.toBe(refusal)
    expect(callWorkerMock).toHaveBeenCalledOnce()
  })

  it.each([
    'unavailable',
    'account',
    'capability',
    'login',
    'gateway',
    'unhydrated',
  ])('checks the actual replacement client after channel setup for %s', async (mode) => {
    const { restartFixture, observation, receipt, recoveryFor } = await import('~/components/shell/agentRestart.test-support')
    const f = restartFixture(mode === 'gateway'
      ? AgentProvider.HERMES
      : AgentProvider.CODEX)
    const loading = deferred<void>()
    const release = deferred<void>()
    const delivered = vi.fn()
    const channel = new AbortController().signal
    let inspections = 0
    callWorkerMock.mockImplementation(async (worker, method, req, opts) => {
      if (method === WorkerAgentService.method.inspectAgentRestart) {
        inspections++
        return {
          snapshot: observation(req.agentId),
        }
      }
      if (method === WorkerSystemService.method.reviewHermesGatewayRestart) {
        opts.assertBeforeSend(channel)
        return receipt(worker, req.candidateAgentIds)
      }
      if (method === WorkerAgentInputService.method.listAgentInputRecoveries) {
        return {
          targets: worker === 'a'
            ? [
                {
                  agentId: '0',
                  recovery: recoveryFor('0'),
                },
              ]
            : [],
        }
      }
      loading.resolve()
      await release.promise
      opts.assertBeforeSend(channel)
      delivered(method)
      throw unavailable()
    })
    if (mode === 'unhydrated')
      f.patch('1', { agentProvider: undefined, supportsAgentRestart: undefined })
    const review = f.open(mode === 'login'
      ? 'login'
      : mode === 'gateway'
        ? 'gateway'
        : 'process')
    if (mode === 'unhydrated')
      review.chooseScope('worker')
    await vi.waitFor(() => expect(review.check('all').checking).toBe(false))
    if (mode === 'unhydrated') {
      for (const target of review.selected()) {
        if (target.kind === 'process' && target.placement.agentId !== '1')
          review.toggle(target.key)
      }
    }
    const pending = review.submit()
    await loading.promise
    if (mode === 'account')
      f.account.abort()
    if (mode === 'capability' || mode === 'unhydrated') {
      f.patch(mode === 'capability'
        ? '0'
        : '1', { supportsAgentRestart: false })
    }
    if (mode === 'login')
      f.setPendingMove(true)
    if (mode === 'gateway')
      f.setOwner(false)
    release.resolve()
    await pending
    expect(delivered).toHaveBeenCalledTimes(mode === 'unavailable'
      ? 1
      : 0)
    if (mode === 'unavailable')
      expect(review.results()[0]?.status).toBe('unconfirmed')
    if (mode === 'unhydrated')
      expect(inspections).toBe(7)
    if (mode === 'account')
      expect(review.results()).toEqual([])
  })

  it('attempts a recovery mutation once after an Unavailable reply', async () => {
    const { createAgentInputRecoveryOperations } = await import('~/components/shell/agentInputRecoveryOperations')
    const { createAgentInputQueueStore } = await import('~/stores/agentInputQueue.store')
    const tab = {
      id: 'a',
      type: TabType.AGENT,
      workerId: 'w-1',
      workspaceId: 'ws',
    } as const
    const operations = createAgentInputRecoveryOperations({
      view: {
        getAgentTab: () => tab,
      },
      workerName: id => id,
      store: createAgentInputQueueStore(),
    })
    const target = operations.captureTarget(tab.id, create(AgentInputProcessRecoverySchema, {
      agentProvider: AgentProvider.CODEX,
      agentSessionId: 's',
      processInstanceId: 'p',
      outputGeneration: 1n,
    }))
    callWorkerMock.mockImplementationOnce(async (_worker, _method, _request, options) => {
      options.assertBeforeSend(new AbortController().signal)
      throw unavailable()
    })
    expect(await operations.recoverTargets([target], {
      signal: new AbortController().signal,
      current: () => true,
    })).toMatchObject([
      { status: 'unconfirmed' },
    ])
    expect(callWorkerMock).toHaveBeenCalledOnce()
  })

  it.each([
    'reviewHermesGatewayRestart',
    'restartHermesGateway',
    'reviewWorkerLifecycle',
    'applyWorkerLifecycle',
    'stageSshWorkerRefresh',
    'discardSshWorkerRefresh',
    'applySshWorkerLifecycle',
  ] as const)('forwards the channel lifetime and disables retry for %s', async (method) => {
    const { workerSystem } = await import('./workerRpc')
    const lifetime = new AbortController().signal
    const assertBeforeSend = vi.fn()
    callWorkerMock.mockImplementation(async (_id, _method, _req, opts) => {
      opts.assertBeforeSend(lifetime)
      throw unavailable()
    })
    const options = {
      retryUnavailable: false,
      assertBeforeSend,
      existingOnly: true,
      waitWhileConnected: true,
      signal: new AbortController().signal,
      requiredPin: {
        pin: { firstSeen: 1, publicKeyHex: 'ab' },
        removalRevision: 4,
      },
    }
    await expect(workerSystem[method]('w-1', {}, options)).rejects.toMatchObject({ code: Code.Unavailable })
    expect(callWorkerMock.mock.calls[0]?.[1]).toBe(WorkerSystemService.method[method])
    expect(callWorkerMock.mock.calls[0]?.[3]).toBe(options)
    expect(callWorkerMock).toHaveBeenCalledOnce()
    expect(assertBeforeSend).toHaveBeenCalledExactlyOnceWith(lifetime)
  })

  it.each([
    'reviewWorkerLifecycle',
    'applyWorkerLifecycle',
    'stageSshWorkerRefresh',
    'discardSshWorkerRefresh',
    'applySshWorkerLifecycle',
  ] as const)('does not retry %s after the caller aborts', async (method) => {
    const { workerSystem } = await import('./workerRpc')
    const abort = new AbortController()
    const sent = deferred<void>()
    callWorkerMock.mockImplementation(async (_, __, ___, opts) => {
      sent.resolve()
      await new Promise<void>(resolve => opts.signal.addEventListener('abort', resolve, { once: true }))
      throw unavailable()
    })
    const pending = workerSystem[method]('w-1', {}, { signal: abort.signal })
    await sent.promise
    abort.abort()
    await expect(pending).rejects.toThrow('provider scan did not finish; retry')
    expect(callWorkerMock).toHaveBeenCalledOnce()
    expect(callWorkerMock.mock.calls[0]?.[1]).toBe(WorkerSystemService.method[method])
  })

  it('passes the synchronous send guard to the channel manager', async () => {
    const { workerSshHost } = await import('./workerRpc')
    const assertBeforeSend = vi.fn()
    callWorkerMock.mockResolvedValueOnce({})
    await workerSshHost.connectSshHost('gw', { id: 'h' }, { assertBeforeSend })
    expect(callWorkerMock.mock.calls[0]?.[3]).toMatchObject({ assertBeforeSend })
  })

  it('passes waitWhileConnected to the channel manager', async () => {
    const { workerGit } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})
    await workerGit.removeReviewedWorktree('w-1', { path: '/wt' }, { waitWhileConnected: true })
    expect(callWorkerMock).toHaveBeenCalledExactlyOnceWith('w-1', WorkerGitService.method.removeReviewedWorktree, { path: '/wt' }, { waitWhileConnected: true }, expect.anything())
  })

  // The worker declares Unavailable as "the caller should retry": an
  // incomplete provider scan, a subagent registry that is not loaded, and
  // a steering message that arrives too early all answer with it. Handling
  // it in the layer that knows the code covers every one of those sites.
  it('retries and returns the later answer', async () => {
    vi.useFakeTimers()
    const { workerAgent } = await import('./workerRpc')
    callWorkerMock
      .mockRejectedValueOnce(unavailable())
      .mockResolvedValueOnce({
        providers: [
          {
            provider: 1,
            permissionPresets: [
              { kind: 1, options: {} },
            ],
          },
        ],
      })

    const p = workerAgent.listAvailableProviders('w-1')
    await vi.advanceTimersByTimeAsync(200)
    await expect(p).resolves.toEqual({
      providers: [
        {
          provider: 1,
          permissionPresets: [
            { kind: 1, options: {} },
          ],
        },
      ],
    })
    expect(callWorkerMock).toHaveBeenCalledTimes(2)
  })

  it('does not retry the original request after its identity retires during backoff', async () => {
    vi.useFakeTimers()
    const { workerAgent, setExpectedUserId } = await import('./workerRpc')
    const outgoing = new AbortController()
    let scope = trustScope('user-a', 1, outgoing.signal)
    const dispose = setExpectedUserId(() => scope)
    try {
      callWorkerMock.mockRejectedValueOnce(unavailable()).mockResolvedValueOnce({})
      const call = workerAgent.listAvailableProviders('worker')
      const outcome = call.then(() => 'returned', (err: unknown) => err)
      await vi.advanceTimersByTimeAsync(0)

      outgoing.abort()
      scope = trustScope('user-b', 2)
      await vi.advanceTimersByTimeAsync(200)
      expect(await outcome).toMatchObject({ name: 'AbortError' })
      expect(callWorkerMock).toHaveBeenCalledTimes(1)
    }
    finally {
      dispose()
    }
  })

  it('gives up after the budget and rejects with the last error', async () => {
    vi.useFakeTimers()
    const { workerAgent, UNAVAILABLE_MAX_RETRIES } = await import('./workerRpc')
    const err = unavailable()
    callWorkerMock.mockRejectedValue(err)

    const p = workerAgent.listAvailableProviders('w-1')
    const settled = expect(p).rejects.toBe(err)
    await vi.advanceTimersByTimeAsync(200 + 400 + 800)
    await settled
    expect(callWorkerMock).toHaveBeenCalledTimes(UNAVAILABLE_MAX_RETRIES + 1)
  })

  // `source` separates the worker's own refusal from a transport failure
  // that happens to carry the same numeric code. Only the former means
  // "ask again"; retrying the latter would hide a dead connection.
  it('does not retry a transport failure with the same code', async () => {
    const { workerAgent } = await import('./workerRpc')
    const err = new ChannelError('transport', 'socket closed', { code: Code.Unavailable })
    callWorkerMock.mockRejectedValue(err)

    await expect(workerAgent.listAvailableProviders('w-1')).rejects.toBe(err)
    expect(callWorkerMock).toHaveBeenCalledTimes(1)
  })

  it('does not retry a different code', async () => {
    const { workerAgent } = await import('./workerRpc')
    const err = new ChannelError('rpc', 'no', { code: Code.FailedPrecondition })
    callWorkerMock.mockRejectedValue(err)

    await expect(workerAgent.listAvailableProviders('w-1')).rejects.toBe(err)
    expect(callWorkerMock).toHaveBeenCalledTimes(1)
  })

  it('stops immediately when the caller aborts', async () => {
    vi.useFakeTimers()
    const { workerAgent } = await import('./workerRpc')
    callWorkerMock.mockRejectedValue(unavailable())
    const abort = new AbortController()

    const p = workerAgent.listAvailableProviders('w-1', {}, { signal: abort.signal })
    // The abort ends the backoff, so the call rejects with the abort and not with the Unavailable reply.
    const settled = expect(p).rejects.toMatchObject({ name: 'AbortError' })
    // Let the first attempt fail, so that its backoff timer is the one pending timer.
    await vi.advanceTimersByTimeAsync(0)
    expect(vi.getTimerCount()).toBe(1)
    // Abort mid-backoff: the pending delay must not outlive the caller.
    abort.abort()
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(2000)
    await settled
    expect(callWorkerMock).toHaveBeenCalledTimes(1)
  })

  // The other abort path: the caller aborts while the attempt is in flight. The check before the backoff then
  // rethrows the reply of the attempt, and no backoff starts.
  it('rethrows the reply without a backoff when the caller aborts during the attempt', async () => {
    vi.useFakeTimers()
    const { workerAgent } = await import('./workerRpc')
    const err = unavailable()
    callWorkerMock.mockRejectedValue(err)
    const abort = new AbortController()

    const p = workerAgent.listAvailableProviders('w-1', {}, { signal: abort.signal })
    abort.abort()
    await expect(p).rejects.toBe(err)
    expect(vi.getTimerCount()).toBe(0)
    expect(callWorkerMock).toHaveBeenCalledTimes(1)
  })

  it('makes exactly one call when the first attempt succeeds', async () => {
    const { workerAgent } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({ providers: [] })

    await expect(workerAgent.listAvailableProviders('w-1')).resolves.toEqual({ providers: [] })
    expect(callWorkerMock).toHaveBeenCalledTimes(1)
  })
})

function isService(value: unknown): value is DescService {
  return typeof value === 'object' && value !== null && 'kind' in value && value.kind === 'service'
}

describe('worker service clients', () => {
  async function clientsByService(): Promise<ReadonlyArray<[string, DescService, Record<string, unknown>]>> {
    const { workerAgent, workerAgentInput, workerArtifact, workerAutomation, workerBrowser, workerComputer, workerDevelopment, workerFile, workerGit, workerMemory, workerNotificationChannel, workerPrivate, workerSearch, workerSshHost, workerSystem, workerTab, workerTerminal } = await import('./workerRpc')
    return [
      ['workerAgent', WorkerAgentService, workerAgent],
      ['workerAgentInput', WorkerAgentInputService, workerAgentInput],
      ['workerArtifact', WorkerArtifactService, workerArtifact],
      ['workerAutomation', WorkerAutomationService, workerAutomation],
      ['workerBrowser', WorkerBrowserService, workerBrowser],
      ['workerComputer', WorkerComputerService, workerComputer],
      ['workerDevelopment', WorkerDevelopmentService, workerDevelopment],
      ['workerFile', WorkerFileService, workerFile],
      ['workerGit', WorkerGitService, workerGit],
      ['workerMemory', WorkerMemoryService, workerMemory],
      ['workerNotificationChannel', WorkerNotificationChannelService, workerNotificationChannel],
      ['workerPrivate', WorkerPrivateService, workerPrivate],
      ['workerSearch', WorkerSearchService, workerSearch],
      ['workerSshHost', SshHostService, workerSshHost],
      ['workerSystem', WorkerSystemService, workerSystem],
      ['workerTab', WorkerTabService, workerTab],
      ['workerTerminal', WorkerTerminalService, workerTerminal],
    ]
  }

  // A method that pairs its name with another method's descriptor sends a
  // request the worker decodes as the wrong message. Each client method carries
  // the local name of its method, so the table derives itself.
  it('routes each method to its own descriptor, through callWorker', async () => {
    const routed: string[] = []
    for (const [name, service, client] of await clientsByService()) {
      for (const method of service.methods) {
        const call = client[method.localName]
        if (method.methodKind !== 'unary')
          continue
        callWorkerMock.mockReset()
        seams.readPin.mockReset()
        seams.ordinaryOpen.mockReset()
        seams.reviewOpen.mockReset().mockResolvedValue({})
        await (call as (workerId: string, req: object) => Promise<unknown>)('w-1', {})
        expect(callWorkerMock, `${name}.${method.localName}`).toHaveBeenCalledExactlyOnceWith('w-1', method, {}, undefined, expect.anything())
        routed.push(method.localName)
      }
    }
    expect(routed).toEqual(expect.arrayContaining([
      'closeTab',
      'cleanupWorkspace',
      'renameTerminal',
      'getWorkerSystemInfo',
      'listFilesystemRoots',
      'getTabPayload',
      'registerTabPayload',
    ]))
  })

  it('holds the unary methods of its service and no other', async () => {
    for (const [name, service, client] of await clientsByService()) {
      expect(Object.keys(client).sort(), name).toEqual(
        service.methods.filter(method => method.methodKind === 'unary').map(method => method.localName).sort(),
      )
    }
  })

  // A new worker service must get a client, or no browser code can call it. A
  // stream-only service has no unary method to offer, and watchEventsViaChannel
  // serves the one that exists. The Go tunnel client of the desktop app is the
  // only caller of WorkerTunnelService, so that service has no browser client.
  it('covers every worker-hosted service that declares a unary method, except the tunnel', async () => {
    const generated = Object.values(import.meta.glob('~/generated/proto/leapmux/v1/*_pb.ts', { eager: true }))
    const services = generated.flatMap(module => Object.values(module as Record<string, unknown>)).filter(isService)
    expect(services.length, 'the glob must reach the generated services').toBeGreaterThan(0)
    const callable = services.filter(service => getOption(service, host) === ServiceHost.WORKER
      && service.typeName !== 'leapmux.v1.WorkerTunnelService'
      && service.methods.some(method => method.methodKind === 'unary'))

    const covered = (await clientsByService()).map(([, service]) => service.typeName)

    expect(callable.map(service => service.typeName).sort()).toEqual(covered.sort())
  })

  // A caller hands a method on as a plain function, as agentInputQueueOperations
  // does, so a method must not rely on `this`.
  it('keeps a method working when a caller detaches it from the client', async () => {
    const { workerFile } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})
    const { statFile } = workerFile

    await statFile('w-1', { path: '/repo' })

    expect(callWorkerMock).toHaveBeenCalledWith('w-1', WorkerFileService.method.statFile, { path: '/repo' }, undefined, expect.anything())
  })

  // Each method is an own property, so a test can spread a client into a mock.
  it('spreads into a plain object that holds every method', async () => {
    const { workerGit } = await import('./workerRpc')

    expect({ ...workerGit }).toEqual(workerGit)
  })

  it('passes the request of a closeTab through unchanged', async () => {
    const { workerTab } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})
    const request = {
      tab: { tabType: TabType.AGENT, tabId: 't-1' },
    }

    await workerTab.closeTab('w-1', request)

    expect(callWorkerMock).toHaveBeenCalledWith('w-1', WorkerTabService.method.closeTab, request, undefined, expect.anything())
  })

  it('returns the response of callWorker', async () => {
    const { workerFile } = await import('./workerRpc')
    const response = { entries: [] }
    callWorkerMock.mockResolvedValue(response)

    await expect(workerFile.statFile('w-1', { path: '/repo' })).resolves.toBe(response)
  })

  // Opening an agent starts a process, so it waits as long as the loading UI.
  // That is the default timeout of the channel manager, so the client sets none
  // of its own.
  it('gives openAgent the loading timeout through the manager default', async () => {
    const { workerAgent } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})

    await workerAgent.openAgent('w-1', {})

    expect(callWorkerMock).toHaveBeenCalledWith('w-1', WorkerAgentService.method.openAgent, {}, undefined, expect.anything())
    expect((seams.channelOpts as { rpcTimeoutFn: () => number }).rpcTimeoutFn()).toBe(30_000)
  })

  // The keys of every channel live in the channel session worker, never on the
  // page's own thread.
  it('gives the manager the spawn of the channel session worker', async () => {
    await import('./workerRpc')
    const { spawnChannelSessionWorker } = await import('~/lib/channelSessionClient')

    expect((seams.channelOpts as { spawnSessionWorker: unknown }).spawnSessionWorker).toBe(spawnChannelSessionWorker)
  })

  // Every method takes the same options, so a caller can stop any call.
  it('passes the abort signal and the timeout of any method through', async () => {
    const { workerFile } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})
    const signal = new AbortController().signal

    await workerFile.statFile('w-1', { path: '/repo' }, { signal, timeoutMs: 5_000 })

    expect(callWorkerMock).toHaveBeenCalledWith('w-1', WorkerFileService.method.statFile, { path: '/repo' }, { signal, timeoutMs: 5_000 }, expect.anything())
  })

  it('sends an empty request for a method whose request has no field', async () => {
    const { workerAgent, workerFile, workerSystem, workerTerminal } = await import('./workerRpc')
    callWorkerMock.mockResolvedValue({})
    const signal = new AbortController().signal

    await workerSystem.getWorkerSystemInfo('w-1')
    await workerFile.listFilesystemRoots('w-1')
    await workerTerminal.listAvailableShells('w-1')
    await workerAgent.listAvailableProviders('w-1', {}, { signal })
    await workerAgent.listAvailableProviders('w-1', undefined, { signal })

    expect(callWorkerMock.mock.calls).toEqual([
      [
        'w-1',
        WorkerSystemService.method.getWorkerSystemInfo,
        {},
        undefined,
        expect.anything(),
      ],
      [
        'w-1',
        WorkerFileService.method.listFilesystemRoots,
        {},
        undefined,
        expect.anything(),
      ],
      [
        'w-1',
        WorkerTerminalService.method.listAvailableShells,
        {},
        undefined,
        expect.anything(),
      ],
      [
        'w-1',
        WorkerAgentService.method.listAvailableProviders,
        {},
        { signal },
        expect.anything(),
      ],
      [
        'w-1',
        WorkerAgentService.method.listAvailableProviders,
        {},
        { signal },
        expect.anything(),
      ],
    ])
  })

  // `bun run typecheck` checks these lines: an unused @ts-expect-error fails the
  // compile, so each line below proves that the compiler refuses the call.
  describe('the mapped type', () => {
    it('refuses a streaming method', async () => {
      const { workerPrivate } = await import('./workerRpc')

      // @ts-expect-error A stream has a handle, so it is no client method.
      expect(workerPrivate.watchWorkerPrivateEvents).toBeUndefined()
    })

    it('refuses an unknown request field', async () => {
      const { workerFile } = await import('./workerRpc')
      callWorkerMock.mockResolvedValue({})

      // @ts-expect-error StatFileRequest has no such field.
      await workerFile.statFile('w-1', { path: '/repo', noSuchField: true })
    })

    it('refuses an option in the place of the request of a request-less method', async () => {
      const { workerAgent } = await import('./workerRpc')
      callWorkerMock.mockResolvedValue({})

      // @ts-expect-error The options come third, so `signal` is an unknown request field.
      await workerAgent.listAvailableProviders('w-1', { signal: new AbortController().signal })
    })

    it('requires the request of a method whose request has a field', async () => {
      const { workerFile } = await import('./workerRpc')
      callWorkerMock.mockResolvedValue({})

      // @ts-expect-error StatFileRequest has fields, so the request is required.
      await workerFile.statFile('w-1')

      expect(callWorkerMock).toHaveBeenCalledWith('w-1', WorkerFileService.method.statFile, {}, undefined, expect.anything())
    })

    it('types the response from the descriptor', async () => {
      const { workerSystem } = await import('./workerRpc')
      callWorkerMock.mockResolvedValue({ name: 'host' })

      const response = await workerSystem.getWorkerSystemInfo('w-1')

      // @ts-expect-error GetWorkerSystemInfoResponse has no such field.
      expect(response.noSuchField).toBeUndefined()
      expect(response.name).toBe('host')
    })
  })
})

describe('the browser channel transport', () => {
  async function channelTransport(): Promise<ChannelTransport> {
    await import('./workerRpc')
    if (seams.channelTransport === undefined)
      throw new Error('The module must hand its ChannelManager a transport.')
    return seams.channelTransport as ChannelTransport
  }

  function handshakeReply(init: MessageInitShape<typeof GetWorkerHandshakeParamsResponseSchema>) {
    return {
      message: create(GetWorkerHandshakeParamsResponseSchema, init),
      header: new Headers(),
      trailer: new Headers(),
    }
  }

  beforeEach(() => {
    seams.unary.mockReset()
  })

  /** A key set of the sizes the handshake takes, each key filled with one byte value. */
  function validKeys() {
    return {
      p521: testWorkerKeyBundle(1).p521PublicKey,
      mlkem: new Uint8Array(MLKEM_PUBLIC_KEY_SIZE).fill(2),
      slhdsa: new Uint8Array(SLHDSA_PUBLIC_KEY_SIZE).fill(3),
    }
  }

  // The hub reports one WorkerPublicKeys message from the worker's hello.
  it('reads the worker keys from the nested key message', async () => {
    const transport = await channelTransport()
    const keys = validKeys()
    seams.unary.mockResolvedValueOnce(handshakeReply({
      keys,
      encryptionMode: EncryptionMode.POST_QUANTUM,
    }))

    await expect(transport.getWorkerHandshakeParams('w-1')).resolves.toEqual({
      keys: {
        p521PublicKey: keys.p521,
        mlkemPublicKey: keys.mlkem,
        slhdsaPublicKey: keys.slhdsa,
      },
      encryptionMode: EncryptionMode.POST_QUANTUM,
    })
    expect(seams.unary.mock.calls[0]?.[0]?.name).toBe('GetWorkerHandshakeParams')
    expect(seams.unary.mock.calls[0]?.[4]).toMatchObject({ workerId: 'w-1' })
  })

  it.each([0, 100])('refuses unsupported encryption mode %i with valid public keys', async (encryptionMode) => {
    const transport = await channelTransport()
    seams.unary.mockResolvedValueOnce(handshakeReply({
      keys: validKeys(),
      encryptionMode: encryptionMode as EncryptionMode,
    }))

    await expect(transport.getWorkerHandshakeParams('w-1')).rejects.toThrow(/encryption mode/i)
  })

  // An absent key set used to become three empty keys. The pin store then
  // compared an empty fingerprint with the pin, and a pinned worker showed a
  // "key differs" prompt with a zero-byte fingerprint; accepting it started a
  // handshake with an empty P-521 key.
  it('refuses a reply that carries no key message, before any pin decision', async () => {
    const transport = await channelTransport()
    seams.unary.mockResolvedValueOnce(handshakeReply({
      encryptionMode: EncryptionMode.POST_QUANTUM,
    }))

    const refusal = await transport.getWorkerHandshakeParams('w-1').catch((err: unknown) => err)

    expect(refusal).toBeInstanceOf(ChannelError)
    expect((refusal as ChannelError).message).toBe('open channel: the hub sent no public keys for worker w-1')
    expect((refusal as ChannelError).disconnected, 'a malformed reply is not a dropped link').toBe(false)
  })

  for (const [name, key, size] of [
    ['P-521', 'p521', P521_PUBLIC_KEY_SIZE],
    ['ML-KEM', 'mlkem', MLKEM_PUBLIC_KEY_SIZE],
    ['SLH-DSA', 'slhdsa', SLHDSA_PUBLIC_KEY_SIZE],
  ] as const) {
    for (const [shape, length] of [
      ['an empty', 0],
      ['a short', size - 1],
      ['a long', size + 1],
    ] as const) {
      it(`refuses ${shape} ${name} key`, async () => {
        const transport = await channelTransport()
        seams.unary.mockResolvedValueOnce(handshakeReply({
          keys: {
            ...validKeys(),
            [key]: new Uint8Array(length),
          },
          encryptionMode: EncryptionMode.POST_QUANTUM,
        }))

        const refusal = await transport.getWorkerHandshakeParams('w-1').catch((err: unknown) => err)

        expect(refusal).toBeInstanceOf(ChannelError)
        expect((refusal as ChannelError).message).toBe(`open channel: the ${name} public key that the hub sent for worker w-1 is ${length} bytes, not ${size}`)
      })
    }
  }
})
describe('BrowserChannelTransport createWebSocket', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    bridgeMocks.openChannelRelay.mockReset()
    bridgeMocks.openChannelRelay.mockResolvedValue(true)
    bridgeMocks.closeChannelRelay.mockReset()
    bridgeMocks.closeChannelRelay.mockResolvedValue(undefined)
    bridgeMocks.sendChannelMessage.mockReset()
  })

  afterEach(() => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  // The webview cannot dial the Hub's channel WebSocket in the bundled
  // desktop, so under Tauri a channel socket is the sidecar's relay wrapper.
  // The scenario is the distributed desktop; the selection itself reads
  // `isTauriApp()` alone and takes no mode.
  it('returns a TauriRelayWebSocket under Tauri in distributed mode', async () => {
    await import('./workerRpc')

    const socket = (seams.channelTransport as ChannelTransport).createWebSocket(ChannelClass.CONTROL)

    expect(socket).toBeInstanceOf(TauriRelayWebSocket)
  })

  it.each([
    { channelClass: ChannelClass.CONTROL, route: WS_CHANNEL_ROUTE, subprotocol: WS_SUBPROTOCOL_CHANNEL_RELAY },
    { channelClass: ChannelClass.MEDIA, route: WS_CHANNEL_MEDIA_ROUTE, subprotocol: WS_SUBPROTOCOL_CHANNEL_MEDIA_RELAY },
  ] as const)('dials $route in a browser for the channel class $channelClass', async ({ channelClass, route, subprotocol }) => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    const dialed: Array<{ url: string, protocols: string[] }> = []
    vi.stubGlobal('WebSocket', class {
      constructor(url: string, protocols: string[]) {
        dialed.push({ url, protocols })
      }
    })
    try {
      await import('./workerRpc')

      ;(seams.channelTransport as ChannelTransport).createWebSocket(channelClass)

      expect(dialed).toHaveLength(1)
      expect(new URL(dialed[0]!.url).pathname).toBe(route)
      expect(dialed[0]!.protocols).toEqual([subprotocol])
    }
    finally {
      vi.unstubAllGlobals()
    }
  })
})

describe('resolveTunnelTrust', () => {
  const workerId = 'worker'
  const savedPin = {
    pin: { publicKeyHex: 'committed', firstSeen: 1000 },
    removalRevision: 0,
  }

  it('opens an ordinary browser channel and independently reads the committed pin on first contact', async () => {
    const { resolveTunnelTrust, setExpectedUserId } = await import('./workerRpc')
    const scope = trustScope('account', 1)
    const dispose = setExpectedUserId(() => scope)
    const proof = deferred<string>()
    const entered = deferred<void>()
    seams.readPin.mockResolvedValueOnce({ pin: null, removalRevision: 0 }).mockResolvedValueOnce(savedPin)
    seams.ordinaryOpen.mockImplementationOnce(() => {
      entered.resolve()
      return proof.promise
    })
    try {
      const trust = resolveTunnelTrust(workerId, scope)
      await entered.promise
      expect(seams.readPin).toHaveBeenCalledTimes(1)
      proof.resolve('channel-id')
      await expect(trust).resolves.toBe('committed')
      expect(seams.ordinaryOpen).toHaveBeenCalledExactlyOnceWith(workerId)
      expect(seams.readPin.mock.calls).toEqual([
        [
          workerId,
          { accountId: scope.storageAccount, signal: scope.signal },
        ],
        [
          workerId,
          { accountId: scope.storageAccount, signal: scope.signal },
        ],
      ])
    }
    finally {
      dispose()
    }
  })

  it('refuses failed pin reads and proof without a durable pin', async () => {
    const { resolveTunnelTrust, setExpectedUserId } = await import('./workerRpc')
    const scope = trustScope('account', 1)
    const dispose = setExpectedUserId(() => scope)
    try {
      seams.readPin.mockRejectedValueOnce(new Error('storage failed'))
      await expect(resolveTunnelTrust(workerId, scope)).rejects.toThrow('storage failed')
      expect(seams.ordinaryOpen).not.toHaveBeenCalled()

      seams.readPin.mockResolvedValue({ pin: null, removalRevision: 0 })
      seams.ordinaryOpen.mockResolvedValueOnce('channel-id')
      await expect(resolveTunnelTrust(workerId, scope)).rejects.toThrow('verified Worker key')
      expect(seams.ordinaryOpen).toHaveBeenCalledOnce()
    }
    finally {
      dispose()
    }
  })

  it.each([
    {
      snapshot: { pin: null, removalRevision: 1 },
      message: 'approved Worker key was removed',
    },
    {
      snapshot: {
        pin: { publicKeyHex: 'committed', firstSeen: 3000 },
        removalRevision: 1,
      },
      message: 'Verify the Worker key again',
    },
    {
      snapshot: {
        pin: { publicKeyHex: 'replacement', firstSeen: 1000 },
        removalRevision: 0,
      },
      message: 'Verify the Worker key again',
    },
  ])('refuses an approved pin that was removed or replaced, without first contact', async ({ snapshot, message }) => {
    const { refreshWorkerTrustForTunnel, resolveTunnelTrust, setExpectedUserId } = await import('./workerRpc')
    const scope = trustScope('account', 2)
    const dispose = setExpectedUserId(() => scope)
    try {
      seams.reviewOpen.mockResolvedValueOnce({ publicKeyHex: 'committed', scope, pinSnapshot: savedPin })
      const approval = await refreshWorkerTrustForTunnel(workerId, scope, undefined, 'previous')
      expect(approval).toEqual({
        workerId,
        expectedUserId: 'account',
        identityGeneration: 2,
        pinSnapshot: savedPin,
      })
      expect(seams.reviewOpen).toHaveBeenCalledExactlyOnceWith(workerId, undefined, 'previous')
      seams.readPin.mockResolvedValueOnce(savedPin).mockResolvedValueOnce(snapshot)
      await expect(resolveTunnelTrust(workerId, scope, approval)).resolves.toBe('committed')
      await expect(resolveTunnelTrust(workerId, scope, approval)).rejects.toThrow(message)
      expect(seams.ordinaryOpen).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })
})

describe('establishWorkerTrustForTunnel', () => {
  it('returns the exact pin snapshot committed by deliberate first contact', async () => {
    const { establishWorkerTrustForTunnel, setExpectedUserId } = await import('./workerRpc')
    const scope = trustScope('account', 3)
    const dispose = setExpectedUserId(() => scope)
    const pinSnapshot = {
      pin: { publicKeyHex: 'committed', firstSeen: 1000 },
      removalRevision: 4,
    }
    seams.firstContactOpen.mockResolvedValueOnce({ publicKeyHex: 'committed', scope, pinSnapshot })
    try {
      await expect(establishWorkerTrustForTunnel('worker', scope)).resolves.toEqual({
        workerId: 'worker',
        expectedUserId: 'account',
        identityGeneration: 3,
        pinSnapshot,
      })
      expect(seams.firstContactOpen).toHaveBeenCalledExactlyOnceWith('worker', undefined, undefined)
    }
    finally {
      dispose()
    }
  })

  it('rejects review data whose proven key differs from its committed pin', async () => {
    const { establishWorkerTrustForTunnel, setExpectedUserId, TunnelKeyApprovalExpiredError } = await import('./workerRpc')
    const scope = trustScope('account', 4)
    const dispose = setExpectedUserId(() => scope)
    seams.firstContactOpen.mockResolvedValueOnce({
      publicKeyHex: 'proven',
      scope,
      pinSnapshot: {
        pin: { publicKeyHex: 'different', firstSeen: 1000 },
        removalRevision: 0,
      },
    })
    try {
      await expect(establishWorkerTrustForTunnel('worker', scope)).rejects.toBeInstanceOf(TunnelKeyApprovalExpiredError)
    }
    finally {
      dispose()
    }
  })
})
