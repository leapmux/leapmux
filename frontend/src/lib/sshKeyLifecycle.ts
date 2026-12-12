import type { Accessor, Setter } from 'solid-js'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createSignal, getOwner, onCleanup, untrack } from 'solid-js'
import { workerClient } from '~/api/clients'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { getOrCreate } from '~/lib/getOrCreate'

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

export type SshKeyLifecycleAbortReason
  = | 'gateway_offline'
    | 'host_removed'
    | 'disconnected'
    | 'canceled'
    | 'reset'

export type SshKeyLifecycleState
  = | 'idle'
    | 'dispatching'
    | 'connecting'
    | 'verifying'
    | 'retrying'
    | { kind: 'verified', workerId: string, online?: boolean }
    | { kind: 'error', host: SshHost, errorMessage?: string, registrationMissing?: true }
    | { kind: 'aborted', reason: SshKeyLifecycleAbortReason }

export type RegistrationRecovery = 'automatic' | 'confirm' | 'confirmed'

export interface ActiveSshAttempt {
  registrationRecovery: RegistrationRecovery
  attemptId: number
  phase: 'dispatching' | 'connecting' | 'verifying' | 'retrying'
  dispatchPromise: Promise<SshHost> | undefined
  lastHost: SshHost | undefined
}

export interface TrackAttemptHandle {
  acceptsReply: (host: SshHost) => boolean
  markResetSubmitted: () => void
  attemptId: number
  setDispatchPromise: (promise: Promise<SshHost>) => void
  attachKeyLease: (keyLease: RegistrationKeyLease) => boolean
  commit: (respHost: SshHost, mergedStoreHost?: SshHost) => void
  rollback: (latestHost?: SshHost) => void
}

export type InternalRetryHandle = Omit<TrackAttemptHandle, 'acceptsReply' | 'attachKeyLease' | 'markResetSubmitted'>

export interface InternalConnectRetryRequest {
  registrationRecovery?: RegistrationRecovery
  gatewayWorkerId: string
  id: string
  expectedAttemptId: number
  forceMintKey?: boolean
  resetStaleRegistration?: boolean
  registrationKey?: RegistrationKeyLease
  isLocalGateway: boolean
}

export type InternalConnectRunner = (req: InternalConnectRetryRequest) => Promise<SshHost | undefined>

export interface SshKeyLifecycleDeps {
  extendRegistrationKey?: (registrationKey: string) => Promise<number | null>
  revokeRegistrationKey?: (registrationKey: string) => Promise<void>
  getWorker?: (workerId: string) => Promise<unknown>
  connectRunner?: InternalConnectRunner
  now?: () => number
}

function parseDateHeader(headers: Headers): number | null {
  const raw = headers.get('date')
  if (!raw)
    return null
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed)
    ? parsed
    : null
}

function normalizeServerExpiry(
  serverExpiresAtMs: number,
  localSentAtMs: number,
  serverDateMs: number | null,
): number {
  if (serverDateMs !== null) {
    const ttlMs = Math.max(0, serverExpiresAtMs - serverDateMs)
    return localSentAtMs + ttlMs
  }
  // Without a Hub Date header, cap remaining lifetime at the Hub's
  // RegistrationKeyTTL so a lagging client clock cannot delay renewal
  // past Hub expiry.
  return Math.min(serverExpiresAtMs, localSentAtMs + DEFAULT_REGISTRATION_KEY_TTL_MS)
}

/** Mint a fresh single-use Hub worker registration key with its expiry timestamp. */
export async function mintRegistrationKey(): Promise<RegistrationKeyLease> {
  const sentAt = Date.now()
  let serverDateMs: number | null = null
  const resp = await workerClient.createRegistrationKey({}, {
    onHeader(headers) {
      serverDateMs = parseDateHeader(headers)
    },
  })
  if (!resp.registrationKey)
    throw new Error('The Hub did not return a registration key.')
  const expiresAt = resp.expiresAt
    ? normalizeServerExpiry(timestampDate(resp.expiresAt).getTime(), sentAt, serverDateMs)
    : sentAt + DEFAULT_REGISTRATION_KEY_TTL_MS
  return {
    registrationKey: resp.registrationKey,
    expiresAt,
  }
}

