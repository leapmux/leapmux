import type { Accessor, Setter } from 'solid-js'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerClient } from '~/api/clients'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'

// Matches RegisterWorkerDialog's 30s cadence. Threshold uses a 10s clock-skew
// margin below the Hub's 2-minute RegistrationKeyExtendBuffer.
export const SSH_KEY_EXTEND_POLL_MS = 30_000
export const SSH_KEY_EXTEND_THRESHOLD_MS = 110_000
const DEFAULT_REGISTRATION_KEY_TTL_MS = 5 * 60_000

export interface RegistrationKeyLease {
  registrationKey: string
  /** Epoch milliseconds when the key expires, or 0 when unknown. */
  expiresAt: number
}

export type SshKeyLifecycleState
  = | 'idle'
    | 'dispatching'
    | 'connecting'
    | 'verifying'
    | 'retrying'
    | { kind: 'verified', workerId: string }
    | { kind: 'error', host: SshHost, errorMessage?: string }

export interface ActiveSshAttempt {
  attemptId: number
  phase: 'dispatching' | 'connecting' | 'verifying' | 'retrying'
  dispatchPromise: Promise<SshHost> | undefined
  lastHost: SshHost | undefined
}

export interface TrackAttemptHandle {
  attemptId: number
  setDispatchPromise: (promise: Promise<SshHost>) => void
  commit: (respHost: SshHost, mergedStoreHost?: SshHost) => void
  rollback: () => void
}

export interface TrackAttemptOptions {
  internalRetry?: boolean
  expectedAttemptId?: number
}

export interface InternalConnectRetryRequest {
  gatewayWorkerId: string
  id: string
  expectedAttemptId: number
  forceMintKey?: boolean
  resetStaleRegistration?: boolean
  registrationKey?: RegistrationKeyLease
}

export type InternalConnectRunner = (req: InternalConnectRetryRequest) => Promise<SshHost | undefined>

export interface SshKeyLifecycleDeps {
  createRegistrationKey?: () => Promise<RegistrationKeyLease>
  extendRegistrationKey?: (registrationKey: string) => Promise<number | null>
  revokeRegistrationKey?: (registrationKey: string) => Promise<void>
  getWorker?: (workerId: string) => Promise<unknown>
  connectRunner?: InternalConnectRunner
  now?: () => number
}

/** Mint a fresh single-use Hub worker registration key with its expiry timestamp. */
export async function mintRegistrationKey(): Promise<RegistrationKeyLease> {
  const resp = await workerClient.createRegistrationKey({})
  if (!resp.registrationKey)
    throw new Error('The Hub did not return a registration key.')
  const expiresAt = resp.expiresAt
    ? timestampDate(resp.expiresAt).getTime()
    : Date.now() + DEFAULT_REGISTRATION_KEY_TTL_MS
  return {
    registrationKey: resp.registrationKey,
    expiresAt,
  }
}

/** Extend a Hub registration key; returns the updated expiry epoch ms or null. */
export async function extendRegistrationKey(registrationKey: string): Promise<number | null> {
  const resp = await workerClient.extendRegistrationKey({ registrationKey })
  return resp.expiresAt
    ? timestampDate(resp.expiresAt).getTime()
    : null
}

/**
 * Revoke a Hub registration key best-effort without throwing or masking a
 * caller error. `Code.NotFound` (already consumed or expired) is ignored.
 */
export async function revokeRegistrationKeyBestEffort(registrationKey: string | undefined): Promise<void> {
  if (!registrationKey)
    return
  try {
    await workerClient.revokeRegistrationKey({ registrationKey })
  }
  catch {
    // Best-effort cleanup; never mask the caller's error.
  }
}

function isNotFoundError(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.NotFound
}

function entryKey(gatewayWorkerId: string, hostId: string): string {
  return `${gatewayWorkerId}\0${hostId}`
}

interface AttemptEntry {
  key: string
  gatewayWorkerId: string
  hostId: string
  attemptId: number
  phase: 'dispatching' | 'connecting' | 'verifying' | 'retrying'
  generation: bigint
  keyLease: RegistrationKeyLease | undefined
  /** Prior key held during an in-flight internal retry that minted a replacement key. */
  pendingPrevKey: string | undefined
  internalDispatchToken: number
  timer: ReturnType<typeof setInterval> | undefined
  extending: boolean
  dispatchPromise: Promise<SshHost> | undefined
  lastHost: SshHost | undefined
  retriedRegistrationRequired: boolean
  retriedStaleState: boolean
  verifying: boolean
  prior: AttemptEntry | undefined
  settled: boolean
}

