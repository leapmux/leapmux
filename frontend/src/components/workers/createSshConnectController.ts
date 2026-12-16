import type { Accessor } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshKeyLifecycleAbortReason } from '~/lib/sshKeyLifecycle'
import type { HubWorkerLookupOptions } from '~/lib/waitForHubWorkerOnline'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { connectSshHost } from '~/api/sshHosts'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { isCurrentLocalWorker } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { waitForHubWorkerOnline } from '~/lib/waitForHubWorkerOnline'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { isSshAuthRequired, isSshHostKeyError } from './sshHostFormat'

const log = createLogger('sshConnectController')

export interface ActiveSshHostTarget {
  gatewayWorkerId: string
  hostId: string
}

export interface SshConnectControllerOptions {
  /** Sidebar actions own a specific attempt. Editors and selectors observe the host. */
  observeDispatchedAttempt?: boolean
  registrationRecovery?: { mode: 'automatic' } | { mode: 'confirm', onMissing: (entry: ManagedSshHost) => void }
  canConnect?: (entry: ManagedSshHost) => boolean
  /** Resolves a host by `(gatewayWorkerId, hostId)`. Defaults to `sshHostsStore.hostById`. */
  resolveHost?: (gatewayWorkerId: string, hostId: string) => SshHost | undefined
  /** Reactive Hub worker list for speculative key minting and Hub online detection. */
  workers?: Accessor<readonly Worker[] | undefined>
  /** Optional injectable Hub worker lookup for tests. Defaults to `workerClient.getWorker`. */
  getHubWorker?: (workerId: string, opts?: HubWorkerLookupOptions) => Promise<{ worker?: { online?: boolean } }>
  /** Called once the host's remote Worker is verified and online on the Hub. */
  onConnected?: (entry: ManagedSshHost, workerId: string) => void | Promise<void>
  /** Called when the attempt settles in a non-host-key error or the gateway disconnects mid-connect. */
  onConnectError?: (entry: ManagedSshHost, message: string) => void
  /** Called on `HOST_KEY_UNKNOWN` / `HOST_KEY_CHANGED`. Defaults to opening `keyDialogHost`. */
  onHostKeyError?: (entry: ManagedSshHost) => void
  /**
   * Called when the observed attempt aborts before completion (`gateway_offline`,
   * `host_removed`, `disconnected`, `canceled`, or `reset`). Defaults to reporting
   * `gateway_offline` via `onConnectError` and staying silent for other reasons.
   */
  onAborted?: (ctx: { entry: ManagedSshHost, reason: SshKeyLifecycleAbortReason }) => void
  /** Called when the `connectSshHost` RPC rejects. */
  onRequestError?: (err: unknown) => void
}

export interface SshConnectController {
  startingHost: Accessor<ActiveSshHostTarget | null>
  connectingHost: Accessor<ActiveSshHostTarget | null>
  waitingHubOnline: Accessor<boolean>
  keyDialogHost: Accessor<ManagedSshHost | null>
  keyDialogBusy: Accessor<boolean>
  keyDialogError: Accessor<string | null>
  connect: (entry: ManagedSshHost) => Promise<void>
  resetRegistration: (entry: ManagedSshHost, validateResetTarget: () => boolean) => Promise<void>
  reconnect: (entry: ManagedSshHost) => Promise<void>
  updateAndRestart: (entry: ManagedSshHost, opts?: { refreshBinary?: boolean }) => Promise<void>
  observe: (entry: ManagedSshHost) => void
  trustHostKey: (entry: ManagedSshHost, fingerprint: string) => Promise<void>
  openKeyDialog: (entry: ManagedSshHost) => void
  closeKeyDialog: () => void
  cancelPending: (target?: ActiveSshHostTarget) => void
  reset: () => void
}

interface ConnectingObservation {
  gatewayWorkerId: string
  hostId: string
  fallbackHost: SshHost
  attemptId?: number
  resetting?: boolean
  gatewayLost?: boolean
  restored?: { workerId: string, generation: bigint, runtimeId: string, dispatchId: number }
  seq: number
}

function sameTarget(a: ActiveSshHostTarget | null, b: ActiveSshHostTarget): boolean {
  return a !== null && a.gatewayWorkerId === b.gatewayWorkerId && a.hostId === b.hostId
}

