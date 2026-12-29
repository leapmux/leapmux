import type { Accessor, Component, JSX } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { NewTabActions, WorkspaceStartActions } from './workspaceStartActions'
import type {
  CheckoutDescriptor,
  CheckoutPlace,
  ChildContext,
  DirectoryDescriptor,
  DirectoryPlace,
  PendingPlace,
  PendingReason,
  PlaceGroup,
  ScratchPlace,
  TabNode,
  UnavailablePinPlace,
  ViewersPlace,
  WorkerProjectionEntry,
} from './workspaceTabTree.model'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { InlineRenameSession, StartInlineRenameOptions } from '~/lib/inlineRenameSession'
import type { TabTapController } from '~/lib/tabDoubleTap'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import type { DiffStats } from '~/stores/repoGit'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps, TerminalDisplayStatus } from '~/stores/tab.types'
import { createDroppable, useDragDropContext } from '@thisbeyond/solid-dnd'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Loader from 'lucide-solid/icons/loader'
import PanelTop from 'lucide-solid/icons/panel-top'
import Plus from 'lucide-solid/icons/plus'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import WifiOff from 'lucide-solid/icons/wifi-off'
import X from 'lucide-solid/icons/x'
import { children, createEffect, createMemo, createSignal, For, Match, on, onCleanup, Show, Switch, useContext } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { CheckoutRefIcons, shouldShowWorkerIcon, TabRefIcons, useIsMultiWorker, WorkerDisplayScope } from '~/components/common/EntityRef'
import * as entityRefStyles from '~/components/common/EntityRef.css'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { InlineRenameInput } from '~/components/common/InlineRenameInput'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { NotificationDot } from '~/components/common/NotificationDot'
import { PinnedMarker } from '~/components/common/PinnedMarker'
import { tabAttentionModeAttr, TabAttentionModeIndicator } from '~/components/common/TabAttentionModeIndicator'
import { sharedTabMenuActions, TabContextMenu } from '~/components/common/TabContextMenu'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { TabTooltip } from '~/components/common/TabTooltip'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { workingTreeKindLabel, WorkingTreeRows } from '~/components/common/WorkingTree'
import { useAgentTabHover } from '~/components/shell/agentTabHover'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX } from '~/components/shell/sectionDragUtils'
import { useOptionalTabDrag } from '~/components/shell/TabDragContext'
import { TabType as CommonTabType } from '~/generated/proto/leapmux/v1/common_pb'
import { buildNoticeLabels } from '~/lib/buildComparison'
import { createStableContext } from '~/lib/createStableContext'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedDraggableRow } from '~/lib/dragRow'
import { createInlineRenameSession } from '~/lib/inlineRenameSession'
import { createKeyLookup, KeyedFor } from '~/lib/keyedRows'
import { createRowWindow, ROW_WINDOW_THRESHOLD, RowGap } from '~/lib/rowWindow'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { isCoarsePointerDevice } from '~/lib/softKeyboard'
import { bindTabRowTapHandlers, createTabTapController } from '~/lib/tabDoubleTap'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { diffStatsFromRepo, hasDiffStats, repoKey } from '~/stores/repoGit'
import { canCloseTab, canRenameTab, isSubagentTab, isTabWorking, tabDetails, tabDisplayLabel, tabKey, terminalDisplayStatus } from '~/stores/tab.helpers'
import { isImageTab } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { terminalStatusClassList } from '../shell/terminalStatus'
import { DiffStatsBadge, RowLabelWithStats } from '../tree/gitStatusUtils'
import * as shared from '../tree/sharedTree.css'
import {
  actionSlot,
  actionSlotResting,
  primaryAction,
  rowWithRestingAction,
  rowWithRestingClusterAction,
  sidebarActions,
  sidebarActionsCluster,
} from '../tree/sidebarActions.css'
import { bindBranchActions, WORKER_OFFLINE_BRANCH_REASON, WORKER_OFFLINE_NEW_TAB_REASON } from './branchActions'
import { BranchContextMenu } from './BranchContextMenu'
import { repoOriginUrlFromKey } from './branchKeys'
import { FolderContextMenu } from './FolderContextMenu'
import { revealWorkspaceRow } from './revealWorkspaceRow'
import { bindNewTabActions } from './workspaceStartActions'
import * as css from './workspaceTabTree.css'
import {
  anyTabHasNotification,
  buildBranchRef,
  buildTree,
  checkoutBranchText,
  checkoutQualifierText,
  childContextFor,
  flattenTabNodes,
  isPendingCandidateTab,
  NO_BRANCH_LABEL,
  tabBuildKey,
  workerProjectionsEqual,
} from './workspaceTabTree.model'
import {
  isWorkspaceTreeRowCollapsed,
  setWorkspaceTreeRowsCollapsed,
  toggleWorkspaceTreeRowCollapsed,
} from './workspaceTabTreeCollapse'

/**
 * The dot a FOLDED row shows for everything under it.
 *
 * `folded()` is read first, so an expanded row never reads `tabs()` and never
 * subscribes to the per-tab signals behind it.
 */
export const RolledUpNotificationDot: Component<{
  folded: () => boolean
  tabs: () => readonly Tab[]
  class?: string | undefined
}> = (props) => {
  const marked = createMemo(() => props.folded() && anyTabHasNotification(props.tabs()))
  return (
    <Show when={marked()}>
      <NotificationDot testId="sidebar-tab-notification" class={props.class} />
    </Show>
  )
}

function workerOfflineReason(
  isOnline: ((workerId: string) => boolean) | undefined,
  workerId: string,
  reason: string,
): string | undefined {
  if (!isOnline || isOnline(workerId))
    return undefined
  return reason
}

function folderMenuActionsFor(
  workspaceId: string,
  workerId: string,
  dir: string,
  startActions: WorkspaceStartActions | undefined,
  checkoutPinId?: string,
): NewTabActions | undefined {
  if (!startActions || !workerId || !dir)
    return undefined
  return bindNewTabActions(startActions, () => ({
    workspaceId,
    workerId,
    checkoutPinId,
    workingDir: dir,
  }))
}

function directoryTooltipText(dir: DirectoryDescriptor, multiWorker: boolean): string {
  const workerName = dir.workerLabel || (multiWorker && dir.workerId
    ? workerInfoStore.getName(dir.workerId) || dir.workerId
    : '')
  return workerName
    ? `${dir.dir} (${workerName})`
    : dir.dir
}

const CheckoutTooltipRows: Component<{ checkout: CheckoutDescriptor, stats?: DiffStats | undefined }> = (props) => {
  const stats = () => props.stats ?? diffStatsFromRepo(props.checkout)
  const flavorProps = () => {
    const f = props.checkout.flavor
    return f !== undefined
      ? { flavor: f }
      : {}
  }
  return (
    <WorkingTreeRows
      isWorktree={props.checkout.isWorktree}
      name={props.checkout.branchName ?? NO_BRANCH_LABEL}
      directory={props.checkout.gitToplevel}
      homeDir={props.checkout.homeDir}
      {...flavorProps()}
      worker={props.checkout.workerLabel}
      workerId={props.checkout.workerId}
      stats={stats()}
    />
  )
}

async function unpinLocation(pins: CheckoutPinsStore, workspaceId: string, ids: readonly string[]) {
  const accountCurrent = pins.captureAccount()
  try {
    await pins.removePins(workspaceId, ids)
    if (!accountCurrent())
      return
    document.querySelector<HTMLElement>(`[data-testid="workspace-item-${CSS.escape(workspaceId)}"] [data-testid="workspace-title"]`)?.closest('button')?.focus()
  }
  catch (error) {
    if (accountCurrent())
      showWarnToast('Could not unpin', error)
  }
}

