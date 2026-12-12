import type { InternalConnectRetryRequest } from './sshKeyLifecycle'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerClient } from '~/api/clients'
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
  extendRegistrationKey,
  mintRegistrationKey,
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
      const retryHandle = lifecycle.trackInternalRetry(
        req.gatewayWorkerId,
        req.id,
        req.expectedAttemptId,
        req.registrationKey,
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
      const retryHandle = lifecycle.trackInternalRetry(
        req.gatewayWorkerId,
        req.id,
        req.expectedAttemptId,
        lease,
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

  it.each(['confirm', 'confirmed'] as const)('requires separate registration consent for %s', async (registrationRecovery) => {
    const getWorker = vi.fn().mockRejectedValue(new ConnectError('missing', Code.NotFound))
    const connectRunner = vi.fn()
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })
    const host = makeHost('h', { generation: 2n, state: SshHostState.CONNECTED, workerId: 'w' })
    lifecycle.trackAttempt('gw', 'h', undefined, undefined, { registrationRecovery }).commit(host)
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    const result = lifecycle.stateOf('gw', 'h')
    expect(result).toMatchObject({ kind: 'error', host })
    if (registrationRecovery === 'confirm')
      expect(result).toMatchObject({ registrationMissing: true })
    else
      expect(result).not.toHaveProperty('registrationMissing')
  })

  it.each(['automatic', 'confirm'] as const)('preserves %s ownership when a different policy joins the same generation', async (registrationRecovery) => {
    const getWorker = vi.fn().mockRejectedValue(new ConnectError('missing', Code.NotFound))
    const connectRunner = vi.fn()
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })
    const original = lifecycle.trackAttempt('gw', 'h', undefined, undefined, { registrationRecovery })
    const host = makeHost('h', { generation: 1n })
    original.commit(host)
    const replacement = lifecycle.trackAttempt('gw', 'h', undefined, undefined, {
      registrationRecovery: registrationRecovery === 'automatic'
        ? 'confirm'
        : 'automatic',
    })
    expect(() => replacement.commit(host)).toThrow(/in progress/)
    expect(lifecycle.activeAttemptOf('gw', 'h')?.attemptId).toBe(original.attemptId)
    lifecycle.observeHostUpdate('gw', makeHost('h', { generation: 1n, state: SshHostState.CONNECTED, workerId: 'w' }))
    await flush()
    expect(connectRunner).toHaveBeenCalledTimes(registrationRecovery === 'automatic'
      ? 1
      : 0)
    if (registrationRecovery === 'confirm')
      expect(lifecycle.stateOf('gw', 'h')).toMatchObject({ registrationMissing: true })
  })

  it.each([
    'rollback',
    'clear',
    'cancel',
    'success',
  ])('stops renewing a submitted reset key without revoking on %s', async (end) => {
    const revoke = vi.fn().mockResolvedValue(undefined)
    const extend = vi.fn().mockResolvedValue(null)
    const lifecycle = createSshKeyLifecycle({
      getWorker: async () => ({}),
      revokeRegistrationKey: revoke,
      extendRegistrationKey: extend,
    })
    const key = { registrationKey: 'reset-key', expiresAt: Date.now() + 60_000 }
    const handle = lifecycle.trackAttempt('gw', 'h', key, undefined, { registrationRecovery: 'confirmed' })
    handle.markResetSubmitted()
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extend).toHaveBeenCalledExactlyOnceWith('reset-key')
    if (end === 'clear')
      lifecycle.clearGateway('gw')
    else if (end === 'cancel')
      lifecycle.cancelHost('gw', 'h')
    else if (end === 'success')
      handle.commit(makeHost('h', { state: SshHostState.CONNECTED, workerId: 'new' }))
    else
      handle.rollback()
    await flush()
    expect(lifecycle.activeAttemptOf('gw', 'h')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(extend).toHaveBeenCalledOnce()
    expect(revoke).not.toHaveBeenCalled()
  })

  it('retires an older runtime reply even when its numeric generation is higher', async () => {
    const getWorker = vi.fn().mockResolvedValue({})
    const lifecycle = createSshKeyLifecycle({ getWorker })
    const old = makeHost('h', { generation: 9n, state: SshHostState.CONNECTED, workerId: 'old' })
    const current = makeHost('h', { generation: 1n, state: SshHostState.CONNECTED, workerId: 'new' })
    old.status!.runtimeId = 'first'
    current.status!.runtimeId = 'second'
    lifecycle.trackAttempt('gw', 'h').commit(old, current)
    await flush()
    expect(getWorker).not.toHaveBeenCalled()
    expect(lifecycle.activeAttemptOf('gw', 'h')).toBeUndefined()
  })

  it('retires a displaced verification when the store accepts a replacement runtime', async () => {
    const obsoleteLookup = deferred<unknown>()
    const currentLookup = deferred<unknown>()
    const getWorker = vi.fn().mockReturnValueOnce(obsoleteLookup.promise).mockReturnValueOnce(currentLookup.promise)
    const revokeRegistrationKey = vi.fn().mockResolvedValue(undefined)
    const connectRunner = vi.fn()
    const lifecycle = createSshKeyLifecycle({ getWorker, revokeRegistrationKey, connectRunner })
    const store = createSshHostsStore(lifecycle)
    const old = makeHost('h', { generation: 9n, state: SshHostState.CONNECTED, workerId: 'old' })
    const current = makeHost('h', { generation: 1n, state: SshHostState.CONNECTED, workerId: 'new' })
    old.status!.runtimeId = 'first'
    current.status!.runtimeId = 'second'
    store.setGatewayHosts('gw', [old])
    lifecycle.trackAttempt('gw', 'h', {
      registrationKey: 'old-key',
      expiresAt: Date.now() + 300_000,
    }, undefined, { registrationRecovery: 'confirm' }).commit(old)
    const replacement = lifecycle.trackAttempt('gw', 'h', {
      registrationKey: 'new-key',
      expiresAt: Date.now() + 300_000,
    })
    store.setGatewayHosts('gw', [current])
    expect(lifecycle.activeAttemptOf('gw', 'h')?.attemptId).toBe(replacement.attemptId)
    expect(revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith('old-key')

    obsoleteLookup.reject(new ConnectError('obsolete registration lookup', Code.NotFound))
    await flush()
    expect(lifecycle.stateOf('gw', 'h')).toBe('dispatching')
    expect(connectRunner).not.toHaveBeenCalled()

    replacement.commit(current, store.hostById('gw', 'h'))
    expect(lifecycle.stateOf('gw', 'h')).toBe('verifying')
    expect(revokeRegistrationKey).toHaveBeenCalledExactlyOnceWith('old-key')
    currentLookup.resolve({
      worker: { online: true },
    })
    await flush()
    expect(lifecycle.stateOf('gw', 'h')).toEqual({ kind: 'verified', workerId: 'new', online: true })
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
      const retryHandle = lifecycle.trackInternalRetry(
        req.gatewayWorkerId,
        req.id,
        req.expectedAttemptId,
        { registrationKey: 'k-fresh', expiresAt: Date.now() + 300_000 },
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

  it('keeps prior key alive and revokes unused replacement when superseding commit joins the same generation', () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({ revokeRegistrationKey: revokeKey })

    const first = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k1', expiresAt: Date.now() + 300_000 })!
    first.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))

    // Gateway joined the running generation=1n attempt (still using k1) instead of superseding it.
    const second = lifecycle.trackAttempt('gw-1', 'h1', { registrationKey: 'k2', expiresAt: Date.now() + 300_000 })!
    second.commit(makeHost('h1', { state: SshHostState.CONNECTING, generation: 1n }))

    expect(revokeKey).toHaveBeenCalledExactlyOnceWith('k2')
    expect(revokeKey).not.toHaveBeenCalledWith('k1')
    expect(lifecycle.activeAttemptOf('gw-1', 'h1')?.attemptId).toBe(first.attemptId)
    expect(lifecycle.stateOf('gw-1', 'h1')).toBe('connecting')

    lifecycle.resetAll()
  })

  it('completes deferred verifying and retrying outcomes when a superseding attempt rolls back', async () => {
    const verifyOk = deferred<unknown>()
    const verifyNotFound = deferred<unknown>()
    const verifyErr = deferred<unknown>()
    const retryDeferred = deferred<SshHost | undefined>()
    const getWorker = vi.fn()
      .mockReturnValueOnce(verifyOk.promise)
      .mockReturnValueOnce(verifyNotFound.promise)
      .mockReturnValueOnce(verifyErr.promise)
    const connectRunner = vi.fn().mockReturnValue(retryDeferred.promise)
    const extendKey = vi.fn().mockResolvedValue(Date.now() + 300_000)
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({
      getWorker,
      connectRunner,
      extendRegistrationKey: extendKey,
      revokeRegistrationKey: revokeKey,
    })

    // 1. Displaced verifying succeeds while superseding is dispatching -> rollback finishes verified and stops timer.
    const hOk = lifecycle.trackAttempt('gw-1', 'h-ok', { registrationKey: 'k-ok', expiresAt: Date.now() + 60_000 })!
    hOk.commit(makeHost('h-ok', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-ok', { state: SshHostState.CONNECTED, workerId: 'wrk-ok', generation: 1n }))
    const supOk = lifecycle.trackAttempt('gw-1', 'h-ok', { registrationKey: 'k-sup-ok', expiresAt: Date.now() + 300_000 })!

    verifyOk.resolve({
      worker: { id: 'wrk-ok', online: true },
    })
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h-ok')).toBe('dispatching')

    supOk.rollback()
    expect(lifecycle.stateOf('gw-1', 'h-ok')).toEqual({ kind: 'verified', workerId: 'wrk-ok', online: true })
    expect(lifecycle.activeAttemptOf('gw-1', 'h-ok')).toBeUndefined()
    expect(revokeKey).toHaveBeenCalledWith('k-ok')
    expect(revokeKey).toHaveBeenCalledWith('k-sup-ok')

    // 2. Displaced verifying gets NotFound -> rollback starts resetStaleRegistration retry instead of wedging.
    const hNf = lifecycle.trackAttempt('gw-1', 'h-nf', { registrationKey: 'k-nf', expiresAt: Date.now() + 300_000 })!
    hNf.commit(makeHost('h-nf', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-nf', { state: SshHostState.CONNECTED, workerId: 'wrk-stale', generation: 1n }))
    const supNf = lifecycle.trackAttempt('gw-1', 'h-nf', { registrationKey: 'k-sup-nf', expiresAt: Date.now() + 300_000 })!

    verifyNotFound.reject(new ConnectError('not found', Code.NotFound))
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()

    supNf.rollback()
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h-nf')).toBe('retrying')
    expect(connectRunner).toHaveBeenCalledTimes(1)
    expect(connectRunner).toHaveBeenLastCalledWith(expect.objectContaining({
      id: 'h-nf',
      resetStaleRegistration: true,
    }))

    // 2b. While displaced again in retrying, connectRunner rejects -> rollback settles error and stops timer.
    const supRetry = lifecycle.trackAttempt('gw-1', 'h-nf', { registrationKey: 'k-sup-retry', expiresAt: Date.now() + 300_000 })!
    retryDeferred.reject(new Error('retry aborted'))
    await flush()
    expect(lifecycle.stateOf('gw-1', 'h-nf')).toBe('dispatching')

    supRetry.rollback()
    expect(lifecycle.stateOf('gw-1', 'h-nf')).toMatchObject({ kind: 'error', errorMessage: 'retry aborted' })
    expect(lifecycle.activeAttemptOf('gw-1', 'h-nf')).toBeUndefined()

    // 3. Displaced verifying fails with non-NotFound error -> rollback settles error immediately.
    const hErr = lifecycle.trackAttempt('gw-1', 'h-err', { registrationKey: 'k-err', expiresAt: Date.now() + 60_000 })!
    hErr.commit(makeHost('h-err', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-1', makeHost('h-err', { state: SshHostState.CONNECTED, workerId: 'wrk-err', generation: 1n }))
    const supErr = lifecycle.trackAttempt('gw-1', 'h-err', { registrationKey: 'k-sup-err', expiresAt: Date.now() + 300_000 })!

    verifyErr.reject(new ConnectError('hub down', Code.Unavailable))
    await flush()
    supErr.rollback()
    expect(lifecycle.stateOf('gw-1', 'h-err')).toMatchObject({
      kind: 'error',
      errorMessage: expect.stringContaining('hub down'),
    })
    expect(lifecycle.activeAttemptOf('gw-1', 'h-err')).toBeUndefined()

    // All settled entries stopped their renewal timers.
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS * 3)
    expect(extendKey).not.toHaveBeenCalled()
  })

  it('avoids duplicate key revocations when an internalRetry handle settles after cancelHost', () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({ revokeRegistrationKey: revokeKey })

    // Case 1: late internalRetry commit after cancelHost.
    const h1 = lifecycle.trackAttempt('gw-1', 'h-dup-commit', { registrationKey: 'k-orig-1', expiresAt: Date.now() + 300_000 })
    h1.commit(makeHost('h-dup-commit', { state: SshHostState.CONNECTING, generation: 1n }))
    const retryCommit = lifecycle.trackInternalRetry(
      'gw-1',
      'h-dup-commit',
      h1.attemptId,
      { registrationKey: 'k-repl-1', expiresAt: Date.now() + 300_000 },
    )!
    lifecycle.cancelHost('gw-1', 'h-dup-commit')
    const revokesAfterCancel1 = revokeKey.mock.calls.filter(c => c[0] === 'k-repl-1').length
    expect(revokesAfterCancel1).toBe(1)

    retryCommit.commit(makeHost('h-dup-commit', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(revokeKey.mock.calls.filter(c => c[0] === 'k-repl-1')).toHaveLength(1)

    // Case 2: late internalRetry rollback after cancelHost.
    const h2 = lifecycle.trackAttempt('gw-1', 'h-dup-rollback', { registrationKey: 'k-orig-2', expiresAt: Date.now() + 300_000 })
    h2.commit(makeHost('h-dup-rollback', { state: SshHostState.CONNECTING, generation: 1n }))
    const retryRollback = lifecycle.trackInternalRetry(
      'gw-1',
      'h-dup-rollback',
      h2.attemptId,
      { registrationKey: 'k-repl-2', expiresAt: Date.now() + 300_000 },
    )!
    lifecycle.cancelHost('gw-1', 'h-dup-rollback')
    expect(revokeKey.mock.calls.filter(c => c[0] === 'k-repl-2')).toHaveLength(1)

    retryRollback.rollback()
    expect(revokeKey.mock.calls.filter(c => c[0] === 'k-repl-2')).toHaveLength(1)
  })

  it('renews keys on time even when client wall clock lags behind the Hub by more than 110s', async () => {
    const extendKey = vi.fn<(_key: string) => Promise<number | null>>()
    const lifecycle = createSshKeyLifecycle({ extendRegistrationKey: extendKey })

    // Client clock lags 200s behind Hub, so a 5-minute Hub key looks 500s away locally.
    const skewMs = 200_000
    const hubTtlMs = 5 * 60_000
    const handle = lifecycle.trackAttempt('gw-1', 'h-skew', {
      registrationKey: 'k-skew',
      expiresAt: Date.now() + hubTtlMs + skewMs,
    })!
    handle.commit(makeHost('h-skew', { state: SshHostState.CONNECTING, generation: 1n }))

    extendKey.mockImplementation(async () => Date.now() + hubTtlMs + skewMs)

    // Advance 210s (real remaining on Hub is 90s < 110s threshold; unadjusted would still think 290s remain).
    await vi.advanceTimersByTimeAsync(210_000)
    expect(extendKey).toHaveBeenCalledTimes(1)
    expect(extendKey).toHaveBeenLastCalledWith('k-skew')

    // A second 210s window also renews on time against the skewed extended expiry.
    await vi.advanceTimersByTimeAsync(210_000)
    expect(extendKey).toHaveBeenCalledTimes(2)

    lifecycle.resetAll()
  })

  it('stops renewal polling on permanent NotFound and expired FailedPrecondition errors but retries early-extend refusals', async () => {
    const extendKey = vi.fn<(_key: string) => Promise<number | null>>()
    const lifecycle = createSshKeyLifecycle({ extendRegistrationKey: extendKey })

    // 1. Code.NotFound stops polling immediately.
    extendKey.mockRejectedValueOnce(new ConnectError('registration key not found', Code.NotFound))
    const h1 = lifecycle.trackAttempt('gw-1', 'h-nf', { registrationKey: 'k-nf', expiresAt: Date.now() + 60_000 })!
    h1.commit(makeHost('h-nf', { state: SshHostState.CONNECTING, generation: 1n }))
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS * 4)
    expect(extendKey).toHaveBeenCalledTimes(1)

    // 2. Code.FailedPrecondition("the registration key expired") stops polling immediately.
    extendKey.mockClear()
    extendKey.mockRejectedValueOnce(new ConnectError('the registration key expired', Code.FailedPrecondition))
    const h2 = lifecycle.trackAttempt('gw-1', 'h-exp', { registrationKey: 'k-exp', expiresAt: Date.now() + 60_000 })!
    h2.commit(makeHost('h-exp', { state: SshHostState.CONNECTING, generation: 1n }))
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS * 4)
    expect(extendKey).toHaveBeenCalledTimes(1)

    // 3. Code.FailedPrecondition("extension not allowed yet") stays transient and retries on next tick.
    extendKey.mockClear()
    extendKey
      .mockRejectedValueOnce(new ConnectError('extension not allowed yet', Code.FailedPrecondition))
      .mockResolvedValueOnce(Date.now() + 300_000)
    const h3 = lifecycle.trackAttempt('gw-1', 'h-early', { registrationKey: 'k-early', expiresAt: Date.now() + 60_000 })!
    h3.commit(makeHost('h-early', { state: SshHostState.CONNECTING, generation: 1n }))
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(2)

    lifecycle.resetAll()
  })

  it.each([
    'rollback',
    'join',
    'replace',
    'cancel',
    'clear',
    'reset',
    'shared',
  ])('handles displaced ordinary success on %s', async (action) => {
    const revoke = vi.fn().mockResolvedValue(undefined)
    const extend = vi.fn().mockResolvedValue(null)
    const getWorker = vi.fn().mockResolvedValue({})
    const lifecycle = createSshKeyLifecycle({ revokeRegistrationKey: revoke, extendRegistrationKey: extend, getWorker })
    const start = (registrationKey: string) => lifecycle.trackAttempt('gw', 'h', { registrationKey, expiresAt: Date.now() + 60_000 })
    const first = start('a')
    const second = start(action === 'shared'
      ? 'a'
      : 'b')
    const connecting = makeHost('h', { generation: 1n })
    first.commit(connecting)
    expect(revoke).not.toHaveBeenCalled()
    if (action === 'replace') {
      second.commit(makeHost('h', { generation: 2n }))
      expect(lifecycle.activeAttemptOf('gw', 'h')?.attemptId).toBe(second.attemptId)
      expect(revoke).toHaveBeenCalledExactlyOnceWith('a')
      lifecycle.resetAll()
    }
    else if (['cancel', 'clear', 'reset'].includes(action)) {
      if (action === 'cancel')
        lifecycle.cancelHost('gw', 'h')
      else if (action === 'clear')
        lifecycle.clearGateway('gw')
      else
        lifecycle.resetAll()
      second.rollback()
    }
    else {
      if (action === 'join') {
        second.commit(connecting)
      }
      else {
        const third = start('c')
        third.rollback()
        second.rollback()
      }
      expect(lifecycle.activeAttemptOf('gw', 'h')).toMatchObject({ attemptId: first.attemptId, phase: 'connecting' })
      await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
      expect(extend).toHaveBeenCalledExactlyOnceWith('a')
      const connected = makeHost('h', { generation: 1n, state: SshHostState.CONNECTED, workerId: 'w' })
      lifecycle.observeHostUpdate('gw', connected)
      lifecycle.observeHostUpdate('gw', connected)
      await flush()
      expect(getWorker).toHaveBeenCalledExactlyOnceWith('w')
      expect(lifecycle.stateOf('gw', 'h')).toEqual({ kind: 'verified', workerId: 'w' })
    }
    expect(lifecycle.activeAttemptOf('gw', 'h')).toBeUndefined()
    const keys = revoke.mock.calls.map(([key]) => key)
    expect(keys.filter(key => key === 'a')).toHaveLength(1)
    expect(new Set(keys).size).toBe(keys.length)
  })

  it.each([
    'error',
    'late',
    'progress',
    'worker',
    'generation',
    'equivalent',
    'absent',
  ])('checks displaced verification against %s', async (change) => {
    const result = deferred<unknown>()
    const getWorker = vi.fn().mockReturnValueOnce(result.promise).mockResolvedValue({})
    const connectRunner = vi.fn()
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })
    const host = makeHost('h', { state: SshHostState.CONNECTED, generation: 1n, workerId: 'w' })
    lifecycle.trackAttempt('gw', 'h').commit(host)
    const second = lifecycle.trackAttempt('gw', 'h')
    const latest = makeHost('h', {
      generation: change === 'generation'
        ? 2n
        : 1n,
      workerId: change === 'worker'
        ? 'new'
        : 'w',
      state: change === 'progress'
        ? SshHostState.RECONNECTING
        : ['error', 'late'].includes(change)
            ? SshHostState.ERROR
            : SshHostState.CONNECTED,
    })
    if (change !== 'late') {
      if (['progress', 'generation', 'worker'].includes(change))
        result.reject(new ConnectError('missing', Code.NotFound))
      else
        result.resolve({})
      await flush()
    }
    second.rollback(change === 'absent'
      ? undefined
      : latest)
    if (change === 'late')
      result.reject(new ConnectError('missing', Code.NotFound))
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(getWorker).toHaveBeenCalledTimes(change === 'worker'
      ? 2
      : 1)
    const outcome = lifecycle.stateOf('gw', 'h')
    if (change === 'progress')
      expect(outcome).toBe('connecting')
    else if (change === 'generation')
      expect(lifecycle.activeAttemptOf('gw', 'h')).toBeUndefined()
    else if (change === 'error' || change === 'late')
      expect(outcome).toEqual({ kind: 'error', host: latest })
    else
      expect(outcome).toEqual({ kind: 'verified', workerId: latest.workerId })
  })

  it.each(['during replacement', 'after rollback'])('discards a displaced NotFound that finishes %s after a reconnect', async (completion) => {
    const obsolete = deferred<unknown>()
    const current = deferred<unknown>()
    const getWorker = vi.fn().mockReturnValueOnce(obsolete.promise).mockReturnValueOnce(current.promise)
    const connectRunner = vi.fn()
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })
    const store = createSshHostsStore(lifecycle)
    const connected = makeHost('h', { state: SshHostState.CONNECTED, generation: 1n, workerId: 'w' })
    store.setGatewayHosts('gw', [connected])
    lifecycle.trackAttempt('gw', 'h', undefined, undefined, { registrationRecovery: 'confirm' }).commit(connected)
    const replacement = lifecycle.trackAttempt('gw', 'h')
    store.setGatewayHosts('gw', [
      makeHost('h', { state: SshHostState.RECONNECTING, generation: 1n, workerId: 'w' }),
    ])
    store.setGatewayHosts('gw', [connected])
    if (completion === 'during replacement') {
      obsolete.reject(new ConnectError('obsolete registration lookup', Code.NotFound))
      await flush()
    }
    expect(lifecycle.stateOf('gw', 'h')).toBe('dispatching')
    expect(getWorker).toHaveBeenCalledExactlyOnceWith('w')
    replacement.rollback(store.hostById('gw', 'h'))
    if (completion === 'after rollback')
      obsolete.reject(new ConnectError('obsolete registration lookup', Code.NotFound))
    await flush()
    expect(lifecycle.stateOf('gw', 'h')).toBe('verifying')
    expect(getWorker.mock.calls).toEqual([
      ['w'],
      ['w'],
    ])
    current.resolve({
      worker: { online: true },
    })
    await flush()
    expect(lifecycle.stateOf('gw', 'h')).toEqual({ kind: 'verified', workerId: 'w', online: true })
    expect(connectRunner).not.toHaveBeenCalled()
  })

  it('retires superseded generations before commit and during verification', async () => {
    const lookup = deferred<unknown>()
    const connectRunner = vi.fn()
    const getWorker = vi.fn(() => lookup.promise)
    const lifecycle = createSshKeyLifecycle({ getWorker, connectRunner })
    const newer = makeHost('h', { state: SshHostState.CONNECTED, generation: 2n, workerId: 'new' })
    lifecycle.trackAttempt('gw', 'h').commit(makeHost('h', { generation: 1n }), newer)
    expect(getWorker).not.toHaveBeenCalled()
    lifecycle.trackAttempt('gw', 'h').commit(makeHost('h', { generation: 1n, state: SshHostState.CONNECTED, workerId: 'old' }))
    lifecycle.observeHostUpdate('gw', newer)
    lookup.reject(new ConnectError('missing', Code.NotFound))
    await flush()
    expect(getWorker).toHaveBeenCalledExactlyOnceWith('old')
    expect(connectRunner).not.toHaveBeenCalled()
  })

  it('completes a displaced internalRetry commit when a superseding attempt rolls back', () => {
    const revokeKey = vi.fn().mockResolvedValue(undefined)
    const lifecycle = createSshKeyLifecycle({ revokeRegistrationKey: revokeKey })

    const h1 = lifecycle.trackAttempt('gw-1', 'h-disp-int', { registrationKey: 'k1', expiresAt: Date.now() + 300_000 })!
    h1.commit(makeHost('h-disp-int', { state: SshHostState.CONNECTING, generation: 1n }))

    const retryHandle = lifecycle.trackInternalRetry(
      'gw-1',
      'h-disp-int',
      h1.attemptId,
      { registrationKey: 'k2', expiresAt: Date.now() + 300_000 },
    )!

    // Superseding attempt displaces h1 while retryHandle is still dispatching.
    const sup = lifecycle.trackAttempt('gw-1', 'h-disp-int', { registrationKey: 'k3', expiresAt: Date.now() + 300_000 })!
    retryHandle.commit(makeHost('h-disp-int', { state: SshHostState.CONNECTING, generation: 2n }))
    expect(lifecycle.stateOf('gw-1', 'h-disp-int')).toBe('dispatching')

    // Superseding rolls back -> deferred internalRetry commit finishes cleanly in connecting (not wedged in dispatching).
    sup.rollback()
    expect(lifecycle.stateOf('gw-1', 'h-disp-int')).toBe('connecting')
    expect(revokeKey).toHaveBeenCalledWith('k3')
    expect(revokeKey).toHaveBeenCalledWith('k1')
    expect(revokeKey).not.toHaveBeenCalledWith('k2')

    lifecycle.resetAll()
  })

  it('adjusts mintRegistrationKey and extendRegistrationKey expiry for Hub clock skew using Date header or TTL cap', async () => {
    const now = Date.now()
    const hubTtlMs = 5 * 60_000

    // 1. Client lags 200s behind Hub with Date header -> local expiry matches now + 5m.
    const lagOffsetMs = 200_000
    const createSpy = vi.spyOn(workerClient, 'createRegistrationKey').mockImplementationOnce(async (_req, opts) => {
      opts?.onHeader?.(new Headers({
        date: new Date(now + lagOffsetMs).toUTCString(),
      }))
      return {
        registrationKey: 'k-lag-header',
        expiresAt: timestampFromDate(new Date(now + lagOffsetMs + hubTtlMs)),
      } as never
    })
    const lagLease = await mintRegistrationKey()
    expect(lagLease.registrationKey).toBe('k-lag-header')
    expect(lagLease.expiresAt).toBe(now + hubTtlMs)

    // 2. Client leads 200s ahead of Hub with Date header -> local expiry still matches now + 5m.
    const leadOffsetMs = -200_000
    createSpy.mockImplementationOnce(async (_req, opts) => {
      opts?.onHeader?.(new Headers({
        date: new Date(now + leadOffsetMs).toUTCString(),
      }))
      return {
        registrationKey: 'k-lead-header',
        expiresAt: timestampFromDate(new Date(now + leadOffsetMs + hubTtlMs)),
      } as never
    })
    const leadLease = await mintRegistrationKey()
    expect(leadLease.expiresAt).toBe(now + hubTtlMs)

    // 3. No Date header and client lags 200s behind Hub -> capped at local now + 5m.
    const extendSpy = vi.spyOn(workerClient, 'extendRegistrationKey').mockImplementationOnce(async () => ({
      expiresAt: timestampFromDate(new Date(now + lagOffsetMs + hubTtlMs)),
    }) as never)
    const extended = await extendRegistrationKey('k-lag-header')
    expect(extended).toBe(now + hubTtlMs)

    createSpy.mockRestore()
    extendSpy.mockRestore()
  })

  it('keeps reactive stateOf subscribers alive across cancelHost, clearGateway, and resetAll', () => {
    const lifecycle = createSshKeyLifecycle()
    const seen: unknown[] = []

    const dispose = createRoot((d) => {
      createEffect(() => {
        seen.push(lifecycle.stateOf('gw-1', 'h-sub'))
      })
      return d
    })
    try {
      expect(seen).toEqual(['idle'])

      // Canceling while already idle must not orphan an active reactive subscriber.
      lifecycle.cancelHost('gw-1', 'h-sub')
      const h1 = lifecycle.trackAttempt('gw-1', 'h-sub')!
      expect(seen).toEqual(['idle', 'dispatching'])

      h1.commit(makeHost('h-sub', { state: SshHostState.CONNECTING, generation: 1n }))
      expect(seen).toEqual(['idle', 'dispatching', 'connecting'])

      lifecycle.clearGateway('gw-1')
      expect(seen).toEqual([
        'idle',
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'gateway_offline' },
      ])

      lifecycle.trackAttempt('gw-1', 'h-sub')
      expect(seen).toEqual([
        'idle',
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'gateway_offline' },
        'dispatching',
      ])

      lifecycle.resetAll()
      expect(seen).toEqual([
        'idle',
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'gateway_offline' },
        'dispatching',
        { kind: 'aborted', reason: 'reset' },
      ])
    }
    finally {
      dispose()
    }
    expect(lifecycle.stateOf('gw-1', 'h-sub')).toBe('idle')
  })

  it('delivers typed abort reasons to all active observers, keeps rollback idle, and prunes after cleanup', () => {
    const lifecycle = createSshKeyLifecycle()

    // Unobserved abort settles directly to idle without retaining an aborted entry.
    const unobserved = lifecycle.trackAttempt('gw-1', 'h-unobs')
    unobserved.commit(makeHost('h-unobs', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.cancelHost('gw-1', 'h-unobs', 'host_removed')
    expect(lifecycle.stateOf('gw-1', 'h-unobs')).toBe('idle')

    // All five abort reasons and rollback -> idle with a live observer.
    const seen: unknown[] = []
    const dispose = createRoot((d) => {
      createEffect(() => {
        seen.push(lifecycle.stateOf('gw-1', 'h-reasons'))
      })
      return d
    })
    try {
      const h1 = lifecycle.trackAttempt('gw-1', 'h-reasons')
      h1.commit(makeHost('h-reasons', { state: SshHostState.CONNECTING, generation: 1n }))
      lifecycle.observeHostUpdate('gw-1', makeHost('h-reasons', { state: SshHostState.DISCONNECTED, generation: 1n }))

      const h2 = lifecycle.trackAttempt('gw-1', 'h-reasons')
      h2.commit(makeHost('h-reasons', { state: SshHostState.CONNECTING, generation: 2n }))
      lifecycle.cancelHost('gw-1', 'h-reasons', 'host_removed')

      const h3 = lifecycle.trackAttempt('gw-1', 'h-reasons')
      h3.commit(makeHost('h-reasons', { state: SshHostState.CONNECTING, generation: 3n }))
      lifecycle.cancelHost('gw-1', 'h-reasons')

      const h4 = lifecycle.trackAttempt('gw-1', 'h-reasons')
      h4.rollback()

      expect(seen).toEqual([
        'idle',
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'disconnected' },
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'host_removed' },
        'dispatching',
        'connecting',
        { kind: 'aborted', reason: 'canceled' },
        'dispatching',
        'idle',
      ])
    }
    finally {
      dispose()
    }

    // Two concurrent observers: first disposes itself upon seeing abort, second still receives it, then slot prunes.
    const seenA: unknown[] = []
    const seenB: unknown[] = []
    let disposeA!: () => void
    let disposeB!: () => void
    createRoot((d) => {
      disposeA = d
      createEffect(() => {
        const s = lifecycle.stateOf('gw-2', 'h-multi')
        seenA.push(s)
        if (typeof s === 'object' && s.kind === 'aborted')
          disposeA()
      })
    })
    createRoot((d) => {
      disposeB = d
      createEffect(() => {
        seenB.push(lifecycle.stateOf('gw-2', 'h-multi'))
      })
    })
    try {
      const hm = lifecycle.trackAttempt('gw-2', 'h-multi')
      hm.commit(makeHost('h-multi', { state: SshHostState.CONNECTING, generation: 1n }))
      lifecycle.clearGateway('gw-2')
      expect(seenA.at(-1)).toEqual({ kind: 'aborted', reason: 'gateway_offline' })
      expect(seenB.at(-1)).toEqual({ kind: 'aborted', reason: 'gateway_offline' })
    }
    finally {
      disposeA()
      disposeB()
    }
    expect(lifecycle.stateOf('gw-2', 'h-multi')).toBe('idle')
  })

  it('does not stop renewal timer for a replacement key when a prior key extend rejects with NotFound', async () => {
    const firstExtend = deferred<number | null>()
    const extendKey = vi.fn<(_key: string) => Promise<number | null>>()
      .mockReturnValueOnce(firstExtend.promise)
      .mockResolvedValue(Date.now() + 300_000)
    const lifecycle = createSshKeyLifecycle({ extendRegistrationKey: extendKey })

    const h1 = lifecycle.trackAttempt('gw-1', 'h-rot', { registrationKey: 'k-old', expiresAt: Date.now() + 60_000 })!
    h1.commit(makeHost('h-rot', { state: SshHostState.CONNECTING, generation: 1n }))

    // First renewal starts for k-old and stays in flight.
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledExactlyOnceWith('k-old')

    // Internal retry rotates to k-new while k-old's extend is still pending.
    const retryHandle = lifecycle.trackInternalRetry(
      'gw-1',
      'h-rot',
      h1.attemptId,
      { registrationKey: 'k-new', expiresAt: Date.now() + 60_000 },
    )!
    retryHandle.commit(makeHost('h-rot', { state: SshHostState.CONNECTING, generation: 2n }))

    // k-old's in-flight extend fails permanently (NotFound because k-old was revoked).
    firstExtend.reject(new ConnectError('registration key not found', Code.NotFound))
    await flush()

    // k-new's renewal timer must still fire on the next 30s tick.
    await vi.advanceTimersByTimeAsync(SSH_KEY_EXTEND_POLL_MS)
    expect(extendKey).toHaveBeenCalledTimes(2)
    expect(extendKey).toHaveBeenLastCalledWith('k-new')

    lifecycle.resetAll()
  })

  it('uses per-attempt connectRunner on trackAttempt and returns null from trackInternalRetry for stale attempt ids', async () => {
    const defaultRunner = vi.fn()
    let lifecycle!: ReturnType<typeof createSshKeyLifecycle>
    const attemptRunner = vi.fn(async (req: InternalConnectRetryRequest) => {
      const retryHandle = lifecycle.trackInternalRetry(
        req.gatewayWorkerId,
        req.id,
        req.expectedAttemptId,
        { registrationKey: 'k-attempt-retry', expiresAt: Date.now() + 300_000 },
      )!
      const nextHost = makeHost(req.id, { state: SshHostState.CONNECTING, generation: 2n })
      retryHandle.commit(nextHost)
      return nextHost
    })
    lifecycle = createSshKeyLifecycle({ connectRunner: defaultRunner })

    const h1 = lifecycle.trackAttempt('gw-1', 'h-runner', undefined, attemptRunner)
    h1.commit(makeHost('h-runner', { state: SshHostState.CONNECTING, generation: 1n }))

    expect(lifecycle.trackInternalRetry('gw-1', 'h-runner', h1.attemptId + 99)).toBeNull()

    lifecycle.observeHostUpdate('gw-1', makeHost('h-runner', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      generation: 1n,
    }))
    await flush()

    expect(attemptRunner).toHaveBeenCalledTimes(1)
    expect(defaultRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-1', 'h-runner')).toBe('connecting')

    lifecycle.cancelHost('gw-1', 'h-runner')
    expect(lifecycle.trackInternalRetry('gw-1', 'h-runner', h1.attemptId)).toBeNull()
  })

  it('settles AUTH_REQUIRED without retrying and forwards isLocalGateway on REGISTRATION_REQUIRED retries', async () => {
    const connectRunner = vi.fn<(_req: InternalConnectRetryRequest) => Promise<SshHost | undefined>>()
    const lifecycle = createSshKeyLifecycle({ connectRunner })

    const authHandle = lifecycle.trackAttempt('gw-local', 'h-auth', undefined, connectRunner, { isLocalGateway: true })
    authHandle.commit(makeHost('h-auth', { state: SshHostState.CONNECTING, generation: 1n }))
    const authRequiredHost = makeHost('h-auth', {
      state: SshHostState.ERROR,
      stage: SshHostStage.AWAITING_AUTH,
      errorCode: SshErrorCode.AUTH_REQUIRED,
      generation: 1n,
    })
    lifecycle.observeHostUpdate('gw-local', authRequiredHost)
    await flush()
    expect(connectRunner).not.toHaveBeenCalled()
    expect(lifecycle.stateOf('gw-local', 'h-auth')).toEqual({ kind: 'error', host: authRequiredHost })

    connectRunner.mockResolvedValueOnce(makeHost('h-reg', { state: SshHostState.CONNECTING, generation: 2n }))
    const regHandle = lifecycle.trackAttempt('gw-local', 'h-reg', undefined, connectRunner, { isLocalGateway: true })
    regHandle.commit(makeHost('h-reg', { state: SshHostState.CONNECTING, generation: 1n }))
    lifecycle.observeHostUpdate('gw-local', makeHost('h-reg', {
      state: SshHostState.ERROR,
      errorCode: SshErrorCode.REGISTRATION_REQUIRED,
      generation: 1n,
    }))
    await flush()

    expect(connectRunner).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      gatewayWorkerId: 'gw-local',
      id: 'h-reg',
      forceMintKey: true,
      isLocalGateway: true,
    }))
    lifecycle.resetAll()
  })
})
