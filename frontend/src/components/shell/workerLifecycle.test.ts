import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SshErrorCode, SshHostSchema, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { GetWorkerSystemInfoResponseSchema, WorkerLaunchKind as Kind, WorkerLifecycleOutcome as Outcome, ReviewWorkerLifecycleResponseSchema, WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { ChannelManagerTestHarness, decodeWireMessage } from '~/lib/channel.test-support'
import { deferred } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { createWorkerLifecycle, lifecycleAvailability } from './workerLifecycle'

const rpc = vi.hoisted(() => ({
  getWorkerSystemInfo: vi.fn(),
  listSshHosts: vi.fn(),
  reviewWorkerLifecycle: vi.fn(),
  applyWorkerLifecycle: vi.fn(),
  stageSshWorkerRefresh: vi.fn(),
  discardSshWorkerRefresh: vi.fn(),
  applySshWorkerLifecycle: vi.fn(),
  warn: vi.fn(),
  pin: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerSystem: rpc, workerSshHost: rpc }))
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: rpc.warn,
}))
vi.mock('~/lib/keyPinStore', async original => ({
  ...await original<typeof import('~/lib/keyPinStore')>(),
  readWorkerKeyPin: rpc.pin,
}))

useTestStorage()
beforeEach(() => {
  vi.resetAllMocks()
  rpc.pin.mockResolvedValue({
    pin: { publicKeyHex: 'verified', firstSeen: 1 },
    removalRevision: 0,
  })
  vi.useFakeTimers()
})
afterEach(() => vi.useRealTimers())

function fixture(kind = Kind.FOREGROUND, gateway = new AbortController()) {
  const account = new AbortController()
  const scope: WorkerTrustScope = {
    userId: 'owner',
    signal: account.signal,
    generation: 1,
    storageAccount: storageAccountFor(TEST_HUB, 'owner'),
  }
  const workers = ['target', 'gateway'].map(id => create(WorkerSchema, { id, registeredBy: 'owner', online: true }))
  const host = create(SshHostSchema, {
    id: 'h',
    workerId: 'target',
    config: { target: 'host' },
    status: { runtimeId: 'r', generation: 1n, state: SshHostState.CONNECTED },
  })
  const target = new AbortController()
  const replacement = new AbortController()
  const operationId = '1'.repeat(32)
  const wake = vi.fn()
  const replacementInfo = { attemptId: 'new', restartOperationId: operationId }
  const controller = createWorkerLifecycle({
    account: () => scope,
    workers: () => workers,
    online: () => true,
    sshHosts: () => kind === Kind.SSH
      ? [
          { gatewayWorkerId: 'gateway', host },
        ]
      : [],
    sshActions: {
      onConnect: vi.fn(),
      onVerifyKey: vi.fn(),
    },
    local: {
      stopReviewed: vi.fn(),
      error: () => null,
      status: () => null,
      pending: () => false,
    },
    localId: () => '',
    tabs: () => [],
    renderedTabs: () => [],
    layoutState: () => null,
    tabLabel: t => t.id,
    workerName: id => id,
    workspaceName: id => id,
    wake,
  })
  rpc.getWorkerSystemInfo.mockImplementation(async (id, _, opts) => {
    const current = id === 'gateway'
      ? gateway
      : target.signal.aborted ? replacement : target
    opts.assertBeforeSend(current.signal)
    return create(GetWorkerSystemInfoResponseSchema, {
      attemptId: current === replacement
        ? replacementInfo.attemptId
        : 'old',
      restartOperationId: current === replacement
        ? replacementInfo.restartOperationId
        : '',
      launchKind: id === 'gateway'
        ? Kind.FOREGROUND
        : kind,
      sshManaged: id !== 'gateway' && kind === Kind.SSH,
      sshAvailable: true,
      sshHostsEnabled: true,
      build: { version: '1.4' },
    })
  })
  rpc.listSshHosts.mockImplementation(async (_, __, opts) => {
    opts.assertBeforeSend(gateway.signal)
    return {
      hosts: [host],
    }
  })
  rpc.reviewWorkerLifecycle.mockImplementation(async (_, __, opts) => {
    opts.assertBeforeSend(target.signal)
    return create(ReviewWorkerLifecycleResponseSchema, {
      attemptId: 'old',
      reviewId: '2'.repeat(32),
      operationId,
      validForSeconds: 60,
    })
  })
  rpc.discardSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
    opts.assertBeforeSend(gateway.signal)
    expect(opts.waitWhileConnected).toBe(true)
    expect(opts.retryUnavailable).toBe(false)
  })
  return {
    controller,
    account,
    target,
    gateway,
    wake,
    workers,
    host,
    replacementInfo,
  }
}

