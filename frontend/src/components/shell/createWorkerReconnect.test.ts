import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SshErrorCode, SshHostSchema, SshHostState, SshTransportMode } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { setStorageAccountForTests, storageAccountId } from '~/lib/browserStorage'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { createWorkerReconnect } from './createWorkerReconnect'

const native = vi.hoisted(() => ({
  wakeLocalWorkerReconnect: vi.fn(),
  setLocalWorkerEnabled: vi.fn(),
  localWorkerStatus: vi.fn(),
}))
const fatal = vi.hoisted(() => vi.fn())
const warn = vi.hoisted(() => vi.fn())
vi.mock('~/api/platformBridge', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/platformBridge')>(),
  platformBridge: native,
}))
vi.mock('~/api/workerRpc', () => ({
  channelManager: { fatalCloseInfo: fatal },
}))
vi.mock('~/components/common/Toast', () => ({ showWarnToast: warn }))

function host(state: SshHostState, gatewayWorkerId = 'gw', workerId = 'w', errorCode = SshErrorCode.UNSPECIFIED): ManagedSshHost {
  return {
    gatewayWorkerId,
    host: create(SshHostSchema, {
      id: 'same',
      workerId,
      config: { target: 'box' },
      status: {
        state,
        errorCode,
        generation: 1n,
        runtimeId: 'runtime',
      },
    }),
  }
}

const local: LocalWorkerStatus = {
  enabled: true,
  workerId: 'w',
  instanceId: 'run',
  state: 'reconnecting',
  resetEpoch: 1,
  refuseWorkerCalls: false,
  errorMessage: '',
}
function account(): WorkerTrustScope {
  return {
    userId: 'u',
    generation: 1,
    signal: new AbortController().signal,
    storageAccount: null,
  }
}
const row = (id: string, online = true) => create(WorkerSchema, { id, online })

function mount(initiallyRefused = false) {
  return createRoot((dispose) => {
    const [workers, setWorkers] = createSignal([
      row('gw'),
      row('other'),
      row('w', false),
    ])
    const [hosts, setHosts] = createSignal<ManagedSshHost[]>([])
    const [scope, setScope] = createSignal(account())
    const [status, setStatus] = createSignal<LocalWorkerStatus | null>(null)
    const [relayRefused, refuse] = createSignal(initiallyRefused)
    const [enabled, enable] = createSignal(true)
    const [gateways, setGateways] = createSignal([
      { id: 'gw', name: 'gw' },
      { id: 'other', name: 'other' },
    ])
    native.localWorkerStatus.mockImplementation(status)
    fatal.mockImplementation(relayRefused)
    const watch = {
      isWaiting: vi.fn(),
      reconnectNow: vi.fn(),
    }
    const privateStreams = {
      isWaiting: vi.fn(),
      reconnectNow: vi.fn(),
    }
    const wake = vi.fn()
    const refresh = vi.fn(async (): Promise<string | null> => null)
    const force = vi.fn(async (_entry: ManagedSshHost) => {})
    const offlineGatewayFor = vi.fn()
    const controller = createWorkerReconnect({
      section: {
        workers,
        sshHosts: hosts,
        sshGatewayWorkers: gateways,
        relayRefused,
        refreshWorkerList: refresh,
        sshHostActions: { onReconnect: force },
        offlineGatewayFor,
        workerInfoFn: () => null,
      },
      desktopCapabilities: () => ({
        localWorker: enabled(),
      }),
      workerTrustScope: scope,
      workspaceConnection: watch,
      privateStreams,
      wakeWorkerStreams: wake,
    })
    return {
      controller,
      setWorkers,
      setHosts,
      scope,
      setScope,
      setStatus,
      refuse,
      enable,
      setGateways,
      watch,
      privateStreams,
      wake,
      refresh,
      force,
      offlineGatewayFor,
      dispose,
    }
  })
}

afterEach(() => vi.resetAllMocks())