function pinExplanation(pin: ResolvedPin): string {
  switch (pin.state) {
    case 'replaced': {
      const reason = pin.mismatch || 'The folder or its Git metadata no longer matches this pin.'
      return `${reason} Restore the original folder or unpin and pin the current folder again.`
    }
    case 'missing':
      return 'The Worker cannot find the pinned folder. Restore it at the saved path, then retry.'
    case 'inaccessible':
      return 'The Worker cannot inspect this folder. Check its permissions and Git metadata, then retry.'
    case 'offline':
      return 'The Worker is offline. Reconnect it to verify this pin.'
    case 'unknown':
      return 'The Worker could not verify this pin. Check the connection and retry.'
    case 'loading':
      return 'The Worker is checking this pin.'
    case 'ready':
      return ''
  }
}

async function retryPins(pins: CheckoutPinsStore, workspaceId: string, ids: string[]) {
  const accountCurrent = pins.captureAccount()
  await pins.resolvePins(ids)
  if (!accountCurrent())
    return
  const requested = new Set(ids)
  const unresolved = pins.forWorkspace(workspaceId).find(pin => requested.has(pin.pinId) && pin.state !== 'ready')
  if (unresolved)
    showWarnToast(pinExplanation(unresolved))
}

const LocationItems: Component<{
  workerId: string
  path: string
  pinIds?: string[] | undefined
  checkout?: boolean
  disabledReason?: string | undefined
  actions?: NewTabActions | undefined
}> = (props) => {
  const pins = useContext(CheckoutPinsContext)
  const sel = useRowSelection()
  const identity = () => props.pinIds?.[0]
  const needsPinRetry = () => {
    const ids = props.pinIds
    return !!ids?.length && !props.disabledReason && typeof pins?.ready === 'function' && !ids.some(id => pins.ready(id))
  }
  const change = async () => {
    if (!pins)
      return
    const workspace = sel.workspaceId()
    const ids = props.pinIds
    if (ids?.length) {
      await unpinLocation(pins, workspace, ids)
      return
    }
    if (props.disabledReason)
      return
    const accountCurrent = pins.captureAccount()
    try {
      const result = await pins.preparePin(workspace, props.workerId, props.path)
      if (accountCurrent() && result.kind === 'unknown')
        showWarnToast('The Hub did not confirm the pin. Use Retry Pin Change in the workspace.')
    }
    catch (error) {
      if (accountCurrent())
        showWarnToast('Could not change the pin', error)
    }
  }
  return (
    <Show when={pins && !sel.archived()}>
      <Show when={props.actions}>
        {actions => <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => actions().onNewAgentAdvanced()}>New Tab Here</DisabledReasonMenuItem>}
      </Show>
      <Show when={identity() && props.checkout}>
        <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => pins?.inspectPin(sel.workspaceId(), identity()!)}>Inspect Changes</DisabledReasonMenuItem>
      </Show>
      <Show when={needsPinRetry()}>
        <button type="button" role="menuitem" onClick={() => pins && props.pinIds && void retryPins(pins, sel.workspaceId(), props.pinIds)}>Retry</button>
      </Show>
      <DisabledReasonMenuItem
        reason={identity()
          ? undefined
          : props.disabledReason}
        onClick={() => void change()}
      >
        {identity()
          ? 'Unpin'
          : props.checkout ? 'Pin Checkout' : 'Pin Folder'}
      </DisabledReasonMenuItem>
      <hr />
    </Show>
  )
}

const CheckoutBranchMenu: Component<{
  checkout: CheckoutDescriptor
  branchActions: BranchRefActions
  contextMenuFor?: () => HTMLElement | undefined
  trigger?: (props: DropdownTriggerProps) => JSX.Element
}> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const disabledReason = () => workerOfflineReason(
    actions.isWorkerKnownOnline,
    props.checkout.workerId,
    WORKER_OFFLINE_BRANCH_REASON,
  )
  const newTabActions = () => {
    const startActions = actions.startActions
    if (!startActions)
      return undefined
    // oxlint-disable-next-line solid/reactivity -- click-time target read for this checkout row
    return bindNewTabActions(startActions, () => ({
      workspaceId: sel.workspaceId(),
      workerId: props.checkout.workerId,
      workingDir: props.checkout.gitToplevel,
      checkoutPinId: props.checkout.pinIds?.[0],
    }))
  }
  return (
    <BranchContextMenu
      locationItems={<LocationItems checkout workerId={props.checkout.workerId} path={props.checkout.gitToplevel} pinIds={props.checkout.pinIds} actions={newTabActions()} disabledReason={disabledReason()} />}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      {...(props.trigger !== undefined
        ? { trigger: props.trigger }
        : {})}
      isWorktree={props.checkout.isWorktree}
      workerId={props.checkout.workerId}
      branchName={props.checkout.branchName ?? undefined}
      checkoutPath={props.checkout.gitToplevel}
      repository={() => ({
        workerId: props.checkout.workerId,
        gitToplevel: props.checkout.gitToplevel,
        originUrl: repoOriginUrlFromKey(props.checkout.repoKey),
        isLocal: sel.isLocalWorker(props.checkout.workerId),
      })}
      {...(disabledReason() !== undefined
        ? {
            disabledReason: disabledReason()!,
          }
        : {})}
      {...(props.checkout.branchName === null
        ? { branchMutationDisabledReason: 'This repository has no commits yet' }
        : {})}
      actions={bindBranchActions(
        props.branchActions,
        () => buildBranchRef(sel.workspaceId(), props.checkout, sel.allLiveTabs(), sel.repoGitStore),
      )}
      newTabActions={newTabActions()}
    />
  )
}

// The tab already shows its Worker. Only the checkout or folder icon belongs here.
const ChildContextButton: Component<{ context: ChildContext }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const trigger = (menu?: DropdownTriggerProps) => (
    <Tooltip
      contentFactory={() => props.context.kind === 'checkout'
        ? <CheckoutTooltipRows checkout={props.context} />
        : directoryTooltipText(props.context, useIsMultiWorker())}
    >
      <button
        type="button"
        class={css.childContextButton}
        data-testid="tab-tree-child-context"
        aria-label={props.context.kind === 'checkout'
          ? `${workingTreeKindLabel(props.context.isWorktree)} ${props.context.displayLabel}`
          : `Folder ${props.context.dir}`}
        {...menu}
        onClick={(e) => {
          e.stopPropagation()
          menu?.onClick()
        }}
      >
        <CheckoutRefIcons
          kind={props.context.kind === 'directory' ? 'folder' : props.context.isWorktree ? 'worktree' : 'branch'}
          size="xs"
        />
      </button>
    </Tooltip>
  )

  return (
    <Switch>
      <Match when={props.context.kind === 'checkout'
        ? props.context
        : undefined}
      >
        {checkout => (
          <Show
            when={!sel.archived() && actions.branchActions}
            fallback={trigger()}
          >
            {branchActions => (
              <CheckoutBranchMenu
                checkout={checkout()}
                branchActions={branchActions()}
                trigger={trigger}
              />
            )}
          </Show>
        )}
      </Match>
      <Match when={props.context.kind === 'directory'
        ? props.context
        : undefined}
      >
        {(dir) => {
          const disabledReason = () => workerOfflineReason(
            actions.isWorkerKnownOnline,
            dir().workerId,
            WORKER_OFFLINE_NEW_TAB_REASON,
          )
          const folderActions = () => folderMenuActionsFor(
            sel.workspaceId(),
            dir().workerId,
            dir().dir,
            actions.startActions,
          )
          return (
            <FolderContextMenu
              workerId={dir().workerId}
              dir={dir().dir}
              isLocal={sel.isLocalWorker(dir().workerId)}
              archived={sel.archived()}
              disabledReason={disabledReason()}
              actions={folderActions()}
              trigger={trigger}
            />
          )
        }}
      </Match>
    </Switch>
  )
}

// --- Tab leaf node ---

