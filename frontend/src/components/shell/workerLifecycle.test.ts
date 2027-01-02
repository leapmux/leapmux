import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { LayoutTab } from '~/lib/layout/state'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import type { BrowserTab } from '~/stores/tab.types'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createComponent, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as desktop from '~/api/platformBridge'
import { WorkerLifecycleDialog } from '~/components/workers/WorkerLifecycleDialog'
import { BrowserSessionStatus, BrowserStateSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { BuildInfoSchema } from '~/generated/proto/leapmux/v1/build_info_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionStatus, ComputerStateSchema } from '~/generated/proto/leapmux/v1/computer_pb'
import { SshErrorCode, SshHostSchema, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkerLifecycleAction as Action, GetWorkerSystemInfoResponseSchema, WorkerLaunchKind as Kind, WorkerLifecycleOutcome as Outcome, ReviewWorkerLifecycleResponseSchema, WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { channelInternals, ChannelManagerTestHarness, decodeWireMessage } from '~/lib/channel.test-support'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { createWorkerLifecycle, lifecycleAvailability } from './workerLifecycle'

const rpc = vi.hoisted(() => ({
  getWorkerSystemInfo: vi.fn(),
  listSshHosts: vi.fn(),
  trustSshHostKey: vi.fn(),
  reviewWorkerLifecycle: vi.fn(),
  applyWorkerLifecycle: vi.fn(),
  stageSshWorkerRefresh: vi.fn(),
  discardSshWorkerRefresh: vi.fn(),
  applySshWorkerLifecycle: vi.fn(),
  warn: vi.fn(),
  info: vi.fn(),
  pin: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerSystem: rpc, workerSshHost: rpc }))
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: rpc.info,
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
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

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
  const sshHosts = kind === Kind.SSH
    ? [
        { gatewayWorkerId: 'gateway', host },
      ]
    : []
  const target = new AbortController()
  const replacement = new AbortController()
  const actions = [Action.STOP, Action.RESTART, Action.REFRESH_AND_RESTART]
  const operationId = '1'.repeat(32)
  const wake = vi.fn()
  const verifyWorkerKey = vi.fn()
  const sshActions = {
    onReconnect: vi.fn(),
    onVerifyKey: vi.fn(),
  }
  const local = {
    stopReviewed: vi.fn(),
    error: () => null,
    status: vi.fn<() => LocalWorkerStatus | null>(() => null),
    pending: () => false,
  }
  const [online, setOnline] = createSignal(true)
  const workspaces = [
    { id: 'ws', title: 'Research' },
  ]
  const tabs: BrowserTab[] = []
  const placements: Record<string, LayoutTab> = {}
  const browsers = new Map<string, BrowserState>()
  const computers = new Map<string, ComputerState>()
  const replacementInfo = { attemptId: 'new', restartOperationId: operationId }
  const controller = createWorkerLifecycle({
    account: () => scope,
    workers: () => workers.map(worker => worker.id === 'target'
      ? {
          ...worker,
          online: online(),
        }
      : worker),
    online: id => id === 'target'
      ? online()
      : true,
    verifyWorkerKey,
    sshHosts: () => sshHosts,
    sshActions,
    local,
    localId: () => local.status()?.workerId,
    tabs: () => tabs,
    browserSession: id => browsers.get(id),
    computerSession: id => computers.get(id),
    renderedTabs: () => [],
    layoutState: () => ({ tabs: placements }),
    tabLabel: t => t.type === TabType.BROWSER
      ? t.url ?? t.id
      : t.id,
    workerName: id => id,
    workspaces: () => workspaces,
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
      reviewableLifecycleActions: [...actions],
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
    actions,
    account,
    target,
    gateway,
    wake,
    workers,
    host,
    sshHosts,
    replacementInfo,
    verifyWorkerKey,
    sshActions,
    local,
    setOnline,
    tabs,
    placements,
    workspaces,
    browsers,
    computers,
  }
}

describe('createWorkerLifecycle', () => {
  it('refuses an unadvertised restart before review and checks again at confirmation', async () => {
    const { controller, actions } = fixture()
    actions.splice(0, actions.length, Action.STOP)
    const row = controller.row('target', () => null)!
    row.observe(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(row.availability().restart).toBeTruthy()
    expect(row.availability().stop).toBe('')
    controller.open('target', Action.RESTART)
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe('review')
    actions.length = 0
    await controller.confirm()
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    expect(controller.result()?.phase).toBe('stale')
    controller.reset()
  })

  it.each([
    { name: 'opened while the Worker reconnected', lostWhileOpen: false },
    { name: 'was open when the Worker went away', lostWhileOpen: true },
  ])('checks again when the Worker comes back, for a menu that $name', async ({ lostWhileOpen }) => {
    const { controller, setOnline, target } = fixture()
    const row = controller.row('target', () => null)!
    setOnline(lostWhileOpen)
    row.observe(true)
    await vi.advanceTimersByTimeAsync(0)
    if (lostWhileOpen) {
      expect(row.availability().restart).toBe('')
      target.abort()
      setOnline(false)
      await vi.advanceTimersByTimeAsync(0)
    }
    expect(row.availability().restart).toBe('This Worker is offline. Check its status on the host.')

    setOnline(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(row.availability()).toEqual({ restart: '', stop: '' })

    // A closed menu shows no answer, so it asks for none.
    row.observe(false)
    rpc.getWorkerSystemInfo.mockClear()
    setOnline(false)
    setOnline(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.getWorkerSystemInfo).not.toHaveBeenCalled()
    controller.reset()
  })

  it('skips transfer and review when SSH advertises only installed restart', async () => {
    const { controller, actions } = fixture(Kind.SSH)
    actions.splice(0, actions.length, Action.RESTART)
    controller.open('target', Action.REFRESH_AND_RESTART)
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.stageSshWorkerRefresh).not.toHaveBeenCalled()
    expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it('explains unsupported operations for each launch owner', () => {
    const availability = (launchKind: Kind, local: boolean) => lifecycleAvailability({
      launchKind,
      reviewableLifecycleActions: [Action.STOP, Action.RESTART],
    }, local)
    for (const kind of [
      Kind.UNSPECIFIED,
      Kind.EPHEMERAL,
      Kind.COMBINED,
      Kind.PRIVILEGED,
      Kind.DESKTOP,
    ]) {
      expect(availability(kind, false).stop).toBeTruthy()
      expect(availability(kind, false).restart).toBeTruthy()
    }
    expect(availability(Kind.CONTAINER, false).stop).toContain('container')
    expect(availability(Kind.DESKTOP, true).stop).toBe('')
    for (const kind of [
      Kind.LOGIN,
      Kind.BOOT,
      Kind.FOREGROUND,
      Kind.SSH,
    ])
      expect(availability(kind, false)).toEqual({ restart: '', stop: '' })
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
    controller.open('target', Action.STOP)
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
    expect(controller.result()?.phase).toBe(change === 'pin'
      ? 'worker-key'
      : 'stale')
    controller.reset()
  })

  it('verifies a new attempt after a lost reply without repeating the request', async () => {
    const { controller, target, wake } = fixture()
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      target.abort()
      throw new Error('lost')
    })
    controller.open('target', Action.RESTART)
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
    controller.open('target', Action.RESTART)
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
    controller.open('target', Action.RESTART)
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
    controller.open('target', Action.STOP)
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
    controller.open('target', Action.REFRESH_AND_RESTART)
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

  it.each(['stale', 'unavailable', 'auth', 'rpc'] as const)('discards a staged candidate after %s refusal at submission', async (refusal) => {
    const { controller, gateway } = fixture(Kind.SSH)
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return {
        build: create(BuildInfoSchema, { version: '1.0.0' }),
      }
    })
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      if (refusal === 'rpc')
        throw new ChannelError('rpc', 'The host changed during review.', { code: Code.FailedPrecondition })
      if (refusal === 'auth')
        return { sshError: SshErrorCode.AUTH_REQUIRED, outcome: Outcome.UNAVAILABLE }
      return {
        outcome: refusal === 'stale'
          ? Outcome.STALE
          : Outcome.UNAVAILABLE,
      }
    })
    controller.open('target', Action.REFRESH_AND_RESTART)
    await vi.advanceTimersByTimeAsync(0)
    const pending = controller.confirm()
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledExactlyOnceWith('gateway', {
      hostId: 'h',
      stageId: rpc.stageSshWorkerRefresh.mock.calls[0]?.[1].stageId,
    }, expect.objectContaining({ existingOnly: true, retryUnavailable: false }))
    await pending
    controller.dismiss()
    expect(rpc.applySshWorkerLifecycle).toHaveBeenCalledOnce()
    expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledOnce()
  })

  it.each(['missing', 'changed'] as const)('offers an independent Worker key review for a %s pin', async (status) => {
    const { controller, verifyWorkerKey, account } = fixture()
    if (status === 'missing')
      rpc.pin.mockResolvedValue({ pin: null, removalRevision: 0 })
    else
      rpc.getWorkerSystemInfo.mockRejectedValue(new ChannelError('client', 'Pin refused.', { keyPinRejected: true }))
    const row = controller.row('target', () => null)!
    row.observe(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(row.availability().restart).toMatch(/Verify the Worker key/)
    expect(row.availability().verifyKey).toBeTypeOf('function')
    expect(verifyWorkerKey).not.toHaveBeenCalled()
    row.availability().verifyKey?.()
    expect(verifyWorkerKey).toHaveBeenCalledWith('target', expect.objectContaining({ signal: account.signal }))
    expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it.each([
    'rename',
    'workspace rename',
    'projection',
    'browser private state',
    'tab vanishes',
    'live browser is absent',
  ] as const)('rejects changed impact evidence when %s', async (change) => {
    const { controller, target, tabs, placements, browsers, workspaces } = fixture()
    const place = {
      workerId: 'target',
      workspaceId: 'ws',
      tileId: 'tile',
      position: 'a',
      pinned: false,
      parentTabId: '',
      nativeRootAgentId: '',
      attentionMode: 1,
      createdRev: 0n,
      parentRev: 1n,
    }
    const tab = {
      ...place,
      type: TabType.BROWSER,
      id: 'browser',
      url: 'about:blank',
    } satisfies BrowserTab
    if (change !== 'projection')
      tabs.push(tab)
    placements.browser = { ...place, tabType: TabType.BROWSER, tabId: tab.id }
    if (change === 'live browser is absent')
      browsers.set(tab.id, create(BrowserStateSchema, { status: BrowserSessionStatus.READY }))
    rpc.reviewWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      return create(ReviewWorkerLifecycleResponseSchema, {
        attemptId: 'old',
        reviewId: '2'.repeat(32),
        operationId: '3'.repeat(32),
        validForSeconds: 60,
        tabs: change === 'live browser is absent'
          ? []
          : [
              {
                tab: { tabId: tab.id, tabType: TabType.BROWSER },
                live: true,
              },
            ],
      })
    })
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    if (change !== 'live browser is absent') {
      expect(controller.result()?.phase).toBe('review')
      if (change === 'workspace rename') {
        expect(controller.result()?.selection.review?.tabs[0]?.workspace).toBe('Research')
        workspaces[0]!.title = 'Production'
      }
      if (change === 'rename')
        tab.url = 'https://example.com'
      if (change === 'projection')
        placements.browser = { ...placements.browser!, tileId: 'other-tile' }
      if (change === 'browser private state')
        Object.assign(tab, { boundAgentId: 'agent' })
      if (change === 'tab vanishes')
        tabs.pop()
      await controller.confirm()
    }
    expect(controller.result()?.phase).toBe('stale')
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it.each([
    [ComputerSessionStatus.ACTIVE, 'stale'],
    [ComputerSessionStatus.READY, 'stale'],
    [ComputerSessionStatus.OFFLINE, 'review'],
  ])('handles a Computer session in status %i that the receipt omits as %s', async (status, phase) => {
    const { controller, placements, computers } = fixture()
    placements.computer = {
      workerId: 'target',
      workspaceId: 'ws',
      tileId: 'tile',
      position: 'a',
      pinned: false,
      parentTabId: '',
      nativeRootAgentId: '',
      attentionMode: 1,
      createdRev: 0n,
      parentRev: 1n,
      tabType: TabType.COMPUTER,
      tabId: 'computer',
    }
    computers.set('computer', create(ComputerStateSchema, { status }))
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe(phase)
    controller.reset()
  })

  it('observes hub presence after Stop acceptance', async () => {
    const { controller, target, setOnline } = fixture()
    rpc.applyWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(target.signal)
      return { outcome: Outcome.ACCEPTED }
    })
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    const pending = controller.confirm()
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.message).toContain('Stop accepted')
    expect(controller.result()?.message).not.toContain('went offline')
    setOnline(false)
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.message).toContain('The Worker went offline')
    await pending
    controller.reset()
  })

  it('dismisses an account result and cleanup warning on reset', async () => {
    const { controller, gateway } = fixture(Kind.SSH)
    const dismissInfo = vi.fn()
    const dismissWarning = vi.fn()
    rpc.info.mockImplementation((_, __, options) => options.signal.addEventListener('abort', dismissInfo))
    rpc.warn.mockImplementation((_, __, options) => options.signal.addEventListener('abort', dismissWarning))
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return {
        build: create(BuildInfoSchema, { version: '1.0.0' }),
      }
    })
    const response = deferred<{ outcome: Outcome }>()
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return response.promise
    })
    rpc.discardSshWorkerRefresh.mockRejectedValue(new Error('cleanup failed'))
    controller.open('target', Action.REFRESH_AND_RESTART)
    await vi.advanceTimersByTimeAsync(0)
    const pending = controller.confirm()
    await vi.advanceTimersByTimeAsync(0)
    controller.dismiss()
    response.resolve({ outcome: Outcome.UNAVAILABLE })
    await pending
    expect(rpc.info).toHaveBeenCalledOnce()
    expect(rpc.warn).toHaveBeenCalledOnce()
    controller.reset()
    expect(dismissInfo).toHaveBeenCalledOnce()
    expect(dismissWarning).toHaveBeenCalledOnce()
  })

  it('does not install the first selection after a second row starts a review', async () => {
    const { controller, gateway } = fixture()
    const late = deferred<ReturnType<typeof create<typeof ReviewWorkerLifecycleResponseSchema>>>()
    const review = rpc.reviewWorkerLifecycle.getMockImplementation()!
    rpc.reviewWorkerLifecycle.mockImplementationOnce((...args) => {
      void review(...args)
      return late.promise
    })
    rpc.reviewWorkerLifecycle.mockImplementationOnce(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return create(ReviewWorkerLifecycleResponseSchema, {
        attemptId: 'old',
        reviewId: '5'.repeat(32),
        operationId: '6'.repeat(32),
        validForSeconds: 60,
      })
    })
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    expect(rpc.reviewWorkerLifecycle.mock.calls[0]?.[0]).toBe('target')
    controller.open('gateway', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    late.resolve(create(ReviewWorkerLifecycleResponseSchema))
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.selection.id).toBe('gateway')
    expect(controller.result()?.phase).toBe('review')
    expect(rpc.applyWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it('discards a cancelled Stage once and ignores the late reply through the rendered dialog', async () => {
    const { controller, gateway } = fixture(Kind.SSH)
    const late = deferred<{ build: { version: string } }>()
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return late.promise
    })
    render(() => createComponent(WorkerLifecycleDialog, { controller }))
    controller.open('target', Action.REFRESH_AND_RESTART)
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe('staging')
    screen.getByRole('button', { name: 'Cancel' }).click()
    late.resolve({
      build: { version: '1.3.0' },
    })
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.queryByTestId('worker-lifecycle-dialog')).toBeNull()
    expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledOnce()
    expect(rpc.reviewWorkerLifecycle).not.toHaveBeenCalled()
    expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
  })

  it('starts a new installed-binary review after turning off refresh', async () => {
    const { controller, gateway } = fixture(Kind.SSH)
    rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return {
        build: create(BuildInfoSchema, { version: '1.0.0' }),
      }
    })
    render(() => createComponent(WorkerLifecycleDialog, { controller }))
    controller.open('target', Action.RESTART)
    await vi.waitFor(() => expect(controller.result()?.phase).toBe('review'))
    const checkbox = screen.getByTestId('worker-lifecycle-refresh')
    checkbox.focus()
    fireEvent.click(checkbox)
    await vi.waitFor(() => expect(controller.result(), controller.result()?.message).toMatchObject({
      phase: 'review',
      selection: { action: Action.REFRESH_AND_RESTART },
    }))
    expect(screen.getByTestId('worker-lifecycle-cancel')).toHaveFocus()
    const stageId = rpc.stageSshWorkerRefresh.mock.calls[0]?.[1].stageId
    expect(stageId).toBeTruthy()
    expect(rpc.reviewWorkerLifecycle.mock.calls[1]?.[1].stageId).toBe(stageId)
    fireEvent.click(screen.getByTestId('worker-lifecycle-refresh'))
    await vi.waitFor(() => expect(controller.result(), controller.result()?.message).toMatchObject({
      phase: 'review',
      selection: { action: Action.RESTART },
    }))
    expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledOnce()
    expect(rpc.reviewWorkerLifecycle.mock.calls[2]?.[1].stageId).toBe('')
    expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
    controller.reset()
  })

  it.each(['the native instance changes', 'an SSH host links to the Worker'] as const)('refuses Desktop Stop when %s during review', async (change) => {
    const { controller, host, local, sshHosts } = fixture(Kind.DESKTOP)
    const status: LocalWorkerStatus = {
      workerId: 'target',
      enabled: true,
      state: 'connected',
      instanceId: 'old',
      resetEpoch: 2,
      refuseWorkerCalls: false,
      errorMessage: '',
    }
    vi.spyOn(desktop, 'getCapabilities').mockReturnValue({
      ...desktop.getCapabilities(),
      mode: 'tauri-desktop-distributed',
      localWorker: true,
    })
    vi.spyOn(desktop.platformBridge, 'getLocalWorkerStatus').mockResolvedValue(status)
    local.status.mockReturnValue(status)
    controller.open('target', Action.STOP)
    await vi.advanceTimersByTimeAsync(0)
    expect(controller.result()?.phase).toBe('review')
    if (change === 'the native instance changes')
      local.status.mockReturnValue({ ...status, instanceId: 'another-instance' })
    else
      sshHosts.push({ gatewayWorkerId: 'gateway', host })
    await controller.confirm()
    expect(local.stopReviewed).not.toHaveBeenCalled()
    expect(controller.result()?.phase).toBe('stale')
    controller.reset()
  })

  it('dismisses a pending sent action and presents the definite replacement failure without replay', async () => {
    const { controller, gateway } = fixture(Kind.SSH)
    const response = deferred<{ outcome: Outcome }>()
    let viewResult: (() => void) | undefined
    rpc.info.mockImplementation((_, action) => viewResult = action.run)
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return response.promise
    })
    render(() => createComponent(WorkerLifecycleDialog, { controller }))
    controller.open('target', Action.RESTART)
    await vi.advanceTimersByTimeAsync(0)
    const confirm = screen.getByRole('button', { name: /^Restart Worker$/ })
    confirm.focus()
    confirm.click()
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByRole('button', { name: 'Dismiss' })).toHaveFocus()
    expect(rpc.applySshWorkerLifecycle).toHaveBeenCalledOnce()
    screen.getByRole('button', { name: 'Dismiss' }).click()
    expect(screen.queryByTestId('worker-lifecycle-dialog')).toBeNull()
    response.resolve({ outcome: Outcome.START_FAILED })
    await vi.advanceTimersByTimeAsync(0)
    expect(viewResult).toBeTypeOf('function')
    viewResult!()
    expect(screen.getByRole('heading', { name: 'Restart result' })).toBeInTheDocument()
    expect(screen.getByText(/replacement could not start/)).toBeInTheDocument()
    expect(rpc.applySshWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })

  it('waits for the encrypted Discard past the normal one-second reply timeout', async () => {
    vi.useRealTimers()
    const h = new ChannelManagerTestHarness()
    h.setup({
      rpcTimeoutFn: () => 1000,
    })
    try {
      const channelId = await h.openTestChannel('gateway')
      const { readWorkerKeyPin } = await vi.importActual<typeof import('~/lib/keyPinStore')>('~/lib/keyPinStore')
      const pin = await readWorkerKeyPin('gateway')
      rpc.pin.mockResolvedValue(pin)
      const { controller, gateway } = fixture(Kind.SSH, channelInternals(h.mgr, channelId).retirement)
      rpc.stageSshWorkerRefresh.mockImplementation(async (_, __, opts) => {
        opts.assertBeforeSend(gateway.signal)
        return {
          build: create(BuildInfoSchema, { version: '1.0.0' }),
        }
      })
      const method = WorkerSystemService.method.discardSshWorkerRefresh
      const sent = deferred<void>()
      const reply = deferred<void>()
      rpc.discardSshWorkerRefresh.mockImplementation(async (id, request, options) => {
        await h.mgr.callWorker(id, method, request, {
          ...options,
          assertBeforeSend(lifetime) {
            options.assertBeforeSend(lifetime)
            sent.resolve()
          },
        })
        reply.resolve()
      })
      vi.useFakeTimers({
        toFake: ['setTimeout', 'clearTimeout', 'Date'],
      })
      controller.open('target', Action.REFRESH_AND_RESTART)
      await vi.advanceTimersByTimeAsync(0)
      const stageId = rpc.stageSshWorkerRefresh.mock.calls[0]?.[1].stageId
      expect(controller.result()?.phase).toBe('review')
      controller.dismiss()
      await sent.promise
      await h.settle()
      const frame = decodeWireMessage(h.mockWs.sent.at(-1)!)
      await vi.advanceTimersByTimeAsync(3000)
      expect(rpc.warn).not.toHaveBeenCalled()
      expect(rpc.discardSshWorkerRefresh).toHaveBeenCalledExactlyOnceWith('gateway', { stageId, hostId: 'h' }, expect.anything())
      await h.sendResponseFromWorker(channelId, Number(frame.correlationId), toBinary(method.output, create(method.output)))
      await reply.promise
      expect(rpc.applySshWorkerLifecycle).not.toHaveBeenCalled()
    }
    finally {
      h.teardown()
    }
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
      const { controller } = fixture(Kind.SSH, channelInternals(h.mgr, channelId).retirement)
      const dispatched = deferred<void>()
      rpc.stageSshWorkerRefresh.mockImplementation((id, request, options) => {
        return h.mgr.callWorker(id, method, request, {
          ...options,
          assertBeforeSend(lifetime) {
            options.assertBeforeSend(lifetime)
            dispatched.resolve()
          },
        })
      })
      vi.useFakeTimers({
        toFake: ['clearTimeout', 'setTimeout', 'Date'],
      })
      controller.open('target', Action.REFRESH_AND_RESTART)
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
    controller.open('target', Action.STOP)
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
    controller.open('target', Action.RESTART)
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
    controller.open('target', Action.REFRESH_AND_RESTART)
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
    const { controller, gateway, sshActions } = fixture(Kind.SSH)
    rpc.applySshWorkerLifecycle.mockImplementation(async (_, __, opts) => {
      opts.assertBeforeSend(gateway.signal)
      return { sshError, outcome: Outcome.UNAVAILABLE }
    })
    rpc.trustSshHostKey.mockImplementation(async (_, request, opts) => {
      expect(request.trust).toBe(false)
      opts.assertBeforeSend(gateway.signal)
      return {
        result: {
          hostKey: { fingerprint: 'SHA256:new' },
          errorCode: sshError,
        },
      }
    })
    render(() => createComponent(WorkerLifecycleDialog, { controller }))
    controller.open('target', Action.RESTART)
    await vi.advanceTimersByTimeAsync(0)
    await controller.confirm()
    expect(controller.result()?.phase).toBe(phase)
    await controller.confirm()
    controller.checkAgain()
    screen.getByRole('button', {
      name: phase === 'auth'
        ? 'Sign In'
        : 'Verify Key',
    }).click()
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.queryByTestId('worker-lifecycle-dialog')).toBeNull()
    expect(sshActions.onReconnect).toHaveBeenCalledTimes(phase === 'auth'
      ? 1
      : 0)
    expect(sshActions.onVerifyKey).toHaveBeenCalledTimes(phase === 'key'
      ? 1
      : 0)
    if (phase === 'key') {
      expect(sshActions.onVerifyKey).toHaveBeenCalledWith(expect.objectContaining({
        host: expect.objectContaining({
          status: expect.objectContaining({
            hostKey: { fingerprint: 'SHA256:new' },
          }),
        }),
      }))
    }
    expect(rpc.applySshWorkerLifecycle).toHaveBeenCalledOnce()
    expect(rpc.reviewWorkerLifecycle).toHaveBeenCalledOnce()
    controller.reset()
  })
})
