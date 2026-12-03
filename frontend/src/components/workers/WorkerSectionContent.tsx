import type { Component } from 'solid-js'
import type { AddTunnelTarget } from './AddTunnelDialog'
import type { SshHostActions } from './sshHostActions'
import type { TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import ArrowBigRightDash from 'lucide-solid/icons/arrow-big-right-dash'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ChevronsLeftRightEllipsis from 'lucide-solid/icons/chevrons-left-right-ellipsis'
import Plus from 'lucide-solid/icons/plus'
import Terminal from 'lucide-solid/icons/terminal'
import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import * as shared from '~/components/tree/sharedTree.css'
import { actionSlot, actionSlotResting, sidebarActions } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { useAuth } from '~/context/AuthContext'
import { useTabTunnels } from '~/context/TabTunnelContext'
import { useTunnel } from '~/context/TunnelContext'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createTrustScopedConfirm } from '~/hooks/createTrustScopedConfirm'
import { createTrustScopeGuard } from '~/hooks/createTrustScopeGuard'
import { formatErrorMessage } from '~/lib/errors'
import { formatHostPort } from '~/lib/ipAddress'
import {
  buildSshHostByWorkerId,
  deriveSshGatewayWorkers,
  hasMultipleSshGateways,
  isCurrentLocalWorker,
  managedSshHostKey,
  resolveGatewayName,
} from '~/lib/sshGateways'
import { errorText } from '~/styles/shared.css'
import {
  formatSshProgress,
  formatSshTargetSummary,
  isSshAuthRequired,
  isSshHostKeyError,
  isSshInProgress,
  sshHostDisplayName,
} from './sshHostFormat'
import { TabTunnelRows } from './TabTunnelRows'
import { TunnelRow } from './TunnelRow'
import { verifyWorkerKey, WorkerKeyPinMissingError } from './verifyWorkerKey'
import { WorkerContextMenu } from './WorkerContextMenu'
import * as styles from './workerSection.css'

export interface WorkerSectionContentProps {
  workers: Worker[]
  workersLoaded?: boolean
  sshHosts?: ManagedSshHost[]
  workerInfo: (id: string) => WorkerInfo | null
  onAddTunnel: (target: AddTunnelTarget) => void
  onDeregister: (worker: Worker) => void
  onRegisterWorker?: () => void
  sshHostActions?: SshHostActions | undefined
}

/**
 * Whether a Worker is connected to the Hub, as the Hub's Worker list reports
 * it. The list refreshes when a Worker comes online or goes offline. The dot
 * follows this presence, not the browser's channels: a channel opens only when
 * something uses the Worker, so an online Worker can have no open channel.
 */
type WorkerPresence = 'connected' | 'disconnected'

const statusClass: Record<WorkerPresence, string> = {
  connected: styles.statusConnected,
  disconnected: styles.statusDisconnected,
}

/** What the dot's colour means. The dot has no other way to say it. */
const statusLabel: Record<WorkerPresence, string> = {
  connected: 'Connected',
  disconnected: 'Disconnected',
}

type DeleteSelection = { kind: 'one', tunnel: TunnelInfo } | { kind: 'all', workerId: string }
interface TunnelReview {
  id: string
  scope: WorkerTrustScope
}

function formatSshSubtitle(host: SshHost, canInteractiveSignIn: boolean): {
  text: string
  tone: 'muted' | 'warning' | 'error'
  showVerifyKey: boolean
  showSignIn: boolean
} {
  const status = host.status
  const state = status?.state
  if (isSshInProgress(host)) {
    return {
      text: formatSshProgress(host),
      tone: 'muted',
      showVerifyKey: false,
      showSignIn: false,
    }
  }
  if (isSshAuthRequired(host)) {
    if (canInteractiveSignIn) {
      return {
        text: 'Sign-in required',
        tone: 'warning',
        showVerifyKey: false,
        showSignIn: true,
      }
    }
    return {
      text: status?.errorMessage || 'Sign-in required',
      tone: state === SshHostState.ERROR
        ? 'error'
        : 'warning',
      showVerifyKey: false,
      showSignIn: false,
    }
  }
  if (state === SshHostState.ERROR) {
    if (status?.errorCode === SshErrorCode.HOST_KEY_UNKNOWN) {
      return {
        text: 'Unknown host key',
        tone: 'warning',
        showVerifyKey: true,
        showSignIn: false,
      }
    }
    if (status?.errorCode === SshErrorCode.HOST_KEY_CHANGED) {
      return {
        text: 'Host key changed',
        tone: 'error',
        showVerifyKey: true,
        showSignIn: false,
      }
    }
    return {
      text: status?.errorMessage || 'SSH connection error',
      tone: 'error',
      showVerifyKey: false,
      showSignIn: false,
    }
  }
  if (state === SshHostState.CONNECTED) {
    return {
      text: formatSshTargetSummary(host),
      tone: 'muted',
      showVerifyKey: false,
      showSignIn: false,
    }
  }
  return {
    text: 'SSH disconnected',
    tone: 'muted',
    showVerifyKey: false,
    showSignIn: false,
  }
}

