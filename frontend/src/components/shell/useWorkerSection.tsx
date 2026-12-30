import type { Component } from 'solid-js'
import type { KeyPinConfirmState } from './AppShellDialogs'
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { AddTunnelTarget } from '~/components/workers/AddTunnelDialog'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { WorkerRenameTarget } from '~/components/workers/WorkerSectionContent'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { OpenRegisterWorkerOptions, WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { GetWorkerSystemInfoResponse } from '~/generated/proto/leapmux/v1/worker_system_pb'
import type { DialogState } from '~/hooks/createDialogState'
import type { BuildNotice } from '~/lib/buildComparison'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { equals } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { getCapabilities, isTunnelAvailable, platformBridge } from '~/api/platformBridge'
import {
  deleteSshHost,
  disconnectSshHost,
  updateSshHost,
} from '~/api/sshHosts'
import { channelManager, setConfirmKeyPin } from '~/api/workerRpc'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { preloadWorkerIcon } from '~/components/common/WorkerIcon'
import { AddTunnelDialog } from '~/components/workers/AddTunnelDialog'
import { RegisterWorkerDialog } from '~/components/workers/RegisterWorkerDialog'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import { formatSshTargetSummary, sshHostDisplayName } from '~/components/workers/sshHostFormat'
import { WorkerAppearanceDialog } from '~/components/workers/WorkerAppearanceDialog'
import { createWorkerRemoval, WorkerRemovalWarnings } from '~/components/workers/workerRemoval'
import * as workerStyles from '~/components/workers/workerSection.css'
import { WorkerSettingsDialog } from '~/components/workers/WorkerSettingsDialog'
import { WorkerVersionMismatchDialog } from '~/components/workers/WorkerVersionDialogs'
import { TAURI_EVENT_TUNNELS_CHANGED } from '~/generated/contracts/desktop'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { workerBuildNotice } from '~/lib/buildComparison'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { createLogger } from '~/lib/logger'
import { deriveCurrentSshGatewayWorkers, isCurrentLocalWorker, sshRefreshTargets } from '~/lib/sshGateways'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { cleanName } from '~/lib/validate'
import { syncRemoteWorkerName } from '~/lib/workerRename'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { createTunnelStore } from '~/stores/tunnel.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import { createSidebarSshConnections } from './createSidebarSshConnections'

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
  onWorkerLifecycle: (workerId: string) => void
  inspectLaunch?: (id: string, signal: AbortSignal) => Promise<GetWorkerSystemInfoResponse>
  wakeWorkerStreams: (workerId: string) => void
  workerTrustScope: () => WorkerTrustScope
  /**
   * Where a TOFU key-pin mismatch is surfaced. Owned by the caller because it
   * lives in the shared `dialogs` record every AppShell dialog is threaded
   * through, and `setConfirmKeyPin` is a module-level singleton in `workerRpc`
   * that must be registered exactly once.
   */
  keyPinConfirmDialog: DialogState<KeyPinConfirmState>
  /** When true, skip the duplicate mount `listWorkers` RPC while `/ws/userevents` bootstraps. */
  deferInitialLoadToSync?: () => boolean
  // No `clearRepoGitForWorker`. See `onDeregistered` below for why the
  // repo-keyed git store outlives a deregistration.
}

export interface WorkerSection {
  offlineGatewayFor: (workerId: string) => string | undefined
  refreshWorkerList: () => Promise<string | null>
  relayRefused: () => boolean
  workers: () => Worker[]
  workersLoaded: () => boolean
  /** The workers, or undefined until the first list of the account arrived. */
  listedWorkers: () => Worker[] | undefined
  workersRefreshing: () => boolean
  sshHosts: () => ManagedSshHost[]
  sshGatewayWorkers: () => SshGatewayWorker[]
  /**
   * Re-fetches the worker list. Coalescing: at most one fetch runs, and any
   * number of calls during it share one trailing fetch after it.
   */
  refetchWorkers: () => Promise<void>
  /** Adopts a Hub-pushed WorkersDelta directly without a ListWorkers round-trip. */
  applyWorkersDelta: (nextWorkers: readonly Worker[]) => void
  registry: WorkerRegistry
  workerInfoFn: typeof workerInfoStore.workerInfo
  tunnelStore: ReturnType<typeof createTunnelStore>
  openAddTunnel: (target: AddTunnelTarget) => void
  openWorkerSettings: (worker: Worker) => void
  renameWorker: (target: WorkerRenameTarget) => Promise<void>
  openRegisterWorker: (opts?: OpenRegisterWorkerOptions) => void
  buildNoticeFor: (workerId: string) => BuildNotice | undefined
  openWorkerRemediation: (workerId: string) => void
  /** Show the build comparison and the available recovery options. */
  openVersionMismatchDetails: (workerId: string) => void
  /** Open the Customize Worker icon and color dialog for a Worker. */
  openEditAppearance: (workerId: string) => void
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
  // The Worker that the open dialog deregisters with its SSH host.
  const sshRemoval = createWorkerRemoval(() => removeDeregisterWorker() ? removeSshTarget()?.host.workerId : undefined)
  const [versionMismatchWorkerId, setVersionMismatchWorkerId] = createSignal<string | null>(null)
  const [editingAppearanceWorkerId, setEditingAppearanceWorkerId] = createSignal<string | null>(null)
  const tunnelStore = createTunnelStore(opts.workerTrustScope)

