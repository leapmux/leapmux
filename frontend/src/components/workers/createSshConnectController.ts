import type { Accessor } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshKeyLifecycleAbortReason } from '~/lib/sshKeyLifecycle'
import type { HubWorkerLookupOptions } from '~/lib/waitForHubWorkerOnline'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { connectSshHost } from '~/api/sshHosts'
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

  const [startingHost, setStartingHost] = createSignal<ActiveSshHostTarget | null>(null)
  const [observation, setObservation] = createSignal<ConnectingObservation | null>(null)
  const [waitingHubWorkerId, setWaitingHubWorkerId] = createSignal<string | null>(null)
  const [keyDialogHost, setKeyDialogHost] = createSignal<ManagedSshHost | null>(null)
  const [keyDialogBusy, setKeyDialogBusy] = createSignal(false)
  const [keyDialogError, setKeyDialogError] = createSignal<string | null>(null)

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

  // Observe reactive `sshKeyLifecycle.stateOf` for the currently watched attempt.
  createEffect(() => {
    const obs = observation()
    if (!obs)
      return
    const state = sshKeyLifecycle.stateOf(obs.gatewayWorkerId, obs.hostId)
    if (
      state === 'dispatching'
      || state === 'connecting'
      || state === 'verifying'
      || state === 'retrying'
    ) {
      return
    }

    if (obs.seq !== attemptSeq)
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
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host }
      if (opts.onAborted) {
        untrack(() => opts.onAborted!({ entry, reason: state.reason }))
      }
      else if (state.reason === 'gateway_offline') {
        untrack(() => opts.onConnectError?.(
          entry,
          'Gateway Worker went offline while connecting.',
        ))
      }
      return
    }

    if (state.kind === 'error') {
      abortHubWait()
      setObservation(null)
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host: state.host }
      if (!state.errorMessage && isSshHostKeyError(state.host)) {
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
    const verifiedWorkerId = state.workerId
    const seq = obs.seq
    abortHubWait()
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
      const host = resolveHost(obs.gatewayWorkerId, obs.hostId) ?? obs.fallbackHost
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host }
      if (!online) {
        reportConnectError(entry, 'Remote Worker did not come online on the Hub in time.')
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
      const host = resolveHost(obs.gatewayWorkerId, obs.hostId) ?? obs.fallbackHost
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
      trustHostKey?: boolean
      expectedHostKeyFingerprint?: string
      onSuccess?: () => void
      onError: (err: unknown) => void
    },
  ): Promise<void> {
    const { gatewayWorkerId, host } = entry
    const target: ActiveSshHostTarget = { gatewayWorkerId, hostId: host.id }
    const seq = ++attemptSeq
    abortHubWait()
    setObservation(null)
    setStartingHost(target)
    try {
      const known = knownHubWorkerIds()
      const isLocalGateway = isCurrentLocalWorker(opts.workers?.() ?? [], gatewayWorkerId)
      const updated = await connectSshHost({
        gatewayWorkerId,
        id: host.id,
        host,
        isLocalGateway,
        ...(known !== undefined
          ? { knownHubWorkerIds: known }
          : {}),
        ...(extra.trustHostKey !== undefined
          ? { trustHostKey: extra.trustHostKey }
          : {}),
        ...(extra.expectedHostKeyFingerprint !== undefined
          ? { expectedHostKeyFingerprint: extra.expectedHostKeyFingerprint }
          : {}),
      })
      if (disposed || seq !== attemptSeq)
        return
      extra.onSuccess?.()
      setObservation({
        gatewayWorkerId,
        hostId: host.id,
        fallbackHost: updated,
        seq,
      })
    }
    catch (err) {
      if (!disposed && seq === attemptSeq)
        extra.onError(err)
    }
    finally {
      if (!disposed && seq === attemptSeq && sameTarget(startingHost(), target))
        setStartingHost(null)
    }
  }

  function observe(entry: ManagedSshHost): void {
    if (disposed)
      return
    const seq = ++attemptSeq
    abortHubWait()
    setStartingHost(null)
    setObservation({
      gatewayWorkerId: entry.gatewayWorkerId,
      hostId: entry.host.id,
      fallbackHost: entry.host,
      seq,
    })
  }

  function connect(entry: ManagedSshHost): Promise<void> {
    return dispatchConnect(entry, {
      onError: (err) => {
        abortHubWait()
        setObservation(null)
        opts.onRequestError?.(err)
      },
    })
  }

  async function trustHostKey(entry: ManagedSshHost, fingerprint: string): Promise<void> {
    const dialogSeq = ++keyDialogSeq
    setKeyDialogBusy(true)
    setKeyDialogError(null)
    try {
      await dispatchConnect(entry, {
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
        onSuccess: () => {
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
      abortHubWait()
      setObservation(null)
      setStartingHost(null)
    }
  }

  function reset(): void {
    attemptSeq++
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
    observe,
    trustHostKey,
    openKeyDialog,
    closeKeyDialog,
    cancelPending,
    reset,
  }
}