const TabLeaf: Component<{
  tab: Tab
  terminalStatus: TerminalDisplayStatus | undefined
  isWorking: boolean
  workspaceId: string
  depth: number
  isActive: boolean
  containsCurrent: boolean
  childCount: number
  childContext?: ChildContext | undefined
  onJumpToSourceAgent?: (() => void) | undefined
  onClick: () => void
  tabItemOps: TabItemOps | undefined
  archived: boolean | undefined
  onReopenClosedTab?: () => void
  canReopenClosedTab?: boolean
  childrenOpen?: boolean | undefined
  hiddenChildNotification?: boolean | undefined
  onToggleChildren?: (() => void) | undefined
  onClose?: () => void
  isClosing?: boolean
}> = (props) => {
  const sel = useRowSelection()
  const edit = useRowEditing()
  const details = createMemo(() => tabDetails(props.tab, props.childCount))
  const isEditing = () => edit.session.editingKey() === tabKey(props.tab)
  const canRename = () => edit.session.canRename(props.tab)
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const tabDrag = useOptionalTabDrag()
  const dragDrop = useDragDropContext()
  // oxlint-disable-next-line solid/reactivity -- the row key identifies the stable tab
  const parentDropId = `${SIDEBAR_PARENT_PREFIX}${props.workspaceId}:${props.tab.id}`
  const parentDrop = dragDrop
    ? createDroppable(parentDropId)
    : undefined
  const becomingParent = () => tabDrag?.parentDropId?.() === parentDropId
  const isNativeSubagent = () => isSubagentTab(props.tab)
  const canCloseLeaf = () => canCloseTab(props.archived, props.tab)
  const hasNotificationDot = () => Boolean(props.tab.hasNotification || props.hiddenChildNotification)
  /* oxlint-disable solid/reactivity -- stable identifier for the draggable row */
  const dragRow = createGuardedDraggableRow(
    `${SIDEBAR_TAB_PREFIX}${props.workspaceId}:${props.tab.type}:${props.tab.id}`,
    {
      get title() {
        return tabDisplayLabel(props.tab)
      },
      type: props.tab.type,
    },
    'y',
  )
  /* oxlint-enable solid/reactivity */
  attachDragActivators(() => rowEl(), dragRow.bodyActivators, { touch: 'block' })

  const bindHover = useAgentTabHover(() => props.tab, details, 'sidebar', () =>
    isEditing() || !!props.isClosing || dragRow.isActiveDraggable)
  const tapHandlers = bindTabRowTapHandlers(sel.tapController, {
    key: () => tabKey(props.tab),
    canRename,
    shouldSuppressClick: () => dragRow.isActiveDraggable,
    activate: () => props.onClick(),
    onDoubleTap: () => edit.startEditing(props.tab, { focusSync: true }),
  })

  return (
    <div
      ref={(el) => {
        setRowEl(el)
        bindHover?.(el)
        dragRow.ref(el)
        parentDrop?.(el)
      }}
      class={`${shared.node} ${css.leafNode} ${props.isActive ? shared.nodeSelected : ''} ${dragRow.isActiveDraggable ? css.leafDragging : ''} ${isNativeSubagent()
        ? css.nativeSubagentRow
        : ''}`}
      classList={{
        [rowWithRestingAction]: hasNotificationDot(),
      }}
      style={{
        'padding-left': `${4 + props.depth * 16}px`,
        ...dragRow.style(),
      }}
      role="group"
      tabIndex={0}
      onKeyDown={(event) => {
        if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
          event.preventDefault()
          props.onClick()
        }
      }}
      onPointerDown={tapHandlers.onPointerDown}
      onPointerMove={tapHandlers.onPointerMove}
      onPointerUp={tapHandlers.onPointerUp}
      onPointerCancel={tapHandlers.onPointerCancel}
      onClick={tapHandlers.onClick}
      onDblClick={tapHandlers.onDblClick}
      onAuxClick={(e) => {
        if (e.button !== 1 || !canCloseLeaf() || props.isClosing)
          return
        e.preventDefault()
        e.stopPropagation()
        props.onClose?.()
      }}
      data-testid="tab-tree-leaf"
      data-pinned={props.tab.pinned
        ? 'true'
        : undefined}
      data-closing={props.isClosing
        ? 'true'
        : undefined}
      data-contains-current={props.containsCurrent || undefined}
      aria-current={props.isActive ? 'true' : undefined}
      data-active={props.isActive ? 'true' : 'false'}
      data-tab-key={tabKey(props.tab)}
      data-tab-id={props.tab.id}
      data-parent-tab-id={props.tab.parentTabId || undefined}
      data-attention-mode={tabAttentionModeAttr(props.tab.attentionMode)}
      data-native-subagent={isNativeSubagent()
        ? 'true'
        : undefined}
      data-terminal-status={props.terminalStatus}
      data-parent-drop={becomingParent()
        ? true
        : undefined}
      aria-label={becomingParent()
        ? `Make child of ${tabDisplayLabel(props.tab)}`
        : tabDisplayLabel(props.tab)}
      aria-description={details().description}
    >
      <Show when={props.onToggleChildren} fallback={<div class={css.disclosureSlot} />}>
        {toggle => (
          <button
            type="button"
            class={css.childDisclosure}
            data-disclosure=""
            aria-description={props.containsCurrent ? 'Contains the current tab' : undefined}
            aria-expanded={props.childrenOpen}
            aria-label={`Child Tabs of ${tabDisplayLabel(props.tab)}`}
            onClick={(event) => {
              event.stopPropagation()
              sel.tapController.recordExternalClick('__disclosure__')
              toggle()()
            }}
          >
            <ChevronRight
              size={14}
              style={{
                transform: props.childrenOpen ? 'rotate(90deg)' : undefined,
              }}
            />
          </button>
        )}
      </Show>
      <Show when={becomingParent()}>
        <span class={css.parentDropHint}>
          Make child of
          {' '}
          {tabDisplayLabel(props.tab)}
        </span>
      </Show>
      <TabRefIcons
        tab={props.tab}
        working={props.isWorking}
        {...(props.isClosing !== undefined
          ? { closing: props.isClosing }
          : {})}
        typeIconClass={css.tabIcon}
      />
      <Show when={props.childContext}>
        {ctx => <ChildContextButton context={ctx()} />}
      </Show>
      <Show
        when={!isEditing()}
        fallback={(
          <InlineRenameInput session={edit.session} item={props.tab} class={css.tabRenameInput} />
        )}
      >
        <TabTooltip details={details()} disabled={!!bindHover}>
          <span
            class={css.tabLabel}
            data-testid="sidebar-tab-label"
            classList={terminalStatusClassList(props.terminalStatus)}
          >
            {details().title}
          </span>
        </TabTooltip>
      </Show>
      <Show when={props.isActive && !isEditing()}>
        <Check size={14} class={css.groupIcon} aria-hidden="true" />
      </Show>
      <TabAttentionModeIndicator mode={props.tab.attentionMode} />
      <Show when={props.tab.pinned}>
        <Tooltip text={bindHover ? undefined : 'Pinned'}>
          <PinnedMarker class={css.pin} testId="sidebar-tab-pin" />
        </Tooltip>
      </Show>
      <div class={shared.rowBadges}>
        <Show when={props.tab.type === CommonTabType.AGENT && !!props.tab.additionalDirs?.length && props.tab.additionalDirs}>
          {dirs => <Tooltip text={dirs().join('\n')}><span class="badge compact" data-tab-hover-detail="" data-variant="secondary">{`+${dirs().length}`}</span></Tooltip>}
        </Show>
        <TabStatusBadge details={details()} layout="sidebar" disableTooltip={!!bindHover} />
      </div>
      <DragHandle activators={dragRow.gripActivators} testId="sidebar-tab-drag-handle" />
      <div class={sidebarActions}>
        <Show when={canCloseLeaf()}>
          <IconButton
            icon={X}
            iconSize="sm"
            size="md"
            class={primaryAction}
            title="Close Tab"
            state={props.isClosing ? IconButtonState.Disabled : IconButtonState.Enabled}
            data-testid="workspace-tab-close"
            onPointerDown={e => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation()
              sel.tapController.recordExternalClick('__close__')
              if (props.isClosing)
                return
              props.onClose?.()
            }}
          />
        </Show>
        <div class={actionSlot}>
          <Show when={hasNotificationDot()}>
            <NotificationDot testId="sidebar-tab-notification" class={actionSlotResting} />
          </Show>
          <TabContextMenu
            {...sharedTabMenuActions(props.tab, props.tabItemOps, props.archived)}
            {...(props.onJumpToSourceAgent
              ? { onJumpToSourceAgent: props.onJumpToSourceAgent }
              : {})}
            {...(props.onReopenClosedTab
              ? {
                  onReopenClosedTab: props.onReopenClosedTab,
                  canReopenClosedTab: Boolean(props.canReopenClosedTab),
                }
              : {})}
            trigger={rowContextMenuTrigger({ 'data-testid': 'workspace-tab-menu-trigger', 'title': 'Tab Actions' })}
            contextMenuFor={rowEl}
            data-testid="tab-tree-leaf-menu"
            {...(canRename()
              ? { onRename: () => edit.startEditing(props.tab) }
              : {})}
            {...(!props.archived && props.onClose !== undefined
              ? { onClose: props.onClose }
              : {})}
            {...(props.isClosing !== undefined
              ? { isClosing: props.isClosing }
              : {})}
          />
        </div>
      </div>
    </div>
  )
}

