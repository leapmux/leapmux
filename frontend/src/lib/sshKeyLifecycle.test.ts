import type { InternalConnectRetryRequest } from './sshKeyLifecycle'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  SshErrorCode,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStage,
  SshHostState,
  SshHostStatusSchema,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createSshHostsStore } from '~/stores/sshHosts.store'
import { deferred, flush } from '~/test-support/async'
import {
  createSshKeyLifecycle,
  SSH_KEY_EXTEND_POLL_MS,
  SSH_KEY_EXTEND_THRESHOLD_MS,
} from './sshKeyLifecycle'

function makeHost(
  id: string,
  opts: {
    workerId?: string
    state?: SshHostState
    stage?: SshHostStage
    errorCode?: SshErrorCode
    errorMessage?: string
    generation?: bigint
  } = {},
): SshHost {
  return create(SshHostSchema, {
    id,
    workerId: opts.workerId ?? '',
    config: create(SshHostConfigSchema, { target: `${id}.example` }),
    status: create(SshHostStatusSchema, {
      state: opts.state ?? SshHostState.CONNECTING,
      stage: opts.stage ?? SshHostStage.PROBING,
      errorCode: opts.errorCode ?? SshErrorCode.UNSPECIFIED,
      errorMessage: opts.errorMessage ?? '',
      generation: opts.generation ?? 0n,
    }),
  })
}

