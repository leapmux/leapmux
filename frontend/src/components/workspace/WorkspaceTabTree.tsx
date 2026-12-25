import type { Accessor, Component, JSX } from 'solid-js'
import type {
  CheckoutDescriptor,
  CheckoutPlace,
  ChildContext,
  DirectoryPlace,
  PendingPlace,
  PlaceGroup,
  ScratchPlace,
  TabNode,
  TabTree,
  UnavailablePinPlace,
  ViewersPlace,
} from './workspaceTabTree.model'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { DiffStats } from '~/stores/repoGit'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps, TerminalDisplayStatus } from '~/stores/tab.types'
import { createDroppable, useDragDropContext } from '@thisbeyond/solid-dnd'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Folder from 'lucide-solid/icons/folder'
import Loader from 'lucide-solid/icons/loader'
import PanelTop from 'lucide-solid/icons/panel-top'
import Pin from 'lucide-solid/icons/pin'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import WifiOff from 'lucide-solid/icons/wifi-off'
import X from 'lucide-solid/icons/x'
import { children, createEffect, createMemo, createSignal, Match, on, Show, Switch, useContext } from 'solid-js'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { NotificationDot } from '~/components/common/NotificationDot'
import { sharedTabMenuActions, TabContextMenu } from '~/components/common/TabContextMenu'
import { TabProgressWash } from '~/components/common/TabProgressWash'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { TabTypeIcon } from '~/components/common/TabTypeIcon'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkingTreeIcon, workingTreeKindLabel, WorkingTreeRows } from '~/components/common/WorkingTree'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX } from '~/components/shell/sectionDragUtils'
import { useOptionalTabDrag } from '~/components/shell/TabDragContext'
import { TabType as CommonTabType } from '~/generated/proto/leapmux/v1/common_pb'
import { buildNoticeLabels } from '~/lib/buildComparison'
import { createStableContext } from '~/lib/createStableContext'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedDraggableRow } from '~/lib/dragRow'
import { createKeyedRows, createKeyLookup, createStableKeys, KeyedFor } from '~/lib/keyedRows'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { diffStatsFromRepo } from '~/stores/repoGit'
import { canCloseTab, canRenameTab, isSubagentTab, isTabWorking, tabDisplayLabel, tabKey, tabProgressView, tabTooltipShowWhen, tabTooltipText, terminalDisplayStatus } from '~/stores/tab.helpers'
import { isImageTab } from '~/stores/tab.types'
import { terminalStatusClassList } from '../shell/terminalStatus'
import { RowLabelWithStats } from '../tree/gitStatusUtils'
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
import { WORKER_OFFLINE_NEW_TAB_REASON } from './branchActions'
import { FolderContextMenu } from './FolderContextMenu'
import { CheckoutBranchMenu, DirectoryMenu, folderMenuActionsFor, newTabHere, NewTabHereButton, offlineReason, pinExplanation, retryPins, unpinLocation, usePlaceActions } from './placeMenus'
import { revealWorkspaceRow } from './revealWorkspaceRow'
import { menuItem } from './workspaceMenuItem'
import * as css from './workspaceTabTree.css'
import {
  anyTabHasNotification,
  checkoutBranchText,
  checkoutPlaceStats,
  checkoutQualifierText,
  childContextFor,
  flattenTabNodes,
  NO_BRANCH_LABEL,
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

export const CheckoutTooltipRows: Component<{
  checkout: CheckoutDescriptor
  stats?: DiffStats | undefined
  /** The tooltip shows the branch already, as the title of a workspace. */
  hideBranch?: boolean
}> = (props) => {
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
      hideName={props.hideBranch}
      directory={props.checkout.gitToplevel}
      homeDir={props.checkout.homeDir}
      {...flavorProps()}
      worker={props.checkout.workerLabel}
      stats={stats()}
    />
  )
}

// --- Interactive Child Context Pill ---