// --- Shared Row Contexts ---

interface RowSelectionContextValue {
  windowed: Accessor<boolean>
  repoGitStore: ReturnType<typeof createRepoGitStore>
  allLiveTabs: () => Tab[]
  childContext: (tab: Tab) => ChildContext | undefined
  sourceAgentOf: (tab: Tab) => Tab | undefined
  workspaceId: Accessor<string>
  archived: Accessor<boolean | undefined>
  activeTabKey: Accessor<string | null>
  currentAncestor: Accessor<string | undefined>
  tabItemOps: Accessor<TabItemOps | undefined>
  onTabClick: (type: TabType, id: string) => void
  tapController: TabTapController
  isCollapsed: (key: string) => boolean
  toggleCollapsed: (key: string) => void
  setCollapsedMany: (keys: readonly string[], collapsed: boolean) => void
  isLocalWorker: (workerId: string) => boolean
  isWorkerStreamOnline: (workerId: string) => boolean
  liveTab: (key: string) => Tab | undefined
  liveTabs: (tabs: readonly Tab[]) => Tab[]
}

interface RowEditingContextValue {
  session: InlineRenameSession<Tab>
  startEditing: (tab: Tab, opts?: StartInlineRenameOptions) => void
}

interface BranchActionsContextValue {
  branchActions?: BranchRefActions | undefined
  startActions?: WorkspaceStartActions | undefined
  isWorkerKnownOnline?: ((workerId: string) => boolean) | undefined
}

const RowSelectionContext = createStableContext<RowSelectionContextValue>('workspace/WorkspaceTabTree#rowSelection')
const RowEditingContext = createStableContext<RowEditingContextValue>('workspace/WorkspaceTabTree#rowEditing')
const BranchActionsContext = createStableContext<BranchActionsContextValue>('workspace/WorkspaceTabTree#branchActions', {})

function useRowSelection(): RowSelectionContextValue {
  const ctx = useContext(RowSelectionContext)
  if (!ctx)
    throw new Error('RowSelectionContext used outside WorkspaceTabTree')
  return ctx
}

function useRowEditing(): RowEditingContextValue {
  const ctx = useContext(RowEditingContext)
  if (!ctx)
    throw new Error('RowEditingContext used outside WorkspaceTabTree')
  return ctx
}

function useBranchActions(): BranchActionsContextValue {
  return useContext(BranchActionsContext)!
}

// --- TabLeafSlot ---

const TabLeafSlot: Component<{ tab: Tab, depth: number, childNodes: readonly TabNode[] }> = (props) => {
  const sel = useRowSelection()
  const isClosingProps = () => {
    const isClosing = sel.tabItemOps()?.closingKeys?.has(tabKey(props.tab))
    return isClosing !== undefined
      ? { isClosing }
      : {}
  }
  const sourceAgent = createMemo(() => sel.sourceAgentOf(props.tab))
  const provenanceAgent = createMemo(() => {
    const agent = sourceAgent()
    if (!agent || agent.id === props.tab.parentTabId)
      return undefined
    return agent
  })
  const childContext = createMemo(() => sel.childContext(props.tab))
  return (
    <TabLeaf
      tab={props.tab}
      childCount={props.childNodes.length}
      childContext={childContext()}
      onJumpToSourceAgent={provenanceAgent()
        ? () => {
            const agent = provenanceAgent()
            if (agent) {
              sel.onTabClick(agent.type, agent.id)
              sel.tabItemOps()?.onRevealSource?.(agent)
            }
          }
        : undefined}
      terminalStatus={terminalDisplayStatus(props.tab, sel.isWorkerStreamOnline)}
      isWorking={!sel.archived() && isTabWorking(props.tab, sel.isWorkerStreamOnline)}
      workspaceId={sel.workspaceId()}
      depth={props.depth}
      isActive={tabKey(props.tab) === sel.activeTabKey()}
      containsCurrent={sel.currentAncestor() === `tab:${tabKey(props.tab)}`}
      onClick={() => sel.onTabClick(props.tab.type, props.tab.id)}
      onToggleChildren={props.childNodes.length > 0
        ? () => sel.setCollapsedMany([`tab:${tabKey(props.tab)}`], !sel.isCollapsed(`tab:${tabKey(props.tab)}`))
        : undefined}
      childrenOpen={!sel.isCollapsed(`tab:${tabKey(props.tab)}`)}
      hiddenChildNotification={sel.isCollapsed(`tab:${tabKey(props.tab)}`) && anyTabHasNotification(sel.liveTabs(flattenTabNodes(props.childNodes)))}
      tabItemOps={sel.tabItemOps()}
      archived={sel.archived()}
      {...(!sel.archived() && sel.tabItemOps()?.onReopenClosedTab
        ? {
            onReopenClosedTab: () => sel.tabItemOps()?.onReopenClosedTab?.(sel.workspaceId()),
            canReopenClosedTab: sel.tabItemOps()?.canReopenClosedTab?.(sel.workspaceId()) ?? false,
          }
        : {})}
      onClose={() => sel.tabItemOps()?.onClose?.(props.tab)}
      {...isClosingProps()}
    />
  )
}

// --- Depth-1 Place Rows ---

