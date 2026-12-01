import type { Component } from 'solid-js'
import type { SshGatewayWorker } from './sshHostFormat'
import type { ManagedSshHost, SshHostConfigInput } from '~/api/sshHosts'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SshConfigHost, SshHost, SshTestResult } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CircleCheck from 'lucide-solid/icons/circle-check'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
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
import { Spinner } from '~/components/common/Spinner'
import {
  SshBinarySource,
  SshErrorCode,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText, fieldTriggerChevron } from '~/styles/shared.css'
import * as styles from './SshHostDialog.css'
import {
  deriveSshGatewayWorkers,
  formatGatewayOptionLabel,
  formatSshEndpoint,
  formatSshProgress,
  formatSshTargetSummary,
  isSshHostKeyError,
  resolveGatewayName,
  sshHostDisplayName,
  waitForHubWorkerOnline,
} from './sshHostFormat'
import { SshHostKeyDialog } from './SshHostKeyDialog'

export interface SshHostDialogProps {
  existingHost?: ManagedSshHost
  /** Online SSH-capable gateway Workers. Derived from `workers` when omitted. */
  gatewayWorkers?: readonly SshGatewayWorker[]
  /** Known Hub Workers for speculative registration-key minting and Hub online wait. */
  workers?: readonly Worker[]
  /** Optional injectable Hub worker lookup for tests. Defaults to `workerClient.getWorker`. */
  getHubWorker?: (workerId: string) => Promise<{ worker?: { online?: boolean } }>
  onClose: () => void
  onSaved?: (entry: ManagedSshHost) => void
  onConnected?: (entry: ManagedSshHost, workerId: string) => void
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

interface AwaitingConnectState {
  gatewayWorkerId: string
  hostId: string
  fallbackHost: SshHost
  startGatewayGen: string
  seq: number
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
    || cfg.forwardAgent,
  )
}

function formatConfigHostEndpoint(host: SshConfigHost): string {
  return formatSshEndpoint({
    target: host.hostname || host.alias,
    user: host.user,
    port: host.port,
  }, host.alias)
}