const ChildContextPill: Component<{ context: ChildContext }> = (props) => {
  const sel = useRowSelection()
  const actions = usePlaceActions()

  return (
    <Switch>
      <Match when={props.context.kind === 'checkout'
        ? props.context
        : undefined}
      >
        {(checkout) => {
          const pillButton = (triggerProps?: DropdownTriggerProps) => (
            <Tooltip
              showWhen="always"
              content={<CheckoutTooltipRows checkout={checkout()} />}
            >
              <button
                type="button"
                class={css.childContextPill}
                data-testid="tab-tree-child-context-pill"
                {...triggerProps}
                onClick={(e) => {
                  e.stopPropagation()
                  triggerProps?.onClick()
                }}
              >
                <WorkingTreeIcon
                  isWorktree={checkout().isWorktree}
                  size="xs"
                />
                <span class={css.childContextPillText}>{checkout().displayLabel}</span>
              </button>
            </Tooltip>
          )
          return (
            <Show
              when={!sel.archived() && actions.branchActions
                ? actions.branchActions
                : undefined}
              fallback={pillButton()}
            >
              {branchActions => (
                <CheckoutBranchMenu
                  checkout={checkout()}
                  branchActions={branchActions()}
                  trigger={triggerProps => pillButton(triggerProps)}
                />
              )}
            </Show>
          )
        }}
      </Match>
      <Match when={props.context.kind === 'directory'
        ? props.context
        : undefined}
      >
        {(dir) => {
          const disabledReason = () => offlineReason(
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
              isLocal={actions.isLocalWorker(dir().workerId)}
              archived={sel.archived()}
              disabledReason={disabledReason()}
              actions={folderActions()}
              trigger={triggerProps => (
                <Tooltip text={dir().dir}>
                  <button
                    type="button"
                    class={css.childContextPill}
                    data-testid="tab-tree-child-context-pill"
                    {...triggerProps}
                    onClick={(e) => {
                      e.stopPropagation()
                      triggerProps.onClick()
                    }}
                  >
                    <Folder size={10} />
                    <span class={css.childContextPillText}>{dir().displayLabel}</span>
                  </button>
                </Tooltip>
              )}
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
  isEditing: boolean
  childContext?: ChildContext | undefined
  onJumpToSourceAgent?: (() => void) | undefined
  editingValue: string
  onClick: () => void
  onDblClick: () => void
  onRename?: () => void
  tabItemOps: TabItemOps | undefined
  archived: boolean | undefined
  onReopenClosedTab?: () => void
  canReopenClosedTab?: boolean
  childrenOpen?: boolean | undefined
  hiddenChildNotification?: boolean | undefined
  onToggleChildren?: (() => void) | undefined
  onClose?: () => void
  isClosing?: boolean
  canClose: boolean
  onEditInput: (value: string) => void
  onEditCommit: () => void
  onEditCancel: () => void
}> = (props) => {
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

  return (
    <div
      ref={(el) => {
        setRowEl(el)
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
      onClick={() => {
        if (!dragRow.isActiveDraggable)
          props.onClick()
      }}
      onDblClick={(e) => {
        e.preventDefault()
        e.stopPropagation()
        props.onDblClick()
      }}
      onAuxClick={(e) => {
        if (e.button !== 1 || !props.canClose || props.isClosing)
          return
        e.preventDefault()
        e.stopPropagation()
        props.onClose?.()
      }}
      data-testid="tab-tree-leaf"
      data-contains-current={props.containsCurrent || undefined}
      aria-current={props.isActive ? 'true' : undefined}
      data-active={props.isActive ? 'true' : 'false'}
      data-tab-key={tabKey(props.tab)}
      data-tab-id={props.tab.id}
      data-parent-tab-id={props.tab.parentTabId || undefined}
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
      <TabTypeIcon tab={props.tab} working={props.isWorking} class={css.tabIcon} />
      <Show
        when={!props.isEditing}
        fallback={(
          <input
            class={css.tabRenameInput}
            type="text"
            value={props.editingValue}
            onInput={e => props.onEditInput(e.currentTarget.value)}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Enter') {
                e.preventDefault()
                props.onEditCommit()
              }
              else if (e.key === 'Escape') {
                props.onEditCancel()
              }
            }}
            onBlur={() => props.onEditCommit()}
            onClick={e => e.stopPropagation()}
            ref={(el) => {
              requestAnimationFrame(() => {
                el.focus()
                el.select()
              })
            }}
          />
        )}
      >
        <Tooltip text={tabTooltipText(props.tab)} showWhen={tabTooltipShowWhen(props.tab)}>
          <span
            class={css.tabLabel}
            data-testid="sidebar-tab-label"
            classList={terminalStatusClassList(props.terminalStatus)}
          >
            {tabDisplayLabel(props.tab)}
          </span>
        </Tooltip>
      </Show>
      <Show when={props.isActive && !props.isEditing}>
        <Check size={14} class={css.tabIcon} aria-hidden="true" />
      </Show>
      <Show when={props.tab.type === CommonTabType.AGENT && !!props.tab.additionalDirs?.length && props.tab.additionalDirs}>
        {dirs => <Tooltip text={dirs().join('\n')}><span class="badge compact" data-variant="secondary">{`+${dirs().length}`}</span></Tooltip>}
      </Show>
      <Show when={props.childContext}>
        {ctx => <ChildContextPill context={ctx()} />}
      </Show>
      <Show when={props.tab.tabStatus}>
        {status => <TabStatusBadge status={status()} />}
      </Show>
      <Show when={tabProgressView(props.tab)}>
        {progress => <TabProgressWash progress={progress()} />}
      </Show>
      <DragHandle activators={dragRow.gripActivators} testId="sidebar-tab-drag-handle" />
      <div class={sidebarActions}>
        <Show when={props.canClose}>
          <IconButton
            icon={X}
            iconSize="sm"
            size="md"
            class={primaryAction}
            title="Close Tab"
            state={props.isClosing ? IconButtonState.Loading : IconButtonState.Enabled}
            data-testid="workspace-tab-close"
            onPointerDown={e => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation()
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
            {...(props.onRename !== undefined
              ? { onRename: props.onRename }
              : {})}
            {...(props.canClose && props.onClose !== undefined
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
  canClose: () => boolean
  isCollapsed: (key: string) => boolean
  toggleCollapsed: (key: string) => void
  setCollapsedMany: (keys: readonly string[], collapsed: boolean) => void
  isWorkerStreamOnline: (workerId: string) => boolean
  liveTab: (key: string) => Tab | undefined
  liveTabs: (tabs: readonly Tab[]) => Tab[]
}

interface RowEditingContextValue {
  editingTabKey: Accessor<string | null>
  editingValue: Accessor<string>
  setEditingValue: (v: string) => void
  canRename: (tab: Tab) => boolean
  startEditing: (tab: Tab) => void
  commitEdit: (tab: Tab) => void
  cancelEdit: () => void
}

const RowSelectionContext = createStableContext<RowSelectionContextValue>('workspace/WorkspaceTabTree#rowSelection')
const RowEditingContext = createStableContext<RowEditingContextValue>('workspace/WorkspaceTabTree#rowEditing')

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

// --- TabLeafSlot & TabNodeList ---

const TabLeafSlot: Component<{ tab: Tab, depth: number, childNodes: readonly TabNode[] }> = (props) => {
  const sel = useRowSelection()
  const edit = useRowEditing()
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
      isEditing={edit.editingTabKey() === tabKey(props.tab)}
      editingValue={edit.editingValue()}
      onClick={() => sel.onTabClick(props.tab.type, props.tab.id)}
      onDblClick={() => edit.startEditing(props.tab)}
      {...(edit.canRename(props.tab)
        ? {
            onRename: () => edit.startEditing(props.tab),
          }
        : {})}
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
      canClose={sel.canClose()}
      onEditInput={v => edit.setEditingValue(v)}
      onEditCommit={() => edit.commitEdit(props.tab)}
      onEditCancel={edit.cancelEdit}
    />
  )
}

const TabNodeList: Component<{ nodes: readonly TabNode[], depth: number }> = (props) => {
  const sel = useRowSelection()
  const keys = createStableKeys(() => props.nodes.map(n => n.tab), tabKey)
  const childrenByKey = createMemo(() => {
    const map = new Map<string, TabNode[]>()
    for (const n of props.nodes) {
      if (n.children.length > 0)
        map.set(tabKey(n.tab), n.children)
    }
    return map
  })
  return (
    <KeyedFor each={keys()} lookup={key => sel.liveTab(key)}>
      {(tab, key) => (
        <>
          <TabLeafSlot tab={tab()} depth={props.depth} childNodes={childrenByKey().get(key) ?? []} />
          <Show when={!sel.isCollapsed(`tab:${key}`) && childrenByKey().get(key)}>
            {children => (
              <TabNodeList nodes={children()} depth={props.depth + 1} />
            )}
          </Show>
        </>
      )}
    </KeyedFor>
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
  const hasStart = () => Boolean(props.start)
  // Read `sel.isCollapsed` first so an expanded group never subscribes to its
  // children's per-tab notification signals.
  const hasRolledUpNotification = createMemo(() =>
    sel.isCollapsed(props.placeKey) && anyTabHasNotification(sel.liveTabs(flattenTabNodes(props.nodes))),
  )
  createEffect(on(() => sel.isCollapsed(props.placeKey), (collapsed) => {
    const el = row()
    if (collapsed && el?.nextElementSibling?.contains(document.activeElement))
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
            <span
              class={props.start
                ? css.pin
                : actionSlot}
            >
              <Pin size={13} aria-label="Pinned" class={css.pin} />
            </span>
          </Tooltip>
        </Show>
        {props.trailing}
        <Show when={hasStart() || rowActions() !== undefined || hasRolledUpNotification()}>
          <div class={hasStart()
            ? sidebarActionsCluster
            : sidebarActions}
          >
            <Show when={hasStart() && props.start}>
              {start => (
                <NewTabHereButton start={start()} />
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

      <Show when={expandable()}>
        <div
          class={`${shared.childrenWrapper} ${!sel.isCollapsed(props.placeKey)
            ? shared.childrenWrapperExpanded
            : ''}`}
        >
          <div class={shared.childrenInner}>
            <TabNodeList nodes={props.nodes} depth={1} />
          </div>
        </div>
      </Show>
    </>
  )
}

const CheckoutPlaceRow: Component<{ place: Accessor<CheckoutPlace> }> = (props) => {
  const sel = useRowSelection()
  const actions = usePlaceActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const stats = createMemo(() => checkoutPlaceStats(props.place(), sel.repoGitStore))

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      pinned={!!props.place().pinIds?.length}
      start={newTabHere(actions, props.place())}
      testId="tab-tree-branch-group"
      onRowEl={setRowEl}
      icon={(
        <WorkingTreeIcon
          isWorktree={props.place().isWorktree}
          size="sm"
          class={css.groupIcon}
          label={workingTreeKindLabel(props.place().isWorktree)}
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
          tooltipContent={<CheckoutTooltipRows checkout={props.place()} stats={stats()} />}
          stats={stats()}
        />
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
              tabActions={actions.checkoutTabActions?.(props.place())}
              contextMenuFor={rowEl}
            />
          )}
        </Show>
      )}
    />
  )
}

/** A folder without a repository. A scratch folder is one also. */
const DirectoryPlaceRow: Component<{ place: Accessor<DirectoryPlace | ScratchPlace> }> = (props) => {
  const actions = usePlaceActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()

  return (
    <PlaceRowShell
      placeKey={props.place().key}
      nodes={props.place().nodes}
      pinned={!!props.place().pinIds?.length}
      start={newTabHere(actions, props.place())}
      testId={props.place().kind === 'scratch'
        ? 'tab-tree-scratch-group'
        : 'tab-tree-directory-group'}
      onRowEl={setRowEl}
      icon={<Folder size={14} class={css.groupIcon} />}
      label={(
        <RowLabelWithStats
          label={props.place().displayLabel}
          tooltipLabel={props.place().dir}
          showWhen="always"
          stats={undefined}
        />
      )}
      actions={(
        <DirectoryMenu place={props.place()} contextMenuFor={rowEl} />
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
  return (
    <PlaceRowShell
      pinned
      placeKey={props.place().key}
      nodes={props.place().nodes}
      testId="tab-tree-unavailable-pin"
      description={description()}
      onRowEl={setRowEl}
      icon={<Folder size={14} />}
      label={(
        <Tooltip
          content={(
            <>
              <Show when={props.place().pin.path}>{path => <div>{path()}</div>}</Show>
              <div>{pinExplanation(props.place().pin)}</div>
            </>
          )}
        >
          <span class={shared.labelWithStats}>
            <span class={css.tabLabel}>{props.place().displayLabel}</span>
            <Show when={props.place().statusLabel}>
              {status => <span class="badge compact" data-variant="warning">{status()}</span>}
            </Show>
          </span>
        </Tooltip>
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
  const closeAll = () => {
    const tabs = props.place().nodes.map(n => n.tab)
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
            {menuItem(
              <>
                <Icon icon={X} size="sm" />
                Close All Viewers
              </>,
              closeAll,
              'viewers-close-all',
            )}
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

/** The tabs of one workspace. The menus of its places read the `PlaceActionsContext` of the caller. */
export interface WorkspaceTabTreeProps {
  /** The places of `tabs`, from `createWorkspaceTree`. */
  tree: TabTree
  tabs: Tab[]
  /** The row of the workspace shows the only place, so its tabs need no row of their own place. */
  merged?: boolean | undefined
  activeTabKey: string | null
  onTabClick: (type: TabType, id: string) => void
  tabItemOps?: TabItemOps
  archived?: boolean
  workspaceId: string
  workerInfoFn?: (id: string) => WorkerInfo | null
  pendingActions?: PendingPlaceActions
  isWorkerStreamOnline: (workerId: string) => boolean
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const WorkspaceTabTree: Component<WorkspaceTabTreeProps> = (props) => {
  const pins = useContext(CheckoutPinsContext)
  const { keys: placeKeys, byKey: placeByKey } = createKeyedRows<PlaceGroup>(
    () => props.tree.places,
    p => p.key,
  )
  const tabByKey = createKeyLookup(() => props.tabs, tabKey)

  // --- Tab rename editing state ---
  const [editingTabKey, setEditingTabKey] = createSignal<string | null>(null)
  const [editingValue, setEditingValue] = createSignal('')
  const canClose = () => canCloseTab(props.archived)
  const canRename = (tab: Tab) =>
    canRenameTab(props.archived, tab) && Boolean(props.tabItemOps?.onRename)

  const startEditing = (tab: Tab) => {
    if (!canRename(tab))
      return
    setEditingTabKey(tabKey(tab))
    setEditingValue(tabDisplayLabel(tab))
  }

  const commitEdit = (tab: Tab) => {
    if (editingTabKey() !== tabKey(tab))
      return
    setEditingTabKey(null)
    const value = editingValue().trim()
    if (value && value !== tabDisplayLabel(tab))
      props.tabItemOps?.onRename?.(tab, value)
  }

  const cancelEdit = () => setEditingTabKey(null)

  const isCollapsed = (key: string) => isWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const toggleCollapsed = (key: string) => toggleWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const setCollapsedMany = (keys: readonly string[], value: boolean) =>
    setWorkspaceTreeRowsCollapsed(props.workspaceId, keys, value)

  const displayLocations = createMemo(() => {
    const byKey = new Map<string, { node: TabNode, parent?: string, placeKey: string }>()
    for (const place of props.tree.places) {
      for (const root of place.nodes) {
        const rootKey = tabKey(root.tab)
        byKey.set(rootKey, { node: root, placeKey: place.key })
        const queue = [root]
        for (let index = 0; index < queue.length; index++) {
          const node = queue[index]!
          const parent = tabKey(node.tab)
          for (const child of node.children) {
            byKey.set(tabKey(child.tab), { node: child, parent, placeKey: place.key })
            queue.push(child)
          }
        }
      }
    }
    return byKey
  })

  let treeElement: HTMLDivElement | undefined
  const tabRow = (key: string) => treeElement?.querySelector<HTMLElement>(`[data-tab-key="${CSS.escape(key)}"]`)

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
      tabRow(tabKey(children[0].tab))?.focus()
    }
    else if (!right && location) {
      if (location.parent) {
        tabRow(location.parent)?.focus()
      }
      else if (props.merged) {
        // The row of the workspace is the parent, and the section moves the focus there.
        return
      }
      else {
        // Place keys can contain NUL, which cannot appear in a CSS selector.
        const group = Array.from(event.currentTarget.querySelectorAll<HTMLElement>('[data-place]'))
          .find(el => el.dataset.place === location.placeKey)
        group?.querySelector<HTMLElement>('[data-disclosure]')?.focus()
      }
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
    if (!props.merged)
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
        : tab.type === CommonTabType.ARTIFACT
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
    canClose,
    isCollapsed,
    toggleCollapsed,
    setCollapsedMany,
    isWorkerStreamOnline: workerId => props.isWorkerStreamOnline(workerId),
    liveTab: key => tabByKey().get(key),
    liveTabs: tabs => tabs
      .map(t => tabByKey().get(tabKey(t)))
      .filter((t): t is Tab => t !== undefined),
  }
  const editing: RowEditingContextValue = {
    editingTabKey,
    editingValue,
    setEditingValue,
    canRename,
    startEditing,
    commitEdit,
    cancelEdit,
  }
  return (
    <RowSelectionContext.Provider value={selection}>
      <RowEditingContext.Provider value={editing}>
        <div ref={treeElement} class={css.treeWrapper} data-testid="workspace-tab-tree" onKeyDown={navigateTabTree}>
          <Show
            when={props.merged}
            fallback={(
              <KeyedFor each={placeKeys()} lookup={key => placeByKey().get(key)}>
                {place => (
                  <Switch>
                    <Match when={place().kind === 'checkout'}>
                      <CheckoutPlaceRow place={place as Accessor<CheckoutPlace>} />
                    </Match>
                    <Match when={place().kind === 'directory' || place().kind === 'scratch'}>
                      <DirectoryPlaceRow place={place as Accessor<DirectoryPlace | ScratchPlace>} />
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
                )}
              </KeyedFor>
            )}
          >
            <TabNodeList nodes={props.tree.places[0]?.nodes ?? []} depth={0} />
          </Show>
        </div>
      </RowEditingContext.Provider>
    </RowSelectionContext.Provider>
  )
}

export { flattenTabNodes }