const PlaceRowShell: Component<{
  description?: string
  pinned?: boolean | undefined
  start?: (() => void) | undefined
  placeKey: string
  nodes: readonly TabNode[]
  testId: string
  onRowEl?: (el: HTMLElement) => void
  icon: JSX.Element
  label: JSX.Element
  trailing?: JSX.Element
  actions?: JSX.Element
}> = (props) => {
  const sel = useRowSelection()
  // Reading the JSX prop twice creates two menus that both listen on the row.
  const rowActions = children(() => props.actions)
  const expandable = createMemo(() => props.nodes.length > 0)
  const [row, setRow] = createSignal<HTMLElement>()
  const dragDrop = useDragDropContext()
  const tabDrag = useOptionalTabDrag()
  const dropId = () => `${SIDEBAR_TOP_LEVEL_PREFIX}${sel.workspaceId()}:${props.placeKey}`
  if (dragDrop) {
    // solid-dnd reads the element once on mount. Create and attach the
    // droppable together after the row ref runs, with the same owner lifetime.
    createEffect(() => {
      const el = row()
      if (el && expandable())
        createDroppable(dropId())(el)
    })
  }
  const containsCurrent = () => sel.currentAncestor() === props.placeKey
  const actions = useBranchActions()
  const workerOffline = createMemo(() => !!props.scopeWorkerId && actions.isWorkerKnownOnline?.(props.scopeWorkerId) === false)
  const showOffline = () => props.pinned && workerOffline()
  const hasStart = () => !sel.archived() && !workerOffline() && Boolean(props.start)
  // Read `sel.isCollapsed` first so an expanded group never subscribes to its
  // children's per-tab notification signals.
  const hasRolledUpNotification = createMemo(() =>
    sel.isCollapsed(props.placeKey) && anyTabHasNotification(sel.liveTabs(flattenTabNodes(props.nodes))),
  )
  createEffect(on(() => sel.isCollapsed(props.placeKey), (collapsed) => {
    const el = row()
    if (collapsed && !sel.windowed() && el?.nextElementSibling?.contains(document.activeElement))
      el.querySelector<HTMLElement>('[data-disclosure]')?.focus()
  }))

  return (
    <>
      <div
        ref={(el) => {
          props.onRowEl?.(el)
          setRow(el)
        }}
        class={`${shared.node} ${css.placeRow}`}
        aria-description={props.description}
        classList={{
          [rowWithRestingClusterAction]: hasRolledUpNotification() && hasStart(),
          [rowWithRestingAction]: hasRolledUpNotification() && !hasStart(),
        }}
        data-place={props.placeKey}
        data-contains-current={containsCurrent() || undefined}
        tabIndex={!expandable() && props.pinned && props.onRowEl
          ? 0
          : undefined}
        onClick={() => expandable() && sel.toggleCollapsed(props.placeKey)}
        onKeyDown={(e) => {
          if (e.shiftKey && e.key === 'F10') {
            e.preventDefault()
            row()?.querySelector<HTMLElement>('[data-dropdown-trigger]')?.click()
          }
        }}
        data-testid={props.testId}
        data-detach-drop={expandable() && tabDrag?.parentDropId?.() === dropId()
          ? 'true'
          : undefined}
      >
        <Show when={expandable()} fallback={<span class={css.disclosureSlot} />}>
          <button
            type="button"
            class={css.childDisclosure}
            aria-expanded={!sel.isCollapsed(props.placeKey)}
            data-disclosure=""
            aria-label="Toggle Group"
            aria-description={containsCurrent()
              ? 'Contains the current tab'
              : undefined}
            onClick={(e) => {
              e.stopPropagation()
              sel.toggleCollapsed(props.placeKey)
            }}
          >
            <ChevronRight
              size={14}
              class={`${shared.chevron} ${!sel.isCollapsed(props.placeKey)
                ? shared.chevronExpanded
                : ''}`}
            />
          </button>
        </Show>
        {props.icon}
        {props.label}
        <Show when={props.pinned}>
          <Tooltip text="Pinned">
            <PinnedMarker class={css.pin} />
          </Tooltip>
        </Show>
        <div class={shared.rowBadges}>
          {props.trailing}
          <Show when={showOffline()}>
            <span class="badge compact" data-variant="secondary">Offline</span>
          </Show>
        </div>
        <Show when={hasStart() || rowActions() !== undefined || hasRolledUpNotification()}>
          <div class={hasStart() ? sidebarActionsCluster : sidebarActions}>
            <Show when={hasStart() && props.start}>
              {start => (
                <IconButton
                  icon={Plus}
                  size="md"
                  class={primaryAction}
                  title="New Tab Here"
                  aria-label="New Tab Here"
                  onPointerDown={e => e.stopPropagation()}
                  onClick={(e) => {
                    e.stopPropagation()
                    start()()
                  }}
                />
              )}
            </Show>
            <Show when={rowActions() !== undefined || hasRolledUpNotification()}>
              <div class={actionSlot}>
                <Show when={hasRolledUpNotification()}>
                  <NotificationDot testId="sidebar-tab-notification" class={actionSlotResting} />
                </Show>
                {rowActions()}
              </div>
            </Show>
          </div>
        </Show>
      </div>
    </>
  )
}

const CheckoutPlaceRow: Component<{ place: Accessor<CheckoutPlace> }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const stats = createMemo(() => {
    const place = props.place()
    if (place.nodes.length)
      return diffStatsFromRepo(place)
    const repo = sel.repoGitStore.peek(repoKey(place.workerId, place.gitToplevel))
    return repo?.gitStatusSeen && !repo.errorHint
      ? diffStatsFromRepo(repo)
      : undefined
  })

  const tooltip = () => <CheckoutTooltipRows checkout={props.place()} stats={stats()} />

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      pinned={!!props.place().pinIds?.length}
      start={actions.startActions
        ? () => actions.startActions?.onNewAgentAt({
            workspaceId: sel.workspaceId(),
            workerId: props.place().workerId,
            workingDir: props.place().gitToplevel,
            checkoutPinId: props.place().pinIds?.[0],
          })
        : undefined}
      testId="tab-tree-branch-group"
      onRowEl={setRowEl}
      icon={(
        <CheckoutRefIcons
          kind={props.place().isWorktree
            ? 'worktree'
            : 'branch'}
          workerId={props.place().workerId}
          size="sm"
          typeIconClass={css.groupIcon}
          iconLabel={workingTreeKindLabel(props.place().isWorktree)}
        />
      )}
      label={(
        <RowLabelWithStats
          label={(
            <span class={css.checkoutLabel} data-testid="checkout-label">
              <span class={css.repository}>{props.place().shortRepo}</span>
              <span class={css.branch}>{checkoutBranchText(props.place().branchName)}</span>
              <Show when={props.place().qualifier}>
                {suffix => <span class={css.qualifier}>{checkoutQualifierText(suffix())}</span>}
              </Show>
            </span>
          )}
          showWhen="always"
          tooltipContent={tooltip()}
          stats={undefined}
        />
      )}
      trailing={(
        <Show when={hasDiffStats(stats()) && stats()}>
          {diff => (
            <Tooltip contentFactory={tooltip}>
              <DiffStatsBadge stats={diff()} />
            </Tooltip>
          )}
        </Show>
      )}
      actions={(
        <Show when={!sel.archived() && props.place().gitToplevel !== ''
          ? actions.branchActions
          : undefined}
        >
          {branchActions => (
            <CheckoutBranchMenu
              checkout={props.place()}
              branchActions={branchActions()}
              contextMenuFor={rowEl}
            />
          )}
        </Show>
      )}
    />
  )
}

const DirectoryPlaceRow: Component<{ place: Accessor<DirectoryPlace> }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const menuDisabledReason = createMemo(() => workerOfflineReason(
    actions.isWorkerKnownOnline,
    props.place().workerId,
    WORKER_OFFLINE_NEW_TAB_REASON,
  ))
  const folderActions = () => folderMenuActionsFor(
    sel.workspaceId(),
    props.place().workerId,
    props.place().dir,
    actions.startActions,
    props.place().pinIds?.[0],
  )

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      pinned={!!props.place().pinIds?.length}
      start={folderActions()?.onNewAgentAdvanced}
      testId="tab-tree-directory-group"
      onRowEl={setRowEl}
      icon={(
        <CheckoutRefIcons
          kind="folder"
          workerId={props.place().workerId}
          size="sm"
          typeIconClass={css.groupIcon}
        />
      )}
      label={(
        <RowLabelWithStats
          label={props.place().displayLabel}
          tooltipLabel={directoryTooltipText(props.place(), useIsMultiWorker())}
          showWhen="always"
          stats={undefined}
        />
      )}
      actions={(
        <FolderContextMenu
          locationItems={<LocationItems workerId={props.place().workerId} path={props.place().dir} pinIds={props.place().pinIds} actions={folderActions()} disabledReason={menuDisabledReason()} />}
          contextMenuFor={rowEl}
          workerId={props.place().workerId}
          dir={props.place().dir}
          isLocal={sel.isLocalWorker(props.place().workerId)}
          archived={sel.archived()}
          disabledReason={menuDisabledReason()}
          actions={folderActions()}
        />
      )}
    />
  )
}