describe('sshKeyLifecycle', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('tracks both keyed and keyless attempts and ignores pre-commit sibling updates while dispatching', async () => {
    const getWorker = vi.fn().mockResolvedValue({})
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({
      getWorker,
      revokeRegistrationKey: revokeKey,
    })

    // Keyless attempt enters dispatching and ignores stale pre-connect store frames until commit.
    const keyless = lifecycle.trackAttempt('gw-1', 'h-keyless')!
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toBe('dispatching')
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.DISCONNECTED, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.ERROR, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.CONNECTED, workerId: 'old-wrk', generation: 1n }))
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toBe('dispatching')
    expect(getWorker).not.toHaveBeenCalled()

    // Commit pins generation=2n; older generation frames are ignored after commit too.
    keyless.commit(makeHost('h-keyless', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toBe('connecting')
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.ERROR, generation: 1n }))
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toBe('connecting')

    // Current-generation CONNECTED triggers GetWorker verification and settles verified.
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.CONNECTED, workerId: 'wrk-2', generation: 2n }))
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toBe('verifying')
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toEqual({ kind: 'verified', workerId: 'wrk-2' })

    // Already-settled entries ignore later updates until a new trackAttempt begins.
    lifecycle.observeHostUpdate('gw-1', makeHost('h-keyless', { state: SshHostState.ERROR, generation: 3n }))
    expect(lifecycle.stateOf('gw-1', 'h-keyless')).toEqual({ kind: 'verified', workerId: 'wrk-2' })

    // Untracked hosts are ignored.
    lifecycle.observeHostUpdate('gw-1', makeHost('h-untracked', { state: SshHostState.CONNECTED, workerId: 'wrk-x', generation: 1n }))
    expect(lifecycle.stateOf('gw-1', 'h-untracked')).toBe('idle')
    expect(getWorker).toHaveBeenCalledTimes(1)
  })

  it('guards in-flight verifying and retrying states against duplicate full-list SshHostsChanged frames', async () => {
    const getWorkerDeferred = deferred<unknown>()
    const getWorker = vi.fn(() => getWorkerDeferred.promise)
    const connectRunner = vi.fn<(_req: InternalConnectRetryRequest) => Promise<SshHost | undefined>>()
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })

    const handle = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k1', expiresAt: Date.now() + 300_000 })!
    handle.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 2n }))

    const connectedFrame = makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-1', generation: 2n })
    lifecycle.observeHostUpdate('gw-1', connectedFrame)
    lifecycle.observeHostUpdate('gw-1', connectedFrame)
    lifecycle.observeHostUpdate('gw-1', connectedFrame)
    expect(getWorker).toHaveBeenCalledTimes(1)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('verifying')

    // When GetWorker returns NotFound, repeated duplicate frames during retrying do not re-trigger connectRunner.
    const retryDeferred = deferred<SshHost | undefined>()
    connectRunner.mockReturnValueOnce(retryDeferred.promise)
    getWorkerDeferred.reject(new ConnectError('not found', Code.NotFound))
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('retrying')
    expect(connectRunner).toHaveBeenCalledTimes(1)

    lifecycle.observeHostUpdate('gw-1', connectedFrame)
    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.ERROR, errorCode: SshErrorCode.REGISTRATION_REQUIRED, generation: 2n }))
    expect(connectRunner).toHaveBeenCalledTimes(1)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('retrying')

    lifecycle.cancelHost('gw-1', 'h1')
    retryDeferred.resolve(undefined)
    await flush()
  })

  it('tears down linked prior chains on cancelHost, clearGateway, resetAll, and third supersede during dispatching', () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const extendKey = vi.fn().mockResolvedValue(Date.now() + 300_000)
    const lifecycle = createSshKeyLifecycle({
      revokeRegistrationKey: revokeKey,
      extendRegistrationKey: extendKey,
    })

    // First attempt is active with k1.
    const first = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k1', expiresAt: Date.now() + 60_000 })!
    first.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))

    // Second supersedes first during dispatching with k2, then third supersedes second with k3.
    const second = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k2', expiresAt: Date.now() + 60_000 })!
    const third = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k3', expiresAt: Date.now() + 60_000 })!

    // Second's late rollback does NOT restore first or clobber third, and revokes only k2.
    second.rollback()
    expect(lifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId).toBe(third.attemptId)
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k2')

    // If third also rolls back, first (still alive) is restored and k3 is revoked without revoking k1.
    third.rollback()
    expect(lifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId).toBe(first.attemptId)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledWith('k3')
    expect(revokeKey).not.toHaveBeenCalledWith('k1')

    // Another supersede chain canceled by clearGateway tears down every linked entry and bumps gateway generation.
    const genBefore = lifecycle.gatewayGenerationOf('gw-1')
    const fourth = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k4', expiresAt: Date.now() + 60_000 })!
    const fifth = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k5', expiresAt: Date.now() + 60_000 })!
    lifecycle.clearGateway('gw-1')
    expect(lifecycle.gatewayGenerationOf('gw-1')).not.toBe(genBefore)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k1')
    expect(revokeKey).toHaveBeenCalledWith('k4')
    expect(revokeKey).toHaveBeenCalledWith('k5')

    // Late commit/rollback on invalidated fourth/fifth do not resurrect state or double-revoke.
    const revokeCountBeforeLate = revokeKey.mock.calls.length
    fourth.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 5n }))
    fifth.rollback()
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledTimes(revokeCountBeforeLate)

    // resetAll bumps global generation and cleans timers/keys across all gateways.
    const gw2Gen = lifecycle.gatewayGenerationOf('gw-2')
    lifecycle.trackAttempt('gw-2', 'h2', { registrationKey: 'k6', expiresAt: Date.now() + 60_000 })
    lifecycle.resetAll()
    expect(lifecycle.gatewayGenerationOf('gw-2')).not.toBe(gw2Gen)
    expect(lifecycle.stateOf('gw-2', 'h2')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k6')
    vi.advanceTimersByTime(SSH_KEY_EXTEND_POLL_MS * 3)
    expect(extendKey).not.toHaveBeenCalled()
  })

  it('aborts in-flight GetWorker continuations when canceled, cleared, reset, or superseded', async () => {
    const pendingGetWorkers: Array<ReturnType<typeof deferred<unknown>>> = []
    const getWorker = vi.fn(() => {
      const next = deferred<unknown>()
      pendingGetWorkers.push(next)
      return next.promise
    })
    const connectRunner = vi.fn()
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({
      getWorker,
      connectRunner,
      revokeRegistrationKey: revokeKey,
    })

    function enterVerifying(gatewayWorkerId: string, hostId: string, key: string, workerId: string) {
      const handle = lifecycle.trackAttempt(gatewayWorkerId, hostId, {
        registrationKey: key,
        expiresAt: Date.now() + 300_000,
      })!
      handle.commit(makeHost(hostId, { state: SshHostState.CONNECTING, generation: 1n }))
      lifecycle.observeHostUpdate(gatewayWorkerId, makeHost(hostId, {
        state: SshHostState.CONNECTED,
        workerId,
        generation: 1n,
      }))
      expect(lifecycle.stateOf(gatewayWorkerId, hostId)).toBe('verifying')
      return pendingGetWorkers.at(-1)!
    }

    // 1. cancelHost racing both NotFound rejection and success resolution.
    const cancelNotFound = enterVerifying('gw-1', 'h-cancel-nf', 'k-cancel-nf', 'wrk-old-1')
    const cancelSuccess = enterVerifying('gw-1', 'h-cancel-ok', 'k-cancel-ok', 'wrk-old-2')
    lifecycle.cancelHost('gw-1', 'h-cancel-nf')
    lifecycle.cancelHost('gw-1', 'h-cancel-ok')
    expect(lifecycle.stateOf('gw-1', 'h-cancel-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-1', 'h-cancel-ok')).toBe('idle')

    cancelNotFound.reject(new ConnectError('not found', Code.NotFound))
    cancelSuccess.resolve({
      worker: { id: 'wrk-old-2' },
    })
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-1', 'h-cancel-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-1', 'h-cancel-ok')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k-cancel-nf')
    expect(revokeKey).toHaveBeenCalledWith('k-cancel-ok')
    expect(revokeKey).toHaveBeenCalledTimes(2)

    // 2. clearGateway racing both NotFound rejection and success resolution.
    revokeKey.mockClear()
    const clearNotFound = enterVerifying('gw-clear', 'h-clear-nf', 'k-clear-nf', 'wrk-old-3')
    const clearSuccess = enterVerifying('gw-clear', 'h-clear-ok', 'k-clear-ok', 'wrk-old-4')
    lifecycle.clearGateway('gw-clear')
    expect(lifecycle.stateOf('gw-clear', 'h-clear-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-clear', 'h-clear-ok')).toBe('idle')

    clearNotFound.reject(new ConnectError('not found', Code.NotFound))
    clearSuccess.resolve({
      worker: { id: 'wrk-old-4' },
    })
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-clear', 'h-clear-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-clear', 'h-clear-ok')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k-clear-nf')
    expect(revokeKey).toHaveBeenCalledWith('k-clear-ok')
    expect(revokeKey).toHaveBeenCalledTimes(2)

    // 3. resetAll racing both NotFound rejection and success resolution across gateways.
    revokeKey.mockClear()
    const resetNotFound = enterVerifying('gw-r1', 'h-reset-nf', 'k-reset-nf', 'wrk-old-5')
    const resetSuccess = enterVerifying('gw-r2', 'h-reset-ok', 'k-reset-ok', 'wrk-old-6')
    lifecycle.resetAll()
    expect(lifecycle.stateOf('gw-r1', 'h-reset-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-r2', 'h-reset-ok')).toBe('idle')

    resetNotFound.reject(new ConnectError('not found', Code.NotFound))
    resetSuccess.resolve({
      worker: { id: 'wrk-old-6' },
    })
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-r1', 'h-reset-nf')).toBe('idle')
    expect(lifecycle.stateOf('gw-r2', 'h-reset-ok')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k-reset-nf')
    expect(revokeKey).toHaveBeenCalledWith('k-reset-ok')
    expect(revokeKey).toHaveBeenCalledTimes(2)

    // 4. Superseding trackAttempt while prior entry is still unsettled (guards entries.get(key) !== entry).
    // 4a. Prior GetWorker rejects with NotFound while superseding attempt is still dispatching.
    revokeKey.mockClear()
    const supNotFound = enterVerifying('gw-sup', 'h-sup-nf', 'k-sup-old-1', 'wrk-stale-1')
    const supDispatching = lifecycle.trackAttempt('gw-sup', 'h-sup-nf', {
      registrationKey: 'k-sup-new-1',
      expiresAt: Date.now() + 300_000,
    })!
    expect(lifecycle.stateOf('gw-sup', 'h-sup-nf')).toBe('dispatching')
    expect(revokeKey).not.toHaveBeenCalled()

    supNotFound.reject(new ConnectError('not found', Code.NotFound))
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-sup', 'h-sup-nf')).toBe('dispatching')
    expect(lifecycle.activeAttemptOf('gw-sup', 'h-sup-nf')?.attemptId).toBe(supDispatching.attemptId)
    expect(revokeKey).not.toHaveBeenCalled()

    supDispatching.commit(makeHost('h-sup-nf', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(lifecycle.stateOf('gw-sup', 'h-sup-nf')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-sup-old-1')

    // 4b. Prior GetWorker resolves successfully while superseding attempt is still dispatching.
    revokeKey.mockClear()
    const supSuccess = enterVerifying('gw-sup', 'h-sup-ok', 'k-sup-old-2', 'wrk-stale-2')
    const supDispatchingOk = lifecycle.trackAttempt('gw-sup', 'h-sup-ok', {
      registrationKey: 'k-sup-new-2',
      expiresAt: Date.now() + 300_000,
    })!
    expect(lifecycle.stateOf('gw-sup', 'h-sup-ok')).toBe('dispatching')
    expect(revokeKey).not.toHaveBeenCalled()

    supSuccess.resolve({
      worker: { id: 'wrk-stale-2' },
    })
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-sup', 'h-sup-ok')).toBe('dispatching')
    expect(lifecycle.activeAttemptOf('gw-sup', 'h-sup-ok')?.attemptId).toBe(supDispatchingOk.attemptId)
    expect(revokeKey).not.toHaveBeenCalled()

    supDispatchingOk.commit(makeHost('h-sup-ok', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(lifecycle.stateOf('gw-sup', 'h-sup-ok')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-sup-old-2')

    // 4c. Prior GetWorker rejects with NotFound after superseding attempt has committed.
    revokeKey.mockClear()
    const supAfterCommit = enterVerifying('gw-sup', 'h-sup-committed', 'k-sup-old-3', 'wrk-stale-3')
    const supCommitted = lifecycle.trackAttempt('gw-sup', 'h-sup-committed', {
      registrationKey: 'k-sup-new-3',
      expiresAt: Date.now() + 300_000,
    })!
    supCommitted.commit(makeHost('h-sup-committed', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(lifecycle.stateOf('gw-sup', 'h-sup-committed')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-sup-old-3')

    supAfterCommit.reject(new ConnectError('not found', Code.NotFound))
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-sup', 'h-sup-committed')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledTimes(1)

    lifecycle.resetAll()
  })

  it('cancels tracked attempt and revokes key when remote host disappears from setGatewayHosts', () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({ revokeRegistrationKey: revokeKey })
    const store = createSshHostsStore(lifecycle)

    const h1 = makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n })
    store.setGatewayHosts('gw-1', [h1])
    const handle = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k-del', expiresAt: Date.now() + 300_000 })!
    handle.commit(h1)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('connecting')

    // Remote deletion pushes empty list for gw-1.
    store.setGatewayHosts('gw-1', [])
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-del')
  })

  it('polls every 30s and extends keys whenever remaining < 110s across consecutive renewals and stale-state key reuse', async () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const extendKey = vi.fn<(_key: string) => Promise<number | null>>()
    const getWorker = vi.fn<(_workerId: string) => Promise<unknown>>()
    let lifecycle!: ReturnType<typeof createSshKeyLifecycle>

    const connectRunner = vi.fn(async (req: InternalConnectRetryRequest) => {
      // Simulate reusing the held key with its already-extended expiresAt!
      const retryHandle = lifecycle.trackAttempt(
        req.gatewayWorkerId,
        req.id,
        req.registrationKey,
        { internalRetry: true, expectedAttemptId: req.expectedAttemptId },
      )!
      const nextHost = makeHost(req.id, { state: SshHostState.CONNECTING, generation: 2n })
      retryHandle.commit(nextHost)
      return nextHost
    })

    lifecycle = createSshKeyLifecycle({
      extendRegistrationKey: extendKey,
      revokeRegistrationKey: revokeKey,
      getWorker,
      connectRunner,
    })

    const start = Date.now()
    const handle = lifecycle.trackAttempt('gw-1', 'h1', {
      registrationKey: 'k-renew',
      expiresAt: start + 150_000, // 150s remaining (> 110s)
    })!
    handle.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))

    // Tick 1 at +30s: 120s remaining (>= 110s) -> no extend yet.
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).not.toHaveBeenCalled()

    // Tick 2 at +60s: 90s remaining (< 110s) -> transient error, retried on next tick.
    extendKey.mockRejectedValueOnce(new Error('transient hub blip'))
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(1)

    // Tick 3 at +90s: 60s remaining -> extends to +270s (180s from now).
    const firstExtendedExpiry = Date.now() + 210_000
    extendKey.mockResolvedValueOnce(firstExtendedExpiry)
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(2)
    expect(extendKey).toHaveBeenLastCalledWith('k-renew')

    // Trigger GetWorker -> NotFound stale-state retry, reusing k-renew with its updated expiresAt!
    getWorker.mockRejectedValueOnce(new ConnectError('not found', Code.NotFound))
    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-stale', generation: 1n }))
    await flush()
    expect(connectRunner).toHaveBeenCalledWith(expect.objectContaining({
      resetStaleRegistration: true,
      registrationKey: { registrationKey: 'k-renew', expiresAt: firstExtendedExpiry },
    }))
    expect(revokeKey).not.toHaveBeenCalled()

    // Advance until remaining < 110s on the extended expiry -> second renewal runs on the reused key!
    const secondExtendedExpiry = firstExtendedExpiry + 240_000
    extendKey.mockResolvedValueOnce(secondExtendedExpiry)
    await vi.advanceTimersByTimeAsync(firstExtendedExpiry - Date.now() - SSH_KEY_EXTEND_THRESHOLD_MS + SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(3)
    expect(extendKey).toHaveBeenLastCalledWith('k-renew')

    // Final GetWorker succeeds -> stops timer, revokes unconsumed key best-effort, settles verified.
    getWorker.mockResolvedValueOnce({
      worker: { id: 'wrk-fresh' },
    })
    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-fresh', generation: 2n }))
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h1')).toEqual({ kind: 'verified', workerId: 'wrk-fresh' })
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-renew')

    // Timer stopped: further ticks trigger zero extensions.
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS * 10)
    expect(extendKey).toHaveBeenCalledTimes(3)
  })

  it('caps REGISTRATION_REQUIRED and stale-state retries at one and settles error with cleanup', async () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const getWorker = vi.fn<(_workerId: string) => Promise<unknown>>()
    let lifecycle!: ReturnType<typeof createSshKeyLifecycle>
    let gen = 1n

    const connectRunner = vi.fn(async (req: InternalConnectRetryRequest) => {
      gen++
      const lease = req.registrationKey ?? { registrationKey: `k-minted-${gen}`, expiresAt: Date.now() + 300_000 }
      const retryHandle = lifecycle.trackAttempt(
        req.gatewayWorkerId,
        req.id,
        lease,
        { internalRetry: true, expectedAttemptId: req.expectedAttemptId },
      )!
      const nextHost = makeHost(req.id, { state: SshHostState.CONNECTING, generation: gen })
      retryHandle.commit(nextHost)
      return nextHost
    })

    lifecycle = createSshKeyLifecycle({
      revokeRegistrationKey: revokeKey,
      getWorker,
      connectRunner,
    })

    // 1. Repeated REGISTRATION_REQUIRED settles in error after 1 retry.
    const h1 = lifecycle.trackAttempt('gw-1', 'h-reg')!
    h1.commit(makeHost('h-reg', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-reg', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      errorMessage: 'needs registration key',
      generation: 1n,
    }))
    await flush()
    expect(connectRunner).toHaveBeenCalledTimes(1)
    expect(connectRunner).toHaveBeenLastCalledWith(expect.objectContaining({ forceMintKey: true }))

    const secondRegErr = makeHost('h-reg', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      errorMessage: 'still needs registration key',
      generation: gen,
    })
    lifecycle.observeHostUpdate('gw-1', secondRegErr)
    await flush()
    expect(connectRunner).toHaveBeenCalledTimes(1)
    expect(lifecycle.stateOf('gw-1', 'h-reg')).toEqual({ kind: 'error', host: secondRegErr })
    expect(revokeKey).toHaveBeenCalledWith(`k-minted-${gen}`)

    // 2. Repeated GetWorker -> NotFound settles in error after 1 resetStaleRegistration retry.
    connectRunner.mockClear()
    revokeKey.mockClear()
    getWorker.mockRejectedValue(new ConnectError('not found', Code.NotFound))

    const h2 = lifecycle.trackAttempt('gw-1', 'h-stale')!
    h2.commit(makeHost('h-stale', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-stale', { state: SshHostState.CONNECTED, workerId: 'wrk-old', generation: 1n }))
    await flush()
    expect(connectRunner).toHaveBeenCalledTimes(1)
    expect(connectRunner).toHaveBeenLastCalledWith(expect.objectContaining({ resetStaleRegistration: true }))

    lifecycle.observeHostUpdate('gw-1', makeHost('h-stale', { state: SshHostState.CONNECTED, workerId: 'wrk-old-2', generation: gen }))
    await flush()
    expect(connectRunner).toHaveBeenCalledTimes(1)
    const finalState = lifecycle.stateOf('gw-1', 'h-stale')
    expect(typeof finalState === 'object' && finalState.kind === 'error').toBe(true)
    if (typeof finalState === 'object' && finalState.kind === 'error')
      expect(finalState.errorMessage).toContain('resetting stale registration')
    expect(revokeKey).toHaveBeenCalledWith(`k-minted-${gen}`)
  })

  it('recovers from stale cached knownHubWorkerIds keyless connect via GetWorker NotFound to verified', async () => {
    const getWorker = vi.fn()
      .mockRejectedValueOnce(new ConnectError('missing', Code.NotFound))
      .mockResolvedValueOnce({
        worker: { id: 'wrk-new' },
      })
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    let lifecycle!: ReturnType<typeof createSshKeyLifecycle>

    const connectRunner = vi.fn(async (req: InternalConnectRetryRequest) => {
      const retryHandle = lifecycle.trackAttempt(
        req.gatewayWorkerId,
        req.id,
        { registrationKey: 'k-fresh', expiresAt: Date.now() + 300_000 },
        { internalRetry: true, expectedAttemptId: req.expectedAttemptId },
      )!
      const nextHost = makeHost(req.id, { state: SshHostState.CONNECTING, generation: 2n })
      retryHandle.commit(nextHost)
      return nextHost
    })

    lifecycle = createSshKeyLifecycle({
      getWorker,
      revokeRegistrationKey: revokeKey,
      connectRunner,
    })

    // Keyless connect (e.g. stale knownHubWorkerIds thought wrk-stale existed).
    const handle = lifecycle.trackAttempt('gw-1', 'h1')!
    handle.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-stale', generation: 1n }))
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('verifying')

    await flush()
    expect(connectRunner).toHaveBeenCalledWith(expect.objectContaining({ resetStaleRegistration: true }))
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('connecting')

    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-new', generation: 2n }))
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('verifying')
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h1')).toEqual({ kind: 'verified', workerId: 'wrk-new' })
    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k-fresh')
  })

  it('propagates errorMessage and revokes keys on GetWorker non-NotFound error, retry dispatch failure, or DISCONNECTED', async () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const getWorker = vi.fn<(_id: string) => Promise<unknown>>()
    const connectRunner = vi.fn<(_req: InternalConnectRetryRequest) => Promise<SshHost | undefined>>()
    const lifecycle = createSshKeyLifecycle({
      revokeRegistrationKey: revokeKey,
      getWorker,
      connectRunner,
    })

    // 1. GetWorker non-NotFound error.
    getWorker.mockRejectedValueOnce(new ConnectError('hub unavailable', Code.Unavailable))
    const h1 = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k1', expiresAt: Date.now() + 300_000 })!
    h1.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h1', { state: SshHostState.CONNECTED, workerId: 'wrk-1', generation: 1n }))
    await flush()
    const s1 = lifecycle.stateOf('gw-1', 'h1')
    expect(s1).toMatchObject({
      kind: 'error',
      errorMessage: expect.stringContaining('hub unavailable'),
    })
    expect(revokeKey).toHaveBeenCalledWith('k1')

    // 2. Retry dispatch failure.
    connectRunner.mockRejectedValueOnce(new Error('mint failed'))
    const h2 = lifecycle.trackAttempt('gw-1', 'h2', { registrationKey: 'k2', expiresAt: Date.now() + 300_000 })!
    h2.commit(makeHost('h2', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h2', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      generation: 1n,
    }))
    await flush()
    const s2 = lifecycle.stateOf('gw-1', 'h2')
    expect(s2).toMatchObject({ kind: 'error', errorMessage: 'mint failed' })
    expect(revokeKey).toHaveBeenCalledWith('k2')

    // 3. Settled DISCONNECTED revokes key and resets state to idle.
    const h3 = lifecycle.trackAttempt('gw-1', 'h3', { registrationKey: 'k3', expiresAt: Date.now() + 300_000 })!
    h3.commit(makeHost('h3', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h3', { state: SshHostState.DISCONNECTED, generation: 1n }))
    expect(lifecycle.stateOf('gw-1', 'h3')).toBe('idle')
    expect(revokeKey).toHaveBeenCalledWith('k3')
  })
})