export const SshHostDialog: Component<SshHostDialogProps> = (props) => {
  let disposed = false
  let discoverSeq = 0
  let discoverAbort: AbortController | undefined
  let connectSeq = 0
  let hubWaitAbort: AbortController | undefined
  let hubWaitWake: (() => void) | undefined

  const isEdit = () => props.existingHost !== undefined
  const initialEntry = untrack(() => props.existingHost)
  const initialHost = initialEntry?.host
  const initialCfg = initialHost?.config

  const gatewayWorkers = createMemo<readonly SshGatewayWorker[]>(() => {
    if (props.gatewayWorkers !== undefined)
      return props.gatewayWorkers
    if (props.workers !== undefined)
      return deriveSshGatewayWorkers(props.workers, workerInfoStore.workerInfo)
    return []
  })

  const [selectedGatewayId, setSelectedGatewayId] = createSignal(initialEntry?.gatewayWorkerId ?? '')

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
    if (list.length === 0)
      return undefined
    const chosen = selectedGatewayId()
    return list.find(gw => gw.id === chosen) ?? list[0]
  })

  const activeGatewayId = createMemo(() => activeGateway()?.id ?? '')
  const hasAvailableGateway = () => isEdit() || gatewayWorkers().length > 0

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
  const [saving, setSaving] = createSignal(false)

  // Reactive connection progress tracking via app-scoped sshKeyLifecycle.
  const [activeHostId, setActiveHostId] = createSignal<string | null>(initialHost?.id ?? null)
  const [activeHostGatewayId, setActiveHostGatewayId] = createSignal<string>(initialEntry?.gatewayWorkerId ?? '')
  const [lastReturnedHost, setLastReturnedHost] = createSignal<SshHost | undefined>(initialHost)
  const [awaitingConnect, setAwaitingConnect] = createSignal<AwaitingConnectState | null>(null)
  const [waitingHubWorkerId, setWaitingHubWorkerId] = createSignal<string | null>(null)
  const [keyPrompt, setKeyPrompt] = createSignal<HostKeyPromptState | null>(null)
  const [keyPromptBusy, setKeyPromptBusy] = createSignal(false)
  const [keyPromptError, setKeyPromptError] = createSignal<string | null>(null)

  const waitingHubOnline = createMemo(() => waitingHubWorkerId() !== null)

  function abortHubWait(): void {
    hubWaitAbort?.abort()
    hubWaitAbort = undefined
    hubWaitWake = undefined
    setWaitingHubWorkerId(null)
  }

  // Cleanup stops only this modal's UI observers and discovery request.
  // Never cancel or revoke registration keys tracked by sshKeyLifecycle.
  onCleanup(() => {
    disposed = true
    discoverAbort?.abort()
    abortHubWait()
  })

  const liveHost = createMemo(() => {
    const id = activeHostId()
    const gwId = awaitingConnect()?.gatewayWorkerId || activeHostGatewayId() || activeGatewayId()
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
    const awaiting = awaitingConnect()
    if (!awaiting)
      return false
    if (saving() || waitingHubOnline())
      return true
    const state = sshKeyLifecycle.stateOf(awaiting.gatewayWorkerId, awaiting.hostId)
    return (
      state === 'dispatching'
      || state === 'connecting'
      || state === 'verifying'
      || state === 'retrying'
    )
  })

  const progressStageText = createMemo(() => {
    if (waitingHubOnline())
      return 'Waiting for remote Worker to come online...'
    const awaiting = awaitingConnect()
    if (awaiting) {
      const state = sshKeyLifecycle.stateOf(awaiting.gatewayWorkerId, awaiting.hostId)
      if (state === 'verifying')
        return 'Verifying remote Worker registration...'
      if (state === 'retrying')
        return 'Retrying SSH connection...'
    }
    return formatSshProgress(liveHost())
  })

  const progressPercent = createMemo(() => {
    const raw = liveHost()?.status?.progressPercent ?? 0
    if (raw > 0)
      return Math.min(100, raw)
    return isConnecting()
      ? 15
      : 0
  })

  async function loadConfigHosts(gwId: string) {
    if (!gwId)
      return
    discoverAbort?.abort()
    const controller = new AbortController()
    discoverAbort = controller
    const seq = ++discoverSeq
    setDiscoverLoading(true)
    setDiscoverError(null)
    try {
      const res = await discoverSshConfigHosts(gwId, { signal: controller.signal })
      if (disposed || seq !== discoverSeq)
        return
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

  // Discover ~/.ssh/config in create mode whenever the selected gateway changes.
  createEffect(() => {
    if (isEdit())
      return
    const gwId = activeGatewayId()
    if (!gwId)
      return
    void loadConfigHosts(gwId)
  })

  // Wake any active Hub online wait when the verified Worker reports online.
  createEffect(() => {
    const workerId = waitingHubWorkerId()
    const list = props.workers
    if (workerId && list?.some(w => w.id === workerId && w.online))
      hubWaitWake?.()
  })

  // Observe reactive sshKeyLifecycle state while awaiting connection completion.
  createEffect(() => {
    const awaiting = awaitingConnect()
    if (!awaiting)
      return
    const state = sshKeyLifecycle.stateOf(awaiting.gatewayWorkerId, awaiting.hostId)
    if (
      state === 'dispatching'
      || state === 'connecting'
      || state === 'verifying'
      || state === 'retrying'
    ) {
      return
    }
    if (awaiting.seq !== connectSeq)
      return

    if (state === 'idle') {
      abortHubWait()
      setAwaitingConnect(null)
      const gatewayWentOffline = sshKeyLifecycle.gatewayGenerationOf(awaiting.gatewayWorkerId) !== awaiting.startGatewayGen
        || (gatewayWorkers().length > 0 && !gatewayWorkers().some(gw => gw.id === awaiting.gatewayWorkerId))
      if (gatewayWentOffline) {
        setFormError('Gateway Worker went offline while connecting.')
      }
      else if (!sshHostsStore.hostById(awaiting.gatewayWorkerId, awaiting.hostId)) {
        setFormError('SSH host was removed before connecting.')
      }
      else {
        setFormError('SSH connection was disconnected before completing.')
      }
      return
    }

    if (state.kind === 'error') {
      abortHubWait()
      setAwaitingConnect(null)
      if (!state.errorMessage && isSshHostKeyError(state.host)) {
        const status = state.host.status
        setKeyPromptError(null)
        setKeyPrompt({
          action: 'connect',
          mode: status?.errorCode === SshErrorCode.HOST_KEY_CHANGED
            ? 'changed'
            : 'unknown',
          gatewayWorkerId: awaiting.gatewayWorkerId,
          hostId: state.host.id,
          hostLabel: sshHostDisplayName(state.host),
          hostEndpoint: formatSshTargetSummary(state.host) || hostEndpointLabel(),
          knownHostsEntry: status?.hostKeyKnownHostsEntry ?? '',
          keyType: status?.hostKeyType ?? '',
          fingerprint: status?.hostKeyFingerprint ?? '',
        })
      }
      else {
        setFormError(state.errorMessage || state.host.status?.errorMessage || 'Failed to connect SSH host.')
      }
      return
    }

    // state.kind === 'verified': wait up to 30s for the verified Worker to come online on Hub.
    const verifiedWorkerId = state.workerId
    const seq = awaiting.seq
    abortHubWait()
    const abort = new AbortController()
    hubWaitAbort = abort
    setWaitingHubWorkerId(verifiedWorkerId)
    void waitForHubWorkerOnline(verifiedWorkerId, {
      signal: abort.signal,
      isKnownOnline: id => untrack(() => Boolean(props.workers?.some(w => w.id === id && w.online))),
      ...(props.getHubWorker
        ? { getWorker: props.getHubWorker }
        : {}),
      registerWake: (wake) => {
        if (hubWaitAbort === abort)
          hubWaitWake = wake
        return () => {
          if (hubWaitWake === wake)
            hubWaitWake = undefined
        }
      },
    }).then((online) => {
      if (hubWaitAbort === abort) {
        hubWaitAbort = undefined
        hubWaitWake = undefined
      }
      if (disposed || seq !== connectSeq || abort.signal.aborted)
        return
      setWaitingHubWorkerId(null)
      setAwaitingConnect(null)
      if (!online) {
        setFormError('Remote Worker did not come online on the Hub in time.')
        return
      }
      const currentHost = sshHostsStore.hostById(awaiting.gatewayWorkerId, awaiting.hostId) ?? awaiting.fallbackHost
      props.onConnected?.({ gatewayWorkerId: awaiting.gatewayWorkerId, host: currentHost }, verifiedWorkerId)
      props.onClose()
    })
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
      extraSshOptions: props.existingHost?.host.config?.extraSshOptions
        ? [
            ...props.existingHost.host.config.extraSshOptions,
          ]
        : [],
    }
  }

  function applyConfigHost(host: SshConfigHost) {
    setTarget(host.alias)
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

  async function runTest(opts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }) {
    const gwId = activeGatewayId()
    if (!gwId)
      return
    const config = buildConfig()
    if (!config)
      return
    setTesting(true)
    setTestError(null)
    setTestResult(null)
    try {
      const result = await testSshHost({
        gatewayWorkerId: gwId,
        config,
        ...(opts?.trustHostKey !== undefined
          ? { trustHostKey: opts.trustHostKey }
          : {}),
        ...(opts?.expectedHostKeyFingerprint !== undefined
          ? { expectedHostKeyFingerprint: opts.expectedHostKeyFingerprint }
          : {}),
      })
      if (disposed)
        return
      if (result.reachable) {
        setTestResult(result)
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
          knownHostsEntry: result.hostKeyKnownHostsEntry,
          keyType: result.hostKeyType,
          fingerprint: result.hostKeyFingerprint,
        })
      }
      setTestError(result.errorMessage || 'SSH connection test failed.')
    }
    catch (err) {
      if (!disposed)
        setTestError(formatErrorMessage(err, 'SSH connection test failed.'))
    }
    finally {
      if (!disposed)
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
    const seq = ++connectSeq
    abortHubWait()
    setAwaitingConnect(null)
    setSaving(true)
    setFormError(null)
    const startGatewayGen = sshKeyLifecycle.gatewayGenerationOf(gwId)
    try {
      let host: SshHost
      // Edit mode updates `props.existingHost`; re-attempting after an earlier
      // Save & connect created the host (for example after dismissing a host-key
      // prompt and editing config) updates `activeHostId()`.
      const existingId = isEdit()
        ? props.existingHost?.host.id
        : activeHostId()
      if (existingId) {
        host = await updateSshHost({ gatewayWorkerId: gwId, id: existingId, config })
        if (connectNow) {
          const known = knownHubWorkerIds()
          host = await connectSshHost({
            gatewayWorkerId: gwId,
            id: host.id,
            host,
            ...(known !== undefined
              ? { knownHubWorkerIds: known }
              : {}),
          })
        }
      }
      else {
        host = await createSshHost({ gatewayWorkerId: gwId, config, connectNow })
      }

      if (disposed || seq !== connectSeq)
        return

      setActiveHostId(host.id)
      setActiveHostGatewayId(gwId)
      setLastReturnedHost(host)

      if (!connectNow) {
        props.onSaved?.({ gatewayWorkerId: gwId, host })
        props.onClose()
        return
      }

      setAwaitingConnect({
        gatewayWorkerId: gwId,
        hostId: host.id,
        fallbackHost: host,
        startGatewayGen,
        seq,
      })
    }
    catch (err) {
      if (!disposed && seq === connectSeq) {
        abortHubWait()
        setAwaitingConnect(null)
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
      abortHubWait()
      setAwaitingConnect(null)
      const startGatewayGen = sshKeyLifecycle.gatewayGenerationOf(gwId)
      const known = knownHubWorkerIds()
      const currentHost = sshHostsStore.hostById(gwId, hostId) ?? lastReturnedHost()
      const updated = await connectSshHost({
        gatewayWorkerId: gwId,
        id: hostId,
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
      setAwaitingConnect({
        gatewayWorkerId: gwId,
        hostId,
        fallbackHost: updated,
        startGatewayGen,
        seq,
      })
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
    if (!saving() && !isConnecting())
      void handleSave(true)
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
        onClose={props.onClose}
      >
        <Show
          when={hasAvailableGateway()}
          fallback={(
            <div class={styles.form}>
              <div class={styles.unavailableCallout} data-testid="ssh-host-unavailable">
                <strong>No SSH-capable Worker is online.</strong>
                <span>
                  In Desktop, enable &quot;Run local Worker on this device&quot; in Preferences &rarr; Desktop. Otherwise, start a Worker or bridge directly from the CLI:
                </span>
                <pre class={styles.commandSnippet}>leapmux daemon worker start</pre>
                <pre class={styles.commandSnippet}>leapmux ssh bridge &lt;host&gt;</pre>
              </div>
              <footer class={actionsFooter}>
                <button type="button" class="outline" onClick={() => props.onClose()}>
                  Close
                </button>
              </footer>
            </div>
          )}
        >
          <form class={styles.form} onSubmit={handleSubmit}>
            <Show when={!isEdit() && gatewayWorkers().length > 1}>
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
                      disabled={saving() || isConnecting() || activeHostId() !== null}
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
                          if (gw.id === activeGatewayId())
                            return
                          setSelectedGatewayId(gw.id)
                          setDiscoveredHosts([])
                          setSshAvailable(true)
                          setTestResult(null)
                          setTestError(null)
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
                      onClick={() => void loadConfigHosts(activeGatewayId())}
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
                  if (targetError())
                    setTargetError(null)
                }}
              />
              <div class={styles.helperText}>
                Target alias, user@host[:port], or ssh://user@host[:port]
              </div>
            </LabeledField>

            <LabeledField label="Display name (optional)">
              <input
                type="text"
                aria-label="Display name"
                placeholder="GPU Box"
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
                      onInput={e => setUser(e.currentTarget.value)}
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
                    onInput={e => setIdentityFile(e.currentTarget.value)}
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
                    onInput={e => setProxyJump(e.currentTarget.value)}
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
                    onInput={e => setRemoteDataDir(e.currentTarget.value)}
                  />
                </LabeledField>

                <LabeledField label="Binary source">
                  <PillGroup
                    label="Binary source"
                    options={BINARY_SOURCE_OPTIONS}
                    selectedKey={binarySource()}
                    onSelect={setBinarySource}
                    disabled={saving() || isConnecting()}
                    small
                  />
                </LabeledField>

                <LabeledField label="Transport">
                  <PillGroup
                    label="Transport"
                    options={TRANSPORT_MODE_OPTIONS}
                    selectedKey={transportMode()}
                    onSelect={setTransportMode}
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
                    onChange={e => setForwardAgent(e.currentTarget.checked)}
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
              </div>
            </Show>

            <div class={styles.testSection}>
              <div class={styles.testActions}>
                <button
                  type="button"
                  class="outline"
                  disabled={testing() || saving() || isConnecting()}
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
            </div>

            <Show when={isConnecting()}>
              <div class={styles.progressBox} data-testid="ssh-host-progress">
                <div class={styles.progressHeader}>
                  <Spinner />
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

            <footer class={actionsFooter}>
              <button
                type="button"
                class="outline"
                disabled={saving()}
                data-testid="ssh-host-cancel"
                onClick={() => props.onClose()}
              >
                Cancel
              </button>
              <button
                type="button"
                class="outline"
                disabled={saving() || isConnecting()}
                data-testid="ssh-host-save"
                onClick={() => void handleSave(false)}
              >
                Save
              </button>
              <button
                type="submit"
                disabled={saving() || isConnecting()}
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