export function createSshKeyLifecycle(deps: SshKeyLifecycleDeps = {}) {
  const extendKeyFn = deps.extendRegistrationKey ?? extendRegistrationKey
  const revokeKeyFn = deps.revokeRegistrationKey ?? revokeRegistrationKeyBestEffort
  const getWorkerFn = deps.getWorker ?? ((workerId: string) => workerClient.getWorker({ workerId }))
  const nowFn = deps.now ?? (() => Date.now())
  let connectRunner: InternalConnectRunner | undefined = deps.connectRunner

  const entries = new Map<string, AttemptEntry>()
  const stateSignals = new Map<string, [Accessor<SshKeyLifecycleState>, Setter<SshKeyLifecycleState>]>()
  const gatewayGenerations = new Map<string, number>()
  let globalGeneration = 0
  let nextAttemptId = 0
  let nextInternalDispatchToken = 0

  function ensureSignal(key: string): [Accessor<SshKeyLifecycleState>, Setter<SshKeyLifecycleState>] {
    let pair = stateSignals.get(key)
    if (!pair) {
      pair = createSignal<SshKeyLifecycleState>('idle')
      stateSignals.set(key, pair)
    }
    return pair
  }

  function setState(key: string, next: SshKeyLifecycleState): void {
    const pair = stateSignals.get(key)
    if (pair) {
      pair[1](() => next)
      return
    }
    if (next !== 'idle')
      ensureSignal(key)[1](() => next)
  }

  function stopRenewalTimer(entry: AttemptEntry): void {
    if (entry.timer !== undefined) {
      clearInterval(entry.timer)
      entry.timer = undefined
    }
  }

  async function tickRenewal(entry: AttemptEntry): Promise<void> {
    if (entry.settled || entry.extending)
      return
    const lease = entry.keyLease
    if (!lease || !lease.registrationKey || lease.expiresAt <= 0)
      return
    const remaining = lease.expiresAt - nowFn()
    if (remaining >= SSH_KEY_EXTEND_THRESHOLD_MS)
      return
    entry.extending = true
    const keyAtStart = lease.registrationKey
    try {
      const nextExpiresAt = await extendKeyFn(keyAtStart)
      if (!entry.settled && entry.keyLease?.registrationKey === keyAtStart && nextExpiresAt !== null) {
        entry.keyLease = {
          registrationKey: keyAtStart,
          expiresAt: nextExpiresAt,
        }
      }
    }
    catch {
      // Transient extension failure; next 30s tick retries.
    }
    finally {
      entry.extending = false
    }
  }

  function startRenewalTimer(entry: AttemptEntry): void {
    stopRenewalTimer(entry)
    if (!entry.keyLease || !entry.keyLease.registrationKey || entry.keyLease.expiresAt <= 0)
      return
    entry.timer = setInterval(() => {
      void tickRenewal(entry)
    }, SSH_KEY_EXTEND_POLL_MS)
  }

  function revokeSafely(registrationKey: string | undefined, excluded?: ReadonlySet<string>): void {
    if (!registrationKey)
      return
    if (excluded?.has(registrationKey))
      return
    void Promise.resolve(revokeKeyFn(registrationKey)).catch(() => {})
  }

  function collectActiveKeys(key: string, skipEntry?: AttemptEntry): Set<string> {
    const activeKeys = new Set<string>()
    let cur = entries.get(key)
    while (cur) {
      if (cur !== skipEntry && !cur.settled) {
        if (cur.keyLease?.registrationKey)
          activeKeys.add(cur.keyLease.registrationKey)
        if (cur.pendingPrevKey)
          activeKeys.add(cur.pendingPrevKey)
      }
      cur = cur.prior
    }
    return activeKeys
  }

  function teardownSingle(entry: AttemptEntry, excluded?: ReadonlySet<string>): void {
    entry.settled = true
    entry.dispatchPromise = undefined
    stopRenewalTimer(entry)
    const keyToRevoke = entry.keyLease?.registrationKey
    const prevKeyToRevoke = entry.pendingPrevKey
    entry.keyLease = undefined
    entry.pendingPrevKey = undefined
    revokeSafely(keyToRevoke, excluded)
    if (prevKeyToRevoke && prevKeyToRevoke !== keyToRevoke)
      revokeSafely(prevKeyToRevoke, excluded)
  }

  function teardownChain(head: AttemptEntry | undefined, excludeKey?: string): void {
    const excluded = new Set<string>()
    if (excludeKey)
      excluded.add(excludeKey)
    let cur = head
    while (cur) {
      const next = cur.prior
      cur.prior = undefined
      if (!cur.settled) {
        const k = cur.keyLease?.registrationKey
        const pk = cur.pendingPrevKey
        teardownSingle(cur, excluded)
        if (k)
          excluded.add(k)
        if (pk)
          excluded.add(pk)
      }
      cur = next
    }
  }

  function settleWithError(entry: AttemptEntry, host: SshHost, errorMessage?: string): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    setState(entry.key, errorMessage !== undefined
      ? { kind: 'error', host, errorMessage }
      : { kind: 'error', host })
  }

  function settleVerified(entry: AttemptEntry, workerId: string): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    setState(entry.key, { kind: 'verified', workerId })
  }

  function settleIdle(entry: AttemptEntry): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    setState(entry.key, 'idle')
  }

  async function runInternalRetry(entry: AttemptEntry, host: SshHost, req: InternalConnectRetryRequest): Promise<void> {
    if (!connectRunner) {
      settleWithError(entry, host, 'SSH reconnect handler is unavailable.')
      return
    }
    try {
      await connectRunner(req)
    }
    catch (err) {
      if (entries.get(entry.key) === entry && !entry.settled)
        settleWithError(entry, host, formatErrorMessage(err))
    }
  }

  async function verifyConnectedWorker(entry: AttemptEntry, host: SshHost): Promise<void> {
    try {
      await getWorkerFn(host.workerId)
      if (entries.get(entry.key) !== entry || entry.settled)
        return
      settleVerified(entry, host.workerId)
    }
    catch (err) {
      if (entries.get(entry.key) !== entry || entry.settled)
        return
      if (isNotFoundError(err) && !entry.retriedStaleState) {
        entry.retriedStaleState = true
        entry.verifying = false
        entry.phase = 'retrying'
        setState(entry.key, 'retrying')
        const heldLease = entry.keyLease?.registrationKey
          ? { ...entry.keyLease }
          : undefined
        void runInternalRetry(entry, host, {
          gatewayWorkerId: entry.gatewayWorkerId,
          id: entry.hostId,
          expectedAttemptId: entry.attemptId,
          resetStaleRegistration: true,
          ...(heldLease !== undefined
            ? { registrationKey: heldLease }
            : {}),
        })
        return
      }
      const message = isNotFoundError(err)
        ? 'Remote Worker did not register on the Hub after resetting stale registration.'
        : formatErrorMessage(err)
      settleWithError(entry, host, message)
    }
  }

  function observeHostUpdate(gatewayWorkerId: string, host: SshHost): void {
    const key = entryKey(gatewayWorkerId, host.id)
    const entry = entries.get(key)
    if (!entry || entry.settled)
      return
    if (entry.phase === 'dispatching' || entry.phase === 'retrying')
      return
    const hostGen = host.status?.generation ?? 0n
    if (hostGen < entry.generation)
      return
    entry.lastHost = host

    const state = host.status?.state ?? SshHostState.UNSPECIFIED
    const errorCode = host.status?.errorCode ?? SshErrorCode.UNSPECIFIED

    if (state === SshHostState.CONNECTED && host.workerId) {
      if (entry.verifying)
        return
      entry.verifying = true
      entry.phase = 'verifying'
      setState(key, 'verifying')
      void verifyConnectedWorker(entry, host)
      return
    }

    if (state === SshHostState.ERROR) {
      if (errorCode === SshErrorCode.REGISTRATION_REQUIRED && !entry.retriedRegistrationRequired) {
        entry.retriedRegistrationRequired = true
        entry.verifying = false
        entry.phase = 'retrying'
        setState(key, 'retrying')
        void runInternalRetry(entry, host, {
          gatewayWorkerId,
          id: host.id,
          expectedAttemptId: entry.attemptId,
          forceMintKey: true,
        })
        return
      }
      settleWithError(entry, host)
      return
    }

    if (state === SshHostState.DISCONNECTED)
      settleIdle(entry)
  }

  function trackAttempt(
    gatewayWorkerId: string,
    hostId: string,
    keyLease?: RegistrationKeyLease,
    opts?: TrackAttemptOptions,
  ): TrackAttemptHandle | null {
    const key = entryKey(gatewayWorkerId, hostId)
    const normalizedLease = keyLease?.registrationKey
      ? { ...keyLease }
      : undefined

    if (opts?.internalRetry) {
      const existing = entries.get(key)
      if (!existing || existing.settled || existing.attemptId !== opts.expectedAttemptId)
        return null

      const prevKeyLease = existing.keyLease
        ? { ...existing.keyLease }
        : undefined
      const prevPhase = existing.phase
      const dispatchToken = ++nextInternalDispatchToken
      const mintedReplacement = Boolean(
        normalizedLease?.registrationKey
        && normalizedLease.registrationKey !== prevKeyLease?.registrationKey,
      )

      existing.internalDispatchToken = dispatchToken
      existing.phase = 'dispatching'
      existing.verifying = false
      existing.dispatchPromise = undefined
      if (normalizedLease) {
        if (mintedReplacement) {
          // If an earlier un-committed prev key existed, clean it up before replacing.
          if (existing.pendingPrevKey && existing.pendingPrevKey !== prevKeyLease?.registrationKey)
            revokeSafely(existing.pendingPrevKey)
          existing.pendingPrevKey = prevKeyLease?.registrationKey
          existing.keyLease = normalizedLease
          startRenewalTimer(existing)
        }
        else {
          existing.keyLease = normalizedLease
          if (existing.timer === undefined)
            startRenewalTimer(existing)
        }
      }
      setState(key, 'retrying')

      return {
        attemptId: existing.attemptId,
        setDispatchPromise(promise: Promise<SshHost>) {
          if (entries.get(key) === existing && !existing.settled && existing.internalDispatchToken === dispatchToken)
            existing.dispatchPromise = promise
        },
        commit(respHost: SshHost, mergedStoreHost?: SshHost) {
          if (entries.get(key) !== existing || existing.settled || existing.internalDispatchToken !== dispatchToken) {
            if (mintedReplacement && normalizedLease?.registrationKey)
              revokeSafely(normalizedLease.registrationKey, collectActiveKeys(key))
            return
          }
          const obsoletePrevKey = existing.pendingPrevKey
          existing.pendingPrevKey = undefined
          if (obsoletePrevKey && obsoletePrevKey !== existing.keyLease?.registrationKey)
            revokeSafely(obsoletePrevKey)

          existing.generation = respHost.status?.generation ?? 0n
          existing.dispatchPromise = undefined
          existing.phase = 'connecting'
          const candidate = mergedStoreHost && (mergedStoreHost.status?.generation ?? 0n) >= existing.generation
            ? mergedStoreHost
            : respHost
          existing.lastHost = candidate
          setState(key, 'connecting')
          observeHostUpdate(gatewayWorkerId, candidate)
        },
        rollback() {
          if (entries.get(key) !== existing || existing.settled || existing.internalDispatchToken !== dispatchToken) {
            if (mintedReplacement && normalizedLease?.registrationKey)
              revokeSafely(normalizedLease.registrationKey, collectActiveKeys(key))
            return
          }
          existing.dispatchPromise = undefined
          existing.pendingPrevKey = undefined
          if (mintedReplacement) {
            stopRenewalTimer(existing)
            const droppedKey = existing.keyLease?.registrationKey
            existing.keyLease = prevKeyLease
            if (existing.keyLease)
              startRenewalTimer(existing)
            revokeSafely(droppedKey, prevKeyLease?.registrationKey
              ? new Set([prevKeyLease.registrationKey])
              : undefined)
          }
          existing.phase = prevPhase
        },
      }
    }

    const attemptId = ++nextAttemptId
    const prior = entries.get(key)
    const entry: AttemptEntry = {
      key,
      gatewayWorkerId,
      hostId,
      attemptId,
      phase: 'dispatching',
      generation: 0n,
      keyLease: normalizedLease,
      pendingPrevKey: undefined,
      internalDispatchToken: 0,
      timer: undefined,
      extending: false,
      dispatchPromise: undefined,
      lastHost: prior?.lastHost,
      retriedRegistrationRequired: false,
      retriedStaleState: false,
      verifying: false,
      prior,
      settled: false,
    }
    entries.set(key, entry)
    startRenewalTimer(entry)
    setState(key, 'dispatching')

    return {
      attemptId,
      setDispatchPromise(promise: Promise<SshHost>) {
        if (entries.get(key) === entry && !entry.settled)
          entry.dispatchPromise = promise
      },
      commit(respHost: SshHost, mergedStoreHost?: SshHost) {
        if (entries.get(key) !== entry || entry.settled) {
          if (!entry.settled) {
            const activeKeys = collectActiveKeys(key, entry)
            teardownSingle(entry, activeKeys)
          }
          return
        }
        const priorChain = entry.prior
        entry.prior = undefined
        teardownChain(priorChain, entry.keyLease?.registrationKey)

        entry.generation = respHost.status?.generation ?? 0n
        entry.dispatchPromise = undefined
        entry.phase = 'connecting'
        const candidate = mergedStoreHost && (mergedStoreHost.status?.generation ?? 0n) >= entry.generation
          ? mergedStoreHost
          : respHost
        entry.lastHost = candidate
        setState(key, 'connecting')
        observeHostUpdate(gatewayWorkerId, candidate)
      },
      rollback() {
        if (entries.get(key) !== entry || entry.settled) {
          if (!entry.settled) {
            const activeKeys = collectActiveKeys(key, entry)
            teardownSingle(entry, activeKeys)
          }
          return
        }
        let restored: AttemptEntry | undefined = entry.prior
        while (restored && restored.settled)
          restored = restored.prior
        entry.prior = undefined

        const restoredKeys = new Set<string>()
        let scan = restored
        while (scan) {
          if (!scan.settled) {
            if (scan.keyLease?.registrationKey)
              restoredKeys.add(scan.keyLease.registrationKey)
            if (scan.pendingPrevKey)
              restoredKeys.add(scan.pendingPrevKey)
          }
          scan = scan.prior
        }
        teardownSingle(entry, restoredKeys)

        if (restored) {
          entries.set(key, restored)
          setState(key, restored.phase)
        }
        else {
          entries.delete(key)
          setState(key, 'idle')
        }
      },
    }
  }

  function activeAttemptOf(gatewayWorkerId: string, hostId: string): ActiveSshAttempt | undefined {
    const entry = entries.get(entryKey(gatewayWorkerId, hostId))
    if (!entry || entry.settled)
      return undefined
    return {
      attemptId: entry.attemptId,
      phase: entry.phase,
      dispatchPromise: entry.dispatchPromise,
      lastHost: entry.lastHost,
    }
  }

  function isAttemptActive(gatewayWorkerId: string, hostId: string, attemptId: number): boolean {
    const entry = entries.get(entryKey(gatewayWorkerId, hostId))
    return entry !== undefined && !entry.settled && entry.attemptId === attemptId
  }

  function gatewayGenerationOf(gatewayWorkerId: string): string {
    return `${globalGeneration}:${gatewayGenerations.get(gatewayWorkerId) ?? 0}`
  }

  function stateOf(gatewayWorkerId: string, hostId: string): SshKeyLifecycleState {
    return ensureSignal(entryKey(gatewayWorkerId, hostId))[0]()
  }

  function cancelHost(gatewayWorkerId: string, hostId: string): void {
    const key = entryKey(gatewayWorkerId, hostId)
    const entry = entries.get(key)
    if (entry) {
      entries.delete(key)
      teardownChain(entry)
    }
    setState(key, 'idle')
  }

  function clearGateway(gatewayWorkerId: string): void {
    gatewayGenerations.set(gatewayWorkerId, (gatewayGenerations.get(gatewayWorkerId) ?? 0) + 1)
    for (const [key, entry] of [
      ...entries.entries(),
    ]) {
      if (entry.gatewayWorkerId === gatewayWorkerId) {
        entries.delete(key)
        teardownChain(entry)
      }
    }
    const prefix = `${gatewayWorkerId}\0`
    for (const [key, [, set]] of stateSignals.entries()) {
      if (key.startsWith(prefix))
        set(() => 'idle')
    }
  }

  function resetAll(): void {
    globalGeneration++
    gatewayGenerations.clear()
    for (const [key, entry] of [
      ...entries.entries(),
    ]) {
      entries.delete(key)
      teardownChain(entry)
    }
    for (const [, [, set]] of stateSignals.entries())
      set(() => 'idle')
  }

  function setConnectRunner(runner: InternalConnectRunner): void {
    connectRunner = runner
  }

  return {
    trackAttempt,
    activeAttemptOf,
    isAttemptActive,
    gatewayGenerationOf,
    stateOf,
    observeHostUpdate,
    cancelHost,
    clearGateway,
    resetAll,
    setConnectRunner,
  }
}

export type SshKeyLifecycle = ReturnType<typeof createSshKeyLifecycle>

export const sshKeyLifecycle: SshKeyLifecycle = createSshKeyLifecycle()