/**
 * Shared SSH host connect and TOFU host-key verification controller used by
 * `SshHostDialog`, `WorkerSelector`, and `useWorkerSection`.
 *
 * Observes app-scoped `sshKeyLifecycle.stateOf(gatewayWorkerId, hostId)` after
 * `connectSshHost` (or `createSshHost({ connectNow: true })`) commits.
 * Unmounting or connecting a second host stops only this controller's UI
 * observation and never cancels or revokes keys tracked by `sshKeyLifecycle`.
 */
export function createSshConnectController(opts: SshConnectControllerOptions = {}): SshConnectController {
  let disposed = false
  let attemptSeq = 0
  let startingAttempt: ConnectingObservation | undefined
  let keyDialogSeq = 0
  let hubWaitAbort: AbortController | undefined
  let hubWaitWake: (() => void) | undefined

  function reportConnectError(entry: ManagedSshHost, message: string): void {
    if (!opts.onConnectError) {
      log.warn(message)
      return
    }
    try {
      opts.onConnectError(entry, message)
    }
    catch (err) {
      log.warn('Failed to report SSH connection error', err)
    }
  }

  function reportAborted(entry: ManagedSshHost, reason: SshKeyLifecycleAbortReason, resetting?: boolean): void {
    if (opts.onAborted) {
      opts.onAborted({ entry, reason })
    }
    else if (reason === 'gateway_offline') {
      const detail = 'Gateway Worker went offline while connecting.'
      if (resetting)
        reportConnectError(entry, resetFailure(detail))
      else
        opts.onConnectError?.(entry, detail)
    }
  }

  const [startingHost, setStartingHost] = createSignal<ActiveSshHostTarget | null>(null)
  const [observation, setObservation] = createSignal<ConnectingObservation | null>(null)
  const [waitingHubWorkerId, setWaitingHubWorkerId] = createSignal<string | null>(null)
  const [keyDialogHost, setKeyDialogHost] = createSignal<ManagedSshHost | null>(null)
  const [keyDialogBusy, setKeyDialogBusy] = createSignal(false)
  const [keyDialogError, setKeyDialogError] = createSignal<string | null>(null)
  let pendingKeyRetryOpts: { forceReconnect?: boolean, restartWorker?: boolean, refreshBinary?: boolean } | undefined

  const waitingHubOnline = createMemo(() => waitingHubWorkerId() !== null)

  const connectingHost = createMemo<ActiveSshHostTarget | null>(() => {
    const obs = observation()
    return obs
      ? { gatewayWorkerId: obs.gatewayWorkerId, hostId: obs.hostId }
      : null
  })

  function abortHubWait(): void {
    hubWaitAbort?.abort()
    hubWaitAbort = undefined
    hubWaitWake = undefined
    setWaitingHubWorkerId(null)
  }

  onCleanup(() => {
    disposed = true
    abortHubWait()
  })

  const resolveHost = (gatewayWorkerId: string, hostId: string): SshHost | undefined =>
    opts.resolveHost
      ? opts.resolveHost(gatewayWorkerId, hostId)
      : sshHostsStore.hostById(gatewayWorkerId, hostId)

  // Wake any active Hub online wait immediately when the verified Worker reports online.
  createEffect(() => {
    const workerId = waitingHubWorkerId()
    const list = opts.workers?.()
    if (workerId && list?.some(w => w.id === workerId && w.online))
      hubWaitWake?.()
  })

  // Keep the slot observed through rollback and asynchronous grant cleanup.
  createEffect(() => {
    const starting = startingHost()
    const obs = observation()
    if (starting) {
      const state = sshKeyLifecycle.stateOf(starting.gatewayWorkerId, starting.hostId)
      if (startingAttempt && typeof state === 'object'
        && state.kind === 'aborted' && state.reason === 'gateway_offline'
        && (startingAttempt.attemptId === undefined || sshKeyLifecycle.attemptIdentityOf(starting.gatewayWorkerId, starting.hostId)?.attemptId === startingAttempt.attemptId)) {
        startingAttempt.gatewayLost = true
      }
      return
    }
    if (!obs || obs.seq !== attemptSeq)
      return
    const { gatewayWorkerId, hostId } = obs
    const published = sshKeyLifecycle.stateOf(gatewayWorkerId, hostId)
    const identity = sshKeyLifecycle.attemptIdentityOf(gatewayWorkerId, hostId)
    const restored = published === 'idle' && obs.restored?.dispatchId === identity?.attemptId
      ? obs.restored
      : undefined
    const state = restored
      ? { kind: 'verified' as const, workerId: restored.workerId, online: false }
      : published
    if (!restored && obs.attemptId !== undefined && identity?.attemptId !== obs.attemptId) {
      abortHubWait()
      setObservation(null)
      return
    }
    if (typeof state === 'string' && state !== 'idle')
      return

    if (state === 'idle') {
      abortHubWait()
      setObservation(null)
      return
    }

    if (state.kind === 'aborted') {
      abortHubWait()
      setObservation(null)
      const host = resolveHost(obs.gatewayWorkerId, obs.hostId) ?? obs.fallbackHost
      untrack(() => reportAborted({ gatewayWorkerId, host }, state.reason, obs.resetting))
      return
    }

    if (state.kind === 'error') {
      abortHubWait()
      setObservation(null)
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host: state.host }
      const recovery = opts.registrationRecovery
      if (!(!state.errorMessage && isSshHostKeyError(state.host)))
        pendingKeyRetryOpts = undefined
      if (state.registrationMissing && recovery?.mode === 'confirm') {
        untrack(() => recovery.onMissing(entry))
      }
      else if (obs.resetting) {
        reportConnectError(entry, resetFailure(state.errorMessage || state.host.status?.errorMessage))
      }
      else if (!state.errorMessage && isSshHostKeyError(state.host)) {
        if (opts.onHostKeyError) {
          untrack(() => opts.onHostKeyError!(entry))
        }
        else {
          setKeyDialogError(null)
          setKeyDialogHost(entry)
        }
      }
      else if (
        !state.errorMessage
        && isSshAuthRequired(state.host)
        && untrack(() => getCapabilities().sshInteractiveAuth && isCurrentLocalWorker(opts.workers?.() ?? [], obs.gatewayWorkerId))
      ) {
        // Actionable sign-in state is shown inline in the sidebar for local
        // Desktop gateways without unexpected-error dialog spam.
      }
      else {
        untrack(() => opts.onConnectError?.(
          entry,
          state.errorMessage
          || state.host.status?.errorMessage
          || (isSshAuthRequired(state.host)
            ? 'SSH authentication required on this gateway.'
            : 'Failed to connect SSH host.'),
        ))
      }
      return
    }

    // state.kind === 'verified': wait up to 30s for the verified Worker to come online on Hub.
    pendingKeyRetryOpts = undefined
    const verifiedWorkerId = state.workerId
    const runtimeId = restored?.runtimeId ?? identity?.runtimeId
    const generation = restored?.generation ?? identity?.generation
    const currentHost = () => {
      const host = resolveHost(gatewayWorkerId, hostId)
      return host && host.workerId === verifiedWorkerId && host.status?.state === SshHostState.CONNECTED
        && host.status.runtimeId === runtimeId && host.status.generation === generation
        ? host
        : undefined
    }
    if (!currentHost()) {
      abortHubWait()
      setObservation(null)
      return
    }
    if (hubWaitAbort)
      return
    const seq = obs.seq
    const abort = new AbortController()
    hubWaitAbort = abort
    setWaitingHubWorkerId(verifiedWorkerId)
    void waitForHubWorkerOnline(verifiedWorkerId, {
      signal: abort.signal,
      isKnownOnline: id => Boolean(state.online) || untrack(() => Boolean(opts.workers?.()?.some(w => w.id === id && w.online))),
      ...(opts.getHubWorker
        ? { getWorker: opts.getHubWorker }
        : {}),
      registerWake: (wake) => {
        if (hubWaitAbort === abort)
          hubWaitWake = wake
        return () => {
          if (hubWaitWake === wake)
            hubWaitWake = undefined
        }
      },
    }).then(async (online) => {
      if (hubWaitAbort === abort) {
        hubWaitAbort = undefined
        hubWaitWake = undefined
      }
      if (disposed || seq !== attemptSeq || abort.signal.aborted)
        return
      setWaitingHubWorkerId(null)
      setObservation(null)
      const host = currentHost()
      if (!host)
        return
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host }
      if (!online) {
        const message = 'Remote Worker did not come online on the Hub in time.'
        reportConnectError(entry, obs.resetting
          ? resetFailure(message)
          : message)
        return
      }
      try {
        await opts.onConnected?.(entry, verifiedWorkerId)
      }
      catch (err) {
        if (!disposed && seq === attemptSeq && !abort.signal.aborted)
          reportConnectError(entry, formatErrorMessage(err, 'Failed to finalize SSH Worker connection.'))
      }
    }).catch((err: unknown) => {
      if (hubWaitAbort === abort) {
        hubWaitAbort = undefined
        hubWaitWake = undefined
      }
      if (disposed || seq !== attemptSeq || abort.signal.aborted)
        return
      setWaitingHubWorkerId(null)
      setObservation(null)
      const host = currentHost()
      if (!host)
        return
      reportConnectError(
        { gatewayWorkerId: obs.gatewayWorkerId, host },
        formatErrorMessage(err, 'Failed to finalize SSH Worker connection.'),
      )
    })
  })

  function knownHubWorkerIds(): ReadonlySet<string> | undefined {
    const list = opts.workers?.()
    if (list === undefined)
      return undefined
    return new Set(list.map(w => w.id))
  }

  async function dispatchConnect(
    entry: ManagedSshHost,
    extra: {
      validateResetTarget?: () => boolean
      forceReconnect?: boolean
      restartWorker?: boolean
      refreshBinary?: boolean
      trustHostKey?: boolean
      expectedHostKeyFingerprint?: string
      onSuccess?: () => void
      onError: (err: unknown) => void
    },
  ): Promise<void> {
    const { gatewayWorkerId, host } = entry
    const target: ActiveSshHostTarget = { gatewayWorkerId, hostId: host.id }
    if (disposed || (opts.canConnect && !opts.canConnect(entry)))
      return
    const previous = startingAttempt ?? observation()
    const prior = previous && sameTarget(previous, target)
      ? previous
      : undefined
    const priorIdentity = sshKeyLifecycle.attemptIdentityOf(gatewayWorkerId, host.id)
    const waitingTarget = prior && waitingHubOnline() && priorIdentity?.attemptId === (prior.restored?.dispatchId ?? prior.attemptId)
      ? prior.restored ?? priorIdentity
      : undefined
    const wasActive = prior?.attemptId !== undefined && sshKeyLifecycle.isAttemptActive(gatewayWorkerId, host.id, prior.attemptId)
    const cancellation = sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, host.id)
    const seq = ++attemptSeq
    const attempt: ConnectingObservation = {
      ...target,
      fallbackHost: host,
      seq,
      resetting: !!extra.validateResetTarget,
    }
    startingAttempt = attempt
    setStartingHost(target)
    abortHubWait()
    setObservation(null)
    try {
      const known = knownHubWorkerIds()
      const isLocalGateway = !host.config?.nonInteractiveOnly && isCurrentLocalWorker(opts.workers?.() ?? [], gatewayWorkerId)
      const updated = await connectSshHost({
        gatewayWorkerId,
        id: host.id,
        host,
        isLocalGateway,
        ...(opts.observeDispatchedAttempt
          ? {
              onAttempt: (id: number) => { attempt.attemptId = id },
            }
          : {}),
        ...(known !== undefined
          ? { knownHubWorkerIds: known }
          : {}),
        ...(extra.validateResetTarget
          ? {
              registrationRecovery: 'confirmed' as const,
              forceReconnect: true as const,
              resetStaleRegistration: true as const,
              validateResetTarget: extra.validateResetTarget,
            }
          : {
              ...(opts.registrationRecovery?.mode === 'confirm'
                ? { registrationRecovery: 'confirm' as const }
                : {}),
              ...(extra.forceReconnect
                ? { forceReconnect: true }
                : {}),
              ...(extra.restartWorker
                ? { restartWorker: true }
                : {}),
              ...(extra.refreshBinary
                ? { refreshBinary: true }
                : {}),
              ...(extra.trustHostKey !== undefined
                ? { trustHostKey: extra.trustHostKey }
                : {}),
              ...(extra.expectedHostKeyFingerprint !== undefined
                ? { expectedHostKeyFingerprint: extra.expectedHostKeyFingerprint }
                : {}),
            }),
      })
      if (disposed || seq !== attemptSeq)
        return
      if (cancellation !== sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, host.id)) {
        // A gateway can leave after admission during Desktop grant cleanup.
        if (attempt.gatewayLost)
          reportAborted({ gatewayWorkerId, host: updated }, 'gateway_offline', attempt.resetting)
        return
      }
      extra.onSuccess?.()
      setObservation({ ...attempt, fallbackHost: updated })
    }
    catch (err) {
      if (disposed || seq !== attemptSeq)
        return
      if (cancellation !== sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, host.id)) {
        if (attempt.gatewayLost)
          reportAborted(entry, 'gateway_offline', attempt.resetting)
        return
      }
      extra.onError(err)
      if (!prior || prior.attemptId === undefined)
        return
      const owner = sshKeyLifecycle.attemptIdentityOf(gatewayWorkerId, host.id)
      if (wasActive && owner?.attemptId === prior.attemptId) {
        setObservation({ ...prior, seq })
      }
      else if (waitingTarget && owner && owner.attemptId === attempt.attemptId
        && sshKeyLifecycle.stateOf(gatewayWorkerId, host.id) === 'idle') {
        setObservation({
          ...prior,
          seq,
          restored: {
            workerId: waitingTarget.workerId,
            generation: waitingTarget.generation,
            runtimeId: waitingTarget.runtimeId,
            dispatchId: owner.attemptId,
          },
        })
      }
    }
    finally {
      if (!disposed && seq === attemptSeq) {
        startingAttempt = undefined
        setStartingHost(null)
      }
    }
  }

  function observe(entry: ManagedSshHost): void {
    if (disposed)
      return
    const seq = ++attemptSeq
    pendingKeyRetryOpts = undefined
    abortHubWait()
    setStartingHost(null)
    setObservation({
      gatewayWorkerId: entry.gatewayWorkerId,
      hostId: entry.host.id,
      fallbackHost: entry.host,
      seq,
    })
  }

  function resetFailure(detail?: string): string {
    return [detail, 'Registration may be incomplete. The remote Worker may be stopped. Check its status before trying again.'].filter(Boolean).join(' ')
  }

  function handleRequestError(err: unknown): void {
    abortHubWait()
    setObservation(null)
    opts.onRequestError?.(err)
  }

  function resetRegistration(entry: ManagedSshHost, validateResetTarget: () => boolean): Promise<void> {
    pendingKeyRetryOpts = undefined
    return dispatchConnect(entry, {
      validateResetTarget,
      onError: err => reportConnectError(entry, resetFailure(formatErrorMessage(err))),
    })
  }

  function connect(entry: ManagedSshHost, forceReconnect = false): Promise<void> {
    pendingKeyRetryOpts = undefined
    return dispatchConnect(entry, {
      forceReconnect,
      onError: handleRequestError,
    })
  }

  function updateAndRestart(entry: ManagedSshHost, updateOpts?: { refreshBinary?: boolean }): Promise<void> {
    const refreshBinary = updateOpts?.refreshBinary ?? true
    pendingKeyRetryOpts = { forceReconnect: true, restartWorker: true, refreshBinary }
    return dispatchConnect(entry, {
      forceReconnect: true,
      restartWorker: true,
      refreshBinary,
      onError: handleRequestError,
    })
  }

  async function trustHostKey(entry: ManagedSshHost, fingerprint: string): Promise<void> {
    const dialogSeq = ++keyDialogSeq
    setKeyDialogBusy(true)
    setKeyDialogError(null)
    const retryOpts = pendingKeyRetryOpts
    try {
      await dispatchConnect(entry, {
        ...retryOpts,
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
        onSuccess: () => {
          pendingKeyRetryOpts = undefined
          setKeyDialogHost(null)
        },
        onError: (err) => {
          setKeyDialogError(formatErrorMessage(err, 'Failed to trust SSH host key.'))
        },
      })
    }
    finally {
      if (!disposed && dialogSeq === keyDialogSeq)
        setKeyDialogBusy(false)
    }
  }

  function openKeyDialog(entry: ManagedSshHost): void {
    keyDialogSeq++
    setKeyDialogBusy(false)
    setKeyDialogError(null)
    setKeyDialogHost(entry)
  }

  function closeKeyDialog(): void {
    keyDialogSeq++
    pendingKeyRetryOpts = undefined
    setKeyDialogHost(null)
    setKeyDialogBusy(false)
    setKeyDialogError(null)
  }

  function cancelPending(target?: ActiveSshHostTarget): void {
    if (
      target === undefined
      || sameTarget(connectingHost(), target)
      || sameTarget(startingHost(), target)
    ) {
      attemptSeq++
      startingAttempt = undefined
      abortHubWait()
      setObservation(null)
      setStartingHost(null)
    }
  }

  function reset(): void {
    attemptSeq++
    startingAttempt = undefined
    keyDialogSeq++
    abortHubWait()
    setStartingHost(null)
    setObservation(null)
    setKeyDialogHost(null)
    setKeyDialogBusy(false)
    setKeyDialogError(null)
  }

  return {
    startingHost,
    connectingHost,
    waitingHubOnline,
    keyDialogHost,
    keyDialogBusy,
    keyDialogError,
    connect,
    resetRegistration,
    reconnect: entry => connect(entry, true),
    updateAndRestart,
    observe,
    trustHostKey,
    openKeyDialog,
    closeKeyDialog,
    cancelPending,
    reset,
  }
}
