import type { Component } from 'solid-js'
import type { AddTunnelTarget } from './AddTunnelDialog'
import type { TunnelConfig, TunnelInfo } from '~/api/platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { ChannelStatus } from '~/stores/workerChannelStatus.store'
import ArrowBigRightDash from 'lucide-solid/icons/arrow-big-right-dash'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ChevronsLeftRightEllipsis from 'lucide-solid/icons/chevrons-left-right-ellipsis'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import * as shared from '~/components/tree/sharedTree.css'
import { actionSlot, actionSlotResting, sidebarActions } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { useAuth } from '~/context/AuthContext'
import { useTabTunnels } from '~/context/TabTunnelContext'
import { useTunnel } from '~/context/TunnelContext'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { createTrustScopedConfirm } from '~/hooks/createTrustScopedConfirm'
import { createTrustScopeGuard } from '~/hooks/createTrustScopeGuard'
import { formatErrorMessage } from '~/lib/errors'
import { formatHostPort } from '~/lib/ipAddress'
import { errorText } from '~/styles/shared.css'
import { TabTunnelRows } from './TabTunnelRows'
import { TunnelRow } from './TunnelRow'
import { verifyWorkerKey, WorkerKeyPinMissingError } from './verifyWorkerKey'
import { formatSshTargetSummary, WorkerContextMenu } from './WorkerContextMenu'
import * as styles from './workerSection.css'

export interface WorkerSectionContentProps {
  workers: Worker[]
  sshHosts?: SshHost[]
  workerInfo: (id: string) => WorkerInfo | null
  channelStatus: (id: string) => ChannelStatus
  onAddTunnel: (target: AddTunnelTarget) => void
  onDeregister: (worker: Worker) => void
  onConnectSshHost?: (host: SshHost) => void
  onDisconnectSshHost?: (host: SshHost) => void
  onEditSshHost?: (host: SshHost) => void
  onRemoveSshHost?: (host: SshHost) => void
  onVerifySshHostKey?: (host: SshHost) => void
}

const statusClass: Record<ChannelStatus, string> = {
  connected: styles.statusConnected,
  disconnected: styles.statusDisconnected,
}

/** What the dot's colour means. The dot has no other way to say it. */
const statusLabel: Record<ChannelStatus, string> = {
  connected: 'Connected',
  disconnected: 'Disconnected',
}

type DeleteSelection = { kind: 'one', tunnel: TunnelInfo } | { kind: 'all', workerId: string }
interface TunnelReview {
  id: string
  scope: WorkerTrustScope
}

function isSshHostKeyError(host: SshHost): boolean {
  const code = host.status?.errorCode
  return code === SshErrorCode.HOST_KEY_UNKNOWN || code === SshErrorCode.HOST_KEY_CHANGED
}

function isSshInProgress(host: SshHost): boolean {
  const state = host.status?.state
  return state === SshHostState.CONNECTING || state === SshHostState.RECONNECTING
}