const UnavailablePinRow: Component<{ place: Accessor<UnavailablePinPlace>, pins: CheckoutPinsStore }> = (props) => {
  const sel = useRowSelection()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const description = () => {
    const { pin } = props.place()
    return [
      pin.path,
      pinExplanation(pin),
    ].filter(Boolean).join('\n')
  }
  const tooltip = () => (
    <>
      <Show when={props.place().pin.path}>{path => <div>{path()}</div>}</Show>
      <div>{pinExplanation(props.place().pin)}</div>
    </>
  )
  return (
    <PlaceRowShell
      pinned
      placeKey={props.place().key}
      nodes={props.place().nodes}
      testId="tab-tree-unavailable-pin"
      description={description()}
      onRowEl={setRowEl}
      icon={<CheckoutRefIcons kind="folder" workerId={props.place().pin.workerId} size="sm" />}
      label={(
        <Tooltip contentFactory={tooltip}>
          <span class={css.tabLabel}>{props.place().displayLabel}</span>
        </Tooltip>
      )}
      trailing={(
        <Show when={props.place().statusLabel}>
          {status => (
            <Tooltip contentFactory={tooltip}>
              <span class="badge compact" data-variant="warning">{status()}</span>
            </Tooltip>
          )}
        </Show>
      )}
      actions={(
        <DropdownMenu contextMenuFor={rowEl} trigger={rowContextMenuTrigger({ 'data-testid': 'unavailable-pin-menu' })}>
          <button type="button" role="menuitem" onClick={() => void retryPins(props.pins, sel.workspaceId(), props.place().pinIds)}>Retry</button>
          <Show when={!sel.archived()}>
            <button type="button" role="menuitem" onClick={() => void unpinLocation(props.pins, sel.workspaceId(), props.place().pinIds)}>Unpin</button>
          </Show>
        </DropdownMenu>
      )}
    />
  )
}

const ViewersPlaceRow: Component<{ place: Accessor<ViewersPlace> }> = (props) => {
  const sel = useRowSelection()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const count = () => props.place().nodes.length
  const unpinnedViewerTabs = createMemo(() => props.place().nodes.map(n => n.tab).filter(t => !t.pinned))
  const closeAll = () => {
    const tabs = unpinnedViewerTabs()
    if (tabs.length > 0)
      sel.tabItemOps()?.onCloseTabs?.(tabs)
  }

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      testId="tab-tree-viewers-group"
      onRowEl={setRowEl}
      icon={<PanelTop size={14} class={css.groupIcon} />}
      label={<RowLabelWithStats label={props.place().displayLabel} stats={undefined} />}
      trailing={(
        <Show when={sel.isCollapsed(props.place().key)}>
          <span class="badge compact" data-variant="secondary">{count()}</span>
        </Show>
      )}
      actions={(
        <Show when={!sel.archived() && sel.tabItemOps()?.onCloseTabs !== undefined}>
          <DropdownMenu
            trigger={rowContextMenuTrigger({ 'data-testid': 'viewers-row-menu-trigger' })}
            contextMenuFor={rowEl}
            data-testid="viewers-context-menu"
          >
            <DisabledReasonMenuItem
              reason={unpinnedViewerTabs().length > 0
                ? undefined
                : 'All viewer tabs are pinned'}
              onClick={closeAll}
              data-testid="viewers-close-all"
            >
              <Icon icon={X} size="sm" />
              Close All Viewers
            </DisabledReasonMenuItem>
          </DropdownMenu>
        </Show>
      )}
    />
  )
}

export interface PendingPlaceActions {
  onUpdateWorker?: (workerId: string) => void
  onRetryStream?: (workerId: string) => void
  onVerifyWorkerKey?: (workerId: string) => void
}

const PendingPlaceRow: Component<{
  place: Accessor<PendingPlace>
  pendingActions?: PendingPlaceActions | undefined
}> = (props) => {
  const reason = createMemo(() => props.place().reason)
  const workerId = createMemo(() => props.place().workerId)
  const hasBuildNotice = () => Object.hasOwn(buildNoticeLabels, reason())
  const action = createMemo((): { label: string, testId: string, run: () => void } | undefined => {
    const actions = props.pendingActions
    if (!actions || !workerId())
      return undefined
    const curReason = reason()
    if (hasBuildNotice() && actions.onUpdateWorker) {
      return {
        label: curReason === 'update_available'
          ? 'Update'
          : 'Details',
        testId: 'pending-action-update',
        run: () => {
          const targetId = workerId()
          if (targetId)
            actions.onUpdateWorker?.(targetId)
        },
      }
    }
    if ((curReason === 'stalled' || curReason === 'disconnected') && actions.onRetryStream) {
      return {
        label: 'Retry',
        testId: 'pending-action-retry',
        run: () => {
          const targetId = workerId()
          if (targetId)
            actions.onRetryStream?.(targetId)
        },
      }
    }
    if (curReason === 'key_pin_rejected' && actions.onVerifyWorkerKey) {
      return {
        label: 'Verify',
        testId: 'pending-action-verify',
        run: () => {
          const targetId = workerId()
          if (targetId)
            actions.onVerifyWorkerKey?.(targetId)
        },
      }
    }
    return undefined
  })

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      testId="tab-tree-pending-group"
      icon={(
        <span class={entityRefStyles.iconPair}>
          <Switch fallback={<Loader size={14} class={css.groupIconMuted} />}>
            <Match when={hasBuildNotice() || reason() === 'stalled' || reason() === 'disconnected'}>
              <TriangleExclamationPoint size={14} class={css.groupIconWarning} />
            </Match>
            <Match when={reason() === 'key_pin_rejected'}>
              <ShieldAlert size={14} class={css.groupIconWarning} />
            </Match>
            <Match when={reason() === 'offline' || reason() === 'unavailable'}>
              <WifiOff size={14} class={css.groupIconMuted} />
            </Match>
          </Switch>
          <Show when={shouldShowWorkerIcon(workerId())}>
            <WorkerIcon workerId={workerId()!} size="sm" />
          </Show>
        </span>
      )}
      label={<RowLabelWithStats label={props.place().displayLabel} stats={undefined} />}
      trailing={(
        <Show when={action()}>
          {act => (
            <button
              type="button"
              class={`outline ${css.pendingInlineAction}`}
              data-testid={act().testId}
              onClick={(e) => {
                e.stopPropagation()
                act().run()
              }}
            >
              {act().label}
            </button>
          )}
        </Show>
      )}
    />
  )
}

export function isTreeArrow(event: KeyboardEvent) {
  return !event.defaultPrevented && !event.isComposing && !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey
    && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')
}

// --- Public API ---

export interface WorkspaceTabTreeProps {
  scroller?: Accessor<HTMLElement | undefined> | undefined
  largeSection?: boolean
  tabs: Tab[]
  activeTabKey: string | null
  onTabClick: (type: TabType, id: string) => void
  tabItemOps?: TabItemOps
  archived?: boolean
  workspaceId: string
  tileOrder?: readonly string[]
  workerInfoFn?: (id: string) => WorkerInfo | null
  isWorkerKnownOnline?: (workerId: string) => boolean
  resolvePendingReason?: (workerId: string) => PendingReason
  pendingActions?: PendingPlaceActions
  branchActions?: BranchRefActions
  startActions?: WorkspaceStartActions
  isLocalWorkerFn: (workerId: string) => boolean
  isWorkerStreamOnline: (workerId: string) => boolean
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

function resolvedPinsEqual(a: readonly ResolvedPin[], b: readonly ResolvedPin[]): boolean {
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]!
    const y = b[i]!
    if (x.pinId !== y.pinId || x.workerId !== y.workerId || x.path !== y.path || x.state !== y.state || x.mismatch !== y.mismatch
      || x.gitToplevel !== y.gitToplevel || x.repoRoot !== y.repoRoot || x.originUrl !== y.originUrl
      || x.branchName !== y.branchName || x.isWorktree !== y.isWorktree || x.repoLabel !== y.repoLabel) {
      return false
    }
  }
  return true
}