  // A failed first read also counts as loaded, and it leaves the list empty. That empty
  // list says nothing about the Workers of the account.
  const listedWorkers = () => workersLoaded() && (workers().length > 0 || !workersError())
    ? workers()
    : undefined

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
    for (const w of returned) {
      opts.wakeWorkerStreams(w.id)
      void workerInfoStore.fetchWorkerInfo(w.id, { force: true })
    }
  }

  // A saved appearance can arrive after the list, while the sidebar is collapsed.
  createEffect(() => {
    for (const worker of workers()) {
      const icon = workerInfoStore.getAppearance(worker.id)?.icon
      if (icon)
        untrack(() => preloadWorkerIcon(icon))
    }
  })

  let workersApplySeq = 0

  function adoptWorkers(nextWorkers: readonly Worker[]): void {
    const stable = workerIdentity.stabilize(nextWorkers)
    untrack(() => acceptPresence(stable))
    workerInfoStore.pruneNames(new Set(stable.map(w => w.id)))
    setWorkersError(null)
    setWorkersLoaded(true)
    for (const w of stable) {
      if (w.online)
        void workerInfoStore.fetchWorkerInfo(w.id)
    }
  }

  function applyWorkersDelta(nextWorkers: readonly Worker[]): void {
    const scope = untrack(opts.workerTrustScope)
    if (!scope.userId || !isScopeLive(scope))
      return
    ++workersApplySeq
    adoptWorkers(nextWorkers)
  }

  async function fetchWorkers(capturedScope: WorkerTrustScope): Promise<string | null> {
    if (!capturedScope.userId || !isScopeLive(capturedScope))
      return null
    const seq = ++workersApplySeq
    try {
      const fetched = await listAllWorkers(capturedScope.signal)
      if (!isScopeLive(capturedScope) || seq !== workersApplySeq)
        return null
      adoptWorkers(fetched)
      return null
    }
    catch (err) {
      if (!isScopeLive(capturedScope) || seq !== workersApplySeq)
        return null
      // Keep the last successful list and its presence history.
      const message = formatErrorMessage(err, 'Failed to load Workers')
      setWorkersError(message)
      setWorkersLoaded(true)
      log.warn('Failed to list the workers; keeping the last list', err)
      return message
    }
  }

  // Each batch returns its own error. Calls during a read share one trailing
  // read. The first background caller waits until all queued reads finish.
  const fetchQueue = createMemo(() => {
    const scope = opts.workerTrustScope()
    let active: Promise<string | null> | undefined
    let queued: Promise<string | null> | undefined

    function start(): Promise<string | null> {
      queued = undefined
      const read = fetchWorkers(scope).finally(() => {
        if (!queued) {
          active = undefined
          if (!sectionDisposed && opts.workerTrustScope() === scope)
            setWorkersRefreshing(false)
        }
      })
      active = read
      if (opts.workerTrustScope() === scope && !sectionDisposed)
        setWorkersRefreshing(true)
      return read
    }

    function refresh(): Promise<string | null> {
      if (!active)
        return start()
      queued ??= active.then(start)
      return queued
    }

    async function refetch(): Promise<void> {
      const first = !active
      await refresh()
      if (first) {
        for (let read = active; read; read = active)
          await read
      }
    }
    return { refresh, refetch }
  })
  const refreshWorkerList = () => fetchQueue().refresh()
  const refetchWorkers = () => fetchQueue().refetch()

  // Track scope changes even when a fetch queues behind an active request.
  createEffect(on(opts.workerTrustScope, () => {
    if (opts.deferInitialLoadToSync?.()) {
      const timer = setTimeout(() => {
        if (!workersLoaded())
          void refetchWorkers()
      }, 1500)
      onCleanup(() => clearTimeout(timer))
      return
    }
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
      void workerInfoStore.fetchWorkerInfo(id)
    }
  }))
  onCleanup(() => {
    lastLocal = undefined
    setOfflineGatewayLinks([])
  })

  function canConnect(entry: ManagedSshHost): boolean {
    return !relayRefused() && !channelManager.fatalCloseInfo()
      && sshGatewayWorkers().some(gw => gw.id === entry.gatewayWorkerId)
  }

  const sshConnections = createSidebarSshConnections({
    workers,
    sshGatewayWorkers,
    workerTrustScope: opts.workerTrustScope,
    wakeWorkerStreams: opts.wakeWorkerStreams,
    isScopeLive,
    canConnect,
    refetchWorkers,
  })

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
      sshConnections.dispose()
      setRemoveSshTarget(null)
      setRemoveError(null)
      setRemoveBusy(false)
      setVersionMismatchWorkerId(null)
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
    sshConnections.cancelHostAttempt(entry)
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

  const refreshHosts = createMemo(() => sshRefreshTargets(sshHostsStore.hosts(), workers(), opts.workerTrustScope().userId))
  function updatableSshHostFor(workerId: string) {
    const entry = refreshHosts().get(workerId)
    return entry && canConnect(entry)
      ? entry
      : undefined
  }

  function buildNoticeFor(workerId: string, linked = updatableSshHostFor(workerId)): BuildNotice | undefined {
    return workerBuildNotice(workerInfoStore.workerInfo(workerId), getBackendBuildInfo(), linked?.host.status?.refreshBuild)
  }

  function openUpdateSshHost(entry: ManagedSshHost): void {
    const id = entry.host.workerId
    const current = updatableSshHostFor(id)
    if (current?.host === entry.host && current.gatewayWorkerId === entry.gatewayWorkerId && isScopeLive(opts.workerTrustScope())) {
      opts.onWorkerLifecycle(id)
    }
  }

  function openVersionMismatchDetails(workerId: string): void {
    setVersionMismatchWorkerId(workerId)
  }

  function openWorkerRemediation(workerId: string): void {
    const linked = updatableSshHostFor(workerId)
    if (linked && buildNoticeFor(workerId, linked) === 'update_available') {
      openUpdateSshHost(linked)
      return
    }
    openVersionMismatchDetails(workerId)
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
        acceptLastCopy: sshRemoval.accepted(),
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
      if (!sshRemoval.isRefusal(err))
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

  async function renameWorker(target: WorkerRenameTarget): Promise<void> {
    const cleaned = cleanName(target.name)
    if (!cleaned)
      return
    const scope = opts.workerTrustScope()
    const isCurrent = () => isScopeLive(scope)
    const currentWorkers = workers()
    const updateSshDisplayName = async (sshHost: ManagedSshHost, displayName: string) => {
      const existingCfg = sshHost.host.config
      if (!existingCfg)
        throw new Error('SSH host configuration is missing.')
      await updateSshHost({
        gatewayWorkerId: sshHost.gatewayWorkerId,
        id: sshHost.host.id,
        config: {
          ...existingCfg,
          displayName,
        },
        connectNow: false,
        isLocalGateway: isCurrentLocalWorker(currentWorkers, sshHost.gatewayWorkerId),
      })
    }

    const updateSiblingSshHosts = async (primary: ManagedSshHost | undefined, workerId: string, displayName: string) => {
      const siblings = sshHostsStore.hosts().filter(entry =>
        entry.host.workerId === workerId
        && (primary === undefined || entry.gatewayWorkerId !== primary.gatewayWorkerId || entry.host.id !== primary.host.id),
      )
      if (siblings.length === 0)
        return
      const failures: unknown[] = []
      await Promise.all(siblings.map(async (entry) => {
        try {
          await updateSshDisplayName(entry, displayName)
        }
        catch (err) {
          failures.push(err)
        }
      }))
      if (failures.length > 0 && isCurrent()) {
        showWarnToast(`Renamed the Worker, but some SSH gateways still show the old name. ${formatErrorMessage(failures[0], 'Try the rename again.')}`)
      }
    }

    try {
      if (target.kind === 'sshHost') {
        await updateSshDisplayName(target.sshHost, cleaned)
        return
      }
      if (target.sshHost) {
        if (target.worker.online) {
          // Rename the remote Worker before mutating SSH host metadata so a
          // rejected or failed remote RPC never leaves the sidebar row ahead.
          const finalName = await syncRemoteWorkerName({
            workerId: target.worker.id,
            name: cleaned,
            online: true,
            isCurrent,
          })
          const appliedName = finalName || cleaned
          await updateSshDisplayName(target.sshHost, appliedName)
          await updateSiblingSshHosts(target.sshHost, target.worker.id, appliedName)
          return
        }
        await updateSshDisplayName(target.sshHost, cleaned)
        await syncRemoteWorkerName({
          workerId: target.worker.id,
          name: cleaned,
          online: false,
          isCurrent,
        })
        await updateSiblingSshHosts(target.sshHost, target.worker.id, cleaned)
        return
      }
      const finalName = await syncRemoteWorkerName({
        workerId: target.worker.id,
        name: cleaned,
        online: true,
        isCurrent,
      })
      await updateSiblingSshHosts(undefined, target.worker.id, finalName || cleaned)
    }
    catch (err) {
      if (isCurrent())
        showWarnToast('Failed to rename the Worker', err)
    }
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
              workerInfoStore.removeName(id)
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
          workers={listedWorkers()}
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

      <sshConnections.Dialogs />

      <Show when={removeSshTarget()} keyed>
        {entry => (
          <ConfirmDialog
            title="Remove SSH Host"
            danger
            busy={removeBusy()}
            confirmDisabled={sshRemoval.blocked()}
            confirmLabel="Remove Host"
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
              <label class={workerStyles.removalCheckbox}>
                <input
                  type="checkbox"
                  data-testid="remove-ssh-deregister-worker"
                  checked={removeDeregisterWorker()}
                  disabled={removeBusy()}
                  onChange={e => setRemoveDeregisterWorker(e.currentTarget.checked)}
                />
                <span>Deregister linked LeapMux Worker (ends active remote agents/shells while connected)</span>
              </label>
              <label class={workerStyles.removalCheckbox}>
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
            <WorkerRemovalWarnings removal={sshRemoval} busy={removeBusy()} />
            <Show when={removeError()}>
              <p class={errorText} role="alert" data-testid="remove-ssh-host-error">{removeError()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>

      <Show when={editingAppearanceWorkerId()} keyed>
        {(workerId) => {
          const workerObj = () => workers().find(w => w.id === workerId)
          const workerName = () =>
            sshHostsStore.hosts().find(entry => entry.host.workerId === workerId)?.host.config?.displayName
            || workerInfoStore.workerInfo(workerId)?.name
            || workerInfoStore.getName(workerId)
            || workerId
          return (
            <WorkerAppearanceDialog
              workerId={workerId}
              workerName={workerName()}
              online={workerObj()?.online ?? false}
              onClose={() => setEditingAppearanceWorkerId(null)}
            />
          )
        }}
      </Show>

      <Show when={versionMismatchWorkerId()} keyed>
        {(workerId) => {
          const activeHost = () => updatableSshHostFor(workerId)
          const sshHost = () => activeHost() ?? sshHostsStore.hosts().find(entry => entry.host.workerId === workerId)
          const reviewRefresh = () => {
            const entry = activeHost()
            if (entry) {
              setVersionMismatchWorkerId(null)
              openUpdateSshHost(entry)
            }
          }
          const gatewayName = () => {
            const gatewayId = sshHost()?.gatewayWorkerId ?? lostGateways().get(workerId)
            if (!gatewayId)
              return undefined
            return workerInfoStore.workerInfo(gatewayId)?.name
              || workerInfoStore.getName(gatewayId)
              || gatewayId
          }
          return (
            <WorkerVersionMismatchDialog
              inspectLaunch={opts.inspectLaunch}
              workerId={workerId}
              sshHost={sshHost()}
              gatewayName={gatewayName()}
              onRefresh={activeHost()
                ? reviewRefresh
                : undefined}
              onClose={() => setVersionMismatchWorkerId(null)}
            />
          )
        }}
      </Show>
    </>
  )

  return {
    workers,
    workersLoaded,
    listedWorkers,
    workersRefreshing,
    refreshWorkerList,
    offlineGatewayFor: id => lostGateways().get(id),
    relayRefused,
    sshHosts: sshHostsStore.hosts,
    sshGatewayWorkers,
    refetchWorkers,
    applyWorkersDelta,
    registry,
    workerInfoFn: workerInfoStore.workerInfo,
    tunnelStore,
    openAddTunnel: (target) => {
      if (target.scope === opts.workerTrustScope() && !target.scope.signal.aborted)
        setAddTunnelTarget(target)
    },
    openWorkerSettings: setDeregisterTarget,
    renameWorker,
    openRegisterWorker,
    buildNoticeFor,
    openWorkerRemediation,
    openVersionMismatchDetails,
    openEditAppearance: setEditingAppearanceWorkerId,
    sshHostActions: {
      onOpenConnect: openConnectSsh,
      onConnect: sshConnections.connect,
      onReconnect: sshConnections.reconnect,
      onDisconnect: handleDisconnectSshHost,
      onEdit: entry => setSshDialogMode({ kind: 'edit', host: entry }),
      onRemove: openRemoveSshHost,
      onVerifyKey: sshConnections.verifyKey,
      onUpdateWorker: openUpdateSshHost,
      onForgetPassword: handleForgetSshHostPassword,
    },
    Dialogs,
  }
}