function formatSshSubtitle(host: SshHost): {
  text: string
  tone: 'muted' | 'warning' | 'error'
  showVerifyKey: boolean
} {
  const status = host.status
  const state = status?.state
  if (state === SshHostState.CONNECTING || state === SshHostState.RECONNECTING) {
    const base = status?.stageDetail || status?.stage || (state === SshHostState.RECONNECTING
      ? 'Reconnecting...'
      : 'Connecting...')
    const text = status && status.progressPercent > 0 && status.progressPercent < 100 && !base.includes('%')
      ? `${base} (${status.progressPercent}%)`
      : base
    return { text, tone: 'muted', showVerifyKey: false }
  }
  if (state === SshHostState.ERROR) {
    if (status?.errorCode === SshErrorCode.HOST_KEY_UNKNOWN)
      return { text: 'Unknown host key', tone: 'warning', showVerifyKey: true }
    if (status?.errorCode === SshErrorCode.HOST_KEY_CHANGED)
      return { text: 'Host key changed', tone: 'error', showVerifyKey: true }
    return { text: status?.errorMessage || 'SSH connection error', tone: 'error', showVerifyKey: false }
  }
  if (state === SshHostState.CONNECTED) {
    return {
      text: formatSshTargetSummary(host),
      tone: 'muted',
      showVerifyKey: false,
    }
  }
  return { text: 'SSH disconnected', tone: 'muted', showVerifyKey: false }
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
  const sshHostByWorkerId = createMemo(() => {
    const byWorker = new Map<string, SshHost>()
    for (const host of props.sshHosts ?? []) {
      if (host.workerId)
        byWorker.set(host.workerId, host)
    }
    return byWorker
  })

  const workerIdSet = createMemo(() => new Set(props.workers.map(w => w.id)))

  const unlinkedSshHosts = createMemo(() =>
    (props.sshHosts ?? []).filter(host => !host.workerId || !workerIdSet().has(host.workerId)),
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

  function renderSshSubtitle(getHost: () => SshHost) {
    const info = createMemo(() => formatSshSubtitle(getHost()))
    const toneClass = () => (info().tone === 'warning'
      ? styles.sshSubtitleWarning
      : info().tone === 'error'
        ? styles.sshSubtitleError
        : '')
    return (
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
              props.onVerifySshHostKey?.(getHost())
            }}
          >
            Verify key
          </button>
        </Show>
      </div>
    )
  }

  return (
    <div class={styles.workerItems} data-testid="worker-list">
      <Show
        when={props.workers.length > 0 || unlinkedSshHosts().length > 0}
        fallback={<div class={listStyles.emptySection}>No workers</div>}
      >
        <For each={props.workers}>
          {(worker) => {
            const workerTunnels = () => tunnel.tunnelsForWorker(worker.id)
            const linkedSsh = () => sshHostByWorkerId().get(worker.id)
            const workerName = createMemo(() =>
              linkedSsh()?.config?.displayName
              || props.workerInfo(worker.id)?.name
              || linkedSsh()?.config?.target
              || '\u2014',
            )
            const status = () => props.channelStatus(worker.id)
            const sshBusy = () => {
              const ssh = linkedSsh()
              return ssh !== undefined && isSshInProgress(ssh)
            }
            const sshWarning = () => {
              const ssh = linkedSsh()
              return ssh !== undefined && ssh.status?.state === SshHostState.ERROR && isSshHostKeyError(ssh)
            }
            // The row element, for its right-click / long-press menu.
            const [rowEl, setRowEl] = createContextMenuAnchor()
            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="worker-row"
                  data-ssh-host-id={linkedSsh()?.id}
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
                        <span
                          class={`${actionSlotResting} ${styles.sshSpinnerSlot}`}
                          role="status"
                          aria-label="Connecting"
                          data-status="connecting"
                        >
                          <Spinner size="xs" />
                        </span>
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        workerInfo={props.workerInfo(worker.id)}
                        autoRegistered={worker.autoRegistered}
                        online={worker.online}
                        hasTunnels={workerTunnels().length > 0}
                        sshHost={linkedSsh()}
                        onAddTunnel={() => {
                          const scope = auth.workerTrustScope()
                          if (scope.userId && identityIsLive(scope))
                            props.onAddTunnel({ worker, scope })
                        }}
                        onDeleteAllTunnels={() => deletion.open({ kind: 'all', workerId: worker.id })}
                        onDeregister={() => props.onDeregister(worker)}
                        {...(props.onConnectSshHost !== undefined
                          ? { onConnectSshHost: props.onConnectSshHost }
                          : {})}
                        {...(props.onDisconnectSshHost !== undefined
                          ? { onDisconnectSshHost: props.onDisconnectSshHost }
                          : {})}
                        {...(props.onEditSshHost !== undefined
                          ? { onEditSshHost: props.onEditSshHost }
                          : {})}
                        {...(props.onRemoveSshHost !== undefined
                          ? { onRemoveSshHost: props.onRemoveSshHost }
                          : {})}
                      />
                    </div>
                  </div>
                </div>
                <Show when={linkedSsh()}>
                  {host => renderSshSubtitle(host)}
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

        <For each={unlinkedSshHosts()}>
          {(host) => {
            const label = () => host.config?.displayName || host.config?.target || host.id
            const inProgress = () => isSshInProgress(host)
            const isErr = () => host.status?.state === SshHostState.ERROR
            const isConnected = () => host.status?.state === SshHostState.CONNECTED
            const [rowEl, setRowEl] = createContextMenuAnchor()

            const dotClass = () => {
              if (isConnected())
                return styles.statusConnected
              if (isErr())
                return styles.statusWarning
              return styles.statusDisconnected
            }
            const dotLabel = () => {
              if (isConnected())
                return 'Connected'
              if (isErr())
                return 'Error'
              return 'Disconnected'
            }
            const dotStatus = () => {
              if (isConnected())
                return 'connected'
              if (isErr())
                return 'error'
              return 'disconnected'
            }

            const handleRowClick = () => {
              if (inProgress())
                return
              if (isErr() && isSshHostKeyError(host)) {
                props.onVerifySshHostKey?.(host)
                return
              }
              if (!isConnected())
                props.onConnectSshHost?.(host)
            }

            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="ssh-host-row"
                  data-ssh-host-id={host.id}
                  onClick={handleRowClick}
                >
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
                            class={`${actionSlotResting} ${dotClass()}`}
                            label={dotLabel()}
                            status={dotStatus()}
                          />
                        )}
                      >
                        <span
                          class={`${actionSlotResting} ${styles.sshSpinnerSlot}`}
                          role="status"
                          aria-label="Connecting"
                          data-status="connecting"
                        >
                          <Spinner size="xs" />
                        </span>
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        workerInfo={null}
                        autoRegistered={false}
                        online={isConnected()}
                        hasTunnels={false}
                        hasWorker={false}
                        sshHost={host}
                        onAddTunnel={() => {}}
                        onDeleteAllTunnels={() => {}}
                        onDeregister={() => {}}
                        {...(props.onConnectSshHost !== undefined
                          ? { onConnectSshHost: props.onConnectSshHost }
                          : {})}
                        {...(props.onDisconnectSshHost !== undefined
                          ? { onDisconnectSshHost: props.onDisconnectSshHost }
                          : {})}
                        {...(props.onEditSshHost !== undefined
                          ? { onEditSshHost: props.onEditSshHost }
                          : {})}
                        {...(props.onRemoveSshHost !== undefined
                          ? { onRemoveSshHost: props.onRemoveSshHost }
                          : {})}
                      />
                    </div>
                  </div>
                </div>
                {renderSshSubtitle(() => host)}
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
