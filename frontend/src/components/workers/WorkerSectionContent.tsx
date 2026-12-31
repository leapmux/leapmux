import type { Component } from 'solid-js'
import type { AddTunnelTarget } from './AddTunnelDialog'
import type { SshHostActions } from './sshHostActions'
import type { TunnelConfig, TunnelInfo, TunnelKeyMismatch } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerReconnect, WorkerRetryAction } from '~/components/shell/createWorkerReconnect'
import type { WorkerLifecycleMenu } from '~/components/shell/workerLifecycle'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { BuildNotice } from '~/lib/buildComparison'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import ArrowBigRightDash from 'lucide-solid/icons/arrow-big-right-dash'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ChevronsLeftRightEllipsis from 'lucide-solid/icons/chevrons-left-right-ellipsis'
import Plus from 'lucide-solid/icons/plus'
import Terminal from 'lucide-solid/icons/terminal'
import { createEffect, createMemo, createSelector, createSignal, For, on, onCleanup, Show, untrack } from 'solid-js'
import { canonicalRouteForWorker } from '~/api/devtools'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { openAutomationRunsSetting } from '~/components/automation/automationShell'
import { ClippedText } from '~/components/common/ClippedText'
import { compactControl } from '~/components/common/CompactControl.css'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { InlineRenameInput } from '~/components/common/InlineRenameInput'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { openAgentDiagnostics, openDevtools } from '~/components/shell/UserMenuState'
import * as shared from '~/components/tree/sharedTree.css'
import { actionSlot, actionSlotResting, sidebarActionsSlot } from '~/components/tree/sidebarActions.css'
import * as listStyles from '~/components/workspace/workspaceList.css'
import { useAuth } from '~/context/AuthContext'
import { useTabTunnels } from '~/context/TabTunnelContext'
import { useTunnel } from '~/context/TunnelContext'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { SshErrorCode, SshHostStage, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createTrustScopedConfirm } from '~/hooks/createTrustScopedConfirm'
import { createTrustScopeGuard } from '~/hooks/createTrustScopeGuard'
import { buildNoticeLabels, formatBuildLabel, workerBuildNotice } from '~/lib/buildComparison'
import { formatErrorMessage } from '~/lib/errors'
import { createInlineRenameSession } from '~/lib/inlineRenameSession'
import { formatHostPort } from '~/lib/ipAddress'
import {
  deriveSshGatewayWorkers,
  hasMultipleSshGateways,
  isCurrentLocalWorker,
  managedSshHostKey,
  resolveGatewayName,
  sshRefreshTargets,
} from '~/lib/sshGateways'
import { getBackendBuildInfo } from '~/lib/systemInfo'
import { bindTabRowTapHandlers, createTabTapController } from '~/lib/tabDoubleTap'
import { cleanName } from '~/lib/validate'
import { errorText, srOnly } from '~/styles/shared.css'
import { iconSize } from '~/styles/tokens'
import { isWorkerCollapsed, toggleWorkerCollapsed } from './collapsedWorkers'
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

export type WorkerRenameTarget
  = | { kind: 'worker', worker: Worker, name: string, sshHost?: ManagedSshHost | undefined }
    | { kind: 'sshHost', sshHost: ManagedSshHost, name: string }

export interface WorkerSectionContentProps {
  workerReconnect: WorkerReconnect
  workers: Worker[]
  workersLoaded?: boolean
  sshHosts?: ManagedSshHost[]
  workerInfo: (id: string) => WorkerInfo | null
  workerName?: ((id: string) => string) | undefined
  onAddTunnel: (target: AddTunnelTarget) => void
  isWorkerStreamOnline?: ((id: string) => boolean) | undefined
  workerLifecycle?: WorkerLifecycleMenu | undefined
  onRestartHermesGateway?: ((workerId: string) => void) | undefined
  onDeregister: (worker: Worker) => void
  onRename?: ((target: WorkerRenameTarget) => Promise<void>) | undefined
  onEditAppearance?: ((workerId: string) => void) | undefined
  onRegisterWorker?: () => void
  onOpenVersionMismatch?: ((workerId: string) => void) | undefined
  sshHostActions?: SshHostActions | undefined
  registerEditing?: ((isEditing: () => boolean) => (() => void) | void) | undefined
  mobileDrawerOpen?: boolean | undefined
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
  mismatch: TunnelKeyMismatch
}

