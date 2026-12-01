import type { Component } from 'solid-js'
import type { SshHostConfigInput } from '~/api/sshHosts'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SshConfigHost, SshHost, SshTestResult } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CircleCheck from 'lucide-solid/icons/circle-check'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, untrack } from 'solid-js'
import {
  connectSshHost,
  createSshHost,
  discoverSshConfigHosts,
  sshHostsBackend,
  testSshHost,
  updateSshHost,
} from '~/api/sshHosts'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { Spinner } from '~/components/common/Spinner'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostState,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './SshHostDialog.css'
import { SshHostKeyDialog } from './SshHostKeyDialog'

export interface SshHostDialogProps {
  existingHost?: SshHost
  onClose: () => void
  onSaved?: (host: SshHost) => void
  onConnected?: (host: SshHost, workerId: string) => void
}

interface HostKeyPromptState {
  action: 'test' | 'connect'
  mode: 'unknown' | 'changed'
  hostId?: string
  hostLabel: string
  hostEndpoint: string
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
    || cfg.forwardAgent,
  )
}

function formatConfigHostEndpoint(host: SshConfigHost): string {
  const hostPart = host.hostname || host.alias
  const withUser = host.user
    ? `${host.user}@${hostPart}`
    : hostPart
  return host.port > 0
    ? `${withUser}:${host.port}`
    : withUser
}

function isInProgressState(state: SshHostState | undefined): boolean {
  return state === SshHostState.CONNECTING
    || state === SshHostState.RECONNECTING
}

function formatProgressLabel(host: SshHost | undefined): string {
  const status = host?.status
  if (!status)
    return 'Connecting...'
  const base = status.stageDetail || status.stage || 'Connecting...'
  if (status.progressPercent > 0 && status.progressPercent < 100 && !base.includes('%'))
    return `${base} (${status.progressPercent}%)`
  return base
}