/** Extend a Hub registration key; returns the updated expiry epoch ms or null. */
export async function extendRegistrationKey(registrationKey: string): Promise<number | null> {
  const sentAt = Date.now()
  let serverDateMs: number | null = null
  const resp = await workerClient.extendRegistrationKey({ registrationKey }, {
    onHeader(headers) {
      serverDateMs = parseDateHeader(headers)
    },
  })
  return resp.expiresAt
    ? normalizeServerExpiry(timestampDate(resp.expiresAt).getTime(), sentAt, serverDateMs)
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

function isPermanentExtendError(err: unknown): boolean {
  if (!(err instanceof ConnectError))
    return false
  if (err.code === Code.NotFound)
    return true
  if (err.code === Code.FailedPrecondition)
    return !err.rawMessage.toLowerCase().includes('not allowed yet')
  return false
}

function isWorkerOnlineResponse(resp: unknown): boolean {
  if (typeof resp !== 'object' || resp === null)
    return false
  const worker = (resp as { worker?: unknown }).worker
  return typeof worker === 'object' && worker !== null && (worker as { online?: unknown }).online === true
}

function computeRenewalDeadline(expiresAt: number, observedAt: number): number {
  if (expiresAt <= 0)
    return 0
  return Math.min(expiresAt, observedAt + DEFAULT_REGISTRATION_KEY_TTL_MS)
}

function entryKey(gatewayWorkerId: string, hostId: string): string {
  return `${gatewayWorkerId}\0${hostId}`
}

interface AttemptIdentity {
  registrationRecovery: RegistrationRecovery
  runtimeId: string
  attemptId: number
  generation: bigint
  workerId: string
}

interface StateSlot {
  identity: Accessor<AttemptIdentity | undefined>
  setIdentity: Setter<AttemptIdentity | undefined>
  read: Accessor<SshKeyLifecycleState>
  write: Setter<SshKeyLifecycleState>
  observers: number
  pendingAbortReads: number
  pruneScheduled: boolean
}

function isAbortedState(
  state: SshKeyLifecycleState,
): state is { kind: 'aborted', reason: SshKeyLifecycleAbortReason } {
  return typeof state === 'object' && state.kind === 'aborted'
}

interface AttemptEntry {
  runtimeId: string
  retiredRuntimeIds?: Set<string>
  registrationRecovery: RegistrationRecovery
  resetSubmitted: boolean
  key: string
  gatewayWorkerId: string
  hostId: string
  attemptId: number
  phase: 'dispatching' | 'connecting' | 'verifying' | 'retrying'
  generation: bigint
  keyLease: RegistrationKeyLease | undefined
  renewalExpiresAt: number
  /** Prior key held during an in-flight internal retry that minted a replacement key. */
  pendingPrevKey: string | undefined
  internalDispatchToken: number
  timer: ReturnType<typeof setInterval> | undefined
  extending: boolean
  dispatchPromise: Promise<SshHost> | undefined
  connectRunner: InternalConnectRunner | undefined
  lastHost: SshHost | undefined
  retriedRegistrationRequired: boolean
  retriedStaleState: boolean
  isLocalGateway: boolean
  resumeRetry?: () => void
  verificationToken: symbol | undefined
  prior: AttemptEntry | undefined
  deferredOutcome: ((latestHost?: SshHost) => void) | undefined
  settled: boolean
}

export function createSshKeyLifecycle(deps: SshKeyLifecycleDeps = {}) {
  const extendKeyFn = deps.extendRegistrationKey ?? extendRegistrationKey
  const revokeKeyFn = deps.revokeRegistrationKey ?? revokeRegistrationKeyBestEffort
  const getWorkerFn = deps.getWorker ?? ((workerId: string) => workerClient.getWorker({ workerId }))
  const nowFn = deps.now ?? (() => Date.now())
  const defaultConnectRunner = deps.connectRunner

  const entries = new Map<string, AttemptEntry>()
  const stateSignals = new Map<string, StateSlot>()
  const gatewayGenerations = new Map<string, number>()
  const hostGenerations = new Map<string, number>()
  let globalGeneration = 0
  let nextAttemptId = 0
  let nextInternalDispatchToken = 0

  function ensureSignal(key: string): StateSlot {
    return getOrCreate(stateSignals, key, () => {
      const [read, write] = createSignal<SshKeyLifecycleState>('idle')
      const [identity, setIdentity] = createSignal<AttemptIdentity>()
      return {
        identity,
        setIdentity,
        read,
        write,
        observers: 0,
        pendingAbortReads: 0,
        pruneScheduled: false,
      }
    })
  }

  function pruneIfUnusedIdle(key: string, slot: StateSlot): void {
    if (stateSignals.get(key) === slot && slot.observers === 0 && untrack(slot.read) === 'idle' && !entries.has(key))
      stateSignals.delete(key)
  }

  function pruneUnusedAbortedNow(key: string, slot: StateSlot): void {
    if (stateSignals.get(key) !== slot || slot.observers !== 0 || entries.has(key))
      return
    if (!isAbortedState(untrack(slot.read)))
      return
    slot.pendingAbortReads = 0
    slot.write(() => 'idle')
    stateSignals.delete(key)
  }

  function scheduleAbortedPrune(key: string, slot: StateSlot): void {
    if (slot.pruneScheduled)
      return
    slot.pruneScheduled = true
    queueMicrotask(() => {
      slot.pruneScheduled = false
      pruneUnusedAbortedNow(key, slot)
    })
  }

  function setState(key: string, next: SshKeyLifecycleState, owner = entries.get(key)): void {
    const slot = stateSignals.get(key) ?? (next !== 'idle'
      ? ensureSignal(key)
      : undefined)
    if (!slot)
      return
    slot.pendingAbortReads = 0
    batch(() => {
      // Keep the last dispatch ID until the final observer releases the idle slot.
      if (owner) {
        slot.setIdentity({
          registrationRecovery: owner.registrationRecovery,
          attemptId: owner.attemptId,
          generation: owner.generation,
          runtimeId: owner.runtimeId,
          workerId: owner.lastHost?.workerId ?? '',
        })
      }
      slot.write(() => next)
    })
    if (next === 'idle')
      pruneIfUnusedIdle(key, slot)
  }

  function attemptIdentityOf(gatewayWorkerId: string, hostId: string): AttemptIdentity | undefined {
    return stateSignals.get(entryKey(gatewayWorkerId, hostId))?.identity()
  }

  function settleAborted(key: string, reason: SshKeyLifecycleAbortReason, hadActiveEntry: boolean): void {
    const slot = stateSignals.get(key)
    if (hadActiveEntry && slot && slot.observers > 0) {
      slot.pendingAbortReads = slot.observers
      slot.write(() => ({ kind: 'aborted', reason }))
      return
    }
    setState(key, 'idle')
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
    if (!lease || !lease.registrationKey || entry.renewalExpiresAt <= 0)
      return
    const remaining = entry.renewalExpiresAt - nowFn()
    if (remaining >= SSH_KEY_EXTEND_THRESHOLD_MS)
      return
    entry.extending = true
    const keyAtStart = lease.registrationKey
    const sentAt = nowFn()
    try {
      const nextExpiresAt = await extendKeyFn(keyAtStart)
      if (!entry.settled && entry.keyLease?.registrationKey === keyAtStart && nextExpiresAt !== null) {
        entry.keyLease = {
          registrationKey: keyAtStart,
          expiresAt: nextExpiresAt,
        }
        entry.renewalExpiresAt = computeRenewalDeadline(nextExpiresAt, sentAt)
      }
    }
    catch (err) {
      if (!entry.settled && entry.keyLease?.registrationKey === keyAtStart && isPermanentExtendError(err))
        stopRenewalTimer(entry)
    }
    finally {
      entry.extending = false
    }
  }

  function startRenewalTimer(entry: AttemptEntry): void {
    stopRenewalTimer(entry)
    if (!entry.keyLease || !entry.keyLease.registrationKey || entry.renewalExpiresAt <= 0)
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

  function collectKeysFromChain(head: AttemptEntry | undefined, skipEntry?: AttemptEntry): Set<string> {
    const activeKeys = new Set<string>()
    let cur = head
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

  function collectActiveKeys(key: string, skipEntry?: AttemptEntry): Set<string> {
    return collectKeysFromChain(entries.get(key), skipEntry)
  }

  function teardownSingle(entry: AttemptEntry, excluded?: ReadonlySet<string>): void {
    entry.settled = true
    entry.resumeRetry?.()
    delete entry.resumeRetry
    entry.dispatchPromise = undefined
    entry.connectRunner = undefined
    entry.deferredOutcome = undefined
    entry.renewalExpiresAt = 0
    stopRenewalTimer(entry)
    const keyToRevoke = entry.keyLease?.registrationKey
    const prevKeyToRevoke = entry.pendingPrevKey
    entry.keyLease = undefined
    entry.pendingPrevKey = undefined
    // The replacement can still consume this single-use key after a lost
    // acknowledgment. Stop extending it and let the Hub enforce expiry.
    if (!entry.resetSubmitted)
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

  function settleWithError(entry: AttemptEntry, host: SshHost, errorMessage?: string, registrationMissing = false): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    setState(entry.key, {
      kind: 'error',
      host,
      ...(errorMessage !== undefined
        ? { errorMessage }
        : {}),
      ...(registrationMissing
        ? { registrationMissing: true }
        : {}),
    }, entry)
  }

  function settleVerified(entry: AttemptEntry, workerId: string, online = false): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    setState(entry.key, online
      ? { kind: 'verified', workerId, online: true }
      : { kind: 'verified', workerId }, entry)
  }

  function settleIdle(entry: AttemptEntry): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    entries.delete(entry.key)
    teardownChain(entry)
    settleAborted(entry.key, 'disconnected', true)
  }

  function latestSnapshot(host: SshHost, latest?: SshHost): SshHost {
    // Generation numbers restart with the runtime. A snapshot from a
    // replacement runtime retires this attempt even when its number is lower.
    if (latest?.status?.runtimeId && latest.status.runtimeId !== host.status?.runtimeId)
      return latest
    return latest && (latest.status?.generation ?? 0n) >= (host.status?.generation ?? 0n)
      ? latest
      : host
  }

  function commitEntry(entry: AttemptEntry, respHost: SshHost, mergedStoreHost?: SshHost): void {
    entry.runtimeId = respHost.status?.runtimeId ?? ''
    entry.generation = respHost.status?.generation ?? 0n
    entry.dispatchPromise = undefined
    entry.phase = 'connecting'
    setState(entry.key, 'connecting')
    observeHostUpdate(entry.gatewayWorkerId, latestSnapshot(respHost, mergedStoreHost))
  }

  function restoreEntry(key: string, restored: AttemptEntry, latestHost?: SshHost): void {
    entries.set(key, restored)
    restored.resumeRetry?.()
    delete restored.resumeRetry
    const outcome = restored.deferredOutcome
    restored.deferredOutcome = undefined
    // A lookup may already have finished while this entry was displaced.
    // Invalidate it against the current snapshot before consuming its result.
    const observed = latestHost ?? restored.lastHost
    if (observed && (restored.phase === 'verifying' || restored.phase === 'connecting'))
      observeHostUpdate(restored.gatewayWorkerId, observed)
    if (entries.get(key) !== restored)
      return
    if (outcome)
      outcome(latestHost)
    if (entries.get(key) === restored)
      setState(key, restored.phase)
  }

  async function runInternalRetry(entry: AttemptEntry, host: SshHost, req: InternalConnectRetryRequest): Promise<void> {
    const runner = entry.connectRunner ?? defaultConnectRunner
    if (!runner) {
      settleWithError(entry, host, 'SSH reconnect handler is unavailable.')
      return
    }
    try {
      await runner(req)
    }
    catch (err) {
      if (entry.settled)
        return
      const message = formatErrorMessage(err)
      if (entries.get(entry.key) === entry) {
        settleWithError(entry, host, message)
      }
      else {
        entry.deferredOutcome = () => settleWithError(entry, host, message)
      }
    }
  }

  function handleVerifyFailure(entry: AttemptEntry, host: SshHost, err: unknown): void {
    if (entries.get(entry.key) !== entry || entry.settled)
      return
    if (isNotFoundError(err) && entry.registrationRecovery === 'confirm') {
      settleWithError(entry, host, 'The Hub cannot find this Worker’s registration.', true)
      return
    }
    if (isNotFoundError(err) && !entry.retriedStaleState) {
      entry.retriedStaleState = true
      entry.verificationToken = undefined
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
        isLocalGateway: entry.isLocalGateway,
      })
      return
    }
    const message = isNotFoundError(err)
      ? 'Remote Worker did not register on the Hub after resetting stale registration.'
      : formatErrorMessage(err)
    settleWithError(entry, host, message)
  }

  async function verifyConnectedWorker(entry: AttemptEntry, host: SshHost, token: symbol): Promise<void> {
    let finish: () => void
    try {
      const online = isWorkerOnlineResponse(await getWorkerFn(host.workerId))
      finish = () => settleVerified(entry, host.workerId, online)
    }
    catch (err) {
      finish = () => handleVerifyFailure(entry, host, err)
    }
    if (entry.settled || entry.verificationToken !== token)
      return
    if (entries.get(entry.key) === entry) {
      finish()
    }
    else {
      entry.deferredOutcome = () => {
        if (entry.verificationToken === token)
          finish()
      }
    }
  }

  function observeHostUpdate(gatewayWorkerId: string, host: SshHost): void {
    const key = entryKey(gatewayWorkerId, host.id)
    const entry = entries.get(key)
    if (!entry || entry.settled)
      return
    const runtimeId = host.status?.runtimeId ?? ''
    const hostGen = host.status?.generation ?? 0n
    const state = host.status?.state ?? SshHostState.UNSPECIFIED

    // Invalidate displaced lookups at the first contradictory snapshot. A
    // reconnect can return to the same Worker and generation before rollback.
    for (let prior = entry.prior; prior; prior = prior.prior) {
      if (prior.settled || prior.phase !== 'verifying')
        continue
      if (prior.runtimeId === runtimeId && hostGen < prior.generation)
        continue
      if (prior.runtimeId !== runtimeId || hostGen > prior.generation
        || state !== SshHostState.CONNECTED || host.workerId !== prior.lastHost?.workerId) {
        prior.verificationToken = undefined
      }
      prior.lastHost = host
    }
    if (entry.phase === 'dispatching' || entry.phase === 'retrying')
      return
    if (entry.runtimeId !== runtimeId) {
      settleIdle(entry)
      return
    }
    if (hostGen < entry.generation)
      return
    if (hostGen > entry.generation) {
      settleIdle(entry)
      return
    }
    const previous = entry.lastHost
    entry.lastHost = host

    const errorCode = host.status?.errorCode ?? SshErrorCode.UNSPECIFIED

    if (state === SshHostState.CONNECTED && host.workerId) {
      if (entry.verificationToken && previous?.workerId === host.workerId)
        return
      const token = Symbol('SSH Worker verification')
      entry.verificationToken = token
      entry.phase = 'verifying'
      setState(key, 'verifying')
      void verifyConnectedWorker(entry, host, token)
      return
    }
    entry.verificationToken = undefined

    if (state === SshHostState.ERROR) {
      if (errorCode === SshErrorCode.REGISTRATION_REQUIRED && !entry.retriedRegistrationRequired) {
        entry.retriedRegistrationRequired = true
        entry.phase = 'retrying'
        setState(key, 'retrying')
        void runInternalRetry(entry, host, {
          gatewayWorkerId,
          id: host.id,
          expectedAttemptId: entry.attemptId,
          forceMintKey: true,
          registrationRecovery: entry.registrationRecovery,
          isLocalGateway: entry.isLocalGateway,
        })
        return
      }
      // The SSH handshake failed before the remote bridge could use the key.
      // A lost reply or transport failure cannot establish that.
      if (errorCode === SshErrorCode.HOST_KEY_CHANGED || errorCode === SshErrorCode.HOST_KEY_UNKNOWN
        || errorCode === SshErrorCode.AUTH_FAILED || errorCode === SshErrorCode.AUTH_REQUIRED) {
        entry.resetSubmitted = false
      }
      settleWithError(entry, host)
      return
    }

    if (state === SshHostState.DISCONNECTED) {
      settleIdle(entry)
      return
    }
    if (entry.phase !== 'connecting') {
      entry.phase = 'connecting'
      setState(key, 'connecting')
    }
  }

  // A replacement owns the slot provisionally until it commits. A displaced
  // internal retry can still resume if that replacement rolls back.
  function pendingReplacement(gatewayWorkerId: string, hostId: string, attemptId: number): Promise<void> | undefined {
    const head = entries.get(entryKey(gatewayWorkerId, hostId))
    for (let prior = head?.prior; prior; prior = prior.prior) {
      if (prior.attemptId === attemptId && !prior.settled) {
        const entry = prior
        return new Promise<void>((resolve) => {
          entry.resumeRetry = resolve
        })
      }
    }
    return undefined
  }

  function trackInternalRetry(
    gatewayWorkerId: string,
    hostId: string,
    expectedAttemptId: number,
    keyLease?: RegistrationKeyLease,
  ): InternalRetryHandle | null {
    const key = entryKey(gatewayWorkerId, hostId)
    const normalizedLease = keyLease?.registrationKey
      ? { ...keyLease }
      : undefined
    const existing = entries.get(key)
    if (!existing || existing.settled || existing.attemptId !== expectedAttemptId)
      return null

    const prevKeyLease = existing.keyLease
      ? { ...existing.keyLease }
      : undefined
    const prevRenewalExpiresAt = existing.renewalExpiresAt
    const prevPhase = existing.phase
    const dispatchToken = ++nextInternalDispatchToken
    const mintedReplacement = Boolean(
      normalizedLease?.registrationKey
      && normalizedLease.registrationKey !== prevKeyLease?.registrationKey,
    )

    existing.internalDispatchToken = dispatchToken
    existing.phase = 'dispatching'
    existing.verificationToken = undefined
    existing.dispatchPromise = undefined
    if (normalizedLease) {
      if (mintedReplacement) {
        // If an earlier un-committed prev key existed, clean it up before replacing.
        if (existing.pendingPrevKey && existing.pendingPrevKey !== prevKeyLease?.registrationKey)
          revokeSafely(existing.pendingPrevKey)
        existing.pendingPrevKey = prevKeyLease?.registrationKey
        existing.keyLease = normalizedLease
        existing.renewalExpiresAt = computeRenewalDeadline(normalizedLease.expiresAt, nowFn())
        startRenewalTimer(existing)
      }
      else {
        existing.keyLease = normalizedLease
        if (existing.renewalExpiresAt <= 0)
          existing.renewalExpiresAt = computeRenewalDeadline(normalizedLease.expiresAt, nowFn())
        else if (normalizedLease.expiresAt > 0 && normalizedLease.expiresAt < existing.renewalExpiresAt)
          existing.renewalExpiresAt = normalizedLease.expiresAt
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
        if (existing.settled || existing.internalDispatchToken !== dispatchToken) {
          if (!existing.settled && mintedReplacement && normalizedLease?.registrationKey)
            revokeSafely(normalizedLease.registrationKey, collectActiveKeys(key))
          return
        }
        const finishCommit = (latestHost?: SshHost) => {
          if (entries.get(key) !== existing || existing.settled || existing.internalDispatchToken !== dispatchToken)
            return
          const obsoletePrevKey = existing.pendingPrevKey
          existing.pendingPrevKey = undefined
          if (obsoletePrevKey && obsoletePrevKey !== existing.keyLease?.registrationKey)
            revokeSafely(obsoletePrevKey)
          commitEntry(existing, respHost, latestSnapshot(mergedStoreHost ?? respHost, latestHost))
        }
        if (entries.get(key) !== existing) {
          existing.deferredOutcome = finishCommit
          return
        }
        finishCommit()
      },
      rollback() {
        if (existing.settled || existing.internalDispatchToken !== dispatchToken) {
          if (!existing.settled && mintedReplacement && normalizedLease?.registrationKey)
            revokeSafely(normalizedLease.registrationKey, collectActiveKeys(key))
          return
        }
        existing.dispatchPromise = undefined
        existing.pendingPrevKey = undefined
        if (mintedReplacement) {
          stopRenewalTimer(existing)
          const droppedKey = existing.keyLease?.registrationKey
          existing.keyLease = prevKeyLease
          existing.renewalExpiresAt = prevRenewalExpiresAt
          if (existing.keyLease)
            startRenewalTimer(existing)
          revokeSafely(droppedKey, collectActiveKeys(key))
        }
        existing.phase = prevPhase
      },
    }
  }

  function trackAttempt(
    gatewayWorkerId: string,
    hostId: string,
    keyLease?: RegistrationKeyLease,
    connectRunner?: InternalConnectRunner,
    opts?: { isLocalGateway?: boolean, registrationRecovery?: RegistrationRecovery, onAttempt?: ((attemptId: number) => void) | undefined },
  ): TrackAttemptHandle {
    const key = entryKey(gatewayWorkerId, hostId)
    const normalizedLease = keyLease?.registrationKey
      ? { ...keyLease }
      : undefined
    const attemptId = ++nextAttemptId
    const prior = entries.get(key)
    const entry: AttemptEntry = {
      key,
      gatewayWorkerId,
      hostId,
      attemptId,
      phase: 'dispatching',
      generation: 0n,
      runtimeId: '',
      registrationRecovery: opts?.registrationRecovery ?? 'automatic',
      resetSubmitted: false,
      keyLease: normalizedLease,
      renewalExpiresAt: normalizedLease
        ? computeRenewalDeadline(normalizedLease.expiresAt, nowFn())
        : 0,
      pendingPrevKey: undefined,
      internalDispatchToken: 0,
      timer: undefined,
      extending: false,
      dispatchPromise: undefined,
      connectRunner,
      lastHost: prior?.lastHost,
      retriedRegistrationRequired: false,
      retriedStaleState: opts?.registrationRecovery === 'confirmed',
      isLocalGateway: opts?.isLocalGateway ?? false,
      verificationToken: undefined,
      prior,
      deferredOutcome: undefined,
      settled: false,
    }
    entries.set(key, entry)
    startRenewalTimer(entry)
    opts?.onAttempt?.(attemptId)
    setState(key, 'dispatching')

    function acceptsReply(host: SshHost): boolean {
      return !entry.settled && !entry.retiredRuntimeIds?.has(host.status?.runtimeId ?? '')
    }

    function rollback(latestHost?: SshHost): void {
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

      teardownSingle(entry, collectKeysFromChain(restored))

      if (restored) {
        restoreEntry(key, restored, latestHost)
      }
      else {
        entries.delete(key)
        setState(key, 'idle')
      }
    }

    return {
      attemptId,
      acceptsReply,
      setDispatchPromise(promise: Promise<SshHost>) {
        if (entries.get(key) === entry && !entry.settled)
          entry.dispatchPromise = promise
      },
      markResetSubmitted() {
        entry.resetSubmitted = true
      },
      attachKeyLease(lease: RegistrationKeyLease): boolean {
        if (entries.get(key) !== entry || entry.settled)
          return false
        if (!lease.registrationKey)
          return true
        entry.keyLease = { ...lease }
        entry.renewalExpiresAt = computeRenewalDeadline(lease.expiresAt, nowFn())
        startRenewalTimer(entry)
        return true
      },
      commit(respHost: SshHost, mergedStoreHost?: SshHost) {
        if (!acceptsReply(respHost)) {
          rollback(mergedStoreHost)
          return
        }
        const respGen = respHost.status?.generation ?? 0n
        entry.runtimeId = respHost.status?.runtimeId ?? ''
        entry.generation = respGen
        const finishCommit = (latestHost?: SshHost) => {
          if (entries.get(key) !== entry || entry.settled)
            return
          const candidate = latestSnapshot(latestSnapshot(respHost, mergedStoreHost), latestHost)
          let joinedPrior: AttemptEntry | undefined
          if (respGen > 0n) {
            let scan = entry.prior
            while (scan) {
              if (!scan.settled && scan.generation === respGen && scan.runtimeId === entry.runtimeId) {
                joinedPrior = scan
                break
              }
              scan = scan.prior
            }
          }
          if (joinedPrior) {
            const excluded = collectKeysFromChain(joinedPrior)
            let cur: AttemptEntry | undefined = entry
            while (cur && cur !== joinedPrior) {
              const next: AttemptEntry | undefined = cur.prior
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
            if (joinedPrior.registrationRecovery !== entry.registrationRecovery) {
              restoreEntry(key, joinedPrior, candidate)
              throw new Error('Another SSH connection is in progress with different registration permissions.')
            }
            opts?.onAttempt?.(joinedPrior.attemptId)
            restoreEntry(key, joinedPrior, candidate)
            return
          }
          const priorChain = entry.prior
          entry.prior = undefined
          teardownChain(priorChain, entry.keyLease?.registrationKey)
          commitEntry(entry, respHost, candidate)
        }
        if (entries.get(key) === entry)
          finishCommit()
        else
          entry.deferredOutcome = finishCommit
      },
      rollback,
    }
  }

  function activeAttemptOf(gatewayWorkerId: string, hostId: string): ActiveSshAttempt | undefined {
    const entry = entries.get(entryKey(gatewayWorkerId, hostId))
    if (!entry || entry.settled)
      return undefined
    return {
      attemptId: entry.attemptId,
      phase: entry.phase,
      registrationRecovery: entry.registrationRecovery,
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

  function hostGenerationOf(gatewayWorkerId: string, hostId: string): string {
    return `${gatewayGenerationOf(gatewayWorkerId)}:${hostGenerations.get(entryKey(gatewayWorkerId, hostId)) ?? 0}`
  }

  function stateOf(gatewayWorkerId: string, hostId: string): SshKeyLifecycleState {
    const key = entryKey(gatewayWorkerId, hostId)
    if (getOwner() === null) {
      const slot = stateSignals.get(key)
      if (!slot)
        return 'idle'
      const state = slot.read()
      if (slot.observers === 0 && isAbortedState(state))
        return 'idle'
      return state
    }
    const slot = ensureSignal(key)
    slot.observers++
    onCleanup(() => {
      slot.observers--
      if (slot.observers === 0) {
        const current = untrack(slot.read)
        if (current === 'idle') {
          // Solid cleans up before re-reading. Keep the failed dispatch identity
          // through that transition so its observer can resume a verified wait.
          queueMicrotask(() => pruneIfUnusedIdle(key, slot))
        }
        else if (isAbortedState(current)) {
          if (slot.pendingAbortReads > 0) {
            // SolidJS runs the previous onCleanup right before re-running the
            // computation that will read the aborted state. Defer pruning so
            // the re-run receives the abort reason, while still pruning if the
            // computation was disposed before re-reading.
            scheduleAbortedPrune(key, slot)
          }
          else {
            pruneUnusedAbortedNow(key, slot)
          }
        }
      }
    })
    const state = slot.read()
    if (isAbortedState(state) && slot.pendingAbortReads > 0)
      slot.pendingAbortReads--
    return state
  }

  function cancelHost(
    gatewayWorkerId: string,
    hostId: string,
    reason: 'canceled' | 'host_removed' = 'canceled',
  ): void {
    const key = entryKey(gatewayWorkerId, hostId)
    hostGenerations.set(key, (hostGenerations.get(key) ?? 0) + 1)
    const entry = entries.get(key)
    if (entry) {
      entries.delete(key)
      teardownChain(entry)
    }
    settleAborted(key, reason, entry !== undefined)
  }

  function retireHostRuntime(gatewayWorkerId: string, hostId: string, runtimeId: string): void {
    const key = entryKey(gatewayWorkerId, hostId)
    const entry = entries.get(key)
    if (!entry || entry.runtimeId === runtimeId) {
      cancelHost(gatewayWorkerId, hostId)
      return
    }

    // The new runtime can publish progress before it acknowledges a dispatch.
    // Keep requests awaiting admission and reject any reply from the old runtime.
    let retained = entry
    for (let pending: AttemptEntry | undefined = entry; pending; pending = retained.prior) {
      if (pending.runtimeId === runtimeId) {
        retained.prior = pending.prior
        pending.prior = undefined
        teardownSingle(pending, collectActiveKeys(key))
      }
      else {
        if (!pending.runtimeId && pending.phase === 'dispatching')
          (pending.retiredRuntimeIds ??= new Set()).add(runtimeId)
        retained = pending
      }
    }
  }

  function clearGateway(gatewayWorkerId: string): void {
    gatewayGenerations.set(gatewayWorkerId, (gatewayGenerations.get(gatewayWorkerId) ?? 0) + 1)
    const prefix = `${gatewayWorkerId}\0`
    for (const key of [
      ...hostGenerations.keys(),
    ]) {
      if (key.startsWith(prefix))
        hostGenerations.delete(key)
    }
    const abortedKeys = new Set<string>()
    for (const [key, entry] of [
      ...entries.entries(),
    ]) {
      if (entry.gatewayWorkerId === gatewayWorkerId) {
        abortedKeys.add(key)
        entries.delete(key)
        teardownChain(entry)
      }
    }
    for (const [key, slot] of [...stateSignals]) {
      if (!key.startsWith(prefix))
        continue
      // Verification releases the key lease before the sidebar finishes
      // waiting for the replacement Worker to come online.
      const state = untrack(slot.read)
      const waitingForReset = typeof state === 'object' && state.kind === 'verified'
        && !state.online && untrack(slot.identity)?.registrationRecovery === 'confirmed'
      settleAborted(key, 'gateway_offline', abortedKeys.has(key) || waitingForReset)
    }
  }

  function resetAll(): void {
    globalGeneration++
    gatewayGenerations.clear()
    hostGenerations.clear()
    const abortedKeys = new Set<string>()
    for (const [key, entry] of [
      ...entries.entries(),
    ]) {
      abortedKeys.add(key)
      entries.delete(key)
      teardownChain(entry)
    }
    for (const key of [
      ...stateSignals.keys(),
    ]) {
      settleAborted(key, 'reset', abortedKeys.has(key))
    }
  }

  return {
    trackAttempt,
    pendingReplacement,
    trackInternalRetry,
    activeAttemptOf,
    attemptIdentityOf,
    isAttemptActive,
    gatewayGenerationOf,
    hostGenerationOf,
    // Create learns the unique host ID only from the reply. A cancellation
    // for that ID already supersedes it, including a streamed removal.
    isNewHost: (gateway: string, id: string, generation: string) =>
      gatewayGenerationOf(gateway) === generation && !hostGenerations.has(entryKey(gateway, id)),
    stateOf,
    observeHostUpdate,
    cancelHost,
    retireHostRuntime,
    clearGateway,
    resetAll,
  }
}

export type SshKeyLifecycle = ReturnType<typeof createSshKeyLifecycle>

export const sshKeyLifecycle: SshKeyLifecycle = createSshKeyLifecycle()