function formatSshSubtitle(host: SshHost, canInteractiveSignIn: boolean): {
  text: string
  tone: 'muted' | 'warning' | 'error'
  showVerifyKey: boolean
  showSignIn: boolean
} {
  const status = host.status
  const state = status?.state
  if (isSshInProgress(host) && !isSshAuthRequired(host)) {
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

const SshConnectingSpinner: Component<{ manualRetryPending: boolean }> = props => (
  <span
    class={`${actionSlotResting} ${styles.sshSpinnerSlot}`}
    role="status"
    aria-label="Connecting"
    aria-hidden={props.manualRetryPending || undefined}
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
 * same kind and addresses. The replacement ID lets native state remove the
 * stopped predecessor only after the new listener is ready.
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
    replacesTunnelId: stopped.id,
  }
}

export const WorkerSectionContent: Component<WorkerSectionContentProps> = (props) => {
  const auth = useAuth()
  const registry = useWorkerRegistry()
  const isWorkersLoaded = () => props.workersLoaded ?? registry?.loaded() ?? true
  // Only shown when the section itself has no rows yet: while Desktop's local
  // Worker is starting (or connected and awaiting the first Hub list update),
  // show a compact progress line instead of "No Workers".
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

  const reconnect = untrack(() => props.workerReconnect)
  let list!: HTMLDivElement
  const device = createMemo(reconnect.localAction)
  const refreshHosts = createMemo(() => sshRefreshTargets(props.sshHosts ?? [], props.workers, auth.workerTrustScope().userId))
  // A presence update replaces the Worker message. Keep its row and menu
  // mounted so keyboard focus survives the later Hub acknowledgment.
  const workersById = createMemo(() => new Map(props.workers.map(worker => [worker.id, worker])))
  const workerIds = createMemo(() => Array.from(workersById().keys()))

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
    for (const worker of props.workers) {
      const winner = reconnect.linkedHost(worker.id)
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

  type WorkerRenameItem
    = | { kind: 'worker', key: string, workerId: string }
      | { kind: 'sshHost', key: string, hostKey: string }

  const workerDisplayName = (workerId: string): string => {
    const linked = reconnect.linkedHost(workerId)
    return linked?.host.config?.displayName
      || props.workerInfo(workerId)?.name
      || props.workerName?.(workerId)
      || linked?.host.config?.target
      || ''
  }

  const canRenameItem = (item: WorkerRenameItem): boolean => {
    if (!props.onRename)
      return false
    if (item.kind === 'worker') {
      const worker = workersById().get(item.workerId)
      if (!worker)
        return false
      const linked = reconnect.linkedHost(item.workerId)
      if (linked)
        return Boolean(props.sshHostActions) && !reconnect.gatewayUnavailableReason(linked.gatewayWorkerId)
      return worker.online
    }
    const entry = unlinkedHostByKey().get(item.hostKey)
    return Boolean(entry && props.sshHostActions && !reconnect.gatewayUnavailableReason(entry.gatewayWorkerId))
  }

  const renameLabelOf = (item: WorkerRenameItem): string => {
    if (item.kind === 'worker')
      return workerDisplayName(item.workerId)
    const entry = unlinkedHostByKey().get(item.hostKey)
    return entry
      ? (entry.host.config?.displayName || sshHostDisplayName(entry.host))
      : ''
  }

  const lookupRenameItem = (key: string): WorkerRenameItem | undefined => {
    if (key.startsWith('worker:')) {
      const workerId = key.slice('worker:'.length)
      return workersById().has(workerId)
        ? { kind: 'worker', key, workerId }
        : undefined
    }
    if (key.startsWith('ssh:')) {
      const hostKey = key.slice('ssh:'.length)
      return unlinkedHostByKey().has(hostKey)
        ? { kind: 'sshHost', key, hostKey }
        : undefined
    }
    return undefined
  }

  const renameSession = createInlineRenameSession<WorkerRenameItem>({
    keyOf: item => item.key,
    labelOf: renameLabelOf,
    lookup: lookupRenameItem,
    canRename: canRenameItem,
    onCommit: (item, nextTitle) => {
      const cleaned = cleanName(nextTitle)
      if (!cleaned || cleaned === renameLabelOf(item) || !props.onRename)
        return
      if (item.kind === 'worker') {
        const currentWorker = workersById().get(item.workerId)
        if (!currentWorker)
          return
        void props.onRename({
          kind: 'worker',
          worker: currentWorker,
          name: cleaned,
          sshHost: reconnect.linkedHost(item.workerId),
        })
        return
      }
      const currentHost = unlinkedHostByKey().get(item.hostKey)
      if (!currentHost)
        return
      void props.onRename({
        kind: 'sshHost',
        sshHost: currentHost,
        name: cleaned,
      })
    },
    registerEditing: isEditing => props.registerEditing?.(isEditing),
  })
  const isRenamingRow = createSelector(renameSession.editingKey)

  const tapController = createTabTapController()
  onCleanup(() => tapController.dispose())
  createEffect(on(() => Boolean(props.mobileDrawerOpen), (open, prevOpen) => {
    if (prevOpen && !open)
      renameSession.cancelEdit()
  }))

  function renderTitleOrRename(item: WorkerRenameItem, label: () => string, testId: string) {
    return (
      <Show
        when={isRenamingRow(item.key)}
        fallback={(
          <ClippedText
            text={label()}
            class={listStyles.itemTitle}
            testId={testId}
          />
        )}
      >
        <InlineRenameInput
          session={renameSession}
          item={item}
          class={listStyles.itemRenameInput}
          testId="worker-rename-input"
          ariaLabel="Worker name"
          maxLength={128}
        />
      </Show>
    )
  }

  const unlinkedHostKeys = createMemo(
    () => unlinkedSshHosts().map(entry => managedSshHostKey(entry.gatewayWorkerId, entry.host.id)),
    [],
    {
      equals: (prev, next) => prev.length === next.length && prev.every((key, i) => key === next[i]),
    },
  )

  function isCurrentTunnelReview({ id, scope, mismatch }: TunnelReview): boolean {
    return identityIsLive(scope) && tunnel.tunnels().some(row =>
      row.id === id
      && row.keyMismatch?.expectedPublicKeyHex === mismatch.expectedPublicKeyHex
      && row.keyMismatch.presentedPublicKeyHex === mismatch.presentedPublicKeyHex,
    )
  }

  createEffect(() => {
    const activeReview = review()
    if (activeReview && !isCurrentTunnelReview(activeReview)) {
      reviewLifetime?.abort()
      setReview(null)
    }
    const failure = verifyError()
    if (failure && !isCurrentTunnelReview(failure))
      setVerifyError(null)
  })

  function isExpanded(id: string): boolean {
    return !isWorkerCollapsed(id)
  }

  function tunnelLabel(t: TunnelInfo): string {
    const bind = formatHostPort(t.bindAddr, t.bindPort)
    return t.type === 'socks5'
      ? `SOCKS5 ${bind}`
      : `${bind} \u2192 ${formatHostPort(t.targetAddr, t.targetPort)}`
  }

  async function verify(worker: Worker, stopped: TunnelInfo): Promise<void> {
    const scope = auth.workerTrustScope()
    const mismatch = stopped.keyMismatch
    if (!scope.userId || !mismatch || review())
      return
    const verification = { id: stopped.id, scope, mismatch }
    if (!isCurrentTunnelReview(verification))
      return
    reviewLifetime?.abort()
    const lifetime = new AbortController()
    reviewLifetime = lifetime
    setReview(verification)
    setVerifyError(null)
    const attemptIsCurrent = () => !lifetime.signal.aborted && isCurrentTunnelReview(verification)
    try {
      const approval = await verifyWorkerKey(worker.id, scope, lifetime.signal, mismatch.expectedPublicKeyHex)
      if (!attemptIsCurrent())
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
      if (!attemptIsCurrent())
        return
      if (err instanceof WorkerKeyPinMissingError) {
        props.onAddTunnel({
          worker,
          scope,
          replacement: {
            config: replacementConfig(worker, stopped),
            firstContactRequired: true,
            expectedPublicKeyHex: mismatch.expectedPublicKeyHex,
          },
        })
        return
      }
      setVerifyError({
        ...verification,
        message: formatErrorMessage(err, 'Could not verify the Worker key.'),
      })
    }
    finally {
      if (reviewLifetime === lifetime)
        reviewLifetime = undefined
      if (!scopeGuard.disposed() && review() === verification)
        setReview(null)
    }
  }

  function rowMenuTrigger(attribute: 'data-worker-id' | 'data-ssh-host-key', key: string) {
    return list.querySelector<HTMLButtonElement>(`[${attribute}="${CSS.escape(key)}"] button[aria-expanded]`)
  }

  // A responsive layout change can replace the entire sidebar during review.
  function firstVisibleControl(selector: string) {
    return Array.from(document.querySelectorAll<HTMLElement>(selector)).find((control) => {
      const rect = control.getClientRects()[0]
      return rect && rect.right > 0 && rect.left < window.innerWidth
        && rect.bottom > 0 && rect.top < window.innerHeight && getComputedStyle(control).visibility === 'visible'
    })
  }

  function workerReviewFocus(id: string) {
    return firstVisibleControl(`[data-worker-id="${CSS.escape(id)}"] button[aria-expanded]`)
      ?? firstVisibleControl('[data-testid="section-header-workers-summary"]')
  }

  function registerWorkerButton() {
    const section = list.closest('[data-testid^="section-header-"]')
    return section?.querySelector<HTMLButtonElement>('[data-testid="sidebar-register-worker"]')
  }

  function restoreFocusAfterRemoval(control: Element, destination: () => HTMLButtonElement | null | undefined) {
    if (document.activeElement !== control)
      return
    // Resolve the destination after Solid updates this sidebar. The user may
    // move focus while the list replaces the row.
    queueMicrotask(() => {
      if (!list.isConnected || control.isConnected || (document.activeElement !== document.body && document.activeElement !== control))
        return
      const target = destination()
      if (!target || getComputedStyle(target).visibility === 'hidden')
        return
      // A closed mobile drawer still has layout boxes because it slides
      // horizontally out of the viewport.
      const rect = target.getClientRects()[0]
      if (rect && rect.right > 0 && rect.left < window.innerWidth)
        target.focus()
    })
  }

  function preserveRowFocus(row: () => Element | null | undefined, destination: () => HTMLButtonElement | null) {
    onCleanup(() => {
      const focused = document.activeElement
      if (focused && row()?.contains(focused))
        restoreFocusAfterRemoval(focused, destination)
    })
  }

  function renderRetryAction(action: () => WorkerRetryAction, name: () => string, menuTrigger?: () => HTMLButtonElement | null) {
    let button!: HTMLButtonElement
    onCleanup(() => restoreFocusAfterRemoval(button, menuTrigger ?? registerWorkerButton))
    return (
      <>
        <Show when={action().kind !== 'ssh'}>
          <span class={srOnly} role="status" aria-live="polite">
            {action().busy
              ? `Retrying ${name()}`
              : ''}
          </span>
        </Show>
        <button
          ref={button}
          type="button"
          class={`outline ${styles.retryAction}`}
          aria-label={`${action().inlineLabel} for ${name()}`}
          aria-disabled={action().busy}
          data-testid="worker-retry"
          onClick={(event) => {
            event.stopPropagation()
            if (!action().busy)
              void action().run()
          }}
        >
          <Show when={action().busy}>
            <span aria-hidden="true"><Spinner size="xs" /></span>
          </Show>
          {action().inlineLabel}
        </button>
      </>
    )
  }

  function renderRetryLine(action: () => WorkerRetryAction, name: () => string, menuTrigger?: () => HTMLButtonElement | null) {
    return (
      <div class={styles.retrySubtitle}>
        <span class={styles.retryText}>{action().statusText}</span>
        {renderRetryAction(action, name, menuTrigger)}
      </div>
    )
  }

  function renderVersionMismatchLine(
    workerId: string,
    mismatch: () => { workerLabel: string, notice: BuildNotice },
    linked: () => ManagedSshHost | undefined,
  ) {
    const sshEntry = () => mismatch().notice === 'update_available'
      ? linked()
      : undefined
    return (
      <div class={styles.sshSubtitle} data-testid="worker-version-mismatch">
        <ClippedText
          class={styles.sshSubtitleWarning}
          testId="worker-version-mismatch-text"
          text={`${buildNoticeLabels[mismatch().notice]} (${mismatch().workerLabel})`}
        />
        <Show
          when={sshEntry()}
          fallback={(
            <Show when={props.onOpenVersionMismatch}>
              {onOpen => (
                <button
                  type="button"
                  class={`outline ${styles.sshInlineAction}`}
                  data-testid="worker-mismatch-details"
                  onClick={(e) => {
                    e.stopPropagation()
                    onOpen()(workerId)
                  }}
                >
                  Details
                </button>
              )}
            </Show>
          )}
        >
          {entry => (
            <button
              type="button"
              class={`outline ${styles.sshInlineAction}`}
              data-testid="worker-update-ssh"
              onClick={(e) => {
                e.stopPropagation()
                props.sshHostActions?.onUpdateWorker?.(entry())
              }}
            >
              Update
            </button>
          )}
        </Show>
      </div>
    )
  }

  function renderSshSubtitle(
    getEntry: () => ManagedSshHost,
    sshAction: () => WorkerRetryAction | undefined,
    menuTrigger: () => HTMLButtonElement | null,
    inlineRetry = sshAction,
    mismatchWorker?: () => { workerId: string, workerLabel: string, notice: BuildNotice } | undefined,
  ) {
    const available = () => props.sshHostActions && reconnect.gatewayAvailable(getEntry().gatewayWorkerId)
    const inline = () => {
      const action = inlineRetry()
      return action?.inlineLabel && (action.kind !== 'ssh' || available())
        ? action
        : undefined
    }
    const info = createMemo(() => {
      const entry = getEntry()
      const canInteractiveSignIn = getCapabilities().sshInteractiveAuth && !entry.host.config?.nonInteractiveOnly && isLocalGatewayFor(entry.gatewayWorkerId)
      return formatSshSubtitle(entry.host, canInteractiveSignIn)
    })
    const showMismatchInstead = () => {
      const m = mismatchWorker?.()
      if (!m)
        return undefined
      const host = getEntry().host
      if (sshAction()?.busy || inline() || isSshInProgress(host) || isSshAuthRequired(host) || host.status?.state === SshHostState.ERROR)
        return undefined
      return m
    }
    const toneClass = () => (info().tone === 'warning'
      ? styles.sshSubtitleWarning
      : info().tone === 'error'
        ? styles.sshSubtitleError
        : '')
    return (
      <>
        <Show
          when={showMismatchInstead()}
          fallback={(
            <div
              class={inline()
                ? styles.retrySubtitle
                : styles.sshSubtitle}
              data-testid="ssh-host-subtitle"
            >
              <span class={srOnly} role="status" aria-live="polite">
                {sshAction()?.busy
                  ? `Reconnecting SSH for ${sshHostDisplayName(getEntry().host)}`
                  : ''}
              </span>
              <Show
                when={inline()}
                fallback={<ClippedText class={toneClass() || undefined} testId="ssh-host-stage" text={info().text} />}
              >
                {action => (
                  <>
                    <span class={`${styles.retryText} ${toneClass()}`} data-testid="ssh-host-stage">
                      {action().statusText ?? info().text}
                    </span>
                    {renderRetryAction(action, () => sshHostDisplayName(getEntry().host), menuTrigger)}
                  </>
                )}
              </Show>
              <Show when={available() && info().showVerifyKey}>
                <button
                  type="button"
                  class={`outline ${styles.sshInlineAction}`}
                  data-testid="ssh-verify-key"
                  onClick={(e) => {
                    e.stopPropagation()
                    props.sshHostActions?.onVerifyKey(getEntry())
                  }}
                >
                  Verify Key
                </button>
              </Show>
              <Show when={available() && info().showSignIn}>
                <button
                  type="button"
                  class={`outline ${styles.sshInlineAction}`}
                  data-testid="ssh-sign-in"
                  onClick={(e) => {
                    e.stopPropagation()
                    props.sshHostActions?.onConnect(getEntry())
                  }}
                >
                  Sign In
                </button>
              </Show>
            </div>
          )}
        >
          {m => renderVersionMismatchLine(m().workerId, m, getEntry)}
        </Show>
        <Show when={showGatewayLabel()}>
          <div class={styles.sshSubtitle} data-testid="ssh-host-gateway">
            <ClippedText text={`via ${gatewayNameFor(getEntry().gatewayWorkerId)}`} />
          </div>
        </Show>
      </>
    )
  }

  return (
    <div ref={list} class={styles.workerItems} data-testid="worker-list">
      <Show when={device()}>
        {action => renderRetryLine(action, () => 'this device')}
      </Show>
      <Show
        when={props.workers.length > 0 || unlinkedSshHosts().length > 0}
        fallback={(
          <Show
            when={!localWorkerStarting()}
            fallback={(
              <div class={styles.emptyStarting} role="status" data-testid="worker-list-local-starting">
                <Spinner size="xs" />
                <span>Starting local Worker…</span>
              </div>
            )}
          >
            <div class={styles.emptyWrap} data-testid="worker-list-empty">
              <Show when={!device()}>
                <div class={styles.emptyLabel}>
                  {isWorkersLoaded()
                    ? 'No Workers'
                    : 'Loading Workers…'}
                </div>
              </Show>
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
                        <span>Register Worker</span>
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
        <For each={workerIds()}>
          {(workerId) => {
            const gatewayAction = () => {
              const scope = auth.workerTrustScope()
              const owned = () => {
                const current = workersById().get(workerId)
                return !!scope.userId && identityIsLive(scope) && current?.online && props.isWorkerStreamOnline?.(workerId) !== false && current.registeredBy === scope.userId
              }
              if (!props.onRestartHermesGateway || !owned())
                return undefined
              return () => {
                if (owned())
                  props.onRestartHermesGateway?.(workerId)
              }
            }
            const worker = createMemo<Worker>(previous => workersById().get(workerId) ?? previous, untrack(workersById).get(workerId)!)
            const workerTunnels = () => tunnel.tunnelsForWorker(workerId)
            const linkedSsh = () => reconnect.linkedHost(workerId)
            const linkedHostKey = () => {
              const linked = linkedSsh()
              return linked && managedSshHostKey(linked.gatewayWorkerId, linked.host.id)
            }
            // The gateway can clear the link before the Hub removes the Worker.
            // Keep the saved host as a focus destination only for that deletion.
            const focusHostKey = createMemo<string | undefined>((previous) => {
              const key = linkedHostKey()
              if (key || !previous)
                return key
              return unlinkedHostByKey().get(previous)?.host.status?.stage === SshHostStage.WORKER_DELETED
                ? previous
                : undefined
            })
            const menuTrigger = () => {
              const key = untrack(focusHostKey)
              return rowMenuTrigger('data-worker-id', workerId) ?? (key
                ? rowMenuTrigger('data-ssh-host-key', key)
                : null)
            }
            const workerAction = createMemo(() => reconnect.workerAction(workerId))
            const sshAction = createMemo(() => {
              const linked = linkedSsh()
              return linked && props.sshHostActions
                ? reconnect.sshAction(linked)
                : undefined
            })
            const inline = createMemo(() => reconnect.inlineAction(workerId))
            const workerName = createMemo(() =>
              linkedSsh()?.host.config?.displayName
              || props.workerInfo(workerId)?.name
              || props.workerName?.(workerId)
              || linkedSsh()?.host.config?.target,
            )
            const renameRowKey = `worker:${workerId}`
            const renameItem: WorkerRenameItem = { kind: 'worker', key: renameRowKey, workerId }
            const canRename = () => renameSession.canRename(renameItem)
            const beginRename = () => {
              renameSession.startEditing(renameItem)
            }
            const status = (): WorkerPresence => (worker().online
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
            const versionMismatch = createMemo(() => {
              if (!worker().online)
                return
              const info = props.workerInfo(workerId)
              const ssh = refreshHosts().get(workerId)
              const target = ssh && props.sshHostActions?.onUpdateWorker && reconnect.gatewayAvailable(ssh.gatewayWorkerId)
                ? ssh.host.status?.refreshBuild
                : undefined
              const notice = workerBuildNotice(info, getBackendBuildInfo(), target)
              return notice
                ? {
                    workerId,
                    workerLabel: formatBuildLabel(info),
                    notice,
                  }
                : undefined
            })
            // The row element, for its right-click / long-press menu.
            const [rowEl, setRowEl] = createContextMenuAnchor()
            preserveRowFocus(rowEl, menuTrigger)
            const tapHandlers = bindTabRowTapHandlers(tapController, {
              key: () => renameRowKey,
              canRename,
              shouldSuppressClick: () => isRenamingRow(renameRowKey),
              activate: () => toggleWorkerCollapsed(workerId),
              onDoubleTap: () => renameSession.startEditing(renameItem, { focusSync: true }),
            })
            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="worker-row"
                  data-worker-id={workerId}
                  data-expanded={isExpanded(workerId)
                    ? 'true'
                    : 'false'}
                  data-ssh-host-key={linkedHostKey()}
                  data-ssh-host-id={linkedSsh()?.host.id}
                  {...tapHandlers}
                >
                  <ChevronRight
                    size={iconSize.sm}
                    class={`${shared.chevron} ${isExpanded(workerId)
                      ? shared.chevronExpanded
                      : ''}`}
                  />
                  <Show
                    when={worker().online && props.onEditAppearance}
                    fallback={<WorkerIcon workerId={workerId} size="sm" />}
                  >
                    {onEdit => (
                      <Tooltip text="Change Icon & Color" showWhen="always">
                        <button
                          type="button"
                          class={styles.workerIconButton}
                          aria-label="Change Icon & Color"
                          data-testid="worker-row-icon-button"
                          onClick={(e) => {
                            e.stopPropagation()
                            onEdit()(workerId)
                          }}
                        >
                          <WorkerIcon workerId={workerId} size="sm" />
                        </button>
                      </Tooltip>
                    )}
                  </Show>
                  {renderTitleOrRename(renameItem, () => workerName() || '\u2014', 'worker-name')}
                  <Show when={linkedSsh()}>
                    <span class="badge compact" data-variant="secondary" data-testid="worker-ssh-badge">SSH</span>
                  </Show>
                  <div class={sidebarActionsSlot}>
                    {/* The dot and the three-dot trigger share one cell: the
                        dot rests at the row's right edge and the trigger takes
                        its place on hover, so the row's width never shifts. */}
                    <div class={actionSlot}>
                      <Show
                        when={sshBusy() || (sshAction()?.busy && inline()?.kind !== 'ssh')}
                        fallback={(
                          /* No tooltip: `actionSlotResting` is `pointer-events:
                             none`, so a hover on this dot never reaches it. The
                             accessible name carries the state instead. */
                          <StatusDot
                            class={`${actionSlotResting} ${sshWarning() || versionMismatch()
                              ? styles.statusWarning
                              : statusClass[status()]}`}
                            label={sshWarning()
                              ? 'Host key verification required'
                              : versionMismatch()
                                ? buildNoticeLabels[versionMismatch()!.notice]
                                : statusLabel[status()]}
                            status={sshWarning() || versionMismatch()
                              ? 'warning'
                              : status()}
                          />
                        )}
                      >
                        <SshConnectingSpinner manualRetryPending={sshAction()?.busy === true} />
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        workerId={workerId}
                        workerMention={workerName() || workerId}
                        onRename={canRename()
                          ? beginRename
                          : undefined}
                        worker={{
                          info: props.workerInfo(workerId),
                          autoRegistered: worker().autoRegistered,
                          online: worker().online,
                          hasTunnels: workerTunnels().length > 0,
                          onAddTunnel: () => {
                            const scope = auth.workerTrustScope()
                            if (scope.userId && identityIsLive(scope)) {
                              props.onAddTunnel({
                                worker: worker(),
                                scope,
                              })
                            }
                          },
                          onDeleteAllTunnels: () => deletion.open({ kind: 'all', workerId }),
                          workerLifecycle: props.workerLifecycle?.row(workerId, () => workerReviewFocus(workerId)),
                          onRestartHermesGateway: gatewayAction(),
                          onEditAppearance: props.onEditAppearance
                            ? () => props.onEditAppearance?.(workerId)
                            : undefined,
                          onCheckAgents: () => openAgentDiagnostics(workerId),
                          onDevtools: () => openDevtools(canonicalRouteForWorker(props.workers, workerId)),
                          onAutomationRuns: () => openAutomationRunsSetting(workerId),
                          onDeregister: () => props.onDeregister(worker()),
                        }}
                        sshHost={linkedSsh()}
                        workerAction={workerAction()}
                        sshAction={sshAction()}
                        gatewayUnavailableReason={linkedSsh()
                          ? reconnect.gatewayUnavailableReason(linkedSsh()!.gatewayWorkerId)
                          : undefined}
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
                <Show
                  when={linkedSsh()}
                  fallback={(
                    <Show
                      when={workerAction()}
                      fallback={(
                        <Show when={versionMismatch()}>
                          {m => renderVersionMismatchLine(m().workerId, m, () => undefined)}
                        </Show>
                      )}
                    >
                      {action => renderRetryLine(action, () => workerName() || workerId, menuTrigger)}
                    </Show>
                  )}
                >
                  {entry => renderSshSubtitle(entry, sshAction, menuTrigger, inline, versionMismatch)}
                </Show>
                <div class={`${shared.childrenWrapper} ${isExpanded(workerId)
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
                            menuLabel="Delete…"
                            onSelect={() => deletion.open({ kind: 'one', tunnel: t })}
                          />
                          {/* A stopped row keeps its place in the list so the
                              mismatch that stopped it stays recoverable: the
                              reason and the available actions. */}
                          <Show when={t.keyMismatch}>
                            <div class={styles.tunnelStopped} data-testid="tunnel-stopped">
                              <div class={styles.tunnelStoppedReason} data-testid="tunnel-stopped-reason">
                                Stopped. Worker key changed.
                              </div>
                              <Show when={verifyError()?.id === t.id && verifyError()?.message}>
                                {message => (
                                  <div class={errorText} role="alert" data-testid="tunnel-verify-error">{message()}</div>
                                )}
                              </Show>
                              <div class={styles.tunnelStoppedActions}>
                                <button
                                  type="button"
                                  class={`${compactControl} outline`}
                                  disabled={review() !== null}
                                  onClick={() => void verify(worker(), t)}
                                  data-testid="tunnel-verify-key"
                                >
                                  <Show when={review()?.id === t.id}><Spinner /></Show>
                                  Verify Worker Key
                                </button>
                                <button
                                  type="button"
                                  class={`${compactControl} outline`}
                                  data-variant="danger"
                                  onClick={() => deletion.open({ kind: 'one', tunnel: t })}
                                  data-testid="tunnel-remove"
                                >
                                  Remove
                                </button>
                              </div>
                            </div>
                          </Show>
                        </>
                      )}
                    </For>
                    {/* A tab tunnel shows under the Worker that it reaches,
                        after the desktop tunnels of that Worker. */}
                    <TabTunnelRows
                      tunnels={tabTunnels.sessionsForTarget(workerId)}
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
            const renameRowKey = `ssh:${hostKey}`
            const renameItem: WorkerRenameItem = { kind: 'sshHost', key: renameRowKey, hostKey }
            const canRename = () => renameSession.canRename(renameItem)
            const beginRename = () => {
              renameSession.startEditing(renameItem)
            }
            const menuTrigger = () => rowMenuTrigger('data-ssh-host-key', hostKey)
            const sshAction = createMemo(() => props.sshHostActions && reconnect.sshAction(entry()))
            const inProgress = () => isSshInProgress(entry().host)
            const dot = createMemo(() => sshHostDotState(entry().host.status?.state))
            const [rowEl, setRowEl] = createContextMenuAnchor()
            preserveRowFocus(rowEl, menuTrigger)

            const handleRowClick = () => {
              const current = entry()
              if (!currentEntry() || !reconnect.gatewayAvailable(current.gatewayWorkerId) || isSshInProgress(current.host) || sshAction()?.busy)
                return
              const state = current.host.status?.state
              if (state === SshHostState.ERROR && isSshHostKeyError(current.host)) {
                props.sshHostActions?.onVerifyKey(current)
                return
              }
              if (state !== SshHostState.CONNECTED)
                props.sshHostActions?.onConnect(current)
            }

            const tapHandlers = bindTabRowTapHandlers(tapController, {
              key: () => renameRowKey,
              canRename,
              shouldSuppressClick: () => isRenamingRow(renameRowKey),
              activate: handleRowClick,
              onDoubleTap: () => renameSession.startEditing(renameItem, { focusSync: true }),
            })

            return (
              <>
                <div
                  ref={setRowEl}
                  class={listStyles.item}
                  data-testid="ssh-host-row"
                  data-ssh-host-key={hostKey}
                  data-ssh-host-id={entry().host.id}
                  {...tapHandlers}
                >
                  <span
                    class={styles.chevronSpacer}
                    aria-hidden="true"
                    data-testid="ssh-host-chevron-spacer"
                  />
                  <WorkerIcon
                    {...(entry().host.workerId
                      ? { workerId: entry().host.workerId }
                      : { color: WorkerColor.NEUTRAL })}
                    {...(entry().host.status?.remoteOs
                      ? { os: entry().host.status!.remoteOs }
                      : {})}
                    size="sm"
                  />
                  {renderTitleOrRename(renameItem, label, 'ssh-host-name')}
                  <span class="badge compact" data-variant="secondary" data-testid="worker-ssh-badge">SSH</span>
                  <div class={sidebarActionsSlot}>
                    <div class={actionSlot}>
                      <Show
                        when={inProgress() || (sshAction()?.busy && !sshAction()?.inlineLabel)}
                        fallback={(
                          <StatusDot
                            class={`${actionSlotResting} ${dot().className}`}
                            label={dot().label}
                            status={dot().status}
                          />
                        )}
                      >
                        <SshConnectingSpinner manualRetryPending={sshAction()?.busy === true} />
                      </Show>
                      <WorkerContextMenu
                        contextMenuFor={rowEl}
                        sshHost={entry()}
                        onRename={canRename()
                          ? beginRename
                          : undefined}
                        sshAction={sshAction()}
                        gatewayUnavailableReason={reconnect.gatewayUnavailableReason(entry().gatewayWorkerId)}
                        isLocalGateway={isLocalGatewayFor(entry().gatewayWorkerId)}
                        gatewayName={showGatewayLabel()
                          ? gatewayNameFor(entry().gatewayWorkerId)
                          : undefined}
                        sshActions={props.sshHostActions}
                      />
                    </div>
                  </div>
                </div>
                {renderSshSubtitle(entry, sshAction, menuTrigger)}
              </>
            )
          }}
        </For>
      </Show>

      <Show when={deletion.target()} keyed>
        {target => (
          <ConfirmDialog
            title={target.kind === 'one'
              ? 'Delete Tunnel'
              : 'Delete All Desktop Tunnels'}
            danger
            busy={deletion.busy()}
            confirmLabel={target.kind === 'one'
              ? 'Delete'
              : 'Delete All'}
            confirmTestId={target.kind === 'one'
              ? 'confirm-delete-tunnel'
              : 'confirm-delete-all-tunnels'}
            onConfirm={() => void deletion.confirm(target)}
            onCancel={() => deletion.close(target)}
          >
            <p>
              {target.kind === 'one'
                ? 'Delete the tunnel '
                : 'Delete all desktop tunnels for Worker '}
              <strong>
                {target.kind === 'one'
                  ? tunnelLabel(target.tunnel)
                  : props.workerInfo(target.workerId)?.name || props.workerName?.(target.workerId) || target.workerId}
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
