import type { Accessor } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { connectSshHost } from '~/api/sshHosts'
import { formatErrorMessage } from '~/lib/errors'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { isSshHostKeyError, waitForHubWorkerOnline } from './sshHostFormat'

export interface ActiveSshHostTarget {
  gatewayWorkerId: string
  hostId: string
}

export interface SshConnectControllerOptions {
  /** Resolves a host by `(gatewayWorkerId, hostId)`. Defaults to `sshHostsStore.hostById`. */
  resolveHost?: (gatewayWorkerId: string, hostId: string) => SshHost | undefined
  /** Reactive Hub worker list for speculative key minting and Hub online detection. */
  workers?: Accessor<readonly Worker[]>
  /** Optional injectable Hub worker lookup for tests. Defaults to `workerClient.getWorker`. */
  getHubWorker?: (workerId: string) => Promise<{ worker?: { online?: boolean } }>
  /** Called once the host's remote Worker is verified and online on the Hub. */
  onConnected?: (entry: ManagedSshHost, workerId: string) => void | Promise<void>
  /** Called when the attempt settles in a non-host-key error or the gateway disconnects mid-connect. */
  onConnectError?: (entry: ManagedSshHost, message: string) => void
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
  startGatewayGen: string
  seq: number
}

function sameTarget(a: ActiveSshHostTarget | null, b: ActiveSshHostTarget): boolean {
  return a !== null && a.gatewayWorkerId === b.gatewayWorkerId && a.hostId === b.hostId
}

/**
 * Shared saved-SSH-host connect and TOFU host-key verification controller used
 * by both `WorkerSelector` and `useWorkerSection`.
 *
 * Observes app-scoped `sshKeyLifecycle.stateOf(gatewayWorkerId, hostId)` after
 * `connectSshHost` commits. Unmounting or connecting a second host stops only
 * this controller's UI observation and never cancels or revokes keys tracked
 * by `sshKeyLifecycle`.
 */
export function createSshConnectController(opts: SshConnectControllerOptions = {}): SshConnectController {
  let disposed = false
  let attemptSeq = 0
  let hubWaitAbort: AbortController | undefined
  let hubWaitWake: (() => void) | undefined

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
      const gatewayWentOffline = sshKeyLifecycle.gatewayGenerationOf(obs.gatewayWorkerId) !== obs.startGatewayGen
      if (gatewayWentOffline) {
        const host = resolveHost(obs.gatewayWorkerId, obs.hostId) ?? obs.fallbackHost
        opts.onConnectError?.(
          { gatewayWorkerId: obs.gatewayWorkerId, host },
          'Gateway Worker went offline while connecting.',
        )
      }
      return
    }

    if (state.kind === 'error') {
      abortHubWait()
      setObservation(null)
      const entry: ManagedSshHost = { gatewayWorkerId: obs.gatewayWorkerId, host: state.host }
      if (!state.errorMessage && isSshHostKeyError(state.host)) {
        setKeyDialogError(null)
        setKeyDialogHost(entry)
      }
      else {
        opts.onConnectError?.(
          entry,
          state.errorMessage || state.host.status?.errorMessage || 'Failed to connect SSH host.',
        )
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
      isKnownOnline: id => untrack(() => Boolean(opts.workers?.().some(w => w.id === id && w.online))),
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
        opts.onConnectError?.(entry, 'Remote Worker did not come online on the Hub in time.')
        return
      }
      await opts.onConnected?.(entry, verifiedWorkerId)
    })
  })

  function knownHubWorkerIds(): ReadonlySet<string> | undefined {
    const list = opts.workers?.()
    if (list === undefined)
      return undefined
    return new Set(list.map(w => w.id))
  }

  async function connect(entry: ManagedSshHost): Promise<void> {
    const { gatewayWorkerId, host } = entry
    const target: ActiveSshHostTarget = { gatewayWorkerId, hostId: host.id }
    const seq = ++attemptSeq
    abortHubWait()
    setObservation(null)
    setStartingHost(target)
    const startGatewayGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
    try {
      const known = knownHubWorkerIds()
      const updated = await connectSshHost({
        gatewayWorkerId,
        id: host.id,
        host,
        ...(known !== undefined
          ? { knownHubWorkerIds: known }
          : {}),
      })
      if (disposed || seq !== attemptSeq)
        return
      setObservation({
        gatewayWorkerId,
        hostId: host.id,
        fallbackHost: updated,
        startGatewayGen,
        seq,
      })
    }
    catch (err) {
      if (!disposed && seq === attemptSeq) {
        abortHubWait()
        setObservation(null)
        opts.onRequestError?.(err)
      }
    }
    finally {
      if (!disposed && sameTarget(startingHost(), target))
        setStartingHost(null)
    }
  }

  async function trustHostKey(entry: ManagedSshHost, fingerprint: string): Promise<void> {
    const { gatewayWorkerId, host } = entry
    const target: ActiveSshHostTarget = { gatewayWorkerId, hostId: host.id }
    const seq = ++attemptSeq
    setKeyDialogBusy(true)
    setKeyDialogError(null)
    abortHubWait()
    setObservation(null)
    setStartingHost(target)
    const startGatewayGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
    try {
      const known = knownHubWorkerIds()
      const updated = await connectSshHost({
        gatewayWorkerId,
        id: host.id,
        host,
        ...(known !== undefined
          ? { knownHubWorkerIds: known }
          : {}),
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
      })
      if (disposed || seq !== attemptSeq)
        return
      setKeyDialogHost(null)
      setObservation({
        gatewayWorkerId,
        hostId: host.id,
        fallbackHost: updated,
        startGatewayGen,
        seq,
      })
    }
    catch (err) {
      if (!disposed && seq === attemptSeq)
        setKeyDialogError(formatErrorMessage(err, 'Failed to trust SSH host key.'))
    }
    finally {
      if (!disposed) {
        setKeyDialogBusy(false)
        if (sameTarget(startingHost(), target))
          setStartingHost(null)
      }
    }
  }

  function openKeyDialog(entry: ManagedSshHost): void {
    setKeyDialogError(null)
    setKeyDialogHost(entry)
  }

  function closeKeyDialog(): void {
    setKeyDialogHost(null)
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
    trustHostKey,
    openKeyDialog,
    closeKeyDialog,
    cancelPending,
    reset,
  }
}