const SshConnectingSpinner: Component = () => (
  <span
    class={`${actionSlotResting} ${styles.sshSpinnerSlot}`}
    role="status"
    aria-label="Connecting"
    data-status="connecting"
  >
    <Spinner size="xs" />
  </span>
)

function sshHostDotState(state: SshHostState | undefined): {
  className: string
  label: string
  status: string
} {
  if (state === SshHostState.CONNECTED)
    return { className: styles.statusConnected, label: 'Connected', status: 'connected' }
  if (state === SshHostState.ERROR)
    return { className: styles.statusWarning, label: 'Error', status: 'error' }
  return { className: styles.statusDisconnected, label: 'Disconnected', status: 'disconnected' }
}

/**
 * The config of the tunnel that replaces a stopped one: the same Worker, the
 * same kind, and the same addresses. The explicit pick keeps the row's `id`
 * and `keyMismatch` out of the create.
 */
function replacementConfig(worker: Worker, stopped: TunnelInfo): TunnelConfig {
  const { type, targetAddr, targetPort, bindAddr, bindPort } = stopped
  return {
    workerId: worker.id,
    type,
    targetAddr,
    targetPort,
    bindAddr,
    bindPort,
  }
}

export const WorkerSectionContent: Component<WorkerSectionContentProps> = (props) => {
  const auth = useAuth()
  const registry = useWorkerRegistry()
  const isWorkersLoaded = () => props.workersLoaded ?? registry?.loaded() ?? true
  // Only shown when the section itself has no rows yet: while Desktop's local
  // Worker is starting (or connected and awaiting the first Hub list update),
  // show a compact progress line instead of "No workers".
  const localWorkerStarting = () => {
    if (!getCapabilities().localWorker)
      return false
    const st = platformBridge.localWorkerStatus()
    return st?.state === 'starting' || st?.state === 'connected'
  }
  // The desktop tunnels. The shell mounts this store in the browser too, where
  // it lists no tunnel.
  const tunnel = useTunnel()
  // The tunnels that processes in tabs opened, in the browser and the desktop
  // app alike.
  const tabTunnels = useTabTunnels()
  const [collapsedIds, setCollapsedIds] = createSignal<Set<string>>(new Set())
  const deletion = createTrustScopedConfirm<DeleteSelection>({
    run: async (target) => {
      if (target.kind === 'one')
        await tunnel.remove(target.tunnel.id, target.scope)
      else
        await tunnel.removeAllForWorker(target.workerId, target.scope)
    },
    errorFallback: 'Could not delete the desktop tunnels. Try again.',
  })
  const [review, setReview] = createSignal<TunnelReview | null>(null)
  const [verifyError, setVerifyError] = createSignal<(TunnelReview & { message: string }) | null>(null)
  const scopeGuard = createTrustScopeGuard()
  const identityIsLive = scopeGuard.isLive
  let reviewLifetime: AbortController | undefined
  onCleanup(() => reviewLifetime?.abort())

  // Join saved SSH hosts onto their linked Workers by `workerId` so an SSH-backed
  // Worker renders as ONE unified row with zero duplicates.
  const sshHostByWorkerId = createMemo(() => buildSshHostByWorkerId(props.sshHosts ?? []))

  const showGatewayLabel = createMemo(() =>
    hasMultipleSshGateways(
      deriveSshGatewayWorkers(props.workers, props.workerInfo).map(gw => gw.id),
      props.sshHosts ?? [],
    ),
  )

  const gatewayNameFor = (gatewayWorkerId: string): string =>
    resolveGatewayName(gatewayWorkerId, props.workerInfo)

  const isLocalGatewayFor = (gatewayWorkerId: string): boolean =>
    isCurrentLocalWorker(props.workers, gatewayWorkerId)

  // Only the winning `(gatewayWorkerId, host.id)` entry attached to each
  // visible Worker row is excluded from `unlinkedSshHosts`, so a second
  // gateway's saved SSH host for the same `workerId` remains visible and
  // manageable.
  const attachedHostKeys = createMemo(() => {
    const keys = new Set<string>()
    const byWorker = sshHostByWorkerId()
    for (const worker of props.workers) {
      const winner = byWorker.get(worker.id)
      if (winner)
        keys.add(managedSshHostKey(winner.gatewayWorkerId, winner.host.id))
    }
    return keys
  })

  const unlinkedSshHosts = createMemo(() => {
    const attached = attachedHostKeys()
    return (props.sshHosts ?? []).filter(
      entry => !attached.has(managedSshHostKey(entry.gatewayWorkerId, entry.host.id)),
    )
  })

  const unlinkedHostByKey = createMemo(() => {
    const byKey = new Map<string, ManagedSshHost>()
    for (const entry of unlinkedSshHosts())
      byKey.set(managedSshHostKey(entry.gatewayWorkerId, entry.host.id), entry)
    return byKey
  })

  const unlinkedHostKeys = createMemo(
    () => unlinkedSshHosts().map(entry => managedSshHostKey(entry.gatewayWorkerId, entry.host.id)),
    [],
    {
      equals: (prev, next) => prev.length === next.length && prev.every((key, i) => key === next[i]),
    },
  )

  /** Whether the list still holds the desktop tunnel `id`, stopped by a key mismatch. */
  function isStillMismatched(id: string): boolean {
    return tunnel.tunnels().some(row => row.id === id && row.keyMismatch)
  }

  createEffect(() => {
    const activeReview = review()
    if (activeReview && (!identityIsLive(activeReview.scope) || !isStillMismatched(activeReview.id))) {
      reviewLifetime?.abort()
      setReview(null)
    }
    const failure = verifyError()
    if (failure && !identityIsLive(failure.scope))
      setVerifyError(null)
  })

  function isExpanded(id: string): boolean {
    return !collapsedIds().has(id)
  }

  function toggleExpanded(id: string) {
    setCollapsedIds((prev) => {
      const next = new Set(prev)
      if (next.has(id))
        next.delete(id)
      else
        next.add(id)
      return next
    })
  }

  function tunnelLabel(t: TunnelInfo): string {
    const bind = formatHostPort(t.bindAddr, t.bindPort)
    return t.type === 'socks5'
      ? `SOCKS5 ${bind}`
      : `${bind} \u2192 ${formatHostPort(t.targetAddr, t.targetPort)}`
  }

  async function verify(worker: Worker, stopped: TunnelInfo): Promise<void> {
    const scope = auth.workerTrustScope()
    if (!scope.userId || !identityIsLive(scope) || review())
      return
    const verification = { id: stopped.id, scope }
    reviewLifetime?.abort()
    const lifetime = new AbortController()
    reviewLifetime = lifetime
    setReview(verification)
    setVerifyError(null)
    try {
      const approval = await verifyWorkerKey(worker.id, scope, lifetime.signal)
      if (!identityIsLive(scope) || !isStillMismatched(stopped.id))
        return
      props.onAddTunnel({
        worker,
        scope,
        replacement: {
          config: replacementConfig(worker, stopped),
          approval,
        },
      })
    }
    catch (err) {
      if (err instanceof WorkerKeyPinMissingError && identityIsLive(scope) && isStillMismatched(stopped.id)) {
        props.onAddTunnel({
          worker,
          scope,
          replacement: {
            config: replacementConfig(worker, stopped),
            firstContactRequired: true,
          },
        })
        return
      }
      if (identityIsLive(scope) && isStillMismatched(stopped.id)) {
        setVerifyError({
          ...verification,
          message: formatErrorMessage(err, 'Could not verify the Worker key.'),
        })
      }
    }
    finally {
      if (reviewLifetime === lifetime)
        reviewLifetime = undefined
      if (!scopeGuard.disposed() && review() === verification)
        setReview(null)
    }
  }

  function renderSshSubtitle(getEntry: () => ManagedSshHost) {
    const info = createMemo(() => {
      const entry = getEntry()
      const canInteractiveSignIn = getCapabilities().sshInteractiveAuth && isLocalGatewayFor(entry.gatewayWorkerId)
      return formatSshSubtitle(entry.host, canInteractiveSignIn)
    })
    const toneClass = () => (info().tone === 'warning'
      ? styles.sshSubtitleWarning
      : info().tone === 'error'
        ? styles.sshSubtitleError
        : '')
    return (
      <>
        <div class={styles.sshSubtitle} data-testid="ssh-host-subtitle">
          <span class={`${styles.sshSubtitleText} ${toneClass()}`} data-testid="ssh-host-stage">
            {info().text}
          </span>
          <Show when={info().showVerifyKey}>
            <button
              type="button"
              class={`outline ${styles.sshInlineAction}`}
              data-testid="ssh-verify-key"
              onClick={(e) => {
                e.stopPropagation()
                props.sshHostActions?.onVerifyKey(getEntry())
              }}
            >
              Verify key
            </button>
          </Show>
          <Show when={info().showSignIn}>
            <button
              type="button"
              class={`outline ${styles.sshInlineAction}`}
              data-testid="ssh-sign-in"
              onClick={(e) => {
                e.stopPropagation()
                props.sshHostActions?.onConnect(getEntry())
              }}
            >
              Sign in
            </button>
          </Show>
        </div>
        <Show when={showGatewayLabel()}>
          <div class={styles.sshSubtitle} data-testid="ssh-host-gateway">
            <span class={styles.sshSubtitleText}>
              {`via ${gatewayNameFor(getEntry().gatewayWorkerId)}`}
            </span>
          </div>
        </Show>
      </>
    )
  }

  return (
    <div class={styles.workerItems} data-testid="worker-list">
      <Show
        when={props.workers.length > 0 || unlinkedSshHosts().length > 0}
        fallback={(
          <Show
            when={!localWorkerStarting()}
            fallback={(
              <div class={styles.emptyStarting} role="status" data-testid="worker-list-local-starting">
                <Spinner size="xs" />
                <span>Starting local Worker...</span>
              </div>
            )}
          >
            <div class={styles.emptyWrap} data-testid="worker-list-empty">
              <div class={styles.emptyLabel}>
                {isWorkersLoaded()
                  ? 'No workers'
                  : 'Loading workers...'}
              </div>
              <Show when={isWorkersLoaded() && (props.onRegisterWorker || props.sshHostActions)}>
                <div class={styles.emptyActions}>
                  <Show when={props.onRegisterWorker}>
                    {onRegister => (
                      <button
                        type="button"
                        class={`outline ${styles.emptyActionButton}`}
                        data-testid="worker-empty-register"
                        onClick={() => onRegister()()}
                      >
                        <Icon icon={Plus} size="xs" />
                        <span>Register worker</span>
                      </button>
                    )}
                  </Show>
                  <Show when={props.sshHostActions}>
                    {actions => (
                      <button
                        type="button"
                        class={`outline ${styles.emptyActionButton}`}
                        data-testid="worker-empty-connect-ssh"
                        onClick={() => actions().onOpenConnect()}
                      >
                        <Icon icon={Terminal} size="xs" />
                        <span>Connect SSH</span>
                      </button>
                    )}
                  </Show>
                </div>
              </Show>
            </div>
          </Show>
        )}
      >
        <For each={props.workers}>
          {(worker) => {
            const workerTunnels = () => tunnel.tunnelsForWorker(worker.id)
            const linkedSsh = () => sshHostByWorkerId().get(worker.id)
            const workerName = createMemo(() =>
              linkedSsh()?.host.config?.displayName
              || props.workerInfo(worker.id)?.name
              || linkedSsh()?.host.config?.target
              || '\u2014',
            )
            const status = (): WorkerPresence => (worker.online
              ? 'connected'
              : 'disconnected')
            const sshBusy = () => {
              const ssh = linkedSsh()
              return ssh !== undefined && isSshInProgress(ssh.host)
            }
            const sshWarning = () => {
              const ssh = linkedSsh()
              return ssh !== undefined && ssh.host.status?.state === SshHostState.ERROR && isSshHostKeyError(ssh.host)
            }
            // The row element, for its right-click / long-press menu.
            const [rowEl, setRowEl] = createContextMenuAnchor()
            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="worker-row"
                  data-ssh-host-id={linkedSsh()?.host.id}
                  onClick={() => toggleExpanded(worker.id)}
                >
                  <ChevronRight
                    size={14}
                    class={`${shared.chevron} ${isExpanded(worker.id)
                      ? shared.chevronExpanded
                      : ''}`}
                  />
                  <ClippedText
                    text={workerName()}
                    class={listStyles.itemTitle}
                    testId="worker-name"
                  />
                  <Show when={linkedSsh()}>
                    <span class={styles.sshBadge} data-testid="worker-ssh-badge">SSH</span>
                  </Show>
                  <div class={sidebarActions}>
                    {/* The dot and the three-dot trigger share one cell: the
                        dot rests at the row's right edge and the trigger takes
                        its place on hover, so the row's width never shifts. */}
                    <div class={actionSlot}>
                      <Show
                        when={sshBusy()}
                        fallback={(
                          /* No tooltip: `actionSlotResting` is `pointer-events:
                             none`, so a hover on this dot never reaches it. The
                             accessible name carries the state instead. */
                          <StatusDot
                            class={`${actionSlotResting} ${sshWarning()
                              ? styles.statusWarning
                              : statusClass[status()]}`}
                            label={sshWarning()
                              ? 'Host key verification required'
                              : statusLabel[status()]}
                            status={sshWarning()
                              ? 'warning'
                              : status()}
                          />
                        )}
                      >
                        <SshConnectingSpinner />
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        workerReference={`Worker ${props.workerInfo(worker.id)?.name || worker.id}`}
                        worker={{
                          info: props.workerInfo(worker.id),
                          autoRegistered: worker.autoRegistered,
                          online: worker.online,
                          hasTunnels: workerTunnels().length > 0,
                          onAddTunnel: () => {
                            const scope = auth.workerTrustScope()
                            if (scope.userId && identityIsLive(scope))
                              props.onAddTunnel({ worker, scope })
                          },
                          onDeleteAllTunnels: () => deletion.open({ kind: 'all', workerId: worker.id }),
                          onDeregister: () => props.onDeregister(worker),
                        }}
                        sshHost={linkedSsh()}
                        isLocalGateway={linkedSsh()
                          ? isLocalGatewayFor(linkedSsh()!.gatewayWorkerId)
                          : false}
                        gatewayName={showGatewayLabel() && linkedSsh()
                          ? gatewayNameFor(linkedSsh()!.gatewayWorkerId)
                          : undefined}
                        sshActions={props.sshHostActions}
                      />
                    </div>
                  </div>
                </div>
                <Show when={linkedSsh()}>
                  {entry => renderSshSubtitle(entry)}
                </Show>
                <div class={`${shared.childrenWrapper} ${isExpanded(worker.id)
                  ? shared.childrenWrapperExpanded
                  : ''}`}
                >
                  <div class={shared.childrenInner}>
                    <For each={workerTunnels()}>
                      {t => (
                        <>
                          <TunnelRow
                            icon={t.type === 'socks5'
                              ? <ChevronsLeftRightEllipsis size={14} class={styles.tunnelIcon} />
                              : <ArrowBigRightDash size={14} class={styles.tunnelIcon} />}
                            label={tunnelLabel(t)}
                            menuLabel="Delete..."
                            onSelect={() => deletion.open({ kind: 'one', tunnel: t })}
                          />
                          {/* A stopped row keeps its place in the list so the
                              mismatch that stopped it stays recoverable: the
                              reason, both fingerprints, and the two ways out. */}
                          <Show when={t.keyMismatch}>
                            {mismatch => (
                              <div class={styles.tunnelStopped} data-testid="tunnel-stopped">
                                <div class={styles.tunnelStoppedReason} data-testid="tunnel-stopped-reason">
                                  Stopped. The Hub reported a different Worker key.
                                </div>
                                <div class={styles.tunnelFingerprints}>
                                  <div>
                                    <strong>Expected</strong>
                                    {' '}
                                    <code data-testid="tunnel-expected-fingerprint">{mismatch().expectedFingerprint}</code>
                                  </div>
                                  <div>
                                    <strong>Presented</strong>
                                    {' '}
                                    <code data-testid="tunnel-presented-fingerprint">{mismatch().presentedFingerprint}</code>
                                  </div>
                                </div>
                                <Show when={verifyError()?.id === t.id && verifyError()?.message}>
                                  {message => (
                                    <div class={errorText} role="alert" data-testid="tunnel-verify-error">{message()}</div>
                                  )}
                                </Show>
                                <div>Compare the presented fingerprint with the one the Worker logs when it starts.</div>
                                <div class={styles.tunnelStoppedActions}>
                                  <button
                                    type="button"
                                    class="outline"
                                    disabled={review() !== null}
                                    onClick={() => void verify(worker, t)}
                                    data-testid="tunnel-verify-key"
                                  >
                                    <Show when={review()?.id === t.id}><Spinner /></Show>
                                    Verify Worker key
                                  </button>
                                  <button
                                    type="button"
                                    class="outline"
                                    data-variant="danger"
                                    onClick={() => deletion.open({ kind: 'one', tunnel: t })}
                                    data-testid="tunnel-remove"
                                  >
                                    Remove
                                  </button>
                                </div>
                              </div>
                            )}
                          </Show>
                        </>
                      )}
                    </For>
                    {/* A tab tunnel shows under the Worker that it reaches,
                        after the desktop tunnels of that Worker. */}
                    <TabTunnelRows
                      tunnels={tabTunnels.sessionsForTarget(worker.id)}
                      label={tabTunnels.label}
                      onStop={tabTunnels.stop}
                    />
                  </div>
                </div>
              </>
            )
          }}
        </For>

        <For each={unlinkedHostKeys()}>
          {(hostKey) => {
            const currentEntry = createMemo(() => unlinkedHostByKey().get(hostKey))
            // Keep the last known entry for the single transaction frame in which a
            // removed key is being torn down so downstream memos never see undefined.
            const entry = createMemo<ManagedSshHost>(prev => currentEntry() ?? prev!, untrack(currentEntry)!)
            const label = () => sshHostDisplayName(entry().host)
            const inProgress = () => isSshInProgress(entry().host)
            const dot = createMemo(() => sshHostDotState(entry().host.status?.state))
            const [rowEl, setRowEl] = createContextMenuAnchor()

            const handleRowClick = () => {
              const current = entry()
              if (isSshInProgress(current.host))
                return
              const state = current.host.status?.state
              if (state === SshHostState.ERROR && isSshHostKeyError(current.host)) {
                props.sshHostActions?.onVerifyKey(current)
                return
              }
              if (state !== SshHostState.CONNECTED)
                props.sshHostActions?.onConnect(current)
            }

            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="ssh-host-row"
                  data-ssh-host-id={entry().host.id}
                  onClick={handleRowClick}
                >
                  <span
                    class={styles.chevronSpacer}
                    aria-hidden="true"
                    data-testid="ssh-host-chevron-spacer"
                  />
                  <ClippedText
                    text={label()}
                    class={listStyles.itemTitle}
                    testId="ssh-host-name"
                  />
                  <span class={styles.sshBadge} data-testid="worker-ssh-badge">SSH</span>
                  <div class={sidebarActions}>
                    <div class={actionSlot}>
                      <Show
                        when={inProgress()}
                        fallback={(
                          <StatusDot
                            class={`${actionSlotResting} ${dot().className}`}
                            label={dot().label}
                            status={dot().status}
                          />
                        )}
                      >
                        <SshConnectingSpinner />
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        sshHost={entry()}
                        isLocalGateway={isLocalGatewayFor(entry().gatewayWorkerId)}
                        gatewayName={showGatewayLabel()
                          ? gatewayNameFor(entry().gatewayWorkerId)
                          : undefined}
                        sshActions={props.sshHostActions}
                      />
                    </div>
                  </div>
                </div>
                {renderSshSubtitle(entry)}
              </>
            )
          }}
        </For>
      </Show>

      <Show when={deletion.target()} keyed>
        {target => (
          <ConfirmDialog
            title={target.kind === 'one'
              ? 'Delete tunnel'
              : 'Delete all desktop tunnels'}
            danger
            busy={deletion.busy()}
            confirmLabel={target.kind === 'one'
              ? 'Delete'
              : 'Delete all'}
            confirmTestId={target.kind === 'one'
              ? 'confirm-delete-tunnel'
              : 'confirm-delete-all-tunnels'}
            onConfirm={() => void deletion.confirm(target)}
            onCancel={() => deletion.close(target)}
          >
            <p>
              {target.kind === 'one'
                ? 'Delete tunnel '
                : 'Delete all desktop tunnels for Worker '}
              <strong>
                {target.kind === 'one'
                  ? tunnelLabel(target.tunnel)
                  : props.workerInfo(target.workerId)?.name ?? target.workerId}
              </strong>
              ?
            </p>
            <Show when={deletion.error()}>
              <p class={errorText} role="alert" data-testid="tunnel-delete-error">{deletion.error()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </div>
  )
}
