import type { Component } from 'solid-js'
import type { ManagedSshHost, SshHostConfigInput } from '~/api/sshHosts'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SshConfigHost, SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import type { SshKeyLifecycleState } from '~/lib/sshKeyLifecycle'
import type { HubWorkerLookupOptions } from '~/lib/waitForHubWorkerOnline'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CircleCheck from 'lucide-solid/icons/circle-check'
import Settings from 'lucide-solid/icons/settings'
import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { getCapabilities, localWorkerId, platformBridge } from '~/api/platformBridge'
import {
  connectSshHost,
  createSshHost,
  sshConnectionFieldsChanged,
  updateSshHost,
} from '~/api/sshHosts'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { openPreferences } from '~/components/shell/UserMenuState'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostStage,
  SshHostState,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { deriveCurrentSshGatewayWorkers, isCurrentLocalWorker, resolveGatewayName } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { cleanName } from '~/lib/validate'
import { generateSlug } from '~/lib/wordSlugs'
import { syncRemoteWorkerName } from '~/lib/workerRename'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText, fieldTriggerChevron } from '~/styles/shared.css'
import { createSshConnectController } from './createSshConnectController'
import { createSshTestController } from './createSshTestController'
import { SshConfigDiscoverySection } from './SshConfigDiscoverySection'
import * as styles from './SshHostDialog.css'
import {
  formatGatewayOptionLabel,
  formatSshEndpoint,
  formatSshProgress,
  formatSshTargetSummary,
  sshHostDisplayName,
} from './sshHostFormat'
import { SshHostKeyDialog } from './SshHostKeyDialog'
import { SshTestSection } from './SshTestSection'
import { WorkerSetupPanel } from './WorkerSetupPanel'

export interface SshHostDialogProps {
  existingHost?: ManagedSshHost
  /** Online SSH-capable gateway Workers. Derived from `workers` when omitted. */
  gatewayWorkers?: readonly SshGatewayWorker[]
  /** Known Hub Workers for speculative registration-key minting and Hub online wait. */
  workers?: readonly Worker[]
  /** Whether the Worker list has completed its initial load. Defaults to true when omitted. */
  workersLoaded?: boolean
  /** Optional injectable Hub worker lookup for tests. Defaults to `workerClient.getWorker`. */
  getHubWorker?: (workerId: string, opts?: HubWorkerLookupOptions) => Promise<{ worker?: { online?: boolean } }>
  onClose: () => void
  onSaved?: (entry: ManagedSshHost) => void
  onConnected?: (entry: ManagedSshHost, workerId: string) => void
  onRefreshWorkers?: () => Promise<void> | void
  /** Swap from zero-gateway SSH setup to RegisterWorkerDialog (Option 1A). */
  onRegisterWorker?: () => void
}

interface HostKeyPromptState {
  action: 'test' | 'connect'
  mode: 'unknown' | 'changed'
  gatewayWorkerId: string
  hostId?: string
  hostLabel: string
  hostEndpoint: string
  knownHostsEntry?: string
  keyType: string
  fingerprint: string
}

const BINARY_SOURCE_OPTIONS: PillOptions<SshBinarySource> = [
  { key: SshBinarySource.AUTO, label: 'Auto' },
  { key: SshBinarySource.UPLOAD, label: 'Upload' },
  { key: SshBinarySource.DOWNLOAD, label: 'Download' },
  { key: SshBinarySource.EXISTING, label: 'Existing' },
]

const TRANSPORT_MODE_OPTIONS: PillOptions<SshTransportMode> = [
  { key: SshTransportMode.AUTO, label: 'Auto' },
  { key: SshTransportMode.BRIDGE, label: 'SSH bridge' },
  { key: SshTransportMode.DIRECT, label: 'Direct' },
]

function hasNonDefaultAdvanced(host: SshHost | undefined): boolean {
  const cfg = host?.config
  if (!cfg)
    return false
  return Boolean(
    cfg.user
    || cfg.port > 0
    || cfg.identityFile
    || cfg.proxyJump
    || cfg.remoteDataDir
    || (cfg.binarySource !== SshBinarySource.UNSPECIFIED && cfg.binarySource !== SshBinarySource.AUTO)
    || (cfg.transportMode !== SshTransportMode.UNSPECIFIED && cfg.transportMode !== SshTransportMode.AUTO)
    || cfg.autoConnect
    || cfg.forwardAgent
    || cfg.nonInteractiveOnly,
  )
}

const CONNECT_COMPLETE_CLOSE_DELAY_MS = 450

function isVerifiedLifecycleState(state: SshKeyLifecycleState | undefined): boolean {
  return typeof state === 'object' && state !== null && state.kind === 'verified'
}

function stageProgressPercent(
  stage: SshHostStage | undefined,
  rawPercent: number,
  lifecycleState: SshKeyLifecycleState | undefined,
  waitingHubOnline: boolean,
): number {
  if (waitingHubOnline)
    return 92
  if (lifecycleState === 'verifying' || isVerifiedLifecycleState(lifecycleState))
    return 88
  switch (stage) {
    case SshHostStage.READY:
      return 86
    case SshHostStage.CONNECTING_CHANNEL:
      return 82
    case SshHostStage.STARTING_WORKER:
      return 76
    case SshHostStage.RESTARTING_WORKER:
      return 74
    case SshHostStage.REGISTERING:
      return 68
    case SshHostStage.UPLOADING_BINARY:
    case SshHostStage.DOWNLOADING_BINARY:
      return rawPercent > 0
        ? 30 + Math.round((Math.min(100, rawPercent) / 100) * 38)
        : 40
    case SshHostStage.CHECKING_BINARY:
      return 28
    case SshHostStage.PROBING:
      return 18
    default:
      return 10
  }
}

