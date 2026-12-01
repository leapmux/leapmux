import type { Accessor } from 'solid-js'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { connectSshHost } from '~/api/sshHosts'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { isSshHostKeyError, isSshInProgress } from './sshHostFormat'

export interface SshConnectControllerOptions {
  /** Resolves a host by ID when watching store updates. Defaults to `sshHostsStore.hostById`. */
  resolveHost?: (hostId: string) => SshHost | undefined
  /** Require a non-empty `workerId` before reporting `CONNECTED`. */
  requireWorkerId?: boolean
  /** Called once the host reaches the `CONNECTED` state (with `workerId` when required). */
  onConnected?: (host: SshHost) => void | Promise<void>
  /** Called when the host reaches `ERROR` with a non-host-key error. */
  onConnectError?: (host: SshHost, message: string) => void
  /** Called when the `connectSshHost` RPC rejects. */
  onRequestError?: (err: unknown) => void
  /** Called after a `connectSshHost` RPC settles to refresh the host list. */
  onRefetchHosts?: () => void
}

export interface SshConnectController {
  startingHostId: Accessor<string | null>
  connectingHostId: Accessor<string | null>
  keyDialogHost: Accessor<SshHost | null>
  keyDialogBusy: Accessor<boolean>
  keyDialogError: Accessor<string | null>
  connect: (hostId: string) => Promise<void>
  trustHostKey: (host: SshHost, fingerprint: string) => Promise<void>
  openKeyDialog: (host: SshHost) => void
  closeKeyDialog: () => void
  cancelPending: (hostId?: string) => void
  reset: () => void
}

/**
 * Shared saved-SSH-host connect and TOFU host-key verification controller used
 * by both `WorkerSelector` and `useWorkerSection`.
 *
 * Starts watching the store only after `connectSshHost` settles in-progress so a
 * stale `ERROR` snapshot from a previous attempt cannot race the new connect.
 */
export function createSshConnectController(opts: SshConnectControllerOptions = {}): SshConnectController {
  let disposed = false
  let attemptSeq = 0
  onCleanup(() => {
    disposed = true
  })

  const [startingHostId, setStartingHostId] = createSignal<string | null>(null)
  const [connectingHostId, setConnectingHostId] = createSignal<string | null>(null)
  const [keyDialogHost, setKeyDialogHost] = createSignal<SshHost | null>(null)
  const [keyDialogBusy, setKeyDialogBusy] = createSignal(false)
  const [keyDialogError, setKeyDialogError] = createSignal<string | null>(null)

  const resolveHost = (hostId: string): SshHost | undefined =>
    opts.resolveHost
      ? opts.resolveHost(hostId)
      : sshHostsStore.hostById(hostId)

  const isConnectedReady = (host: SshHost): boolean =>
    host.status?.state === SshHostState.CONNECTED
    && (!opts.requireWorkerId || Boolean(host.workerId))

  // Watch the SSH host currently being connected. Never clear on DISCONNECTED
  // here because both a pre-connect snapshot and a racing refetch can still
  // report DISCONNECTED before CONNECTING/ERROR arrives; callers cancel
  // explicitly via `cancelPending`.
  createEffect(() => {
    const hostId = connectingHostId()
    if (!hostId)
      return
    const host = resolveHost(hostId)
    if (!host)
      return
    if (isConnectedReady(host)) {
      setConnectingHostId(null)
      void opts.onConnected?.(host)
      return
    }
    if (host.status?.state === SshHostState.ERROR) {
      setConnectingHostId(null)
      if (isSshHostKeyError(host)) {
        setKeyDialogError(null)
        setKeyDialogHost(host)
      }
      else {
        opts.onConnectError?.(host, host.status?.errorMessage || 'Failed to connect SSH host.')
      }
    }
  })

  async function applyConnectResponse(hostId: string, updated: SshHost, seq: number): Promise<void> {
    if (disposed || seq !== attemptSeq)
      return
    sshHostsStore.upsertHost(updated)
    if (isConnectedReady(updated)) {
      setConnectingHostId(null)
      await opts.onConnected?.(updated)
      if (!disposed && seq === attemptSeq)
        opts.onRefetchHosts?.()
      return
    }
    if (updated.status?.state === SshHostState.ERROR) {
      setConnectingHostId(null)
      if (isSshHostKeyError(updated)) {
        setKeyDialogError(null)
        setKeyDialogHost(updated)
      }
      else {
        opts.onConnectError?.(updated, updated.status?.errorMessage || 'Failed to connect SSH host.')
      }
      opts.onRefetchHosts?.()
      return
    }
    if (isSshInProgress(updated) || (opts.requireWorkerId && updated.status?.state === SshHostState.CONNECTED && !updated.workerId)) {
      setConnectingHostId(hostId)
    }
    opts.onRefetchHosts?.()
  }

  async function connect(hostId: string): Promise<void> {
    const seq = ++attemptSeq
    setConnectingHostId(null)
    setStartingHostId(hostId)
    try {
      const updated = await connectSshHost({ id: hostId })
      if (disposed || seq !== attemptSeq)
        return
      await applyConnectResponse(hostId, updated, seq)
    }
    catch (err) {
      if (!disposed && seq === attemptSeq) {
        setConnectingHostId(null)
        opts.onRequestError?.(err)
      }
    }
    finally {
      if (!disposed && startingHostId() === hostId)
        setStartingHostId(null)
    }
  }

  async function trustHostKey(host: SshHost, fingerprint: string): Promise<void> {
    const seq = ++attemptSeq
    setKeyDialogBusy(true)
    setKeyDialogError(null)
    setConnectingHostId(null)
    setStartingHostId(host.id)
    try {
      const updated = await connectSshHost({
        id: host.id,
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
      })
      if (disposed || seq !== attemptSeq)
        return
      setKeyDialogHost(null)
      await applyConnectResponse(host.id, updated, seq)
    }
    catch (err) {
      if (!disposed && seq === attemptSeq)
        setKeyDialogError(formatErrorMessage(err, 'Failed to trust SSH host key.'))
    }
    finally {
      if (!disposed) {
        setKeyDialogBusy(false)
        if (startingHostId() === host.id)
          setStartingHostId(null)
      }
    }
  }

  function openKeyDialog(host: SshHost): void {
    setKeyDialogError(null)
    setKeyDialogHost(host)
  }

  function closeKeyDialog(): void {
    setKeyDialogHost(null)
    setKeyDialogError(null)
  }

  function cancelPending(hostId?: string): void {
    if (hostId === undefined || connectingHostId() === hostId || startingHostId() === hostId) {
      attemptSeq++
      setConnectingHostId(null)
      setStartingHostId(null)
    }
  }

  function reset(): void {
    attemptSeq++
    setStartingHostId(null)
    setConnectingHostId(null)
    setKeyDialogHost(null)
    setKeyDialogBusy(false)
    setKeyDialogError(null)
  }

  return {
    startingHostId,
    connectingHostId,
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
