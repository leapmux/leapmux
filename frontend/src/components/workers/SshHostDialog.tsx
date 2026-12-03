import type { Component } from 'solid-js'
import type { SshAuthDiagnostics } from '~/api/platformBridge'
import type { DiscoverSshConfigHostsResult, ManagedSshHost, SshHostConfigInput } from '~/api/sshHosts'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SshConfigHost, SshHost, SshHostConfig, SshTestResult } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import type { SshKeyLifecycleState } from '~/lib/sshKeyLifecycle'
import type { HubWorkerLookupOptions } from '~/lib/waitForHubWorkerOnline'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CircleCheck from 'lucide-solid/icons/circle-check'
import Copy from 'lucide-solid/icons/copy'
import ExternalLink from 'lucide-solid/icons/external-link'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Settings from 'lucide-solid/icons/settings'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { generateSlug } from 'random-word-slugs'
import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { getCapabilities, localWorkerId, platformBridge } from '~/api/platformBridge'
import {
  connectSshHost,
  createSshHost,
  discoverSshConfigHosts,
  testSshHost,
  updateSshHost,
} from '~/api/sshHosts'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { openPreferences } from '~/components/shell/UserMenuState'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostStage,
  SshHostState,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { useCopyButton } from '~/hooks/useCopyButton'
import { formatErrorMessage } from '~/lib/errors'
import { deriveCurrentSshGatewayWorkers, resolveGatewayName } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { isLocalWorker } from '~/lib/workerLocality'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText, fieldTriggerChevron } from '~/styles/shared.css'
import { createSshConnectController } from './createSshConnectController'
import * as styles from './SshHostDialog.css'
import {
  formatGatewayOptionLabel,
  formatSshEndpoint,
  formatSshProgress,
  formatSshTargetSummary,
  sshHostDisplayName,
} from './sshHostFormat'
import { SshHostKeyDialog } from './SshHostKeyDialog'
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

function normalizeBinarySource(v: SshBinarySource | undefined): SshBinarySource {
  return !v
    ? SshBinarySource.AUTO
    : v
}

function normalizeTransportMode(v: SshTransportMode | undefined): SshTransportMode {
  return !v
    ? SshTransportMode.AUTO
    : v
}

function stringArraysEqual(
  a: readonly string[] | undefined,
  b: readonly string[] | undefined,
): boolean {
  const lhs = a ?? []
  const rhs = b ?? []
  if (lhs.length !== rhs.length)
    return false
  for (let i = 0; i < lhs.length; i++) {
    if (lhs[i] !== rhs[i])
      return false
  }
  return true
}

/**
 * Matches `sshworker.ConnectionFieldsChanged` across all 11 connection-affecting
 * fields (excluding `displayName` and `autoConnect`).
 */
function connectionFieldsChanged(
  prev: SshHostConfig | undefined,
  next: SshHostConfigInput,
): boolean {
  if (!prev)
    return true
  return (
    prev.target.trim() !== next.target.trim()
    || prev.user.trim() !== (next.user ?? '').trim()
    || prev.port !== (next.port ?? 0)
    || prev.identityFile.trim() !== (next.identityFile ?? '').trim()
    || prev.proxyJump.trim() !== (next.proxyJump ?? '').trim()
    || prev.remoteDataDir.trim() !== (next.remoteDataDir ?? '').trim()
    || prev.forwardAgent !== (next.forwardAgent ?? false)
    || !stringArraysEqual(prev.extraSshOptions, next.extraSshOptions)
    || normalizeBinarySource(prev.binarySource) !== normalizeBinarySource(next.binarySource)
    || normalizeTransportMode(prev.transportMode) !== normalizeTransportMode(next.transportMode)
    || prev.nonInteractiveOnly !== (next.nonInteractiveOnly ?? false)
  )
}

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

