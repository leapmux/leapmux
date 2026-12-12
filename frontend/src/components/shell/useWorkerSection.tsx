import type { Component } from 'solid-js'
import type { KeyPinConfirmState } from './AppShellDialogs'
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { AddTunnelTarget } from '~/components/workers/AddTunnelDialog'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { OpenRegisterWorkerOptions, WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { DialogState } from '~/hooks/createDialogState'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { equals } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createEffect, createMemo, createRoot, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { workerClient } from '~/api/clients'
import { getCapabilities, isTunnelAvailable, platformBridge } from '~/api/platformBridge'
import {
  deleteSshHost,
  disconnectSshHost,
  sshConnectionFieldsChanged,
} from '~/api/sshHosts'
import { channelManager, setConfirmKeyPin } from '~/api/workerRpc'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { AddTunnelDialog } from '~/components/workers/AddTunnelDialog'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { RegisterWorkerDialog } from '~/components/workers/RegisterWorkerDialog'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import {
  formatSshTargetSummary,
  sshHostDisplayName,
} from '~/components/workers/sshHostFormat'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import * as workerStyles from '~/components/workers/workerSection.css'
import { WorkerSettingsDialog } from '~/components/workers/WorkerSettingsDialog'
import { TAURI_EVENT_TUNNELS_CHANGED } from '~/generated/contracts/desktop'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { createLogger } from '~/lib/logger'
import { deriveCurrentSshGatewayWorkers, managedSshHostKey, resolveGatewayName } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { createTunnelStore } from '~/stores/tunnel.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'

const log = createLogger('workerSection')

// Recover a missed native hint while a visible sidebar shows an active tunnel.
const TUNNEL_REFRESH_INTERVAL_MS = 30_000

type SshDialogMode = { kind: 'create' } | { kind: 'edit', host: ManagedSshHost }

/**
 * The worker registry: the list, its refresh triggers, SSH host management,
 * and the dialogs that mutate them.
 *
 * Lifted out of `AppShell` because it shares nothing with the rest of that
 * component — no tabs, no layout, no projection, no CRDT. It receives one trust
 * scope for Worker registry and tunnel operations. Leaving it inline
 * meant a change to how workers are
 * listed landed in the same 1300-line file that owns the CRDT bootstrap, the
 * tab join, git-status orchestration and routing policy.
 *
 * Returns the sidebar wiring plus a `Dialogs` component, because the dialogs
 * are the other half of this state: `WorkerSettingsDialog`'s `onDeregistered`
 * has to splice the list, so separating them would hand the caller a setter it
 * has no other use for.
 */
export interface UseWorkerSectionOpts {
  wakeWorkerStreams: (workerId: string) => void
  workerTrustScope: () => WorkerTrustScope
  /**
   * Where a TOFU key-pin mismatch is surfaced. Owned by the caller because it
   * lives in the shared `dialogs` record every AppShell dialog is threaded
   * through, and `setConfirmKeyPin` is a module-level singleton in `workerRpc`
   * that must be registered exactly once.
   */
  keyPinConfirmDialog: DialogState<KeyPinConfirmState>
  // No `clearRepoGitForWorker`. See `onDeregistered` below for why the
  // repo-keyed git store outlives a deregistration.
}

export interface WorkerSection {
  offlineGatewayFor: (workerId: string) => string | undefined
  refreshWorkerList: () => Promise<string | null>
  relayRefused: () => boolean
  workers: () => Worker[]
  workersLoaded: () => boolean
  workersRefreshing: () => boolean
  sshHosts: () => ManagedSshHost[]
  sshGatewayWorkers: () => SshGatewayWorker[]
  /**
   * Re-fetches the worker list. Coalescing: at most one fetch runs, and any
   * number of calls during it share one trailing fetch after it.
   */
  refetchWorkers: () => Promise<void>
  registry: WorkerRegistry
  workerInfoFn: typeof workerInfoStore.workerInfo
  tunnelStore: ReturnType<typeof createTunnelStore>
  openAddTunnel: (target: AddTunnelTarget) => void
  openWorkerSettings: (worker: Worker) => void
  openRegisterWorker: (opts?: OpenRegisterWorkerOptions) => void
  sshHostActions: SshHostActions
  Dialogs: Component
}

export function useWorkerSection(opts: UseWorkerSectionOpts): WorkerSection {
  let sectionDisposed = false
  onCleanup(() => {
    sectionDisposed = true
  })
  const isScopeLive = (scope: WorkerTrustScope): boolean =>
    !sectionDisposed && opts.workerTrustScope() === scope && !scope.signal.aborted

  const [relayRefused, setRelayRefused] = createSignal(!!channelManager.fatalCloseInfo())
  onCleanup(channelManager.onFatalClose(() => setRelayRefused(true)))
  createEffect(on(opts.workerTrustScope, () => setRelayRefused(!!channelManager.fatalCloseInfo())))

  const [workers, setWorkers] = createSignal<Worker[]>([])
  const [workersLoaded, setWorkersLoaded] = createSignal(false)
  const [workersRefreshing, setWorkersRefreshing] = createSignal(false)
  const [workersError, setWorkersError] = createSignal<string | null>(null)
  const [deregisterTarget, setDeregisterTarget] = createSignal<Worker | null>(null)
  const [addTunnelTarget, setAddTunnelTarget] = createSignal<AddTunnelTarget | null>(null)
  const [showRegisterWorker, setShowRegisterWorker] = createSignal(false)
  const [registerReturnToSsh, setRegisterReturnToSsh] = createSignal(false)
  const [sshDialogMode, setSshDialogMode] = createSignal<SshDialogMode | null>(null)
  const [removeSshTarget, setRemoveSshTarget] = createSignal<ManagedSshHost | null>(null)
  const [removeDeregisterWorker, setRemoveDeregisterWorker] = createSignal(true)
  const [removeStopRemoteWorker, setRemoveStopRemoteWorker] = createSignal(false)
  const [removeBusy, setRemoveBusy] = createSignal(false)
  const [removeError, setRemoveError] = createSignal<string | null>(null)
  const tunnelStore = createTunnelStore(opts.workerTrustScope)

  const sshGatewayWorkers = createMemo<SshGatewayWorker[]>(() => deriveCurrentSshGatewayWorkers(workers()))

  // Stabilize Worker values for consumers of the registry. Each read
  // deserializes fresh timestamps, so shallow comparison misses equal rows.
  const workerIdentity = createIdentityCache<Worker>({
    keyOf: w => w.id,
    equals: (cached, fresh) => equals(WorkerSchema, cached, fresh),
  })

  // Keep only IDs when the gateway subscription and its saved hosts disappear.
  interface GatewayLink { workerId: string, gatewayId: string }
  const [offlineGatewayLinks, setOfflineGatewayLinks] = createSignal<GatewayLink[]>([])
  // A capability update or local deregistration can precede the next list.
  // Discard invalid links permanently, even if the same IDs reappear later.
  createEffect(() => {
    const links = offlineGatewayLinks()
    if (!links.length)
      return
    const listed = new Map(workers().map(w => [w.id, w.online]))
    const valid = links.filter(({ gatewayId, workerId }) =>
      listed.has(workerId) && listed.get(gatewayId) === false && workerInfoStore.workerInfo(gatewayId)?.sshHostsEnabled !== false)
    if (valid.length !== links.length)
      setOfflineGatewayLinks(valid)
  })
  const lostGateways = createMemo(() => {
    const hints = new Map<string, string>()
    for (const { workerId, gatewayId } of offlineGatewayLinks()) {
      const prior = hints.get(workerId)
      if (!prior || gatewayId < prior)
        hints.set(workerId, gatewayId)
    }
    return hints
  })
  function acceptPresence(stable: Worker[]): void {
    const previous = new Map(workers().map(w => [w.id, w.online]))
    const current = new Map(stable.map(w => [w.id, w.online]))
    const returned = stable.filter(w => w.online && previous.get(w.id) === false)
    const links = offlineGatewayLinks().slice()
    for (const { gatewayWorkerId, host } of sshHostsStore.hosts()) {
      if (host.workerId && current.has(host.workerId) && previous.get(gatewayWorkerId)
        && current.get(gatewayWorkerId) === false && workerInfoStore.workerInfo(gatewayWorkerId)?.sshHostsEnabled !== false) {
        links.push({ workerId: host.workerId, gatewayId: gatewayWorkerId })
      }
    }
    batch(() => {
      setOfflineGatewayLinks(links)
      setWorkers(stable)
    })
    for (const w of returned)
      opts.wakeWorkerStreams(w.id)
  }

  async function fetchWorkers(): Promise<string | null> {
    const capturedScope = opts.workerTrustScope()
    if (!capturedScope.userId || !isScopeLive(capturedScope))
      return null
    try {
      const fetched = await listAllWorkers()
      if (!isScopeLive(capturedScope))
        return null
      const stable = workerIdentity.stabilize(fetched)
      untrack(() => acceptPresence(stable))
      setWorkersError(null)
      setWorkersLoaded(true)
      for (const w of stable) {
        if (w.online)
          workerInfoStore.fetchWorkerInfo(w.id)
      }
      return null
    }
    catch (err) {
      if (!isScopeLive(capturedScope))
        return null
      // Keep the last successful list and its presence history.
      const message = formatErrorMessage(err, 'Failed to load workers')
      setWorkersError(message)
      setWorkersLoaded(true)
      log.warn('Failed to list the workers; keeping the last list', err)
      return message
    }
  }

  // Each batch returns its own error. Calls during a read share one trailing
  // read. The first background caller waits until all queued reads finish.
  let activeFetch: Promise<string | null> | undefined
  let queuedFetch: Promise<string | null> | undefined
  function startFetch(): Promise<string | null> {
    queuedFetch = undefined
    const read = fetchWorkers().finally(() => {
      if (!queuedFetch) {
        activeFetch = undefined
        setWorkersRefreshing(false)
      }
    })
    activeFetch = read
    setWorkersRefreshing(true)
    return read
  }

  function refreshWorkerList(): Promise<string | null> {
    if (!activeFetch)
      return startFetch()
    queuedFetch ??= activeFetch.then(startFetch)
    return queuedFetch
  }

  async function refetchWorkers(): Promise<void> {
    const first = !activeFetch
    await refreshWorkerList()
    if (first) {
      for (let read = activeFetch; read; read = activeFetch)
        await read
    }
  }

  // Track scope changes even when a fetch queues behind an active request.
  createEffect(on(opts.workerTrustScope, () => {
    void refetchWorkers()
  }))

  // Belt-and-suspenders alongside Hub `workersChanged`: when Desktop's local
  // Worker reports connected before the Worker list reflects it, refresh once
  // and eagerly hydrate its workerInfo so SSH capability becomes visible.
  let lastLocal: { scope: WorkerTrustScope, status: LocalWorkerStatus } | undefined
  createEffect(on(platformBridge.localWorkerStatus, (status) => {
    const scope = opts.workerTrustScope()
    const previous = lastLocal?.scope === scope
      ? lastLocal.status
      : undefined
    if (!status?.enabled || !isScopeLive(scope)) {
      lastLocal = undefined
      return
    }
    lastLocal = { scope, status }
    const id = status.workerId
    if (status.state !== 'connected' || !id.trim())
      return
    if (status.instanceId && previous && previous.resetEpoch === status.resetEpoch
      && (previous.state === 'error' || previous.state === 'starting'
        || (previous.state === 'reconnecting' && previous.workerId === id && previous.instanceId === status.instanceId))) {
      opts.wakeWorkerStreams(id)
    }
    if (previous?.state !== 'connected' || previous.workerId !== id || !workers().some(w => w.id === id && w.online)) {
      void refetchWorkers()
      workerInfoStore.fetchWorkerInfo(id)
    }
  }))
  onCleanup(() => {
    lastLocal = undefined
    setOfflineGatewayLinks([])
  })

  type SshController = ReturnType<typeof createSshConnectController>
  interface SidebarSshKeyPrompt {
    kind: 'key'
    controller: SshController
  }
  interface SidebarSshResetPrompt {
    kind: 'reset'
    target: ManagedSshHost
    busy: () => boolean
    confirm: () => void
    dismiss: () => void
  }
  type SidebarSshPrompt = SidebarSshKeyPrompt | SidebarSshResetPrompt
  interface SidebarSshController {
    controller: SshController
    dispose: () => void
    dismissReset: () => void
    keyPrompt: () => SidebarSshKeyPrompt | undefined
    resetPrompt: () => SidebarSshResetPrompt | undefined
  }
  const [sshControllers, setSshControllers] = createSignal(new Map<string, SidebarSshController>())
  function canConnect(entry: ManagedSshHost): boolean {
    return !relayRefused() && !channelManager.fatalCloseInfo()
      && sshGatewayWorkers().some(gw => gw.id === entry.gatewayWorkerId)
  }

  const controllerKey = (entry: ManagedSshHost) => managedSshHostKey(entry.gatewayWorkerId, entry.host.id)

  function disposeSshControllers(): void {
    const current = untrack(sshControllers)
    setSshControllers(new Map())
    for (const item of current.values())
      item.dispose()
  }
  onCleanup(disposeSshControllers)

  function sshControllerFor(entry: ManagedSshHost): SshController {
    const key = controllerKey(entry)
    const current = untrack(sshControllers).get(key)
    if (current)
      return current.controller
    const scope = opts.workerTrustScope()
    return createRoot((dispose) => {
      const [registrationResetTarget, setRegistrationResetTarget] = createSignal<ManagedSshHost>()
      const [resetBusy, setResetBusy] = createSignal(false)
      const dismissReset = () => setRegistrationResetTarget(undefined)
      const available = (target: ManagedSshHost) => isScopeLive(scope) && canConnect(target)
      const controller = createSshConnectController({
        workers,
        canConnect: available,
        onRegistrationMissing: setRegistrationResetTarget,
        onConnected: (_, workerId) => {
          if (!isScopeLive(scope))
            return
          opts.wakeWorkerStreams(workerId)
          void refetchWorkers()
        },
        onConnectError: (target, message) => {
          if (isScopeLive(scope))
            showWarnToast(`Failed to connect SSH host "${sshHostDisplayName(target.host)}": ${message}`)
        },
        onRequestError: (err) => {
          if (isScopeLive(scope))
            showWarnToast('Failed to connect SSH host', err)
        },
      })
      function sameConnection(target: ManagedSshHost): boolean {
        const { gatewayWorkerId, host } = target
        const live = sshHostsStore.hostById(gatewayWorkerId, host.id)
        return available(target) && !!host.workerId.trim() && !!host.status?.runtimeId
          && host.status.generation > 0n && live?.workerId === host.workerId
          && live.status?.state === SshHostState.CONNECTED
          && live.status.generation === host.status.generation && live.status.runtimeId === host.status.runtimeId
          && !!host.config && !sshConnectionFieldsChanged(live.config, host.config)
      }
      function currentPrompt(target: ManagedSshHost): boolean {
        return registrationResetTarget() === target && sameConnection(target)
          && !sshKeyLifecycle.activeAttemptOf(target.gatewayWorkerId, target.host.id)
      }
      createEffect(() => {
        const prompt = registrationResetTarget()
        if (prompt) {
          sshKeyLifecycle.stateOf(prompt.gatewayWorkerId, prompt.host.id)
          if (!currentPrompt(prompt))
            dismissReset()
        }
        const keyHost = controller.keyDialogHost()
        if (keyHost && !available(keyHost))
          controller.closeKeyDialog()
      })
      async function confirmRegistrationReset(target: ManagedSshHost): Promise<void> {
        if (resetBusy() || !currentPrompt(target))
          return
        setResetBusy(true)
        try {
          try {
            await workerClient.getWorker({ workerId: target.host.workerId }, { signal: scope.signal })
            if (currentPrompt(target))
              void refetchWorkers()
            return
          }
          catch (err) {
            if (!currentPrompt(target))
              return
            if (!(err instanceof ConnectError && err.code === Code.NotFound)) {
              showWarnToast('Could not check the SSH Worker registration. No reset was sent.', err)
              return
            }
          }
          dismissReset()
          await controller.resetRegistration(target, () => untrack(() => sameConnection(target)))
        }
        finally {
          if (registrationResetTarget() === target)
            dismissReset()
          setResetBusy(false)
        }
      }
      const keyPrompt = createMemo<SidebarSshKeyPrompt | undefined>(() => {
        if (!controller.keyDialogHost())
          return undefined
        return { kind: 'key', controller }
      })
      const resetPrompt = createMemo<SidebarSshResetPrompt | undefined>(() => {
        const initialTarget = registrationResetTarget()
        if (!initialTarget)
          return undefined
        return {
          kind: 'reset',
          target: initialTarget,
          busy: resetBusy,
          confirm: () => void confirmRegistrationReset(initialTarget),
          dismiss: dismissReset,
        }
      })
      setSshControllers(prev => new Map(prev).set(key, {
        controller,
        dispose,
        dismissReset,
        keyPrompt,
        resetPrompt,
      }))
      const busy = () => controller.startingHost() || controller.connectingHost() || controller.waitingHubOnline()
        || controller.keyDialogHost() || controller.keyDialogBusy() || registrationResetTarget() || resetBusy()
      createEffect(() => {
        if (busy())
          return
        // Dispatch and transitions between observation and a prompt are synchronous.
        queueMicrotask(() => {
          if (sshControllers().get(key)?.controller !== controller || busy())
            return
          const next = new Map(sshControllers())
          next.delete(key)
          setSshControllers(next)
          dispose()
        })
      })
      return controller
    })
  }
  const pendingDialogs = createMemo<SidebarSshPrompt[]>((previous) => {
    const pending = new Set<SidebarSshPrompt>()
    for (const item of sshControllers().values()) {
      const keyPrompt = item.keyPrompt()
      const resetPrompt = item.resetPrompt()
      if (keyPrompt)
        pending.add(keyPrompt)
      if (resetPrompt)
        pending.add(resetPrompt)
    }
    // Keep the current dialog mounted when another host's lookup finishes.
    return [
      ...previous.filter(prompt => pending.delete(prompt)),
      ...pending,
    ]
  }, [])

  if (isTunnelAvailable()) {
    const [registered, setRegistered] = createSignal(false)
    const [visible, setVisible] = createSignal(document.visibilityState === 'visible')
    let disposed = false
    let unlisten: (() => void) | undefined

    function refreshTunnels(scope: WorkerTrustScope, mode: 'coalesce' | 'invalidate' = 'coalesce'): void {
      if (disposed || !scope.userId || scope.signal.aborted)
        return
      void tunnelStore.refresh(scope, mode).catch((err: unknown) => {
        if (!disposed && !scope.signal.aborted)
          log.warn('Failed to list the tunnels', err)
      })
    }

    // The hint carries no rows. Wait until its listener is attached before
    // reading the initial snapshot, then invalidate a list already in flight.
    void platformBridge.onEvent(TAURI_EVENT_TUNNELS_CHANGED, () => {
      untrack(() => {
        if (registered())
          refreshTunnels(opts.workerTrustScope(), 'invalidate')
      })
    }).then((disposeListener) => {
      if (disposed)
        disposeListener()
      else
        unlisten = disposeListener
    }).catch((err: unknown) => {
      if (!disposed)
        log.warn('Failed to listen for tunnel changes', err)
    }).finally(() => {
      if (!disposed)
        setRegistered(true)
    })

    createEffect(() => {
      const scope = opts.workerTrustScope()
      if (registered())
        refreshTunnels(scope)
    })

    const onVisibilityChange = () => {
      setVisible(document.visibilityState === 'visible')
      if (registered() && visible())
        refreshTunnels(opts.workerTrustScope(), 'invalidate')
    }
    document.addEventListener('visibilitychange', onVisibilityChange)
    createEffect(() => {
      if (!registered() || !visible() || !tunnelStore.tunnels().some(tunnel => !tunnel.keyMismatch))
        return
      const timer = window.setInterval(() => {
        refreshTunnels(opts.workerTrustScope())
      }, TUNNEL_REFRESH_INTERVAL_MS)
      onCleanup(() => window.clearInterval(timer))
    })

    onCleanup(() => {
      disposed = true
      unlisten?.()
      document.removeEventListener('visibilitychange', onVisibilityChange)
    })
  }

  let lastTrustScope: WorkerTrustScope | undefined
  createEffect(() => {
    const scope = opts.workerTrustScope()
    const target = addTunnelTarget()
    if (target && (target.scope !== scope || target.scope.signal.aborted))
      setAddTunnelTarget(null)
    if (lastTrustScope !== undefined && lastTrustScope !== scope) {
      setOfflineGatewayLinks([])
      lastLocal = undefined
      setWorkers([])
      setWorkersLoaded(false)
      setWorkersError(null)
      setShowRegisterWorker(false)
      setRegisterReturnToSsh(false)
      setSshDialogMode(null)
      disposeSshControllers()
      setRemoveSshTarget(null)
      setRemoveError(null)
      setRemoveBusy(false)
    }
    lastTrustScope = scope
  })

  const closeAddTunnel = (target: AddTunnelTarget): void => {
    if (addTunnelTarget() === target)
      setAddTunnelTarget(null)
  }

  function handleDisconnectSshHost(entry: ManagedSshHost): void {
    const capturedScope = opts.workerTrustScope()
    if (!isScopeLive(capturedScope) || !canConnect(entry))
      return
    const item = sshControllers().get(controllerKey(entry))
    item?.dismissReset()
    item?.controller.reset()
    void disconnectSshHost({ gatewayWorkerId: entry.gatewayWorkerId, id: entry.host.id })
      .then(() => {
        if (isScopeLive(capturedScope))
          void refetchWorkers()
      })
      .catch((err: unknown) => {
        if (isScopeLive(capturedScope))
          log.warn('Failed to disconnect SSH host', err)
      })
  }

  function handleForgetSshHostPassword(entry: ManagedSshHost): void {
    const capturedScope = opts.workerTrustScope()
    void platformBridge.forgetSshHostCredentials(entry.host.id)
      .then(() => {
        if (isScopeLive(capturedScope))
          showInfoToast(`Cleared saved SSH passwords for "${sshHostDisplayName(entry.host)}".`)
      })
      .catch((err: unknown) => {
        if (isScopeLive(capturedScope))
          showWarnToast(`Failed to clear saved SSH passwords for "${sshHostDisplayName(entry.host)}": ${formatErrorMessage(err)}`)
      })
  }

  function openRemoveSshHost(entry: ManagedSshHost): void {
    setRemoveDeregisterWorker(true)
    setRemoveStopRemoteWorker(false)
    setRemoveError(null)
    setRemoveSshTarget(entry)
  }

  async function confirmRemoveSshHost(entry: ManagedSshHost): Promise<void> {
    if (removeBusy())
      return
    const capturedScope = opts.workerTrustScope()
    if (!isScopeLive(capturedScope))
      return
    setRemoveBusy(true)
    setRemoveError(null)
    const deregister = removeDeregisterWorker()
    const stopRemote = removeStopRemoteWorker()
    try {
      await deleteSshHost({
        gatewayWorkerId: entry.gatewayWorkerId,
        id: entry.host.id,
        workerId: entry.host.workerId,
        deregisterWorker: deregister,
        stopRemoteWorker: stopRemote,
      })
      if (!isScopeLive(capturedScope))
        return
      sshHostsStore.removeHostLocal(entry.gatewayWorkerId, entry.host.id)
      if (deregister && entry.host.workerId)
        setWorkers(prev => prev.filter(w => w.id !== entry.host.workerId))
      if (removeSshTarget() === entry)
        setRemoveSshTarget(null)
      void refetchWorkers()
    }
    catch (err) {
      if (!isScopeLive(capturedScope))
        return
      setRemoveError(formatErrorMessage(err, 'Could not remove SSH host. Try again.'))
    }
    finally {
      if (isScopeLive(capturedScope))
        setRemoveBusy(false)
    }
  }

  // The singleton registration retires with this owner and aborts its prompt.
  onCleanup(setConfirmKeyPin((workerId, expectedPublicKeyHex, actualPublicKeyHex, signal, expectedSource) =>
    new Promise((resolve, reject) => {
      signal.throwIfAborted()
      const dialog = opts.keyPinConfirmDialog
      let state: KeyPinConfirmState
      const close = () => {
        if (dialog.value() === state)
          dialog.close()
      }
      const abort = () => {
        close()
        reject(signal.reason)
      }
      state = {
        workerId,
        expectedPublicKeyHex,
        actualPublicKeyHex,
        expectedSource,
        resolve: (decision) => {
          if (signal.aborted || dialog.value() !== state)
            return
          signal.removeEventListener('abort', abort)
          close()
          resolve(decision)
        },
      }
      signal.addEventListener('abort', abort, { once: true })
      dialog.open(state)
    }),
  ))

  function openRegisterWorker(openOpts?: OpenRegisterWorkerOptions): void {
    setSshDialogMode(null)
    setRegisterReturnToSsh(openOpts?.returnToSsh === true)
    setShowRegisterWorker(true)
  }

  function openConnectSsh(): void {
    setShowRegisterWorker(false)
    setRegisterReturnToSsh(false)
    setSshDialogMode({ kind: 'create' })
  }

  const registry: WorkerRegistry = {
    workers,
    sshGatewayWorkers,
    loaded: workersLoaded,
    error: workersError,
    refetch: refetchWorkers,
    openRegisterWorker,
    openConnectSsh,
  }

  const Dialogs: Component = () => (
    <>
      <Show when={deregisterTarget()}>
        {target => (
          <WorkerSettingsDialog
            worker={target()}
            onClose={() => setDeregisterTarget(null)}
            // The repo-keyed git store is NOT cleared here. Deregistration
            // removes the worker from this list, and nothing removes that
            // worker's tab rows: they keep `gitToplevel`, and the sidebar groups
            // a tab by that field while it reads the branch label from the
            // store. Clearing therefore left every tab of the worker under its
            // repo with no branch name, for the life of the page, with no way
            // back -- the same defect the worker-offline sweep used to cause.
            //
            // An entry is last-known working-tree state. The rows it labels
            // outlive the deregistration, so it should too.
            onDeregistered={() => {
              const id = target().id
              setWorkers(prev => prev.filter(w => w.id !== id))
              setDeregisterTarget(null)
            }}
          />
        )}
      </Show>

      <Show when={addTunnelTarget()} keyed>
        {target => (
          <AddTunnelDialog
            target={target}
            onClose={() => closeAddTunnel(target)}
            onCreated={() => closeAddTunnel(target)}
          />
        )}
      </Show>

      <Show when={showRegisterWorker()}>
        <RegisterWorkerDialog
          workers={workers()}
          sshGatewayWorkers={sshGatewayWorkers()}
          returnToSsh={registerReturnToSsh()}
          onContinueToSsh={openConnectSsh}
          onClose={() => {
            setShowRegisterWorker(false)
            setRegisterReturnToSsh(false)
          }}
          {...(!registerReturnToSsh() && (sshGatewayWorkers().length > 0 || getCapabilities().localWorker)
            ? {
                onConnectSsh: openConnectSsh,
              }
            : {})}
        />
      </Show>

      <Show when={sshDialogMode()} keyed>
        {mode => (
          <SshHostDialog
            gatewayWorkers={sshGatewayWorkers()}
            workers={workers()}
            workersLoaded={workersLoaded()}
            {...(mode.kind === 'edit'
              ? { existingHost: mode.host }
              : {})}
            onConnected={() => {
              void refetchWorkers()
            }}
            onRefreshWorkers={refetchWorkers}
            onRegisterWorker={() => openRegisterWorker({ returnToSsh: true })}
            onClose={() => setSshDialogMode(null)}
          />
        )}
      </Show>

      <Show when={pendingDialogs()[0]} keyed>
        {prompt => (prompt.kind === 'key'
          ? (
              <SshConnectKeyDialog
                controller={prompt.controller}
                gatewayNameOf={id => sshGatewayWorkers().find(gw => gw.id === id)?.name}
              />
            )
          : (
              <ConfirmDialog
                title="Reset SSH Worker registration?"
                danger
                busy={prompt.busy()}
                confirmLabel="Reset registration"
                data-testid="reset-ssh-registration-dialog"
                confirmTestId="confirm-ssh-registration-reset"
                cancelTestId="cancel-ssh-registration-reset"
                onConfirm={prompt.confirm}
                onCancel={prompt.dismiss}
              >
                <p>
                  <strong>{sshHostDisplayName(prompt.target.host)}</strong>
                  {' '}
                  <code>{`(${formatSshTargetSummary(prompt.target.host)})`}</code>
                  {' via '}
                  <strong>{resolveGatewayName(prompt.target.gatewayWorkerId, workerInfoStore.workerInfo)}</strong>
                </p>
                <p>The Hub cannot find this Worker’s registration.</p>
                <p role="alert" data-variant="danger">
                  <span>
                    <strong>Reset stops the remote Worker and ends its running agents and shells.</strong>
                    {' It clears the old Worker registration and its credentials. If the new registration fails, the Worker may stay stopped.'}
                  </span>
                </p>
                <p>A fresh SSH connection can prompt for SSH credentials and interrupt the existing bridge before registration starts.</p>
              </ConfirmDialog>
            ))}
      </Show>

      <Show when={removeSshTarget()} keyed>
        {entry => (
          <ConfirmDialog
            title="Remove SSH host"
            danger
            busy={removeBusy()}
            confirmLabel="Remove host"
            data-testid="remove-ssh-host-dialog"
            confirmTestId="confirm-remove-ssh-host"
            onConfirm={() => void confirmRemoveSshHost(entry)}
            onCancel={() => {
              setRemoveSshTarget(null)
              setRemoveError(null)
            }}
          >
            <p>
              {`Remove "${sshHostDisplayName(entry.host)}" (${formatSshTargetSummary(entry.host)}) from LeapMux?`}
            </p>
            <div class={workerStyles.sshRemoveOptions}>
              <label class={workerStyles.sshRemoveCheckbox}>
                <input
                  type="checkbox"
                  data-testid="remove-ssh-deregister-worker"
                  checked={removeDeregisterWorker()}
                  disabled={removeBusy()}
                  onChange={e => setRemoveDeregisterWorker(e.currentTarget.checked)}
                />
                <span>Deregister linked LeapMux Worker (ends active remote agents/shells while connected)</span>
              </label>
              <label class={workerStyles.sshRemoveCheckbox}>
                <input
                  type="checkbox"
                  data-testid="remove-ssh-stop-remote-worker"
                  checked={removeStopRemoteWorker()}
                  disabled={removeBusy()}
                  onChange={e => setRemoveStopRemoteWorker(e.currentTarget.checked)}
                />
                <span>Stop remote Worker daemon (ends remote agents/shells)</span>
              </label>
            </div>
            <Show when={removeError()}>
              <p class={errorText} role="alert" data-testid="remove-ssh-host-error">{removeError()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </>
  )

  return {
    workers,
    workersLoaded,
    workersRefreshing,
    refreshWorkerList,
    offlineGatewayFor: id => lostGateways().get(id),
    relayRefused,
    sshHosts: sshHostsStore.hosts,
    sshGatewayWorkers,
    refetchWorkers,
    registry,
    workerInfoFn: workerInfoStore.workerInfo,
    tunnelStore,
    openAddTunnel: (target) => {
      if (target.scope === opts.workerTrustScope() && !target.scope.signal.aborted)
        setAddTunnelTarget(target)
    },
    openWorkerSettings: setDeregisterTarget,
    openRegisterWorker,
    sshHostActions: {
      onOpenConnect: openConnectSsh,
      onConnect: entry => void sshControllerFor(entry).connect(entry),
      onReconnect: entry => sshControllerFor(entry).reconnect(entry),
      onDisconnect: handleDisconnectSshHost,
      onEdit: entry => setSshDialogMode({ kind: 'edit', host: entry }),
      onRemove: openRemoveSshHost,
      onVerifyKey: (entry) => {
        if (isScopeLive(opts.workerTrustScope()) && canConnect(entry))
          sshControllerFor(entry).openKeyDialog(entry)
      },
      onForgetPassword: handleForgetSshHostPassword,
    },
    Dialogs,
  }
}