describe('createWorkerReconnect', () => {
  it('remembers only the preferred SSH label of each registered Worker after its gateway leaves', () => {
    setStorageAccountForTests('ssh-host-labels')
    const s = mount()
    try {
      s.setScope({ ...account(), storageAccount: storageAccountId() })
      const preferred = host(SshHostState.CONNECTED)
      preferred.host.config!.displayName = 'Build box'
      const unnamed = host(SshHostState.DISCONNECTED, 'gw', 'extra')
      unnamed.host.id = 'unnamed'
      const absent = host(SshHostState.CONNECTED, 'gw', 'absent')
      absent.host.id = 'absent'
      s.setHosts([host(SshHostState.DISCONNECTED, 'other'), preferred, unnamed, absent])
      s.setWorkers([row('gw'), row('other'), row('w'), row('extra', false)])
      s.setWorkers([row('gw', false), row('other', false), row('w', false), row('extra', false)])
      s.setHosts([])
      expect(s.controller.linkedHost('w')).toBeUndefined()
      expect(workerInfoStore.getName('w')).toBe('Build box')
      expect(workerInfoStore.getName('extra')).toBe('box')
      expect(workerInfoStore.getName('absent')).toBe('')
    }
    finally {
      s.dispose()
    }
  })

  it('blocks captured and current reconnects until the confirmed reset settles', async () => {
    const s = mount()
    const entry = host(SshHostState.CONNECTING)
    s.setHosts([entry])
    const saved = s.controller.sshAction(entry)!
    const reset = sshKeyLifecycle.trackAttempt('gw', entry.host.id, undefined, undefined, { registrationRecovery: 'confirmed' })
    try {
      await saved.run()
      expect(s.force).not.toHaveBeenCalled()
      reset.commit(entry.host)
      const current = s.controller.sshAction(entry)!
      expect(current.busy).toBe(true)
      await current.run()
      expect(s.force).not.toHaveBeenCalled()
      sshKeyLifecycle.cancelHost('gw', entry.host.id)
      expect(s.controller.sshAction(entry)?.busy).toBe(false)
    }
    finally {
      sshKeyLifecycle.resetAll()
      s.dispose()
    }
  })

  it.each([SshTransportMode.BRIDGE, SshTransportMode.DIRECT])('dispatches exact SSH targets with transport %s', async (mode) => {
    const s = mount()
    const c = s.controller
    const one = host(SshHostState.CONNECTED)
    one.host.config!.transportMode = mode
    const two = host(SshHostState.RECONNECTING, 'other')
    s.setHosts([two, one])
    expect(c.linkedHost('w')).toBe(one)
    expect(c.inlineAction('w')?.inlineLabel).toBe('Reconnect')
    await c.reconnectWorker('w')
    expect(s.force).toHaveBeenCalledExactlyOnceWith(one)
    expect(s.wake.mock.calls.flat()).toEqual(['w', 'gw'])
    expect(s.refresh).not.toHaveBeenCalled()
    for (const nextRetryAtMs of [0n, -1n, 500n, 2n ** 62n]) {
      two.host.status!.nextRetryAtMs = nextRetryAtMs
      expect(c.sshAction(two)?.inlineLabel).toBe('Retry Now')
    }
    await c.sshAction(two)!.run()
    expect(s.force).toHaveBeenLastCalledWith(two)
    const stale = c.inlineAction('w')!
    s.setHosts([two])
    await stale.run()
    expect(s.force).toHaveBeenCalledTimes(2)
    const operation = c.sshAction(two)!
    s.setGateways([])
    await operation.run()
    expect(s.force).toHaveBeenCalledTimes(2)
    expect(c.gatewayUnavailableReason('other')).toBe('unavailable')
    s.setWorkers([
      row('other', false),
      row('w', false),
    ])
    expect(c.workerAction('w')?.statusText).toBe('Gateway other is offline')
    s.dispose()
  })

  it.each(['offline', 'unavailable'] as const)('routes Worker retry through a live disconnected host when the connected gateway is %s', async (unavailable) => {
    const s = mount()
    const c = s.controller
    const stale = host(SshHostState.CONNECTED)
    const live = host(SshHostState.DISCONNECTED, 'other')
    s.setHosts([live, stale])
    expect(c.linkedHost('w')).toBe(stale)
    const retired = c.inlineAction('w')!
    s.setWorkers([
      row('gw', unavailable !== 'offline'),
      row('other'),
      row('w', false),
    ])
    s.setGateways([
      { id: 'other', name: 'other' },
    ])

    expect(c.linkedHost('w')).toBe(live)
    await retired.run()
    expect(s.force).not.toHaveBeenCalled()
    await c.reconnectWorker('w')
    expect(s.force).toHaveBeenCalledExactlyOnceWith(live)
    expect(s.wake.mock.calls.flat()).toEqual(['w', 'other'])
    expect(s.refresh).not.toHaveBeenCalled()

    s.setWorkers([
      row('gw', false),
      row('other', false),
      row('w', false),
    ])
    expect(c.linkedHost('w')).toBe(stale)
    expect(c.inlineAction('w')?.statusText).toBe('Gateway gw is offline')
    await c.reconnectWorker('w')
    expect(s.force).toHaveBeenCalledOnce()
    expect(s.refresh).toHaveBeenCalledOnce()
    s.dispose()
  })

  it.each([
    'runtime',
    'generation',
    'worker',
    'endpoint',
    'relay',
  ])('rechecks the %s before using a captured SSH action with the same saved ID', async (change) => {
    const s = mount()
    const original = host(SshHostState.RECONNECTING)
    s.setHosts([original])
    const stale = s.controller.sshAction(original)!
    const replacement = host(SshHostState.RECONNECTING)
    if (change === 'runtime')
      replacement.host.status!.runtimeId = 'new'
    else if (change === 'generation')
      replacement.host.status!.generation++
    else if (change === 'worker')
      replacement.host.workerId = 'other-worker'
    else if (change === 'endpoint')
      replacement.host.config!.target = 'new.example'
    else
      fatal.mockReturnValue({}) // Refusal precedes the reactive notification.
    s.setHosts([replacement])
    await stale.run()
    expect(s.force).not.toHaveBeenCalled()
    expect(s.wake).not.toHaveBeenCalled()
    expect(s.refresh).not.toHaveBeenCalled()
    fatal.mockReturnValue(null)
    await s.controller.sshAction(replacement)!.run()
    expect(s.force).toHaveBeenCalledExactlyOnceWith(replacement)
    s.dispose()
  })

  it('distinguishes active, unlinked, retryable and protected SSH states', () => {
    const s = mount()
    const action = (state: SshHostState, code = SshErrorCode.UNSPECIFIED) => {
      const entry = host(state, 'gw', '', code)
      s.setHosts([entry])
      return s.controller.sshAction(entry)
    }
    expect(action(SshHostState.DISCONNECTED)?.inlineLabel).toBe('Reconnect')
    expect(action(SshHostState.UNSPECIFIED)).toBeUndefined()
    for (const state of [SshHostState.CONNECTING, SshHostState.CONNECTED]) {
      expect(action(state)?.menuLabel).toBe('Reconnect SSH')
      expect(action(state)?.inlineLabel).toBeUndefined()
    }
    for (const code of [SshErrorCode.HOST_KEY_CHANGED, SshErrorCode.HOST_KEY_UNKNOWN, SshErrorCode.AUTH_REQUIRED])
      expect(action(SshHostState.ERROR, code)).toBeUndefined()
    for (const code of [
      SshErrorCode.UNSPECIFIED,
      SshErrorCode.UNREACHABLE,
      SshErrorCode.TIMEOUT,
      SshErrorCode.BRIDGE_DISCONNECTED,
      SshErrorCode.REGISTRATION_REQUIRED,
      SshErrorCode.REGISTRATION_FAILED,
    ])
      expect(action(SshHostState.ERROR, code)?.inlineLabel).toBe('Retry Now')
    for (const code of [
      SshErrorCode.AUTH_FAILED,
      SshErrorCode.BINARY_UNAVAILABLE,
      SshErrorCode.REMOTE_NOEXEC,
      SshErrorCode.SSH_UNAVAILABLE,
      SshErrorCode.UNSUPPORTED_PLATFORM,
    ]) {
      expect(action(SshHostState.ERROR, code)?.inlineLabel).toBeUndefined()
      expect(action(SshHostState.ERROR, code)?.menuLabel).toBe('Reconnect SSH')
    }
    s.dispose()
  })

  it('refreshes only the current Worker and coalesces two sidebar activations', async () => {
    const s = mount()
    const c = s.controller
    expect(c.workerAction('')).toBeUndefined()
    expect(c.workerAction('gw')).toBeUndefined()
    s.offlineGatewayFor.mockReturnValue('lost')
    const action = c.workerAction('w')!
    expect(action.inlineLabel).toBe('Refresh Status')
    expect(action.menuLabel).toBe('Refresh Status')
    expect(action.statusText).toBe('Gateway lost is offline')
    const read = deferred<string | null>()
    s.refresh.mockReturnValueOnce(read.promise)
    const first = action.run()
    expect(c.workerAction('w')?.busy).toBe(true)
    const second = c.workerAction('w')!.run()
    expect(s.refresh).toHaveBeenCalledOnce()
    expect(s.wake).toHaveBeenCalledExactlyOnceWith('w')
    read.resolve('offline')
    await Promise.all([first, second])
    expect(warn).toHaveBeenCalledOnce()
    s.setHosts([
      host(SshHostState.DISCONNECTED),
    ])
    await action.run()
    expect(s.force).not.toHaveBeenCalled()
    s.setWorkers([])
    await action.run()
    expect(s.refresh).toHaveBeenCalledOnce()
    s.dispose()
  })

  it.each(['watch', 'privateStreams'] as const)('keeps %s retry separate from force and withdraws both on refusal', async (stream) => {
    const s = mount()
    const c = s.controller
    const entry = host(SshHostState.CONNECTED)
    s.setHosts([entry])
    s.setWorkers([
      row('gw'),
      row('w'),
    ])
    expect(c.inlineAction('w')).toBeUndefined()
    const force = c.sshAction(entry)!
    s[stream].isWaiting.mockReturnValue(true)
    const client = c.inlineAction('w')!
    expect(client.kind).toBe('streams')
    expect(client.inlineLabel).toBe('Retry Connection')
    expect(client.menuLabel).toBe('Retry Connection')
    await client.run()
    expect(s.force).not.toHaveBeenCalled()
    expect(s.wake).toHaveBeenCalledExactlyOnceWith('w')
    s.refuse(true)
    expect(c.sshAction(entry)).toBeUndefined()
    expect(c.inlineAction('w')).toBeUndefined()
    await force.run()
    await client.run()
    expect(s.refresh).toHaveBeenCalledOnce()
    s.setWorkers([
      row('w', false),
    ])
    await c.reconnectWorker('w')
    expect(s.refresh).toHaveBeenCalledTimes(2)
    expect(s.wake).toHaveBeenCalledOnce()
    s.dispose()
  })

  it.each([false, true])('blocks both waiting streams and SSH on refusal (initial refusal: %s)', async (initiallyRefused) => {
    const s = mount(initiallyRefused)
    const c = s.controller
    const entry = host(SshHostState.CONNECTED)
    s.setHosts([entry])
    s.setWorkers([
      row('gw'),
      row('w'),
    ])
    s.watch.isWaiting.mockReturnValue(true)
    s.privateStreams.isWaiting.mockReturnValue(true)

    if (!initiallyRefused) {
      const client = c.inlineAction('w')!
      const force = c.sshAction(entry)!
      expect(client.kind).toBe('streams')
      expect(force.kind).toBe('ssh')
      // The channel can be refused before the section receives its notification.
      fatal.mockReturnValue({})
      await client.run()
      await force.run()
    }

    expect(c.gatewayUnavailableReason('gw')).toBe('refused')
    expect(c.sshAction(entry)).toBeUndefined()
    expect(c.workerAction('w')).toBeUndefined()
    await c.reconnectWorker('w')
    expect(s.force).not.toHaveBeenCalled()
    expect(s.refresh).not.toHaveBeenCalled()
    expect(s.wake).not.toHaveBeenCalled()
    s.dispose()
  })

  it.each(['disabled', 'replaced'] as const)('does not wake from a late start reply after the local Worker is %s', async (change) => {
    const s = mount()
    const c = s.controller
    s.setStatus({
      ...local,
      state: 'error',
      workerId: '',
      instanceId: '',
    })
    const reply = deferred<LocalWorkerStatus>()
    native.setLocalWorkerEnabled.mockReturnValueOnce(reply.promise)
    const start = c.localAction()!
    expect(start.inlineLabel).toBe('Retry Local Worker')
    expect(start.menuLabel).toBe('Retry Local Worker')
    const starting = start.run()
    expect(native.setLocalWorkerEnabled).toHaveBeenCalledExactlyOnceWith(s.scope(), true)

    const accepted = change === 'disabled'
      ? {
          ...local,
          enabled: false,
          state: 'disabled' as const,
          workerId: '',
          instanceId: '',
        }
      : { ...local, instanceId: 'replacement' }
    s.setStatus(accepted)
    reply.resolve(local)
    await starting
    expect(native.wakeLocalWorkerReconnect).not.toHaveBeenCalled()
    expect(s.wake).not.toHaveBeenCalled()
    expect(c.localAction()).toBeUndefined()

    if (change === 'disabled') {
      expect(c.inlineAction('w')?.kind).toBe('refresh')
    }
    else {
      expect(c.inlineAction('w')?.kind).toBe('wake')
      await c.reconnectWorker('w')
      expect(native.wakeLocalWorkerReconnect).toHaveBeenCalledExactlyOnceWith(s.scope(), 'w', 'replacement')
    }
    s.dispose()
  })

  it('releases force on acknowledgment independently of the list and ignores late errors on disposal', async () => {
    const s = mount()
    const ssh = host(SshHostState.RECONNECTING)
    s.setHosts([ssh])
    const read = deferred<string | null>()
    const ack = deferred<void>()
    s.refresh.mockReturnValue(read.promise)
    s.force.mockReturnValueOnce(ack.promise)
    const action = s.controller.sshAction(ssh)!
    const pending = action.run()
    const duplicate = s.controller.sshAction(ssh)!.run()
    expect(s.force).toHaveBeenCalledOnce()
    expect(s.controller.sshAction(ssh)?.busy).toBe(true)
    ack.resolve()
    await Promise.all([pending, duplicate])
    expect(s.controller.sshAction(ssh)?.busy).toBe(false)
    s.setHosts([])
    const refresh = s.controller.workerAction('w')!.run()
    s.dispose()
    read.resolve('late')
    await refresh
    await action.run()
    expect(s.force).toHaveBeenCalledOnce()
    expect(warn).not.toHaveBeenCalled()
  })

  it('keeps a new account’s pending retry when the prior account’s read fails', async () => {
    const s = mount()
    const oldRead = deferred<string | null>()
    const newRead = deferred<string | null>()
    s.refresh.mockReturnValueOnce(oldRead.promise).mockReturnValueOnce(newRead.promise)
    const old = s.controller.workerAction('w')!
    const first = old.run()
    s.setScope({
      ...account(),
      userId: 'new',
      generation: 2,
    })
    const current = s.controller.workerAction('w')!
    expect(current.busy).toBe(false)
    const second = current.run()
    oldRead.resolve('retired account')
    await first
    await old.run()
    expect(warn).not.toHaveBeenCalled()
    expect(s.controller.workerAction('w')?.busy).toBe(true)
    const duplicate = s.controller.workerAction('w')!.run()
    expect(s.refresh).toHaveBeenCalledTimes(2)
    newRead.resolve('current account')
    await Promise.all([second, duplicate])
    expect(warn).toHaveBeenCalledExactlyOnceWith('current account')
    expect(s.controller.workerAction('w')?.busy).toBe(false)
    s.dispose()
  })

  it('protects the displayed local instance, account and opt-in across dispatch', async () => {
    const s = mount()
    const c = s.controller
    s.setStatus(local)
    const old = c.workerAction('w')!
    for (const change of [
      { enabled: false },
      { instanceId: '' },
      { instanceId: 'other' },
      { resetEpoch: 2 },
      { state: 'starting' as const },
    ]) {
      s.setStatus({
        ...local,
        ...change,
      })
      await old.run()
    }
    s.setStatus(local)
    s.setScope(account())
    await old.run()
    expect(native.wakeLocalWorkerReconnect).not.toHaveBeenCalled()
    s.refuse(true)
    const pending = deferred<void>()
    native.wakeLocalWorkerReconnect.mockReturnValueOnce(pending.promise)
    const run = c.reconnectWorker('w')
    s.setWorkers([])
    expect(c.localAction()?.busy).toBe(true)
    const other = c.localAction()!.run()
    expect(native.wakeLocalWorkerReconnect).toHaveBeenCalledExactlyOnceWith(s.scope(), 'w', 'run')
    expect(s.wake).not.toHaveBeenCalled()
    pending.reject(new Error('failed'))
    await Promise.all([run, other])
    expect(warn).toHaveBeenCalledOnce()
    s.setStatus({
      ...local,
      state: 'error',
      workerId: '',
      instanceId: '',
    })
    // The user dismissed the step-up prompt: the toast says why nothing started.
    native.setLocalWorkerEnabled.mockRejectedValueOnce(new Error('Verify your identity to use this computer as a Worker.'))
    await c.localAction()!.run()
    expect(native.setLocalWorkerEnabled).toHaveBeenCalledExactlyOnceWith(s.scope(), true)
    expect(warn).toHaveBeenLastCalledWith('Verify your identity to use this computer as a Worker.')
    s.enable(false)
    expect(c.localAction()).toBeUndefined()
    s.dispose()
  })
})
