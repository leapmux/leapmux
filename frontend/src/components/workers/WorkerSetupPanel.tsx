import type { Component } from 'solid-js'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker, WorkerSetupPurpose, WorkerSetupRegisterVariant } from '~/lib/sshGateways'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Copy from 'lucide-solid/icons/copy'
import Laptop from 'lucide-solid/icons/laptop'
import Server from 'lucide-solid/icons/server'
import { createEffect, createMemo, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { getCapabilities } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { Tooltip } from '~/components/common/Tooltip'
import { openPreferences } from '~/components/shell/UserMenuState'
import { createLocalWorkerController } from '~/hooks/createLocalWorkerController'
import { useCopyButton } from '~/hooks/useCopyButton'
import { hubOrigin } from '~/lib/hubSite'
import { deriveWorkerSetupState } from '~/lib/sshGateways'
import { isSoloMode } from '~/lib/systemInfo'
import { extractUrlHost } from '~/lib/url'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import { cliAuthLoginCommand } from './workerRegistrationCommands'
import * as styles from './WorkerSetupPanel.css'

export function formatHubHost(origin: string): string {
  return extractUrlHost(origin) || origin
}

export interface CopyableCliLineProps {
  command: string
  tooltip: string
  testId: string
  copyTestId: string
  class?: string
}

export const CopyableCliLine: Component<CopyableCliLineProps> = (props) => {
  const { copied, copy } = useCopyButton(() => props.command)
  return (
    <div class={props.class
      ? `${styles.cliRow} ${props.class}`
      : styles.cliRow}
    >
      <pre class={styles.command} data-testid={props.testId}>{props.command}</pre>
      <Tooltip text={props.tooltip} ariaLabel>
        <button
          type="button"
          class={`outline ${styles.compactButton}${copied()
            ? ` ${styles.copyButtonCopied}`
            : ''}`}
          data-testid={props.copyTestId}
          onClick={() => void copy()}
        >
          <Icon
            icon={copied()
              ? Check
              : Copy}
            size="xs"
          />
          <span>
            {copied()
              ? 'Copied'
              : 'Copy'}
          </span>
        </button>
      </Tooltip>
    </div>
  )
}

export interface WorkerSetupPanelProps {
  purpose: WorkerSetupPurpose
  workers: readonly Worker[]
  workersLoaded: boolean
  gatewayWorkers: readonly SshGatewayWorker[]
  workerInfo?: (id: string) => WorkerInfo | null
  scope?: () => WorkerTrustScope | undefined
  /** True while this dialog is explicitly waiting for Desktop's local Worker to start. */
  awaitingLocalWorker?: boolean
  /** Another gateway that came online while the user was waiting for Desktop's local Worker. */
  competingGateway?: SshGatewayWorker | null
  onUseCompetingGateway?: (gateway: SshGatewayWorker) => void
  /** Invoked when the user clicks the explicit Desktop local-Worker enable CTA. */
  onLocalWorkerEnableRequested?: () => void
  /** Invoked if the enable call fails or is refused before startup begins. */
  onLocalWorkerEnableFailed?: () => void
  onRegisterWorker?: () => void
  onRefreshWorkers?: () => Promise<void> | void
  /** Called when the user clicks the inline "Preferences -> Desktop" link. */
  onOpenDesktopSettings?: () => void
  testId?: string
}

/**
 * Shared zero-Worker / zero-gateway onboarding panel rendered inside
 * `SshHostDialog` and the launcher when no Worker is online,
 * `AgentLaunchFields`, and `TerminalLaunchFields`.
 */
export const WorkerSetupPanel: Component<WorkerSetupPanelProps> = (props) => {
  const readWorkerInfo = (id: string) => (props.workerInfo
    ? props.workerInfo(id)
    : workerInfoStore.workerInfo(id))
  const readScope = () => (props.scope
    ? props.scope()
    : currentWorkerTrustScope())

  const caps = () => getCapabilities()
  const localWorker = createLocalWorkerController({
    scope: readScope,
    active: () => caps().localWorker,
  })

  const [hydratingCount, setHydratingCount] = createSignal(0)
  const [syncError, setSyncError] = createSignal<string | null>(null)
  const [cliOpen, setCliOpen] = createSignal(false)

  let disposed = false
  const probedOnlineIds = new Set<string>()
  let lastSyncedLocalId = ''

  onCleanup(() => {
    disposed = true
  })

  // For SSH readiness, probe workerInfo once per online Worker that has no
  // cached info yet so we wait for real sshHostsEnabled before declaring none.
  createEffect(() => {
    if (props.purpose !== 'ssh' || !props.workersLoaded)
      return
    for (const w of props.workers) {
      if (!w.online || readWorkerInfo(w.id) !== null || probedOnlineIds.has(w.id))
        continue
      probedOnlineIds.add(w.id)
      setHydratingCount(c => c + 1)
      void workerInfoStore.fetchWorkerInfo(w.id)
        .catch(() => {})
        .finally(() => {
          if (!disposed)
            setHydratingCount(c => Math.max(0, c - 1))
        })
    }
  })

  const setupState = createMemo(() => deriveWorkerSetupState({
    purpose: props.purpose,
    workers: props.workers,
    workersLoaded: props.workersLoaded,
    gatewayWorkers: props.gatewayWorkers,
    workerInfo: readWorkerInfo,
    hydratingWorkerInfo: hydratingCount() > 0,
    ...(props.awaitingLocalWorker
      ? { awaitingLocalWorker: true }
      : {}),
    capabilities: {
      localWorker: caps().localWorker,
      localSolo: caps().localSolo,
    },
    soloMode: isSoloMode(),
  }))
  const registerState = createMemo(() => {
    const s = setupState()
    return s.kind === 'register'
      ? s
      : undefined
  })

  // When Desktop's local Worker reports connected before the Hub worker list
  // or E2EE workerInfo catches up, trigger one refresh + info probe so a
  // missed event cannot strand the user on a spinner.
  function syncConnectedLocalWorker(workerId: string): void {
    setSyncError(null)
    void Promise.resolve(props.onRefreshWorkers?.())
      .then(() => workerInfoStore.fetchWorkerInfo(workerId))
      .then((info) => {
        if (disposed)
          return
        if (info === null && readWorkerInfo(workerId) === null)
          setSyncError('LeapMux could not read capabilities from the local Worker yet.')
      })
      .catch(() => {
        if (!disposed)
          setSyncError('LeapMux could not reach the local Worker yet.')
      })
  }

  createEffect(() => {
    const st = localWorker.status()
    if (setupState().kind !== 'local-worker') {
      lastSyncedLocalId = ''
      setSyncError(null)
      return
    }
    if (st?.state === 'connected' && st.workerId && st.workerId !== lastSyncedLocalId) {
      lastSyncedLocalId = st.workerId
      syncConnectedLocalWorker(st.workerId)
    }
    else if (st?.state !== 'connected') {
      lastSyncedLocalId = ''
      setSyncError(null)
    }
  })

  const origin = () => hubOrigin()
  const hubHost = () => formatHubHost(origin())
  const authCmd = () => cliAuthLoginCommand(origin())

  async function handleEnableLocalWorker(): Promise<void> {
    props.onLocalWorkerEnableRequested?.()
    const ok = await localWorker.enable()
    if (!ok)
      props.onLocalWorkerEnableFailed?.()
  }

  function handleOpenDesktopSettings(): void {
    if (props.onOpenDesktopSettings) {
      props.onOpenDesktopSettings()
      return
    }
    openPreferences('desktop')
  }

  const leadCopy = () => {
    const state = setupState()
    if (props.purpose === 'ssh') {
      if (state.kind === 'register') {
        switch (state.variant) {
          case 'ssh-disabled':
            return 'None of your online Workers have SSH enabled (ssh_enabled: false).'
          case 'all-offline':
            return 'None of your registered Workers are online right now.'
          case 'no-workers':
            return 'Browsers cannot run ssh directly, and the Hub never stores your SSH keys.'
        }
      }
      return 'A Worker runs ssh for LeapMux so your SSH keys stay off the Hub.'
    }
    if (state.kind === 'register' && state.variant === 'all-offline')
      return 'None of your registered Workers are online. Start a Worker or register another machine to continue.'
    return 'No Worker is online. A Worker runs your tabs and SSH connections.'
  }

  const canActOnLocalWorker = () => {
    const scope = readScope()
    return Boolean(scope?.userId && !scope.signal.aborted)
  }

  const renderRegisterVariantDescription = (variant: WorkerSetupRegisterVariant, offlineNames: string[]) => {
    if (variant === 'all-offline') {
      const namesText = offlineNames.length > 0
        ? `Offline: ${offlineNames.join(', ')}. `
        : ''
      return `${namesText}Start it on its machine (for a CLI Worker, run leapmux daemon worker start; for LeapMux Desktop, open the app and sign in), or register another machine.`
    }
    if (variant === 'ssh-disabled') {
      return 'Restart a Worker with SSH enabled (the default), or register an SSH-capable Worker on a machine that can reach your hosts.'
    }
    if (props.purpose === 'ssh') {
      return 'Install and register a Worker on a machine that can reach your SSH hosts and holds your SSH keys.'
    }
    return 'Install and register a Worker on a machine where you want to run agents, terminals, and browsers. A registered Worker also unlocks SSH hosts it can reach.'
  }

  return (
    <div class={styles.container} data-testid={props.testId ?? 'worker-setup-panel'}>
      <Switch>
        <Match when={setupState().kind === 'loading'}>
          <div class={styles.card} role="status" data-testid="worker-setup-loading">
            <span class={styles.statusRow}>
              <Spinner size="xs" />
              <span>
                {props.purpose === 'ssh'
                  ? 'Checking for SSH-capable Workers...'
                  : 'Loading workers...'}
              </span>
            </span>
          </div>
        </Match>

        <Match when={setupState().kind === 'bundled-offline'}>
          <div class={styles.card} role="status" data-testid="worker-setup-bundled-offline">
            <span class={styles.statusRow}>
              <Spinner size="xs" />
              <span>Waiting for the local Worker to come online...</span>
            </span>
            <p class={styles.hint}>
              LeapMux manages the local Worker automatically in this mode.
            </p>
          </div>
        </Match>

        <Match when={setupState().kind === 'local-worker'}>
          <p class={styles.lead}>{leadCopy()}</p>

          <div class={styles.card} data-testid="worker-setup-desktop-card">
            <div class={styles.cardHeader}>
              <Icon icon={Laptop} size="sm" aria-hidden="true" />
              <span>Run local Worker on this device</span>
            </div>

            <Switch>
              <Match when={localWorker.status() === null}>
                <span class={styles.statusRow} role="status" data-testid="local-worker-setup-checking">
                  <Spinner size="xs" />
                  <span>Checking local Worker status...</span>
                </span>
              </Match>

              <Match when={localWorker.status()?.state === 'starting'}>
                <span class={styles.statusRow} role="status" data-testid="local-worker-setup-starting">
                  <Spinner size="xs" />
                  <span>Starting local Worker...</span>
                </span>
                <p class={styles.hint}>
                  You can close this dialog while startup finishes in the background.
                </p>
              </Match>

              <Match when={localWorker.status()?.state === 'connected'}>
                <span class={styles.statusRow} role="status" data-testid="local-worker-setup-syncing">
                  <Spinner size="xs" />
                  <span>
                    {props.purpose === 'ssh'
                      ? 'Local Worker connected — checking SSH availability...'
                      : 'Local Worker connected — finishing setup...'}
                  </span>
                </span>
                <Show when={syncError()}>
                  {msg => (
                    <>
                      <Alert variant="error" data-testid="local-worker-sync-error">{msg()}</Alert>
                      <div class={styles.actions}>
                        <button
                          type="button"
                          class="outline"
                          data-testid="local-worker-check-again"
                          onClick={() => {
                            const id = localWorker.status()?.workerId
                            if (id)
                              syncConnectedLocalWorker(id)
                          }}
                        >
                          Check again
                        </button>
                      </div>
                    </>
                  )}
                </Show>
              </Match>

              <Match when={localWorker.status()?.state === 'reconnecting'}>
                <span class={styles.statusRow} role="status" data-testid="local-worker-setup-reconnecting">
                  <StatusDot class={styles.statusWarningDot} label="Reconnecting" status="reconnecting" />
                  <span>Local Worker is reconnecting to the Hub...</span>
                </span>
                <Show when={localWorker.status()?.errorMessage}>
                  {msg => <p class={styles.hint}>{msg()}</p>}
                </Show>
              </Match>

              <Match when={localWorker.status()?.state === 'stopping'}>
                <span class={styles.statusRow} role="status" data-testid="local-worker-setup-stopping">
                  <Spinner size="xs" />
                  <span>Local Worker is stopping...</span>
                </span>
              </Match>

              <Match when={localWorker.status()?.state === 'error'}>
                <Alert variant="error" data-testid="local-worker-setup-error">
                  {localWorker.status()?.errorMessage || 'The local Worker did not start.'}
                </Alert>
                <div class={styles.actions}>
                  <button
                    type="button"
                    disabled={localWorker.pending() || !canActOnLocalWorker()}
                    data-testid="worker-setup-enable-local"
                    onClick={() => void handleEnableLocalWorker()}
                  >
                    <Show when={localWorker.pending()}>
                      <Spinner size="xs" />
                    </Show>
                    Retry local Worker
                  </button>
                </div>
              </Match>

              <Match when={localWorker.status()?.state === 'disabled'}>
                <p class={styles.hint} data-testid="local-worker-consent-copy">
                  <Show
                    when={localWorker.enabled()}
                    fallback={(
                      <>
                        {`This registers this computer as a Worker for your account on ${hubHost()}`}
                        {props.purpose === 'ssh'
                          ? ' and uses your local '
                          : '. '}
                        <Show when={props.purpose === 'ssh'}>
                          <code class={styles.inlineCode}>~/.ssh/config</code>
                          {' and keys. Agents and terminals can also run here. '}
                        </Show>
                        {'LeapMux starts it each time you sign in to this Hub. Turn it off anytime in '}
                        <button
                          type="button"
                          class={styles.linkButton}
                          data-testid="worker-setup-desktop-prefs-link"
                          onClick={handleOpenDesktopSettings}
                        >
                          Preferences → Desktop
                        </button>
                        .
                      </>
                    )}
                  >
                    The local Worker is turned on for this account but is not running right now.
                  </Show>
                </p>
                <div class={styles.actions}>
                  <button
                    type="button"
                    disabled={localWorker.pending() || !canActOnLocalWorker()}
                    data-testid="worker-setup-enable-local"
                    onClick={() => void handleEnableLocalWorker()}
                  >
                    <Show when={localWorker.pending()}>
                      <Spinner size="xs" />
                    </Show>
                    {localWorker.enabled()
                      ? 'Start local Worker'
                      : 'Run local Worker on this device'}
                  </button>
                </div>
              </Match>
            </Switch>

            <Show when={localWorker.error()}>
              {msg => <div class={errorText} role="alert" data-testid="worker-setup-local-error">{msg()}</div>}
            </Show>
          </div>

          <Show when={props.competingGateway && props.onUseCompetingGateway}>
            <div class={styles.competingRow} role="status" data-testid="worker-setup-competing-gateway">
              <span>{`${props.competingGateway!.name} came online while your local Worker is starting.`}</span>
              <button
                type="button"
                class={`outline ${styles.compactButton}`}
                data-testid="worker-setup-use-competing-gateway"
                onClick={() => props.onUseCompetingGateway!(props.competingGateway!)}
              >
                {`Use ${props.competingGateway!.name} instead`}
              </button>
            </div>
          </Show>

          <Show when={props.onRegisterWorker}>
            <div class={styles.altRow}>
              <span class={styles.hint}>
                {props.purpose === 'ssh'
                  ? 'Want SSH to run on another machine?'
                  : 'Want to use another machine?'}
              </span>
              <button
                type="button"
                class={`outline ${styles.compactButton}`}
                data-testid="worker-setup-register-worker"
                onClick={() => props.onRegisterWorker!()}
              >
                <Icon icon={Server} size="xs" />
                <span>Register another machine...</span>
              </button>
            </div>
          </Show>
        </Match>

        <Match when={registerState()}>
          {regState => (
            <>
              <p class={styles.lead}>{leadCopy()}</p>

              <div class={styles.card} data-testid="worker-setup-web-card">
                <div class={styles.cardHeader}>
                  <Icon icon={Server} size="sm" aria-hidden="true" />
                  <span>
                    {props.purpose === 'ssh'
                      ? 'Register an SSH-capable Worker'
                      : 'Register a Worker'}
                  </span>
                </div>
                <p class={styles.hint}>
                  {renderRegisterVariantDescription(regState().variant, regState().offlineWorkerNames)}
                </p>
                <Show when={props.onRegisterWorker}>
                  <div class={styles.actions}>
                    <button
                      type="button"
                      data-testid="worker-setup-register-worker"
                      onClick={() => props.onRegisterWorker!()}
                    >
                      {regState().variant === 'all-offline'
                        ? 'Register another worker...'
                        : 'Register a worker...'}
                    </button>
                  </div>
                </Show>
              </div>

              <Show when={props.purpose === 'ssh'}>
                <div class={styles.disclosure}>
                  <button
                    type="button"
                    class={styles.disclosureToggle}
                    aria-expanded={cliOpen()}
                    data-testid="ssh-cli-disclosure"
                    onClick={() => setCliOpen(open => !open)}
                  >
                    <Icon
                      icon={cliOpen()
                        ? ChevronDown
                        : ChevronRight}
                      size="xs"
                    />
                    <span>Or bridge a single host from the CLI</span>
                  </button>
                  <Show when={cliOpen()}>
                    <div class={styles.disclosureBody} data-testid="ssh-cli-instructions">
                      <p class={styles.hint}>
                        Sign in on a machine that has your SSH config and keys, then keep the bridge terminal open:
                      </p>
                      <Show when={authCmd()}>
                        {cmd => (
                          <CopyableCliLine
                            command={cmd()}
                            tooltip="Copy the CLI sign-in command"
                            testId="ssh-cli-auth-command"
                            copyTestId="copy-ssh-cli-auth"
                          />
                        )}
                      </Show>
                      <CopyableCliLine
                        command="leapmux ssh bridge <host>"
                        tooltip="Copy the SSH bridge command"
                        testId="ssh-cli-bridge-command"
                        copyTestId="copy-ssh-cli-bridge"
                      />
                    </div>
                  </Show>
                </div>
              </Show>

              <p class={styles.hint}>
                Using LeapMux Desktop? You can also enable its built-in local Worker from the desktop app.
              </p>
            </>
          )}
        </Match>
      </Switch>
    </div>
  )
}

export interface LocalWorkerOfferProps {
  scope?: () => WorkerTrustScope | undefined
}

/**
 * Compact inline offer shown at the top of Desktop Distributed
 * `RegisterWorkerDialog` while the built-in local Worker is inactive, helping
 * users avoid registering their own laptop as a second unmanaged daemon.
 */
export const LocalWorkerOffer: Component<LocalWorkerOfferProps> = (props) => {
  const readScope = () => (props.scope
    ? props.scope()
    : currentWorkerTrustScope())
  const caps = () => getCapabilities()
  const localWorker = createLocalWorkerController({
    scope: readScope,
    active: () => caps().localWorker,
  })
  // Keep the offer mounted if the user triggered startup from this dialog so
  // live starting/connected/error progress stays visible instead of vanishing.
  const [activatedHere, setActivatedHere] = createSignal(false)

  const visible = () => {
    if (!caps().localWorker)
      return false
    if (activatedHere())
      return true
    const st = localWorker.status()
    return st !== null && !st.enabled
  }

  const canEnable = () => {
    const scope = readScope()
    return Boolean(scope?.userId && !scope.signal.aborted)
  }

  const hubHost = () => formatHubHost(hubOrigin())
  const offerError = () => {
    if (localWorker.error())
      return localWorker.error()
    const st = localWorker.status()
    if (st?.state === 'error')
      return st.errorMessage || 'The local Worker did not start.'
    return null
  }

  async function handleEnable(): Promise<void> {
    setActivatedHere(true)
    await localWorker.enable()
  }

  return (
    <Show when={visible()}>
      <div class={styles.container} data-testid="register-worker-local-offer">
        <div class={styles.localOffer}>
          <div class={styles.localOfferText}>
            <div class={styles.localOfferTitle}>
              <Icon icon={Laptop} size="xs" aria-hidden="true" />
              <span>Use this computer instead?</span>
            </div>
            <p class={styles.hint}>
              {`Run LeapMux Desktop's built-in local Worker on ${hubHost()} — no manual registration or second daemon needed.`}
            </p>
          </div>

          <div class={styles.localOfferAction}>
            <Switch>
              <Match when={localWorker.status()?.state === 'starting'}>
                <span class={styles.statusRow} role="status" data-testid="register-local-offer-starting">
                  <Spinner size="xs" />
                  <span>Starting...</span>
                </span>
              </Match>
              <Match when={localWorker.status()?.state === 'connected'}>
                <span class={styles.statusRow} role="status" data-testid="register-local-offer-connected">
                  <StatusDot class={styles.statusConnectedDot} label="Connected" status="connected" />
                  <span>Local Worker running</span>
                </span>
              </Match>
              <Match when={true}>
                <button
                  type="button"
                  disabled={localWorker.pending() || !canEnable()}
                  data-testid="register-local-offer-enable"
                  onClick={() => void handleEnable()}
                >
                  <Show when={localWorker.pending()}>
                    <Spinner size="xs" />
                  </Show>
                  {localWorker.status()?.state === 'error'
                    ? 'Retry local Worker'
                    : 'Run local Worker'}
                </button>
              </Match>
            </Switch>
          </div>
        </div>

        <Show when={offerError()}>
          {msg => <div class={errorText} role="alert" data-testid="register-local-offer-error">{msg()}</div>}
        </Show>

        <div class={styles.dividerLabel}>
          <span>Or register another machine</span>
        </div>
      </div>
    </Show>
  )
}