function formatConfigHostEndpoint(host: SshConfigHost): string {
  return formatSshEndpoint({
    target: host.hostname || host.alias,
    user: host.user,
    port: host.port,
  }, host.alias)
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
  let discoverSeq = 0
  let discoverAbort: AbortController | undefined
  let testSeq = 0
  let testAbort: AbortController | undefined
  let connectSeq = 0
  const discoveryCache = new Map<string, DiscoverSshConfigHostsResult>()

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

  // Clear awaitingLocalWorker if Desktop's local Worker errors or returns to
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

  // ~/.ssh/config discovery state (create mode).
  const [discoveredHosts, setDiscoveredHosts] = createSignal<SshConfigHost[]>([])
  const [sshAvailable, setSshAvailable] = createSignal(true)
  const [discoverLoading, setDiscoverLoading] = createSignal(false)
  const [discoverError, setDiscoverError] = createSignal<string | null>(null)
  const [configFilter, setConfigFilter] = createSignal('')

  // Validation and request state.
  const [targetError, setTargetError] = createSignal<string | null>(null)
  const [portError, setPortError] = createSignal<string | null>(null)
  const [formError, setFormError] = createSignal<string | null>(null)
  const [testing, setTesting] = createSignal(false)
  const [testResult, setTestResult] = createSignal<SshTestResult | null>(null)
  const [testError, setTestError] = createSignal<string | null>(null)
  const [testAuthFailed, setTestAuthFailed] = createSignal(false)
  const [parkedTestGrantId, setParkedTestGrantId] = createSignal<string | undefined>(undefined)
  const [parkedTestExpiresAtMs, setParkedTestExpiresAtMs] = createSignal<number>(0)
  const [parkedRemainingSec, setParkedRemainingSec] = createSignal<number>(0)
  const [authDiagnostics, setAuthDiagnostics] = createSignal<SshAuthDiagnostics | null>(null)
  const [saving, setSaving] = createSignal(false)
  let parkedCountdownTimer: ReturnType<typeof setInterval> | undefined
  let diagnosticsSeq = 0

  function isLocalGatewayFor(gwId: string): boolean {
    if (!gwId)
      return false
    const caps = getCapabilities()
    return isLocalWorker(props.workers ?? [], gwId, caps.localSolo, localWorkerId(caps))
  }

  const isLocalGatewayActive = createMemo(() => isLocalGatewayFor(activeGatewayId()))

  const showOpenSshUnsupportedWarning = createMemo(() => {
    const diag = authDiagnostics()
    return (
      getCapabilities().sshInteractiveAuth
      && isLocalGatewayActive()
      && diag !== null
      && diag.sshAvailable
      && !diag.interactiveSupported
    )
  })

  const showAgentHint = createMemo(() => {
    if (!testAuthFailed() || !getCapabilities().sshInteractiveAuth || !isLocalGatewayActive() || nonInteractiveOnly())
      return false
    const diag = authDiagnostics()
    return diag === null || diag.agentSource === 'none'
  })

  const agentHintSnippet = createMemo(() => {
    const raw = target().trim()
    let hostPattern = '*'
    if (raw && !/\s/.test(raw)) {
      const noScheme = raw.replace(/^ssh:\/\//i, '')
      const atIdx = noScheme.lastIndexOf('@')
      const hostPort = atIdx >= 0
        ? noScheme.slice(atIdx + 1)
        : noScheme
      const cleaned = hostPort.startsWith('[')
        ? hostPort.slice(1, hostPort.indexOf(']') > 0
            ? hostPort.indexOf(']')
            : hostPort.length)
        : (hostPort.split(':')[0] ?? '')
      if (cleaned)
        hostPattern = cleaned
    }
    return `Host ${hostPattern}\n  IdentityAgent ~/.1password/agent.sock`
  })
  const { copied: agentSnippetCopied, copy: copyAgentSnippet } = useCopyButton(agentHintSnippet)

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

  function clearParkedCountdownTimer(): void {
    if (parkedCountdownTimer !== undefined) {
      clearInterval(parkedCountdownTimer)
      parkedCountdownTimer = undefined
    }
  }

  function clearParkedTestSignals(): void {
    clearParkedCountdownTimer()
    setParkedTestGrantId(undefined)
    setParkedTestExpiresAtMs(0)
    setParkedRemainingSec(0)
  }

  function cancelHeldParkedTest(updateSignals = true): void {
    const grantId = untrack(parkedTestGrantId)
    clearParkedCountdownTimer()
    if (updateSignals && !disposed) {
      setParkedTestGrantId(undefined)
      setParkedTestExpiresAtMs(0)
      setParkedRemainingSec(0)
    }
    if (grantId)
      void platformBridge.cancelSshSignIn(grantId, true).catch(() => {})
  }

  function startParkedTestCountdown(grantId: string, expiresAtMs: number): void {
    clearParkedCountdownTimer()
    const computeRemaining = () => Math.max(0, Math.ceil((expiresAtMs - Date.now()) / 1000))
    const initial = computeRemaining()
    if (initial <= 0) {
      void platformBridge.cancelSshSignIn(grantId, true).catch(() => {})
      return
    }
    setParkedTestGrantId(grantId)
    setParkedTestExpiresAtMs(expiresAtMs)
    setParkedRemainingSec(initial)
    parkedCountdownTimer = setInterval(() => {
      const rem = computeRemaining()
      if (disposed || rem <= 0) {
        clearParkedCountdownTimer()
        if (!disposed) {
          setParkedTestGrantId(undefined)
          setParkedTestExpiresAtMs(0)
          setParkedRemainingSec(0)
        }
        return
      }
      setParkedRemainingSec(rem)
    }, 1000)
  }

  function onConnectionFieldEdited(): void {
    if (untrack(parkedTestGrantId))
      cancelHeldParkedTest()
    if (untrack(testAuthFailed))
      setTestAuthFailed(false)
  }

  function cancelPendingTest(updateSignals = true): void {
    testSeq++
    testAbort?.abort()
    testAbort = undefined
    if (updateSignals && !disposed) {
      setTesting(false)
      if (keyPrompt()?.action === 'test') {
        setKeyPrompt(null)
        setKeyPromptError(null)
      }
    }
  }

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
    cancelPendingTest()
    cancelHeldParkedTest()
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

  // Cleanup stops only this modal's UI observers and discovery/test requests.
  // Never cancel or revoke registration keys tracked by sshKeyLifecycle.
  onCleanup(() => {
    disposed = true
    clearCloseAfterCompleteTimer()
    discoverAbort?.abort()
    cancelPendingTest(false)
    cancelHeldParkedTest(false)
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

  const filteredConfigHosts = createMemo(() => {
    const q = configFilter().trim().toLowerCase()
    const list = discoveredHosts()
    if (!q)
      return list
    return list.filter(host =>
      host.alias.toLowerCase().includes(q)
      || host.hostname.toLowerCase().includes(q)
      || host.user.toLowerCase().includes(q)
      || host.proxyJump.toLowerCase().includes(q),
    )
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

  async function loadConfigHosts(gwId: string, opts?: { force?: boolean }) {
    if (!gwId)
      return
    if (!opts?.force) {
      const cached = discoveryCache.get(gwId)
      if (cached) {
        discoverAbort?.abort()
        discoverAbort = undefined
        ++discoverSeq
        setDiscoverLoading(false)
        setDiscoverError(null)
        setSshAvailable(cached.sshAvailable)
        setDiscoveredHosts(cached.hosts)
        return
      }
    }
    discoverAbort?.abort()
    const controller = new AbortController()
    discoverAbort = controller
    const seq = ++discoverSeq
    if (!opts?.force) {
      setDiscoveredHosts([])
      setSshAvailable(true)
    }
    setDiscoverLoading(true)
    setDiscoverError(null)
    try {
      const res = await discoverSshConfigHosts(gwId, { signal: controller.signal })
      if (disposed || seq !== discoverSeq)
        return
      discoveryCache.set(gwId, res)
      setSshAvailable(res.sshAvailable)
      setDiscoveredHosts(res.hosts)
    }
    catch (err) {
      if (disposed || seq !== discoverSeq)
        return
      setDiscoverError(formatErrorMessage(err, 'Failed to read ~/.ssh/config.'))
    }
    finally {
      if (!disposed && seq === discoverSeq)
        setDiscoverLoading(false)
    }
  }

  // Invalidate any in-flight connection test or parked Test session if the
  // active gateway changes (e.g. user switch or selected gateway going offline).
  let lastActiveGatewayId = untrack(activeGatewayId)
  createEffect(() => {
    const gwId = activeGatewayId()
    if (lastActiveGatewayId && gwId !== lastActiveGatewayId) {
      cancelPendingTest()
      cancelHeldParkedTest()
      setTestResult(null)
      setTestError(null)
      setTestAuthFailed(false)
    }
    lastActiveGatewayId = gwId
  })

  // Load local Desktop SSH auth diagnostics (OpenSSH >= 8.5 support, discovered
  // agent source) when targeting the local Desktop gateway.
  createEffect(() => {
    const gwId = activeGatewayId()
    const caps = getCapabilities()
    if (!caps.sshInteractiveAuth || !isLocalGatewayFor(gwId)) {
      setAuthDiagnostics(null)
      return
    }
    const seq = ++diagnosticsSeq
    void platformBridge.getSshAuthSettings(false)
      .then((state) => {
        if (!disposed && seq === diagnosticsSeq)
          setAuthDiagnostics(state.diagnostics)
      })
      .catch(() => {
        if (!disposed && seq === diagnosticsSeq)
          setAuthDiagnostics(null)
      })
  })

  // Discover ~/.ssh/config in create mode whenever the selected gateway changes.
  createEffect(() => {
    if (isEdit())
      return
    const gwId = activeGatewayId()
    if (!gwId)
      return
    void loadConfigHosts(gwId)
  })

  function knownHubWorkerIds(): ReadonlySet<string> | undefined {
    if (props.workers === undefined)
      return undefined
    return new Set(props.workers.map(w => w.id))
  }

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
      displayName: displayName().trim(),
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

  function applyConfigHost(host: SshConfigHost) {
    setTarget(host.alias)
    onConnectionFieldEdited()
    setTargetError(null)
    setTestResult(null)
    setTestError(null)
    setFormError(null)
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

  async function handleOpenSshConfig(): Promise<void> {
    try {
      await platformBridge.openSshConfig()
    }
    catch (err) {
      if (!disposed)
        setTestError(formatErrorMessage(err, 'Failed to open ~/.ssh/config.'))
    }
  }

  async function runTest(opts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }) {
    const gwId = activeGatewayId()
    if (!gwId)
      return
    const config = buildConfig()
    if (!config)
      return
    cancelHeldParkedTest()
    testAbort?.abort()
    const controller = new AbortController()
    testAbort = controller
    const seq = ++testSeq
    const isLocalGateway = isLocalGatewayFor(gwId)
    setTesting(true)
    setTestError(null)
    setTestResult(null)
    setTestAuthFailed(false)
    try {
      const { result, desktopAuthGrantId } = await testSshHost({
        gatewayWorkerId: gwId,
        config,
        isLocalGateway,
        ...(opts?.trustHostKey !== undefined
          ? { trustHostKey: opts.trustHostKey }
          : {}),
        ...(opts?.expectedHostKeyFingerprint !== undefined
          ? { expectedHostKeyFingerprint: opts.expectedHostKeyFingerprint }
          : {}),
      })
      if (disposed || seq !== testSeq || controller.signal.aborted) {
        if (desktopAuthGrantId && result.parkedSessionReady)
          void platformBridge.cancelSshSignIn(desktopAuthGrantId, true).catch(() => {})
        return
      }
      if (result.reachable) {
        setTestResult(result)
        if (desktopAuthGrantId && result.parkedSessionReady) {
          const expiresAtMs = Number(result.parkedSessionExpiresAtMs) || (Date.now() + 60_000)
          startParkedTestCountdown(desktopAuthGrantId, expiresAtMs)
        }
        return
      }
      if (result.errorCode === SshErrorCode.HOST_KEY_UNKNOWN || result.errorCode === SshErrorCode.HOST_KEY_CHANGED) {
        setKeyPromptError(null)
        setKeyPrompt({
          action: 'test',
          mode: result.errorCode === SshErrorCode.HOST_KEY_CHANGED
            ? 'changed'
            : 'unknown',
          gatewayWorkerId: gwId,
          hostLabel: displayName().trim() || config.target,
          hostEndpoint: hostEndpointLabel(),
          knownHostsEntry: result.hostKey?.knownHostsEntry ?? '',
          keyType: result.hostKey?.keyType ?? '',
          fingerprint: result.hostKey?.fingerprint ?? '',
        })
      }
      if (result.errorCode === SshErrorCode.AUTH_FAILED || result.errorCode === SshErrorCode.AUTH_REQUIRED)
        setTestAuthFailed(true)
      setTestError(result.errorMessage || 'SSH connection test failed.')
    }
    catch (err) {
      if (!disposed && seq === testSeq && !controller.signal.aborted)
        setTestError(formatErrorMessage(err, 'SSH connection test failed.'))
    }
    finally {
      if (testAbort === controller)
        testAbort = undefined
      if (!disposed && seq === testSeq && !controller.signal.aborted)
        setTesting(false)
    }
  }

  async function handleSave(connectNow: boolean) {
    const gwId = activeHostGatewayId() || activeGatewayId()
    if (!gwId)
      return
    const config = buildConfig()
    if (!config)
      return
    cancelPendingTest()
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
    const connChanged = Boolean(existingId) && connectionFieldsChanged(liveEntry?.config, config)
    const willReconnect = connectNow || (Boolean(existingId) && isLocalGateway && isActive && connChanged)

    const heldParkedGrantId = untrack(parkedTestGrantId)
    const adoptedTestGrantId = willReconnect
      ? heldParkedGrantId
      : undefined
    // Clear parkedTestGrantId BEFORE dispatching so handleClose() never cancels
    // an in-flight async ADOPT_TEST handoff.
    clearParkedTestSignals()
    if (!willReconnect && heldParkedGrantId)
      void platformBridge.cancelSshSignIn(heldParkedGrantId, true).catch(() => {})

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
        if (willReconnect) {
          try {
            host = await updateSshHost({
              gatewayWorkerId: gwId,
              id: existingId,
              config,
              skipReconnect: true,
            })
          }
          catch (err) {
            if (adoptedTestGrantId)
              void platformBridge.cancelSshSignIn(adoptedTestGrantId, true).catch(() => {})
            throw err
          }
          const known = knownHubWorkerIds()
          host = await connectSshHost({
            gatewayWorkerId: gwId,
            id: host.id,
            host,
            isLocalGateway,
            ...(adoptedTestGrantId !== undefined
              ? { linkedTestGrantId: adoptedTestGrantId }
              : {}),
            ...(known !== undefined
              ? { knownHubWorkerIds: known }
              : {}),
          })
        }
        else {
          host = await updateSshHost({ gatewayWorkerId: gwId, id: existingId, config })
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
        await runTest({ trustHostKey: true, expectedHostKeyFingerprint: fingerprint })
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

  const discoveryHeading = () => {
    const gw = activeGateway()
    return gw?.name
      ? `From ~/.ssh/config (on ${gw.name})`
      : 'From ~/.ssh/config'
  }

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
                <Show when={showOpenSshUnsupportedWarning()}>
                  <Alert variant="warning" data-testid="ssh-openssh-unsupported-warning">
                    <div class={styles.alertRow}>
                      <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
                      <span>
                        {`${authDiagnostics()?.sshVersion || 'OpenSSH'} does not support interactive SSH authentication (requires OpenSSH 8.5 or newer). Connections run in non-interactive BatchMode=yes.`}
                      </span>
                    </div>
                  </Alert>
                </Show>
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
                          disabled={saving() || isConnecting() || testing() || activeHostId() !== null}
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
                              if (testing() || saving() || isConnecting() || activeHostId() !== null || gw.id === activeGatewayId())
                                return
                              cancelPendingTest()
                              cancelHeldParkedTest()
                              setSelectedGatewayId(gw.id)
                              lastSelectedGatewayName = gw.name
                              setLostGatewayName(null)
                              setTestResult(null)
                              setTestError(null)
                              setTestAuthFailed(false)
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
                  <div class={styles.discoverySection}>
                    <div class={styles.discoveryHeader}>
                      <span class={styles.discoveryTitle} data-testid="ssh-config-heading">{discoveryHeading()}</span>
                      <div class={styles.discoveryControls}>
                        <input
                          type="text"
                          class={styles.discoveryFilter}
                          placeholder="Filter..."
                          aria-label="Filter SSH config hosts"
                          data-testid="ssh-config-filter"
                          value={configFilter()}
                          onInput={e => setConfigFilter(e.currentTarget.value)}
                        />
                        <IconButton
                          icon={RefreshCw}
                          size="sm"
                          title="Refresh SSH config"
                          data-testid="ssh-config-refresh"
                          state={discoverLoading()
                            ? IconButtonState.Loading
                            : IconButtonState.Enabled}
                          onClick={() => void loadConfigHosts(activeGatewayId(), { force: true })}
                        />
                      </div>
                    </div>

                    <Show when={!sshAvailable()}>
                      <Alert variant="warning" data-testid="ssh-binary-missing">
                        <div class={styles.alertRow}>
                          <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
                          <span>OpenSSH (ssh) was not found in PATH. Install OpenSSH before connecting over SSH.</span>
                        </div>
                      </Alert>
                    </Show>

                    <Show when={discoverError()}>
                      {msg => <div class={errorText} role="alert">{msg()}</div>}
                    </Show>

                    <Show when={sshAvailable()}>
                      <div class={styles.discoveryList} data-testid="ssh-config-list">
                        <Show
                          when={filteredConfigHosts().length > 0}
                          fallback={(
                            <div class={styles.discoveryEmpty}>
                              {discoverLoading()
                                ? 'Reading ~/.ssh/config...'
                                : 'No hosts found in ~/.ssh/config'}
                            </div>
                          )}
                        >
                          <For each={filteredConfigHosts()}>
                            {host => (
                              <button
                                type="button"
                                class={styles.discoveryItem}
                                classList={{
                                  [styles.discoveryItemSelected]: target().trim() === host.alias,
                                }}
                                data-testid={`ssh-config-host-${host.alias}`}
                                onClick={() => applyConfigHost(host)}
                              >
                                <span class={styles.discoveryAlias}>{host.alias}</span>
                                <span class={styles.discoveryMeta}>
                                  <span>{formatConfigHostEndpoint(host)}</span>
                                  <Show when={host.proxyJump}>
                                    <span>{`via ${host.proxyJump}`}</span>
                                  </Show>
                                  <Show when={host.alreadySaved}>
                                    <span class={styles.savedBadge}>Saved</span>
                                  </Show>
                                </span>
                              </button>
                            )}
                          </For>
                        </Show>
                      </div>
                    </Show>
                  </div>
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
                      onConnectionFieldEdited()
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
                            onConnectionFieldEdited()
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
                            onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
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
                          onConnectionFieldEdited()
                        }}
                      />
                      <span>Require non-interactive SSH only (BatchMode=yes)</span>
                    </label>
                  </div>
                </Show>

                <div class={styles.testSection}>
                  <div class={styles.testActions}>
                    <button
                      type="button"
                      class="outline"
                      disabled={testing() || saving() || isConnecting() || connectCompleted() || !activeGatewayId()}
                      data-testid="ssh-host-test-button"
                      onClick={() => void runTest()}
                    >
                      <Show when={testing()}>
                        <Spinner />
                      </Show>
                      Test connection
                    </button>
                  </div>

                  <Show when={testResult()}>
                    {res => (
                      <div class={styles.testSuccess} data-testid="ssh-host-test-result">
                        <Show
                          when={parkedTestGrantId() && parkedTestExpiresAtMs() > 0 && parkedRemainingSec() > 0}
                          fallback={(
                            <div class={styles.testSuccessHeader}>
                              <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
                              <span>
                                {[
                                  [res().remoteOs, res().remoteArch].filter(Boolean).join(' '),
                                  res().existingWorkerVersion
                                    ? `leapmux ${res().existingWorkerVersion} installed`
                                    : 'leapmux not installed (will bootstrap)',
                                ].filter(Boolean).join(' \u00B7 ')}
                              </span>
                            </div>
                          )}
                        >
                          <div class={styles.parkedReadyBadge} data-testid="ssh-host-parked-ready">
                            <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
                            <span>{`Test passed \u00B7 Ready to connect (${parkedRemainingSec()}s)`}</span>
                          </div>
                          <div class={styles.testAgents}>
                            {[
                              [res().remoteOs, res().remoteArch].filter(Boolean).join(' '),
                              res().existingWorkerVersion
                                ? `leapmux ${res().existingWorkerVersion} installed`
                                : 'leapmux not installed (will bootstrap)',
                            ].filter(Boolean).join(' \u00B7 ')}
                          </div>
                        </Show>
                        <Show when={res().detectedAgents.length > 0}>
                          <div class={styles.testAgents} data-testid="ssh-host-detected-agents">
                            {`Detected agents: ${res().detectedAgents.join(', ')}`}
                          </div>
                        </Show>
                      </div>
                    )}
                  </Show>

                  <Show when={testError()}>
                    {msg => <div class={errorText} role="alert" data-testid="ssh-host-test-error">{msg()}</div>}
                  </Show>

                  <Show when={showAgentHint()}>
                    <div class={styles.agentHintBox} data-testid="ssh-host-agent-hint">
                      <span>
                        No SSH agent was detected. If your keys live in a password manager (such as 1Password or Secretive), add an
                        {' '}
                        <code>IdentityAgent</code>
                        {' '}
                        entry to
                        {' '}
                        <code>~/.ssh/config</code>
                        :
                      </span>
                      <pre class={styles.agentHintCode} data-testid="ssh-host-agent-hint-code">{agentHintSnippet()}</pre>
                      <div class={styles.agentHintActions}>
                        <button
                          type="button"
                          class="outline"
                          data-testid="ssh-host-copy-agent-snippet"
                          onClick={() => void copyAgentSnippet()}
                        >
                          <Icon
                            icon={agentSnippetCopied()
                              ? Check
                              : Copy}
                            size="xs"
                            aria-hidden="true"
                          />
                          <span>
                            {agentSnippetCopied()
                              ? 'Copied'
                              : 'Copy snippet'}
                          </span>
                        </button>
                        <button
                          type="button"
                          class="outline"
                          data-testid="ssh-host-open-config"
                          onClick={() => void handleOpenSshConfig()}
                        >
                          <Icon icon={ExternalLink} size="xs" aria-hidden="true" />
                          <span>Open ~/.ssh/config</span>
                        </button>
                      </div>
                    </div>
                  </Show>
                </div>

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