export const SshHostDialog: Component<SshHostDialogProps> = (props) => {
  let disposed = false
  let connectSeq = 0

  const isEdit = () => props.existingHost !== undefined
  const initialEntry = untrack(() => props.existingHost)
  const initialHost = initialEntry?.host
  const initialCfg = initialHost?.config

  const gatewayWorkers = createMemo<readonly SshGatewayWorker[]>(() => {
    if (props.gatewayWorkers !== undefined)
      return props.gatewayWorkers
    if (props.workers !== undefined)
      return deriveCurrentSshGatewayWorkers(props.workers)
    return []
  })

  const [selectedGatewayId, setSelectedGatewayId] = createSignal(
    initialEntry?.gatewayWorkerId ?? untrack(() => gatewayWorkers()[0]?.id ?? ''),
  )
  const [awaitingLocalWorker, setAwaitingLocalWorker] = createSignal(false)
  const [lostGatewayName, setLostGatewayName] = createSignal<string | null>(null)
  const [gatewayAnnouncement, setGatewayAnnouncement] = createSignal('')
  let targetInputRef: HTMLInputElement | undefined
  let lastSelectedGatewayName = untrack(() => gatewayWorkers()[0]?.name ?? '')

  // Clear awaitingLocalWorker if Desktop's local Worker fails or returns to
  // disabled after leaving disabled (startup was requested while status was
  // still disabled, so ignore the initial pre-RPC disabled snapshot).
  let localWorkerLeftDisabled = false
  createEffect(() => {
    if (!awaitingLocalWorker()) {
      localWorkerLeftDisabled = false
      return
    }
    const st = platformBridge.localWorkerStatus()
    if (!st)
      return
    if (st.state === 'starting' || st.state === 'connected' || st.state === 'reconnecting' || st.enabled) {
      localWorkerLeftDisabled = true
      return
    }
    if (st.state === 'error' || (localWorkerLeftDisabled && st.state === 'disabled' && !st.enabled))
      setAwaitingLocalWorker(false)
  })

  const competingGateway = createMemo<SshGatewayWorker | null>(() => {
    if (!awaitingLocalWorker())
      return null
    const list = gatewayWorkers()
    if (list.length === 0)
      return null
    const localId = localWorkerId(getCapabilities())
    if (list.some(gw => (localId && gw.id === localId) || gw.isLocal))
      return null
    return list[0] ?? null
  })

  const activeGateway = createMemo<SshGatewayWorker | undefined>(() => {
    const existing = props.existingHost
    if (existing) {
      const fromList = gatewayWorkers().find(gw => gw.id === existing.gatewayWorkerId)
      if (fromList)
        return fromList
      return {
        id: existing.gatewayWorkerId,
        name: resolveGatewayName(existing.gatewayWorkerId, workerInfoStore.workerInfo),
      }
    }
    const list = gatewayWorkers()
    if (list.length === 0 || awaitingLocalWorker())
      return undefined
    const chosen = selectedGatewayId()
    if (!chosen)
      return undefined
    return list.find(gw => gw.id === chosen)
  })

  const activeGatewayId = createMemo(() => activeGateway()?.id ?? '')
  const hasAvailableGateway = () => isEdit() || (gatewayWorkers().length > 0 && !awaitingLocalWorker())

  let hadUnavailableState = !untrack(hasAvailableGateway)
  createEffect(() => {
    const available = hasAvailableGateway()
    if (!available) {
      hadUnavailableState = true
      return
    }
    if (hadUnavailableState) {
      hadUnavailableState = false
      setGatewayAnnouncement('SSH gateway Worker is ready.')
      queueMicrotask(() => {
        if (!disposed)
          targetInputRef?.focus()
      })
    }
  })

  const [target, setTarget] = createSignal(initialCfg?.target ?? '')
  const [displayName, setDisplayName] = createSignal(initialCfg?.displayName ?? '')
  const [user, setUser] = createSignal(initialCfg?.user ?? '')
  const [portText, setPortText] = createSignal(
    initialCfg?.port && initialCfg.port > 0
      ? String(initialCfg.port)
      : '',
  )
  const [identityFile, setIdentityFile] = createSignal(initialCfg?.identityFile ?? '')
  const [proxyJump, setProxyJump] = createSignal(initialCfg?.proxyJump ?? '')
  const [remoteDataDir, setRemoteDataDir] = createSignal(initialCfg?.remoteDataDir ?? '')
  const [binarySource, setBinarySource] = createSignal<SshBinarySource>(
    initialCfg?.binarySource || SshBinarySource.AUTO,
  )
  const [transportMode, setTransportMode] = createSignal<SshTransportMode>(
    initialCfg?.transportMode || SshTransportMode.AUTO,
  )
  const [autoConnect, setAutoConnect] = createSignal(initialCfg?.autoConnect ?? false)
  const [forwardAgent, setForwardAgent] = createSignal(initialCfg?.forwardAgent ?? false)
  const [nonInteractiveOnly, setNonInteractiveOnly] = createSignal(initialCfg?.nonInteractiveOnly ?? false)
  const [advancedOpen, setAdvancedOpen] = createSignal(hasNonDefaultAdvanced(initialHost))

  // Validation and request state.
  const [targetError, setTargetError] = createSignal<string | null>(null)
  const [portError, setPortError] = createSignal<string | null>(null)
  const [formError, setFormError] = createSignal<string | null>(null)
  const [saving, setSaving] = createSignal(false)

  function isLocalGatewayFor(gwId: string): boolean {
    return isCurrentLocalWorker(props.workers ?? [], gwId)
  }

  const isLocalGatewayActive = createMemo(() => isLocalGatewayFor(activeGatewayId()))

  // Reactive connection progress tracking via shared createSshConnectController.
  const [activeHostId, setActiveHostId] = createSignal<string | null>(initialHost?.id ?? null)
  const [activeHostGatewayId, setActiveHostGatewayId] = createSignal<string>(initialEntry?.gatewayWorkerId ?? '')
  const [lastReturnedHost, setLastReturnedHost] = createSignal<SshHost | undefined>(initialHost)
  const [keyPrompt, setKeyPrompt] = createSignal<HostKeyPromptState | null>(null)
  const [keyPromptBusy, setKeyPromptBusy] = createSignal(false)
  const [keyPromptError, setKeyPromptError] = createSignal<string | null>(null)

  // Lock the initial gateway once `gatewayWorkers()` first becomes non-empty in
  // create mode so startup reordering does not flip gateways mid-form. When
  // waiting on Desktop's local Worker started from this dialog, keep waiting
  // until the local Worker arrives (unless the user picks a competing gateway).
  // When a selected gateway disappears mid-draft, require an explicit choice
  // rather than silently switching to another machine's ~/.ssh/config.
  createEffect(() => {
    if (isEdit())
      return
    const list = gatewayWorkers()
    if (list.length === 0)
      return

    if (awaitingLocalWorker()) {
      const localId = localWorkerId(getCapabilities())
      const localGw = list.find(gw => (localId && gw.id === localId) || gw.isLocal)
      if (localGw) {
        setSelectedGatewayId(localGw.id)
        lastSelectedGatewayName = localGw.name
        setAwaitingLocalWorker(false)
        setLostGatewayName(null)
        setFormError(null)
      }
      return
    }

    const current = untrack(selectedGatewayId)
    if (current && list.some(gw => gw.id === current)) {
      const match = list.find(gw => gw.id === current)
      if (match)
        lastSelectedGatewayName = match.name
      return
    }

    if (current) {
      const hasDraft = untrack(target).trim() !== '' || untrack(activeHostId) !== null
      if (hasDraft) {
        setSelectedGatewayId('')
        setLostGatewayName(lastSelectedGatewayName || current)
        return
      }
    }

    if (untrack(lostGatewayName) === null) {
      setSelectedGatewayId(list[0]!.id)
      lastSelectedGatewayName = list[0]!.name
    }
  })

  function buildConfig(): SshHostConfigInput | null {
    setTargetError(null)
    setPortError(null)
    const trimmedTarget = target().trim()
    if (!trimmedTarget) {
      setTargetError('SSH host target is required.')
      return null
    }
    let port = 0
    const rawPort = portText().trim()
    if (rawPort) {
      const parsed = Number(rawPort)
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 65535) {
        setPortError('Port must be an integer between 1 and 65535.')
        setAdvancedOpen(true)
        return null
      }
      port = parsed
    }
    return {
      target: trimmedTarget,
      displayName: cleanName(displayName()),
      user: user().trim(),
      port,
      identityFile: identityFile().trim(),
      proxyJump: proxyJump().trim(),
      remoteDataDir: remoteDataDir().trim(),
      binarySource: binarySource(),
      transportMode: transportMode(),
      autoConnect: autoConnect(),
      forwardAgent: forwardAgent(),
      nonInteractiveOnly: nonInteractiveOnly(),
      extraSshOptions: props.existingHost?.host.config?.extraSshOptions
        ? [
            ...props.existingHost.host.config.extraSshOptions,
          ]
        : [],
    }
  }

  function hostEndpointLabel(): string {
    const parsedPort = Number(portText().trim())
    return formatSshEndpoint({
      target: target(),
      user: user(),
      port: Number.isInteger(parsedPort) && parsedPort > 0
        ? parsedPort
        : 0,
    })
  }

  const testController = createSshTestController({
    activeGatewayId,
    isLocalGatewayActive,
    isLocalGatewayFor,
    target,
    displayName,
    nonInteractiveOnly,
    buildConfig,
    hostEndpointLabel,
    onHostKeyPrompt: (prompt) => {
      setKeyPromptError(null)
      setKeyPrompt({
        action: 'test',
        ...prompt,
      })
    },
    onCancelTestHostKeyPrompt: () => {
      if (keyPrompt()?.action === 'test') {
        setKeyPrompt(null)
        setKeyPromptError(null)
      }
    },
  })

  const [connectCompleted, setConnectCompleted] = createSignal(false)
  const [highWaterProgress, setHighWaterProgress] = createSignal(0)
  let closeAfterCompleteTimer: ReturnType<typeof setTimeout> | undefined
  let closed = false

  function clearCloseAfterCompleteTimer(): void {
    if (closeAfterCompleteTimer !== undefined) {
      clearTimeout(closeAfterCompleteTimer)
      closeAfterCompleteTimer = undefined
    }
  }

  function handleClose(): void {
    clearCloseAfterCompleteTimer()
    testController.cancelPendingTest()
    testController.cancelHeldParkedTest()
    if (closed)
      return
    closed = true
    props.onClose()
  }

  const initialGetHubWorker = untrack(() => props.getHubWorker)
  const sshConnect = createSshConnectController({
    workers: () => props.workers,
    ...(initialGetHubWorker
      ? { getHubWorker: initialGetHubWorker }
      : {}),
    onConnected: (entry, verifiedWorkerId) => {
      props.onConnected?.(entry, verifiedWorkerId)
      if (disposed || closed)
        return
      setHighWaterProgress(100)
      setConnectCompleted(true)
      clearCloseAfterCompleteTimer()
      closeAfterCompleteTimer = setTimeout(() => {
        closeAfterCompleteTimer = undefined
        if (!disposed)
          handleClose()
      }, CONNECT_COMPLETE_CLOSE_DELAY_MS)
    },
    onConnectError: (_entry, message) => {
      setFormError(message)
    },
    onHostKeyError: (entry) => {
      const status = entry.host.status
      setKeyPromptError(null)
      setKeyPrompt({
        action: 'connect',
        mode: status?.errorCode === SshErrorCode.HOST_KEY_CHANGED
          ? 'changed'
          : 'unknown',
        gatewayWorkerId: entry.gatewayWorkerId,
        hostId: entry.host.id,
        hostLabel: sshHostDisplayName(entry.host),
        hostEndpoint: formatSshTargetSummary(entry.host) || hostEndpointLabel(),
        knownHostsEntry: status?.hostKey?.knownHostsEntry ?? '',
        keyType: status?.hostKey?.keyType ?? '',
        fingerprint: status?.hostKey?.fingerprint ?? '',
      })
    },
    onAborted: ({ reason }) => {
      switch (reason) {
        case 'gateway_offline':
          setFormError('Gateway Worker went offline while connecting.')
          break
        case 'host_removed':
          setFormError('SSH host was removed before connection completed.')
          break
        case 'disconnected':
          setFormError('Connection ended before the remote Worker came online.')
          break
        case 'canceled':
        case 'reset':
          break
      }
    },
  })

  // Cleanup stops only this modal's UI observers and pending timers.
  // Never cancel or revoke registration keys tracked by sshKeyLifecycle.
  onCleanup(() => {
    disposed = true
    clearCloseAfterCompleteTimer()
  })

  const liveHost = createMemo(() => {
    const connecting = sshConnect.connectingHost()
    const id = connecting?.hostId ?? activeHostId()
    const gwId = connecting?.gatewayWorkerId || activeHostGatewayId() || activeGatewayId()
    if (id && gwId) {
      const fromStore = sshHostsStore.hostById(gwId, id)
      if (fromStore)
        return fromStore
    }
    return lastReturnedHost()
  })

  const isConnecting = createMemo(() => {
    const connecting = sshConnect.connectingHost()
    if (!connecting)
      return false
    if (saving() || sshConnect.waitingHubOnline())
      return true
    const state = sshKeyLifecycle.stateOf(connecting.gatewayWorkerId, connecting.hostId)
    return (
      state === 'dispatching'
      || state === 'connecting'
      || state === 'verifying'
      || isVerifiedLifecycleState(state)
      || state === 'retrying'
    )
  })

  const progressStageText = createMemo(() => {
    if (connectCompleted())
      return 'Connected'
    if (sshConnect.waitingHubOnline())
      return 'Waiting for remote Worker to come online...'
    const connecting = sshConnect.connectingHost()
    if (connecting) {
      const state = sshKeyLifecycle.stateOf(connecting.gatewayWorkerId, connecting.hostId)
      if (state === 'verifying')
        return 'Verifying remote Worker registration...'
      if (state === 'retrying')
        return 'Retrying SSH connection...'
    }
    return formatSshProgress(liveHost())
  })

  const rawStageProgress = createMemo(() => {
    if (connectCompleted())
      return 100
    if (!isConnecting())
      return 0
    const connecting = sshConnect.connectingHost()
    const lifecycleState = connecting
      ? sshKeyLifecycle.stateOf(connecting.gatewayWorkerId, connecting.hostId)
      : undefined
    return stageProgressPercent(
      liveHost()?.status?.stage,
      liveHost()?.status?.progressPercent ?? 0,
      lifecycleState,
      sshConnect.waitingHubOnline(),
    )
  })

  createEffect(() => {
    const next = rawStageProgress()
    if (next === 0 && !isConnecting() && !connectCompleted()) {
      setHighWaterProgress(0)
      return
    }
    setHighWaterProgress(prev => Math.max(prev, next))
  })

  const progressPercent = createMemo(() => {
    if (connectCompleted())
      return 100
    if (!isConnecting())
      return 0
    return Math.max(highWaterProgress(), rawStageProgress())
  })

  function knownHubWorkerIds(): ReadonlySet<string> | undefined {
    if (props.workers === undefined)
      return undefined
    return new Set(props.workers.map(w => w.id))
  }

  function applyConfigHost(host: SshConfigHost) {
    setTarget(host.alias)
    testController.resetTestState()
    setTargetError(null)
    setFormError(null)
  }

  async function handleSave(connectNow: boolean) {
    const gwId = activeHostGatewayId() || activeGatewayId()
    if (!gwId)
      return
    const config = buildConfig()
    if (!config)
      return
    testController.cancelPendingTest()
    const isLocalGateway = isLocalGatewayFor(gwId)
    // Edit mode updates `props.existingHost`; re-attempting after an earlier
    // Save & connect created the host (for example after dismissing a host-key
    // prompt and editing config) updates `activeHostId()`.
    const existingId = isEdit()
      ? props.existingHost?.host.id
      : activeHostId()
    const liveEntry = existingId
      ? (sshHostsStore.hostById(gwId, existingId) ?? props.existingHost?.host ?? lastReturnedHost())
      : undefined
    const liveState = liveEntry?.status?.state
    const isActive = (
      liveState === SshHostState.CONNECTED
      || liveState === SshHostState.CONNECTING
      || liveState === SshHostState.RECONNECTING
    )
    const connChanged = Boolean(existingId) && sshConnectionFieldsChanged(liveEntry?.config, config)
    const willReconnect = connectNow || (Boolean(existingId) && isLocalGateway && isActive && connChanged)
    const adoptedTestGrantId = testController.takeParkedGrantForAdopt(willReconnect)

    const seq = ++connectSeq
    sshConnect.cancelPending()
    clearCloseAfterCompleteTimer()
    setConnectCompleted(false)
    setHighWaterProgress(0)
    setSaving(true)
    setFormError(null)
    try {
      let host: SshHost
      if (existingId) {
        const known = knownHubWorkerIds()
        host = await updateSshHost({
          gatewayWorkerId: gwId,
          id: existingId,
          config,
          connectNow: willReconnect,
          isLocalGateway,
          ...(willReconnect && liveEntry !== undefined
            ? { host: liveEntry }
            : {}),
          ...(willReconnect && adoptedTestGrantId !== undefined
            ? { linkedTestGrantId: adoptedTestGrantId }
            : {}),
          ...(willReconnect && known !== undefined
            ? { knownHubWorkerIds: known }
            : {}),
        })
        const linkedWorkerId = host.workerId || liveEntry?.workerId || ''
        const previousName = liveEntry?.config?.displayName ?? ''
        if (disposed || seq !== connectSeq)
          return
        if (linkedWorkerId && config.displayName && config.displayName !== previousName && !willReconnect) {
          const isOnline = props.workers?.some(w => w.id === linkedWorkerId && w.online) ?? false
          try {
            await syncRemoteWorkerName({
              workerId: linkedWorkerId,
              name: config.displayName,
              online: isOnline,
              isCurrent: () => !disposed && seq === connectSeq,
            })
          }
          catch (renameErr) {
            if (!disposed) {
              showWarnToast(
                'SSH host saved, but worker rename failed',
                formatErrorMessage(renameErr, 'Could not rename remote worker.'),
              )
            }
          }
        }
      }
      else {
        host = await createSshHost({
          gatewayWorkerId: gwId,
          config,
          connectNow,
          isLocalGateway,
          ...(adoptedTestGrantId !== undefined
            ? { linkedTestGrantId: adoptedTestGrantId }
            : {}),
        })
      }

      if (disposed || seq !== connectSeq)
        return

      setActiveHostId(host.id)
      setActiveHostGatewayId(gwId)
      setLastReturnedHost(host)

      if (!connectNow) {
        props.onSaved?.({ gatewayWorkerId: gwId, host })
        handleClose()
        return
      }

      sshConnect.observe({ gatewayWorkerId: gwId, host })
    }
    catch (err) {
      if (!disposed && seq === connectSeq) {
        sshConnect.cancelPending()
        setFormError(formatErrorMessage(err, 'Failed to save SSH host.'))
      }
    }
    finally {
      if (!disposed)
        setSaving(false)
    }
  }

  async function handleTrustHostKey(fingerprint: string) {
    const prompt = keyPrompt()
    if (!prompt || prompt.mode !== 'unknown')
      return
    setKeyPromptBusy(true)
    setKeyPromptError(null)
    try {
      if (prompt.action === 'test') {
        setKeyPrompt(null)
        await testController.runTest({ trustHostKey: true, expectedHostKeyFingerprint: fingerprint })
        return
      }
      const gwId = prompt.gatewayWorkerId || activeHostGatewayId() || activeGatewayId()
      const hostId = prompt.hostId ?? activeHostId()
      if (!gwId || !hostId)
        throw new Error('Missing SSH host ID for host-key trust retry.')
      const seq = ++connectSeq
      sshConnect.cancelPending()
      clearCloseAfterCompleteTimer()
      setConnectCompleted(false)
      setHighWaterProgress(0)
      const known = knownHubWorkerIds()
      const currentHost = sshHostsStore.hostById(gwId, hostId) ?? lastReturnedHost()
      const isLocalGateway = isLocalGatewayFor(gwId)
      const updated = await connectSshHost({
        gatewayWorkerId: gwId,
        id: hostId,
        isLocalGateway,
        ...(currentHost !== undefined
          ? { host: currentHost }
          : {}),
        ...(known !== undefined
          ? { knownHubWorkerIds: known }
          : {}),
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
      })
      if (disposed || seq !== connectSeq)
        return
      setLastReturnedHost(updated)
      setKeyPrompt(null)
      setFormError(null)
      sshConnect.observe({ gatewayWorkerId: gwId, host: updated })
    }
    catch (err) {
      if (!disposed)
        setKeyPromptError(formatErrorMessage(err, 'Failed to trust SSH host key.'))
    }
    finally {
      if (!disposed)
        setKeyPromptBusy(false)
    }
  }

  const handleSubmit = (e: SubmitEvent) => {
    e.preventDefault()
    e.stopPropagation()
    if (!saving() && !isConnecting() && !connectCompleted())
      void handleSave(true)
  }

  function regenerateDisplayName() {
    const current = displayName().trim()
    let next = generateSlug(2, { format: 'title' })
    for (let i = 0; i < 8 && next === current; i++)
      next = generateSlug(2, { format: 'title' })
    setDisplayName(next)
  }

  const title = () => (isEdit()
    ? 'Edit SSH host'
    : 'Connect SSH host')

  return (
    <>
      <Dialog
        title={title()}
        class={styles.dialog}
        busy={saving()}
        data-testid="ssh-host-dialog"
        onClose={handleClose}
      >
        <span class={styles.srOnly} role="status" aria-live="polite" data-testid="ssh-host-live-announcement">
          {gatewayAnnouncement()}
        </span>
        <Show
          when={hasAvailableGateway()}
          fallback={(
            <>
              <section>
                <div class={styles.form}>
                  <Show when={formError()}>
                    {msg => <div class={errorText} role="alert" data-testid="ssh-host-form-error">{msg()}</div>}
                  </Show>
                  <WorkerSetupPanel
                    purpose="ssh"
                    workers={props.workers ?? []}
                    workersLoaded={props.workersLoaded ?? true}
                    gatewayWorkers={gatewayWorkers()}
                    awaitingLocalWorker={awaitingLocalWorker()}
                    competingGateway={competingGateway()}
                    onUseCompetingGateway={(gw) => {
                      setAwaitingLocalWorker(false)
                      setLostGatewayName(null)
                      setSelectedGatewayId(gw.id)
                      lastSelectedGatewayName = gw.name
                      setFormError(null)
                    }}
                    onLocalWorkerEnableRequested={() => {
                      localWorkerLeftDisabled = false
                      setAwaitingLocalWorker(true)
                      setFormError(null)
                    }}
                    onLocalWorkerEnableFailed={() => {
                      setAwaitingLocalWorker(false)
                    }}
                    {...(props.onRefreshWorkers
                      ? { onRefreshWorkers: props.onRefreshWorkers }
                      : {})}
                    {...(props.onRegisterWorker
                      ? { onRegisterWorker: props.onRegisterWorker }
                      : {})}
                    onOpenDesktopSettings={() => {
                      handleClose()
                      openPreferences('desktop')
                    }}
                    testId="ssh-host-unavailable"
                  />
                </div>
              </section>
              <footer class={actionsFooter}>
                <Show when={getCapabilities().localWorker}>
                  <button
                    type="button"
                    class={`outline ${styles.footerLeft}`}
                    data-testid="ssh-host-open-desktop-settings"
                    onClick={() => {
                      handleClose()
                      openPreferences('desktop')
                    }}
                  >
                    <Icon icon={Settings} size="xs" />
                    <span>Desktop settings</span>
                  </button>
                </Show>
                <button type="button" class="outline" onClick={handleClose}>
                  Close
                </button>
              </footer>
            </>
          )}
        >
          <form onSubmit={handleSubmit}>
            <section>
              <div class={styles.form}>
                <Show when={lostGatewayName()}>
                  {name => (
                    <Alert variant="warning" data-testid="ssh-gateway-lost-warning">
                      {`${name()} went offline. Select another gateway Worker below to continue.`}
                    </Alert>
                  )}
                </Show>
                <Show when={!isEdit() && (gatewayWorkers().length > 1 || lostGatewayName() !== null)}>
                  <LabeledField label="Connect via Worker *">
                    <DropdownMenu
                      class={styles.gatewayMenu}
                      aria-label="Connect via Worker"
                      data-testid="ssh-gateway-picker"
                      trigger={triggerProps => (
                        <button
                          type="button"
                          class={styles.gatewayTrigger}
                          aria-label="Connect via Worker"
                          aria-expanded={triggerProps['aria-expanded']}
                          disabled={saving() || isConnecting() || testController.testing() || activeHostId() !== null}
                          data-testid="ssh-gateway-picker-trigger"
                          ref={triggerProps.ref}
                          onPointerDown={triggerProps.onPointerDown}
                          onClick={triggerProps.onClick}
                        >
                          <span class={styles.gatewayTriggerLabel}>
                            {activeGateway()
                              ? formatGatewayOptionLabel(activeGateway()!)
                              : 'Select a Worker'}
                          </span>
                          <ChevronDown size={16} class={fieldTriggerChevron} aria-hidden="true" />
                        </button>
                      )}
                    >
                      <For each={gatewayWorkers()}>
                        {gw => (
                          <DropdownMenuCheckableItem
                            kind="radio"
                            label={formatGatewayOptionLabel(gw)}
                            checked={gw.id === activeGatewayId()}
                            data-testid={`ssh-gateway-option-${gw.id}`}
                            onSelect={() => {
                              if (testController.testing() || saving() || isConnecting() || activeHostId() !== null || gw.id === activeGatewayId())
                                return
                              testController.resetTestState()
                              setSelectedGatewayId(gw.id)
                              lastSelectedGatewayName = gw.name
                              setLostGatewayName(null)
                              setFormError(null)
                            }}
                          />
                        )}
                      </For>
                    </DropdownMenu>
                    <div class={styles.helperText}>
                      Uses ~/.ssh/config and SSH keys on this Worker
                    </div>
                  </LabeledField>
                </Show>

                <Show when={!isEdit()}>
                  <SshConfigDiscoverySection
                    gatewayId={activeGatewayId()}
                    gatewayName={activeGateway()?.name ?? ''}
                    selectedTarget={target()}
                    onSelectHost={applyConfigHost}
                  />
                </Show>

                <LabeledField
                  label="SSH host *"
                  error={targetError()}
                  errorId="ssh-host-target-error"
                >
                  <input
                    ref={(el) => {
                      targetInputRef = el
                    }}
                    type="text"
                    aria-label="SSH host"
                    aria-invalid={targetError()
                      ? 'true'
                      : undefined}
                    aria-describedby={targetError()
                      ? 'ssh-host-target-error'
                      : undefined}
                    placeholder="gpu-box or alice@10.0.0.42:22"
                    data-testid="ssh-host-target-input"
                    value={target()}
                    disabled={saving() || isConnecting()}
                    onInput={(e) => {
                      setTarget(e.currentTarget.value)
                      testController.onConnectionFieldEdited()
                      if (targetError())
                        setTargetError(null)
                    }}
                  />
                  <div class={styles.helperText}>
                    Target alias, user@host[:port], or ssh://user@host[:port]
                  </div>
                </LabeledField>

                <LabeledField
                  label="Display name (optional)"
                  actions={(
                    <RefreshButton
                      onClick={regenerateDisplayName}
                      disabled={saving() || isConnecting()}
                      title="Generate random name"
                      data-testid="ssh-host-display-name-regenerate"
                    />
                  )}
                >
                  <input
                    type="text"
                    aria-label="Display name"
                    placeholder="My remote host"
                    data-testid="ssh-host-display-name-input"
                    value={displayName()}
                    disabled={saving() || isConnecting()}
                    onInput={e => setDisplayName(e.currentTarget.value)}
                  />
                </LabeledField>

                <button
                  type="button"
                  class={styles.advancedToggle}
                  aria-expanded={advancedOpen()}
                  data-testid="ssh-host-advanced-toggle"
                  onClick={() => setAdvancedOpen(v => !v)}
                >
                  <Icon
                    icon={ChevronRight}
                    size="xs"
                    class={styles.chevron}
                    classList={{
                      [styles.chevronOpen]: advancedOpen(),
                    }}
                    aria-hidden="true"
                  />
                  <span>Advanced options</span>
                </button>

                <Show when={advancedOpen()}>
                  <div class={styles.advancedPanel} data-testid="ssh-host-advanced-panel">
                    <div class={styles.twoColumn}>
                      <LabeledField label="User">
                        <input
                          type="text"
                          aria-label="SSH user"
                          placeholder="alice"
                          data-testid="ssh-host-user-input"
                          value={user()}
                          disabled={saving() || isConnecting()}
                          onInput={(e) => {
                            setUser(e.currentTarget.value)
                            testController.onConnectionFieldEdited()
                          }}
                        />
                      </LabeledField>
                      <LabeledField
                        label="Port"
                        error={portError()}
                        errorId="ssh-host-port-error"
                      >
                        <input
                          type="number"
                          min="1"
                          max="65535"
                          aria-label="SSH port"
                          aria-invalid={portError()
                            ? 'true'
                            : undefined}
                          aria-describedby={portError()
                            ? 'ssh-host-port-error'
                            : undefined}
                          placeholder="22"
                          data-testid="ssh-host-port-input"
                          value={portText()}
                          disabled={saving() || isConnecting()}
                          onInput={(e) => {
                            setPortText(e.currentTarget.value)
                            testController.onConnectionFieldEdited()
                            if (portError())
                              setPortError(null)
                          }}
                        />
                      </LabeledField>
                    </div>

                    <LabeledField label="Identity file">
                      <input
                        type="text"
                        aria-label="Identity file"
                        placeholder="~/.ssh/id_ed25519"
                        data-testid="ssh-host-identity-input"
                        value={identityFile()}
                        disabled={saving() || isConnecting()}
                        onInput={(e) => {
                          setIdentityFile(e.currentTarget.value)
                          testController.onConnectionFieldEdited()
                        }}
                      />
                    </LabeledField>

                    <LabeledField label="ProxyJump">
                      <input
                        type="text"
                        aria-label="ProxyJump"
                        placeholder="bastion"
                        data-testid="ssh-host-proxy-jump-input"
                        value={proxyJump()}
                        disabled={saving() || isConnecting()}
                        onInput={(e) => {
                          setProxyJump(e.currentTarget.value)
                          testController.onConnectionFieldEdited()
                        }}
                      />
                    </LabeledField>

                    <LabeledField label="Remote dir">
                      <input
                        type="text"
                        aria-label="Remote dir"
                        placeholder="~/.local/share/leapmux/ssh-worker"
                        data-testid="ssh-host-remote-dir-input"
                        value={remoteDataDir()}
                        disabled={saving() || isConnecting()}
                        onInput={(e) => {
                          setRemoteDataDir(e.currentTarget.value)
                          testController.onConnectionFieldEdited()
                        }}
                      />
                    </LabeledField>

                    <LabeledField label="Binary source">
                      <PillGroup
                        label="Binary source"
                        options={BINARY_SOURCE_OPTIONS}
                        selectedKey={binarySource()}
                        onSelect={(next) => {
                          setBinarySource(next)
                          testController.onConnectionFieldEdited()
                        }}
                        disabled={saving() || isConnecting()}
                        small
                      />
                    </LabeledField>

                    <LabeledField label="Transport">
                      <PillGroup
                        label="Transport"
                        options={TRANSPORT_MODE_OPTIONS}
                        selectedKey={transportMode()}
                        onSelect={(next) => {
                          setTransportMode(next)
                          testController.onConnectionFieldEdited()
                        }}
                        disabled={saving() || isConnecting()}
                        small
                      />
                    </LabeledField>

                    <label class={styles.checkboxRow}>
                      <input
                        type="checkbox"
                        data-testid="ssh-host-auto-connect"
                        checked={autoConnect()}
                        disabled={saving() || isConnecting()}
                        onChange={e => setAutoConnect(e.currentTarget.checked)}
                      />
                      <span>Auto-connect when LeapMux starts</span>
                    </label>

                    <label class={styles.checkboxRow}>
                      <input
                        type="checkbox"
                        data-testid="ssh-host-forward-agent"
                        checked={forwardAgent()}
                        disabled={saving() || isConnecting()}
                        onChange={(e) => {
                          setForwardAgent(e.currentTarget.checked)
                          testController.onConnectionFieldEdited()
                        }}
                      />
                      <span>
                        Forward local SSH agent (agents inherit SSH keys)
                        <Show when={forwardAgent()}>
                          <span class={styles.checkboxNote} data-testid="ssh-host-forward-agent-warning">
                            Remote agents and shells on this host can use your local SSH agent keys while connected.
                          </span>
                        </Show>
                      </span>
                    </label>

                    <label class={styles.checkboxRow}>
                      <input
                        type="checkbox"
                        data-testid="ssh-host-non-interactive"
                        checked={nonInteractiveOnly()}
                        disabled={saving() || isConnecting()}
                        onChange={(e) => {
                          setNonInteractiveOnly(e.currentTarget.checked)
                          testController.onConnectionFieldEdited()
                        }}
                      />
                      <span>Require non-interactive SSH only (BatchMode=yes)</span>
                    </label>
                  </div>
                </Show>

                <SshTestSection
                  controller={testController}
                  disabled={saving() || isConnecting() || connectCompleted() || !activeGatewayId()}
                />

                <Show when={isConnecting() || connectCompleted()}>
                  <div class={styles.progressBox} data-testid="ssh-host-progress">
                    <div class={styles.progressHeader}>
                      <Show when={connectCompleted()} fallback={<Spinner />}>
                        <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
                      </Show>
                      <span data-testid="ssh-host-progress-stage">{progressStageText()}</span>
                    </div>
                    <div class={styles.progressTrack} role="progressbar" aria-valuenow={progressPercent()} aria-valuemin={0} aria-valuemax={100}>
                      <div class={styles.progressFill} style={{ width: `${progressPercent()}%` }} />
                    </div>
                  </div>
                </Show>

                <Show when={formError()}>
                  {msg => <div class={errorText} role="alert" data-testid="ssh-host-form-error">{msg()}</div>}
                </Show>
              </div>
            </section>

            <footer class={actionsFooter}>
              <button
                type="button"
                class="outline"
                disabled={saving()}
                data-testid="ssh-host-cancel"
                onClick={handleClose}
              >
                Cancel
              </button>
              <button
                type="button"
                class="outline"
                disabled={saving() || isConnecting() || connectCompleted() || !activeGatewayId()}
                data-testid="ssh-host-save"
                onClick={() => void handleSave(false)}
              >
                Save
              </button>
              <button
                type="submit"
                disabled={saving() || isConnecting() || connectCompleted() || !activeGatewayId()}
                data-testid="ssh-host-save-connect"
              >
                <Show when={saving() || isConnecting()}>
                  <Spinner />
                </Show>
                Save &amp; connect
              </button>
            </footer>
          </form>
        </Show>
      </Dialog>

      <Show when={keyPrompt()}>
        {prompt => (
          <SshHostKeyDialog
            mode={prompt().mode}
            hostLabel={prompt().hostLabel}
            hostEndpoint={prompt().hostEndpoint}
            knownHostsEntry={prompt().knownHostsEntry ?? ''}
            gatewayName={gatewayWorkers().find(gw => gw.id === prompt().gatewayWorkerId)?.name ?? ''}
            actionLabel={prompt().action === 'test'
              ? 'Trust & test'
              : 'Trust & connect'}
            keyType={prompt().keyType}
            fingerprint={prompt().fingerprint}
            busy={keyPromptBusy()}
            error={keyPromptError()}
            onTrust={fp => void handleTrustHostKey(fp)}
            onClose={() => {
              setKeyPrompt(null)
              setKeyPromptError(null)
            }}
          />
        )}
      </Show>
    </>
  )
}