export const WorkspaceTabTree: Component<WorkspaceTabTreeProps> = (props) => {
  const tapController = createTabTapController()
  onCleanup(() => tapController.dispose())
  const pins = useContext(CheckoutPinsContext)
  const places = createMemo<readonly ResolvedPin[]>(
    () => pins?.forWorkspace(props.workspaceId) ?? [],
    [],
    { equals: resolvedPinsEqual },
  )

  const tabsProjection = createMemo<readonly string[]>(
    () => props.tabs.map(t => tabBuildKey(t, props.repoGitStore)),
    [],
    { equals: shallowEqualArrays },
  )
  const tileOrderProjection = createMemo<readonly string[]>(
    () => props.tileOrder ?? [],
    [],
    { equals: shallowEqualArrays },
  )
  const workersProjection = createMemo<readonly WorkerProjectionEntry[]>(
    () => {
      const fn = props.workerInfoFn
      if (!fn)
        return []
      const ids = new Set(places().map(p => p.workerId))
      for (const t of props.tabs) {
        if (t.workerId)
          ids.add(t.workerId)
      }
      return [...ids].sort().map(id => ({
        id,
        info: fn(id),
        cachedName: fn === workerInfoStore.workerInfo
          ? (workerInfoStore.getName(id) || undefined)
          : undefined,
      }))
    },
    [],
    { equals: workerProjectionsEqual },
  )
  const effectiveResolvePendingReason = (): ((workerId: string) => PendingReason) | undefined => {
    if (props.resolvePendingReason)
      return props.resolvePendingReason
    const onlineFn = props.isWorkerKnownOnline
    if (!onlineFn)
      return undefined
    return (workerId: string): PendingReason => (onlineFn(workerId)
      ? 'loading'
      : 'offline')
  }
  const onlineProjection = createMemo<readonly string[]>(
    () => {
      const reasonFn = effectiveResolvePendingReason()
      if (!reasonFn)
        return []
      const ids = new Set<string>()
      for (const t of props.tabs) {
        if (t.workerId && isPendingCandidateTab(t))
          ids.add(t.workerId)
      }
      if (ids.size === 0)
        return []
      return [...ids].sort().map(id => `${id}:${reasonFn(id)}`)
    },
    [],
    { equals: shallowEqualArrays },
  )
  const tree = createMemo(
    on(
      () => [
        tabsProjection(),
        tileOrderProjection(),
        workersProjection(),
        onlineProjection(),
        places(),
      ] as const,
      () => buildTree(
        props.tabs,
        props.repoGitStore,
        props.tileOrder,
        props.workerInfoFn,
        effectiveResolvePendingReason(),
        places(),
      ),
    ),
  )

  const placeByKey = createKeyLookup<PlaceGroup>(
    () => tree().places,
    p => p.key,
  )
  const tabByKey = createKeyLookup(() => props.tabs, tabKey)

  // --- Tab rename editing state ---
  const canRename = (tab: Tab) =>
    canRenameTab(props.archived, tab) && Boolean(props.tabItemOps?.onRename)

  const renameSession = createInlineRenameSession<Tab>({
    keyOf: tabKey,
    labelOf: tabDisplayLabel,
    lookup: key => tabByKey().get(key),
    canRename,
    onCommit: (tab, value) => props.tabItemOps?.onRename?.(tab, value),
    registerEditing: fn => props.tabItemOps?.registerEditing?.(fn),
  })

  const startEditing = (tab: Tab, startOpts?: StartInlineRenameOptions) => {
    renameSession.startEditing(tab, startOpts)
  }

  createEffect(on(() => Boolean(props.tabItemOps?.mobileDrawerOpen), (open, prevOpen) => {
    if (prevOpen && !open)
      renameSession.cancelEdit()
  }))

  const isCollapsed = (key: string) => isWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const toggleCollapsed = (key: string) => toggleWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const setCollapsedMany = (keys: readonly string[], value: boolean) =>
    setWorkspaceTreeRowsCollapsed(props.workspaceId, keys, value)

  // In a large section, render the visible part of the whole tree. A window
  // per folder would still mount thousands of rows for one tab per folder.
  const windowed = createMemo(() => !!props.scroller && (props.largeSection ?? props.tabs.length > ROW_WINDOW_THRESHOLD))
  const displayLocations = createMemo(() => {
    const byKey = new Map<string, { node: TabNode, parent: string | undefined, placeKey: string, depth: number }>()
    for (const place of tree().places) {
      const stack: { node: TabNode, parent: string | undefined, depth: number }[]
        = place.nodes.map(node => ({ node, parent: undefined, depth: 1 }))
      while (stack.length) {
        const entry = stack.pop()!
        const key = tabKey(entry.node.tab)
        byKey.set(key, { ...entry, placeKey: place.key })
        const children = entry.node.children
        for (let i = children.length - 1; i >= 0; i--)
          stack.push({ node: children[i]!, parent: key, depth: entry.depth + 1 })
      }
    }
    return byKey
  })

  let treeElement: HTMLDivElement | undefined
  const tabRow = (key: string) => treeElement?.querySelector<HTMLElement>(`[data-tab-key="${CSS.escape(key)}"]`)

  const [focusKey, setFocusKey] = createSignal<string>()
  function focusTab(key: string) {
    setFocusKey(`tab:${key}`)
    tabRow(key)?.focus()
  }

  function focusGroup(key: string) {
    setFocusKey(key)
    // Place keys can contain NUL, which cannot appear in a CSS selector.
    const group = Array.from(treeElement?.querySelectorAll<HTMLElement>('[data-place]') ?? [])
      .find(el => el.dataset.place === key)
    group?.querySelector<HTMLElement>('[data-disclosure]')?.focus()
  }

  function navigateTabTree(event: KeyboardEvent & { currentTarget: HTMLDivElement }) {
    const target = event.target
    if (!isTreeArrow(event) || !(target instanceof HTMLElement) || !target.matches('[data-disclosure], [data-tab-key], [data-place]'))
      return
    const row = target.closest<HTMLElement>('[data-place], [data-tab-key]')
    if (!row)
      return
    const key = row.dataset.tabKey
    const location = key
      ? displayLocations().get(key)
      : undefined
    const place = row.dataset.place
    const children = place !== undefined
      ? placeByKey().get(place)?.nodes
      : location?.node.children
    const collapseKey = place ?? `tab:${key}`
    const right = event.key === 'ArrowRight'
    if (children?.length && isCollapsed(collapseKey) === right) {
      setCollapsedMany([collapseKey], !right)
    }
    else if (right && children?.[0]) {
      focusTab(tabKey(children[0].tab))
    }
    else if (!right && location) {
      if (location.parent)
        focusTab(location.parent)
      else
        focusGroup(location.placeKey)
    }
    else {
      return
    }
    event.preventDefault()
    event.stopPropagation()
  }

  // Walk the displayed lineage. A cross-checkout child appears under its
  // parent, even when the child belongs to a different checkout.
  function ancestors(key: string): string[] {
    const locations = displayLocations()
    const location = locations.get(key)
    if (!location)
      return []
    const keys: string[] = []
    for (let parent = location.parent; parent; parent = locations.get(parent)?.parent)
      keys.push(`tab:${parent}`)
    keys.push(location.placeKey)
    return keys.reverse()
  }

  createEffect(() => {
    const request = props.tabItemOps?.sidebarFocusRequest
    if (request?.workspaceId !== props.workspaceId || !request.tabKey)
      return
    const key = request.tabKey
    setCollapsedMany(ancestors(key), false)
    revealWorkspaceRow(
      () => tabRow(key),
      request.focus,
      props.tabItemOps?.onSidebarRevealHandled,
    )
  })

  // Only the outermost collapsed ancestor is visible.
  const currentAncestor = createMemo(() => props.activeTabKey
    ? ancestors(props.activeTabKey).find(isCollapsed)
    : undefined)

  const selection: RowSelectionContextValue = {
    windowed,
    get repoGitStore() {
      return props.repoGitStore
    },
    allLiveTabs: () => props.tabs,
    childContext: (tab) => {
      const parentKey = displayLocations().get(tabKey(tab))?.parent
      const parent = parentKey
        ? tabByKey().get(parentKey)
        : undefined
      if (!parent)
        return undefined
      return childContextFor(tab, parent, props.repoGitStore, props.workerInfoFn)
    },
    sourceAgentOf: (tab) => {
      const agentId = isImageTab(tab)
        ? tab.imageAgentId
        : tab.type === CommonTabType.ARTIFACT || tab.type === CommonTabType.ARTIFACT_GROUP
          ? tab.artifactOriginAgentId
          : undefined
      if (!agentId)
        return undefined
      return tabByKey().get(tabKey({ type: CommonTabType.AGENT, id: agentId }))
    },
    workspaceId: () => props.workspaceId,
    archived: () => props.archived,
    activeTabKey: () => currentAncestor()
      ? null
      : props.activeTabKey,
    currentAncestor,
    tabItemOps: () => props.tabItemOps,
    onTabClick: (type, id) => props.onTabClick(type, id),
    tapController,
    isCollapsed,
    toggleCollapsed,
    setCollapsedMany,
    isLocalWorker: workerId => props.isLocalWorkerFn(workerId),
    isWorkerStreamOnline: workerId => props.isWorkerStreamOnline(workerId),
    liveTab: key => tabByKey().get(key),
    liveTabs: tabs => tabs
      .map(t => tabByKey().get(tabKey(t)))
      .filter((t): t is Tab => t !== undefined),
  }
  const editing: RowEditingContextValue = {
    session: renameSession,
    startEditing,
  }
  const actions: BranchActionsContextValue = {
    get branchActions() {
      return props.branchActions
    },
    get startActions() {
      return props.startActions
    },
    get isWorkerKnownOnline() {
      return props.isWorkerKnownOnline
    },
  }

  const Place = (place: Accessor<PlaceGroup>) => (
    <Switch>
      <Match when={place().kind === 'checkout'}>
        <CheckoutPlaceRow place={place as Accessor<CheckoutPlace>} />
      </Match>
      <Match when={place().kind === 'directory'}>
        <DirectoryPlaceRow place={place as Accessor<DirectoryPlace>} />
      </Match>
      <Match when={place().kind === 'scratch'}>
        <PlaceRowShell
          placeKey={place().key}
          nodes={place().nodes}
          testId="tab-tree-scratch-group"
          icon={<CheckoutRefIcons kind="folder" workerId={(place() as ScratchPlace).workerId} size="sm" />}
          label={<span class={css.tabLabel}>{place().displayLabel}</span>}
        />
      </Match>
      <Match when={place().kind === 'unavailable' && pins}>
        {pinStore => <UnavailablePinRow place={place as Accessor<UnavailablePinPlace>} pins={pinStore()} />}
      </Match>
      <Match when={place().kind === 'viewers'}>
        <ViewersPlaceRow place={place as Accessor<ViewersPlace>} />
      </Match>
      <Match when={place().kind === 'pending'}>
        <PendingPlaceRow
          place={place as Accessor<PendingPlace>}
          pendingActions={props.pendingActions}
        />
      </Match>
    </Switch>
  )

  const visibleKeys = createMemo(() => {
    const keys: string[] = []
    for (const place of tree().places) {
      keys.push(place.key)
      if (windowed() && isCollapsed(place.key))
        continue
      const stack = place.nodes.slice().reverse()
      while (stack.length) {
        const node = stack.pop()!
        const key = `tab:${tabKey(node.tab)}`
        keys.push(key)
        if (!isCollapsed(key)) {
          for (let i = node.children.length - 1; i >= 0; i--)
            stack.push(node.children[i]!)
        }
      }
    }
    return keys
  })
  const drag = useOptionalTabDrag()
  const rowHeight = isCoarsePointerDevice() ? 36 : 28
  const rows = createRowWindow({
    keys: visibleKeys,
    enabled: windowed,
    focusKey,
    rowHeight,
    list: () => treeElement,
    scroller: () => props.scroller?.(),
    retain: () => {
      const request = props.tabItemOps?.sidebarFocusRequest
      const editing = renameSession.editingKey()
      const dragged = drag?.draggedTabKey()
      return [
        currentAncestor() ?? `tab:${props.activeTabKey}`,
        request?.workspaceId === props.workspaceId && request.tabKey ? `tab:${request.tabKey}` : undefined,
        editing && `tab:${editing}`,
        dragged && `tab:${dragged}`,
      ]
    },
  })

  // Keep one keyed owner per place and one per tab on both sides of the
  // threshold. The small tree keeps collapsed children for its transition.
  const mounted = createMemo(() => {
    const groups = new Map<string, { header: boolean, tabs: string[] }>()
    for (const key of rows.keys()) {
      const tab = key.startsWith('tab:')
      const place = tab ? displayLocations().get(key.slice(4))?.placeKey : key
      if (!place)
        continue
      let group = groups.get(place)
      if (!group) {
        group = { header: !tab, tabs: [] }
        groups.set(place, group)
      }
      if (tab)
        group.tabs.push(key)
    }
    return groups
  })

  const renderTab = (key: string) => {
    const id = key.slice(4)
    // A folded group removes its rows from the window. Move focus while
    // the browser still knows which row held it.
    onCleanup(() => {
      const focused = document.activeElement?.closest<HTMLElement>('[data-tab-key]')
      if (focused?.dataset.tabKey !== id || !treeElement?.contains(focused))
        return
      const folded = ancestors(id).find(isCollapsed)
      if (folded?.startsWith('tab:'))
        focusTab(folded.slice(4))
      else if (folded)
        focusGroup(folded)
    })
    const location = () => displayLocations().get(id)
    const parentWorker = () => {
      const entry = location()
      if (!entry)
        return undefined
      if (entry.parent)
        return selection.liveTab(entry.parent)?.workerId
      const place = placeByKey().get(entry.placeKey)
      return place?.kind === 'viewers' ? undefined : place?.workerId
    }
    return (
      <Show when={selection.liveTab(id)}>
        {tab => (
          <WorkerDisplayScope workerId={parentWorker()}>
            <TabLeafSlot tab={tab()} depth={location()?.depth ?? 1} childNodes={location()?.node.children ?? []} />
          </WorkerDisplayScope>
        )}
      </Show>
    )
  }

  return (
    <RowSelectionContext.Provider value={selection}>
      <RowEditingContext.Provider value={editing}>
        <BranchActionsContext.Provider value={actions}>
          <div
            ref={treeElement}
            class={css.treeWrapper}
            data-testid="workspace-tab-tree"
            onKeyDown={navigateTabTree}
            onFocusIn={(event) => {
              const row = event.target.closest<HTMLElement>('[data-place], [data-tab-key]')
              if (row)
                setFocusKey(row.dataset.place ?? `tab:${row.dataset.tabKey}`)
            }}
          >
            <KeyedFor each={[...mounted().keys()]} lookup={key => mounted().get(key)}>
              {(group, placeKey) => (
                <>
                  <Show when={group().header}>
                    <RowGap height={rows.before(placeKey)} />
                    <Show when={placeByKey().get(placeKey)}>{Place}</Show>
                  </Show>
                  <Show when={group().tabs.length > 0}>
                    <div class={shared.childrenWrapper} classList={{ [shared.childrenWrapperExpanded]: !isCollapsed(placeKey) }}>
                      <div class={shared.childrenInner}>
                        <For each={group().tabs}>
                          {key => (
                            // Keep the gap on a stable node. Inserting a sibling
                            // before a retained row can detach its focused control.
                            <div style={{ 'padding-top': `${rows.before(key)}px`, 'overflow-anchor': 'none' }}>
                              {renderTab(key)}
                            </div>
                          )}
                        </For>
                      </div>
                    </div>
                  </Show>
                </>
              )}
            </KeyedFor>
            <RowGap height={rows.after()} />
          </div>
        </BranchActionsContext.Provider>
      </RowEditingContext.Provider>
    </RowSelectionContext.Provider>
  )
}

export { flattenTabNodes }