describe('createWorkerLifecycle', () => {
  it('explains unsupported operations for each launch owner', () => {
    for (const kind of [
      Kind.UNSPECIFIED,
      Kind.EPHEMERAL,
      Kind.COMBINED,
      Kind.PRIVILEGED,
      Kind.DESKTOP,
    ]) {
      expect(lifecycleAvailability(kind, false).stop).toBeTruthy()
      expect(lifecycleAvailability(kind, false).restart).toBeTruthy()
    }
    expect(lifecycleAvailability(Kind.CONTAINER, false).stop).toContain('container')
    expect(lifecycleAvailability(Kind.DESKTOP, true).stop).toBe('')
    for (const kind of [
      Kind.LOGIN,
      Kind.BOOT,
      Kind.FOREGROUND,
      Kind.SSH,
    ])
      expect(lifecycleAvailability(kind, false)).toEqual({ restart: '', stop: '' })
  })

  it.each([
    'mapping',
    'configuration',
    'generation',
    'pin',
  ])('refuses a changed SSH %s before sending Stop', async (change) => {
    const { controller, host, gateway } = fixture(Kind.SSH)
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return { outcome: Outcome.STOPPED }
    })
    controller.open('target', 'stop')
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe('review')
    switch (change) {
      case 'mapping':
        host.workerId = 'another'
        break
      case 'configuration':
        host.config!.target = 'other-host'
        break
      case 'generation':
        host.status!.generation++
        break
      case 'pin':
        rpc.pin.mockResolvedValue({ pin: null, removalRevision: 1 })
        break
    }
    await controller.confirm()
    expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    expect(controller.result()?.phase).toBe('stale')
    controller.reset()
  })

  it('verifies a new attempt after a lost reply without repeating the request', async () => {
    const { controller, target, wake } = fixture()
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      target.abort()
      throw new Error('lost')
    })
    controller.open('target', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe('review')
    await Promise.all([
      controller.confirm(),
      controller.confirm(),
    ])
    expect(rpc.applyWorkerLifecycle).toHaveBeenCalledOnce()
    expect(wake).toHaveBeenCalledExactlyOnceWith('target')
    expect(controller.result()?.phase).toBe('result')
    controller.reset()
  })

  it('never reports a restart when the old channel remains live', async () => {
    const { controller, target, wake } = fixture()
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      return { outcome: Outcome.ACCEPTED }
    })
    controller.open('target', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    const pending = controller.confirm()
    await vi.advanceTimersByTimeAsync(240000)
    await pending
    expect(controller.result()?.phase).toBe('unconfirmed')
    expect(wake).not.toHaveBeenCalled()
    expect(rpc.applyWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })

  it('rechecks a refused receipt only on demand and requires another confirmation', async () => {
    const { controller, target } = fixture()
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      return { outcome: Outcome.STALE }
    })
    controller.open('target', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    await controller.confirm()
    expect(controller.result()?.phase).toBe('stale')
    await controller.confirm()
    expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledOnce()
    controller.checkAgain()
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledTimes(2)
    expect(controller.result()?.phase).toBe('review')
    expect(rpc.applyWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })

  it('discards an expired review and refuses a stale account', async () => {
    const { controller, account } = fixture()
    controller.open('target', 'stop')
    await vi.advanceTimersByTimeAsync(60001)
    expect(controller.result()?.phase).toBe('stale')
    await controller.confirm()
    account.abort()
    expect(controller.row('target', () => null)).toBeUndefined()
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it.each([
    'cancel',
    'expiry',
    'timeout',
    'loss',
    'success',
  ])('keeps the Stage deadline independent of review on %s', async (scenario) => {
    const { controller, gateway, target, wake } = fixture(Kind.SSH)
    const stage = deferred<{ build: { version: string } }>()
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      expect(opts.waitWhileConnected).toBe(true)
      opts.signal.addEventListener('abort', () => stage.reject(new Error('cancelled')), { once: true })
      return stage.promise
    })
    controller.open('target', 'restart', true)
    await vi.advanceTimersByTimeAsync(90000)
    expect(controller.result()?.phase).toBe('staging')
    expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
    const id = rpc.stageSshWorkerRefresh.mock.calls[0]?.[1].stageId
    expect(id).toMatch(/^0000000000000001[0-9a-f]{16}$/)
    if (scenario === 'timeout') {
      await vi.advanceTimersByTimeAsync(570000)
    }
    else if (scenario === 'cancel' || scenario === 'loss') {
      if (scenario === 'loss')
        gateway.abort()
      controller.dismiss()
      await vi.advanceTimersByTimeAsync(0)
    }
    else {
      stage.resolve({
        build: { version: '1.2' },
      })
      await vi.advanceTimersByTimeAsync(0)
      expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledOnce()
      expect(controller.result()?.phase).toBe('review')
      if (scenario === 'expiry') {
        await vi.advanceTimersByTimeAsync(60000)
      }
      else {
        rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
          opts.assertBeforeSend(gateway.signal)
          target.abort()
          return { outcome: Outcome.ACCEPTED, replacementAttemptId: 'new' }
        })
        await controller.confirm()
        expect(rpc.applySshWorkerLifecycle.mock.calls[0]?.[1]).toMatchObject({
          stageId: id,
          refreshBuild: { version: '1.2' },
        })
        expect(wake).toHaveBeenCalledOnce()
      }
    }
    controller.reset()
    if (scenario === 'success' || scenario === 'loss')
      expect(rpc.discardSshWorkerRefresh).not.toHaveBeenCalled()
    else
      expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledExactlyOnceWith('gateway', { hostId: 'h', stageId: id }, expect.objectContaining({ existingOnly: true }))
    if (scenario === 'loss')
      expect(rpc.warn).toHaveBeenCalledOnce()
    if (scenario !== 'success')
      expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
  })

  it('starts a fresh review only after the encrypted gateway finishes the long transfer', async () => {
    vi.useRealTimers()
    const h = new ChannelManagerTestHarness()
    h.setup()
    try {
      const channelId = await h.openTestChannel('gateway')
      const { readWorkerKeyPin } = await vi.importActual<typeof import('~/lib/keyPinStore')>('~/lib/keyPinStore')
      const pin = await readWorkerKeyPin('gateway')
      rpc.pin.mockResolvedValue(pin)
      const method = WorkerSystemService.method.stageSshWorkerRefresh
      const gate = new AbortController()
      const { controller } = fixture(Kind.SSH, gate)
      const dispatched = deferred<void>()
      rpc.stageSshWorkerRefresh.mockImplementation((id, request, options) => {
        return h.mgr.callWorker(id, method, request, {
          ...options,
          assertBeforeSend(lifetime) {
            lifetime.addEventListener('abort', () => gate.abort(), { once: true })
            options.assertBeforeSend(gate.signal)
            dispatched.resolve()
          },
        })
      })
      vi.useFakeTimers({
        toFake: ['clearTimeout', 'setTimeout', 'Date'],
      })
      controller.open('target', 'restart', true)
      await dispatched.promise
      await h.settle()
      const frame = decodeWireMessage(h.mockWs.sent.at(-1)!)
      await vi.advanceTimersByTimeAsync(90000)
      expect(controller.result()?.phase).toBe('staging')
      expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
      await h.sendResponseFromWorker(channelId, Number(frame.correlationId), toBinary(method.output, create(method.output, {
        build: { version: '1.0.0' },
      })))
      await vi.advanceTimersByTimeAsync(0)
      expect(controller.result()?.phase).toBe('review')
      expect(rpc.stageSshWorkerRefresh).toHaveBeenCalledOnce()
      expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledOnce()
      expect(controller.result()?.selection.review?.expires).toBe(Date.now() + 60000)
      controller.reset()
    }
    finally {
      h.teardown()
    }
  })

  it.each([
    'duplicate',
    'unknown',
    'negative',
    'overflow',
    'large',
  ])('checks a %s inventory before allowing confirmation', async (scenario) => {
    const { controller, target } = fixture()
    rpc.reviewWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      const tabs = Array.from({
        length: scenario === 'large'
          ? 2000
          : 2,
      }, (_, i) => ({
        tab: {
          tabType: TabType.TERMINAL,
          tabId: scenario === 'duplicate'
            ? 'same'
            : String(i),
        },
      }))
      const receipt = create(ReviewWorkerLifecycleResponseSchema, {
        attemptId: 'old',
        reviewId: '2'.repeat(32),
        operationId: '3'.repeat(32),
        validForSeconds: 60,
        tabs,
      })
      const tab = receipt.tabs[0]!
      if (scenario === 'negative')
        tab.terminalProcesses = -1
      if (scenario === 'overflow')
        tab.terminalProcesses = 2 ** 32
      if (scenario === 'unknown')
        tab.tab!.tabType = 999 as TabType
      return receipt
    })
    controller.open('target', 'stop')
    await vi.advanceTimersByTimeAsync(0)
    if (scenario === 'large') {
      const tabs = controller.result()?.selection.review?.tabs
      expect(tabs).toHaveLength(2000)
      expect(tabs?.[0]?.workspace).toBe('Other activity on this Worker')
    }
    else {
      expect(controller.result()?.phase).toBe('stale')
      await controller.confirm()
    }
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it.each(['attemptId', 'restartOperationId'] as const)('does not accept a new channel with the wrong %s', async (field) => {
    const { controller, target, wake, replacementInfo } = fixture()
    replacementInfo[field] = field === 'attemptId'
      ? 'old'
      : '9'.repeat(32)
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      target.abort()
      return { outcome: Outcome.ACCEPTED }
    })
    controller.open('target', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    const pending = controller.confirm()
    await vi.advanceTimersByTimeAsync(240001)
    await pending
    expect(controller.result()?.phase).toBe('unconfirmed')
    expect(wake).not.toHaveBeenCalled()
    replacementInfo.attemptId = 'new'
    replacementInfo.restartOperationId = '1'.repeat(32)
    await controller.checkStatus()
    expect(controller.result()?.phase).toBe('result')
    expect(wake).toHaveBeenCalledOnce()
    expect(rpc.applyWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })

  it.each(['slow', 'lost', 'timeout'])('uses an independent cleanup deadline when removal is %s', async (scenario) => {
    const { controller, gateway } = fixture(Kind.SSH)
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return {
        build: { version: '1.0.0' },
      }
    })
    rpc.discardSshWorkerRefresh.mockImplementation((_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      expect(opts.waitWhileConnected).toBe(true)
      return new Promise<void>((resolve, reject) => {
        opts.signal.addEventListener('abort', () => reject(new Error('timeout')), { once: true })
        if (scenario === 'slow')
          setTimeout(resolve, 3000)
        if (scenario === 'lost')
          reject(new Error('lost'))
      })
    })
    controller.open('target', 'restart', true)
    await vi.advanceTimersByTimeAsync(0)
    controller.dismiss()
    await vi.advanceTimersByTimeAsync(19999)
    expect(rpc.warn).toHaveBeenCalledTimes(scenario === 'lost'
      ? 1
      : 0)
    await vi.advanceTimersByTimeAsync(1)
    expect(rpc.warn).toHaveBeenCalledTimes(scenario === 'slow'
      ? 0
      : 1)
    expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledOnce()
    expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
  })

  it.each([
    [SshErrorCode.AUTH_REQUIRED, 'auth'],
    [SshErrorCode.AUTH_FAILED, 'auth'],
    [SshErrorCode.HOST_KEY_UNKNOWN, 'key'],
    [SshErrorCode.HOST_KEY_CHANGED, 'key'],
  ] as const)('separates SSH recovery for error %s', async (sshError, phase) => {
    const { controller, gateway } = fixture(Kind.SSH)
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return { sshError, outcome: Outcome.UNAVAILABLE }
    })
    controller.open('target', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    await controller.confirm()
    expect(controller.result()?.phase).toBe(phase)
    await controller.confirm()
    controller.checkAgain()
    expect(rpc.applySshWorkerLifecycle).toHaveBeenCalledOnce()
    expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })
})