export const SshHostDialog: Component<SshHostDialogProps> = (props) => {
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const backend = createMemo(() => sshHostsBackend())
  const isEdit = () => props.existingHost !== undefined
  const initialHost = untrack(() => props.existingHost)
  const initialCfg = initialHost?.config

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

  // Reactive connection progress tracking.
  const [activeHostId, setActiveHostId] = createSignal<string | null>(initialHost?.id ?? null)
  const [lastReturnedHost, setLastReturnedHost] = createSignal<SshHost | undefined>(initialHost)
  const [awaitingConnect, setAwaitingConnect] = createSignal(false)
  const [keyPrompt, setKeyPrompt] = createSignal<HostKeyPromptState | null>(null)
  const [keyPromptBusy, setKeyPromptBusy] = createSignal(false)
  const [keyPromptError, setKeyPromptError] = createSignal<string | null>(null)
  let handledConnectErrorKey = ''

  const liveHost = createMemo(() => {
    const id = activeHostId()
    if (id) {
      const fromStore = sshHostsStore.hostById(id)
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

  const isConnecting = createMemo(() =>
    awaitingConnect() && (saving() || isInProgressState(liveHost()?.status?.state)),
  )

  const progressPercent = createMemo(() => {
    const raw = liveHost()?.status?.progressPercent ?? 0
    if (raw > 0)
      return Math.min(100, raw)
    return isConnecting()
      ? 15
      : 0
  })

  async function loadConfigHosts() {
    if (backend() === 'unavailable')
      return
    setDiscoverLoading(true)
    setDiscoverError(null)
    try {
      const res = await discoverSshConfigHosts()
      if (disposed)
        return
      setSshAvailable(res.sshAvailable)
      setDiscoveredHosts(res.hosts)
    }
    catch (err) {
      if (!disposed)
        setDiscoverError(formatErrorMessage(err, 'Failed to read ~/.ssh/config.'))
    }
    finally {
      if (!disposed)
        setDiscoverLoading(false)
    }
  }

  onMount(() => {
    if (!isEdit() && backend() !== 'unavailable')
      void loadConfigHosts()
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
      extraSshOptions: props.existingHost?.config?.extraSshOptions
        ? [
            ...props.existingHost.config.extraSshOptions,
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
    const rawTarget = target().trim()
    const rawUser = user().trim()
    const rawPort = portText().trim()
    let endpoint = rawTarget
    if (rawUser && !endpoint.includes('@') && !endpoint.startsWith('ssh://'))
      endpoint = `${rawUser}@${endpoint}`
    if (rawPort && !endpoint.includes(':'))
      endpoint = `${endpoint}:${rawPort}`
    return endpoint
  }

  async function runTest(opts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }) {
    const config = buildConfig()
    if (!config)
      return
    setTesting(true)
    setTestError(null)
    setTestResult(null)
    try {
      const result = await testSshHost({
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
          hostLabel: displayName().trim() || config.target,
          hostEndpoint: hostEndpointLabel(),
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

  // Watch liveHost status while awaiting connection completion.
  createEffect(() => {
    if (!awaitingConnect())
      return
    const host = liveHost()
    if (!host)
      return
    const state = host.status?.state
    if (state === SshHostState.CONNECTED && host.workerId) {
      setAwaitingConnect(false)
      props.onConnected?.(host, host.workerId)
      props.onClose()
      return
    }
    if (state === SshHostState.ERROR) {
      const status = host.status
      const errKey = `${host.id}:${status?.errorCode ?? 0}:${status?.hostKeyFingerprint ?? ''}:${status?.errorMessage ?? ''}`
      if (errKey === handledConnectErrorKey)
        return
      handledConnectErrorKey = errKey
      setAwaitingConnect(false)
      if (status?.errorCode === SshErrorCode.HOST_KEY_UNKNOWN || status?.errorCode === SshErrorCode.HOST_KEY_CHANGED) {
        setKeyPromptError(null)
        setKeyPrompt({
          action: 'connect',
          mode: status.errorCode === SshErrorCode.HOST_KEY_CHANGED
            ? 'changed'
            : 'unknown',
          hostId: host.id,
          hostLabel: host.config?.displayName || host.config?.target || host.id,
          hostEndpoint: host.config?.target || hostEndpointLabel(),
          keyType: status.hostKeyType,
          fingerprint: status.hostKeyFingerprint,
        })
      }
      else {
        setFormError(status?.errorMessage || 'Failed to connect SSH host.')
      }
    }
  })

  async function handleSave(connectNow: boolean) {
    const config = buildConfig()
    if (!config)
      return
    setSaving(true)
    setFormError(null)
    handledConnectErrorKey = ''
    try {
      let host: SshHost
      const currentId = activeHostId()
      if (isEdit() && props.existingHost) {
        host = await updateSshHost({ id: props.existingHost.id, config })
        sshHostsStore.upsertHost(host)
        if (connectNow) {
          host = await connectSshHost({ id: host.id })
          sshHostsStore.upsertHost(host)
        }
      }
      else if (currentId) {
        // Re-attempting after an earlier Save & connect created the host (for
        // example after the user dismissed a host-key prompt and edited config).
        host = await updateSshHost({ id: currentId, config })
        sshHostsStore.upsertHost(host)
        if (connectNow) {
          host = await connectSshHost({ id: host.id })
          sshHostsStore.upsertHost(host)
        }
      }
      else {
        host = await createSshHost({ config, connectNow })
        sshHostsStore.upsertHost(host)
      }

      if (disposed)
        return

      setActiveHostId(host.id)
      setLastReturnedHost(host)

      if (!connectNow) {
        props.onSaved?.(host)
        props.onClose()
        return
      }

      setAwaitingConnect(true)
      void sshHostsStore.refetch()
    }
    catch (err) {
      if (!disposed) {
        setAwaitingConnect(false)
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
      const hostId = prompt.hostId ?? activeHostId()
      if (!hostId)
        throw new Error('Missing SSH host ID for host-key trust retry.')
      handledConnectErrorKey = ''
      const updated = await connectSshHost({
        id: hostId,
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
      })
      if (disposed)
        return
      sshHostsStore.upsertHost(updated)
      setLastReturnedHost(updated)
      setKeyPrompt(null)
      setFormError(null)
      setAwaitingConnect(true)
      void sshHostsStore.refetch()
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
    if (!saving() && !isConnecting())
      void handleSave(true)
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
        onClose={props.onClose}
      >
        <Show
          when={backend() !== 'unavailable'}
          fallback={(
            <div class={styles.form}>
              <div class={styles.unavailableCallout} data-testid="ssh-host-unavailable">
                <strong>SSH host management is disabled on this Hub.</strong>
                <span>
                  To connect to a remote SSH host without installing a Worker first, open this Hub in LeapMux Desktop or run the CLI command below:
                </span>
                <pre class={styles.commandSnippet}>leapmux ssh connect &lt;host&gt;</pre>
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
            <Show when={!isEdit()}>
              <div class={styles.discoverySection}>
                <div class={styles.discoveryHeader}>
                  <span class={styles.discoveryTitle}>From ~/.ssh/config</span>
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
                      onClick={() => void loadConfigHosts()}
                    />
                  </div>
                </div>

                <Show when={!sshAvailable()}>
                  <div class={styles.warningCallout} role="alert" data-testid="ssh-binary-missing">
                    <Icon icon={ShieldAlert} size="md" aria-hidden="true" />
                    <span>OpenSSH (ssh) was not found in PATH. Install OpenSSH before connecting over SSH.</span>
                  </div>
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
                  <span data-testid="ssh-host-progress-stage">{formatProgressLabel(liveHost())}</span>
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
