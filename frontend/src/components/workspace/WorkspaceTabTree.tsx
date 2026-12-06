import type { Accessor, Component } from 'solid-js'
import type { BranchRefActions } from './branchActions'
import type { FolderMenuActions } from './FolderContextMenu'
import type { WorkspaceStartActions } from './workspaceStartActions'
import type {
  CheckoutPlace,
  ChildContext,
  DirectoryPlace,
  PendingPlace,
  PlaceGroup,
  TabNode,
  ViewersPlace,
  WorkerProjectionEntry,
} from './workspaceTabTree.model'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab, TabItemOps, TerminalDisplayStatus } from '~/stores/tab.types'
import { createDroppable, useDragDropContext } from '@thisbeyond/solid-dnd'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Folder from 'lucide-solid/icons/folder'
import Loader from 'lucide-solid/icons/loader'
import Sparkles from 'lucide-solid/icons/sparkles'
import WifiOff from 'lucide-solid/icons/wifi-off'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, Match, on, Show, Switch, useContext } from 'solid-js'
import { DragHandle } from '~/components/common/DragHandle'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { NotificationDot } from '~/components/common/NotificationDot'
import { TabContextMenu } from '~/components/common/TabContextMenu'
import { TabStatusBadge } from '~/components/common/TabStatusBadge'
import { TabTypeIcon } from '~/components/common/TabTypeIcon'
import { TerminalProgressBar } from '~/components/common/TerminalProgressBar'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkingTreeIcon, workingTreeKindLabel, WorkingTreeRows } from '~/components/common/WorkingTree'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX } from '~/components/shell/sectionDragUtils'
import { useOptionalTabDrag } from '~/components/shell/TabDragContext'
import { TabType as CommonTabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createStableContext } from '~/lib/createStableContext'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedDraggableRow } from '~/lib/dragRow'
import { createKeyedRows, createKeyLookup, createStableKeys, KeyedFor } from '~/lib/keyedRows'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { diffStatsFromRepo } from '~/stores/repoGit'
import { canCloseTab, canRenameTab, isSubagentTab, tabDisplayLabel, tabKey, tabTooltipShowWhen, tabTooltipText, terminalDisplayStatus, terminalProgressVisible } from '~/stores/tab.helpers'
import { canParentTab, isAgentTab, isImageTab } from '~/stores/tab.types'
import { terminalStatusClassList } from '../shell/terminalStatus'
import { RowLabelWithStats } from '../tree/gitStatusUtils'
import * as shared from '../tree/sharedTree.css'
import { menuTrigger, sidebarActions } from '../tree/sidebarActions.css'
import { bindBranchActions, WORKER_OFFLINE_BRANCH_REASON, WORKER_OFFLINE_NEW_TAB_REASON } from './branchActions'
import { BranchContextMenu } from './BranchContextMenu'
import { repoOriginUrlFromKey } from './branchKeys'
import { FolderContextMenu } from './FolderContextMenu'
import * as css from './workspaceTabTree.css'
import {
  anyTabHasNotification,
  buildBranchRef,
  buildTree,
  childContextFor,
  flattenTabNodes,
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
}> = (props) => {
  const marked = createMemo(() => props.folded() && anyTabHasNotification(props.tabs()))
  return (
    <Show when={marked()}>
      <NotificationDot testId="sidebar-tab-notification" />
    </Show>
  )
}

function liveNodes(nodes: readonly TabNode[], lookup: (key: string) => Tab | undefined): Tab[] {
  const queue = [...nodes]
  const tabs: Tab[] = []
  for (let index = 0; index < queue.length; index++) {
    const node = queue[index]!
    const tab = lookup(tabKey(node.tab))
    if (tab)
      tabs.push(tab)
    for (const child of node.children)
      queue.push(child)
  }
  return tabs
}

function folderMenuActionsFor(
  workspaceId: string,
  workerId: string,
  dir: string,
  startActions: WorkspaceStartActions | undefined,
): FolderMenuActions | undefined {
  if (!startActions || !workerId || !dir)
    return undefined
  const at = {
    workspaceId,
    workerId,
    workingDir: dir,
  }
  return {
    onNewAgent: () => startActions.onNewAgentAt(at),
    onNewAgentAdvanced: () => startActions.onNewAgentAt(at),
    onNewTerminalWithShell: () => startActions.onNewTerminalAt(at),
    onNewTerminalAdvanced: () => startActions.onNewTerminalAt(at),
  }
}

// --- Interactive Child Context Pill ---

const ChildContextPill: Component<{ context: ChildContext }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()

  return (
    <Switch>
      <Match when={props.context.kind === 'checkout'
        ? props.context
        : undefined}
      >
        {(checkout) => {
          const stats = () => diffStatsFromRepo(checkout())
          const menuDisabledReason = () => {
            const isOnline = actions.isWorkerKnownOnline
            if (!isOnline || isOnline(checkout().workerId))
              return undefined
            return WORKER_OFFLINE_BRANCH_REASON
          }
          const flavorProps = () => {
            const f = checkout().flavor
            return f !== undefined
              ? { flavor: f }
              : {}
          }
          const pillButton = (triggerProps?: Record<string, unknown>) => (
            <Tooltip
              showWhen="always"
              content={(
                <WorkingTreeRows
                  isWorktree={checkout().isWorktree}
                  name={checkout().branchName ?? NO_BRANCH_LABEL}
                  directory={checkout().gitToplevel}
                  homeDir={checkout().homeDir}
                  {...flavorProps()}
                  worker={checkout().workerLabel}
                  stats={stats()}
                />
              )}
            >
              <button
                type="button"
                class={css.childContextPill}
                data-testid="tab-tree-child-context-pill"
                {...triggerProps}
                onClick={(e) => {
                  e.stopPropagation()
                  ;(triggerProps?.onClick as ((event: MouseEvent) => void) | undefined)?.(e)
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
                <BranchContextMenu
                  trigger={triggerProps => pillButton(triggerProps as unknown as Record<string, unknown>)}
                  isWorktree={checkout().isWorktree}
                  workerId={checkout().workerId}
                  branchName={checkout().branchName ?? undefined}
                  checkoutPath={checkout().gitToplevel}
                  repository={() => ({
                    workerId: checkout().workerId,
                    gitToplevel: checkout().gitToplevel,
                    originUrl: repoOriginUrlFromKey(checkout().repoKey),
                    isLocal: sel.isLocalWorker(checkout().workerId),
                  })}
                  {...(menuDisabledReason() !== undefined
                    ? {
                        disabledReason: menuDisabledReason()!,
                      }
                    : {})}
                  {...(checkout().branchName === null
                    ? { branchMutationDisabledReason: 'This repository has no commits yet' }
                    : {})}
                  actions={bindBranchActions(
                    branchActions(),
                    () => buildBranchRef(sel.workspaceId(), checkout(), sel.allLiveTabs(), sel.repoGitStore),
                  )}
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
          const disabledReason = () => {
            const isOnline = actions.isWorkerKnownOnline
            if (!isOnline || isOnline(dir().workerId))
              return undefined
            return WORKER_OFFLINE_NEW_TAB_REASON
          }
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
  workspaceId: string
  depth: number
  isActive: boolean
  isEditing: boolean
  childContext?: ChildContext | undefined
  provenanceLabel?: string | undefined
  onJumpToSourceAgent?: (() => void) | undefined
  editingValue: string
  onClick: () => void
  onDblClick: () => void
  onRename?: () => void
  onChooseParent?: () => void
  onDetach?: () => void
  onOpenChild?: () => void
  onFork?: () => void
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
  // eslint-disable-next-line solid/reactivity -- the row key identifies the stable tab
  const parentDropId = `${SIDEBAR_PARENT_PREFIX}${props.workspaceId}:${props.tab.id}`
  const parentDrop = dragDrop
    ? createDroppable(parentDropId)
    : undefined
  const becomingParent = () => tabDrag?.parentDropId?.() === parentDropId
  const isNativeSubagent = () => isSubagentTab(props.tab) || Boolean(props.tab.nativeRootAgentId)
  /* eslint-disable solid/reactivity -- stable identifier for the draggable row */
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
  /* eslint-enable solid/reactivity */
  attachDragActivators(() => rowEl(), dragRow.bodyActivators, { touch: 'block' })

  return (
    <div
      ref={(el) => {
        setRowEl(el)
        dragRow.ref(el)
        parentDrop?.(el)
      }}
      class={`${shared.node} ${css.leafNode} ${props.isActive ? css.leafActive : ''} ${dragRow.isActiveDraggable ? css.leafDragging : ''} ${isNativeSubagent()
        ? css.nativeSubagentRow
        : ''}`}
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
      data-active={props.isActive ? 'true' : 'false'}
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
      <Show when={props.onToggleChildren} fallback={<div class={shared.chevronPlaceholder} />}>
        {toggle => (
          <button
            type="button"
            class={css.childDisclosure}
            aria-expanded={props.childrenOpen}
            aria-label={`Child tabs of ${tabDisplayLabel(props.tab)}`}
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
      <TabTypeIcon tab={props.tab} class={css.tabIcon} />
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
            classList={terminalStatusClassList(props.terminalStatus)}
          >
            {tabDisplayLabel(props.tab)}
          </span>
        </Tooltip>
      </Show>
      <Show when={props.provenanceLabel}>
        {label => (
          <span class={css.provenanceLabel} data-testid="tab-tree-provenance">
            {`· ${label()}`}
          </span>
        )}
      </Show>
      <Show when={props.childContext}>
        {ctx => <ChildContextPill context={ctx()} />}
      </Show>
      <Show when={props.tab.tabStatus}>
        {status => <TabStatusBadge status={status()} />}
      </Show>
      <Show when={props.tab.hasNotification || props.hiddenChildNotification}>
        <NotificationDot testId="sidebar-tab-notification" />
      </Show>
      <Show when={terminalProgressVisible(props.tab)}>
        <TerminalProgressBar tab={props.tab} />
      </Show>
      <DragHandle activators={dragRow.gripActivators} testId="sidebar-tab-drag-handle" />
      <Show when={props.canClose}>
        <div class={`${sidebarActions} ${css.leafActions}`}>
          <IconButton
            icon={X}
            iconSize="sm"
            size="md"
            class={menuTrigger}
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
        </div>
      </Show>
      <TabContextMenu
        {...(props.onChooseParent
          ? { onChooseParent: props.onChooseParent }
          : {})}
        {...(props.onDetach
          ? { onDetach: props.onDetach }
          : {})}
        {...(props.onOpenChild
          ? { onOpenChild: props.onOpenChild }
          : {})}
        {...(props.onFork
          ? { onFork: props.onFork }
          : {})}
        {...(props.onJumpToSourceAgent
          ? { onJumpToSourceAgent: props.onJumpToSourceAgent }
          : {})}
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
  )
}

// --- Shared Row Contexts ---

interface RowSelectionContextValue {
  repoGitStore: ReturnType<typeof createRepoGitStore>
  allLiveTabs: () => Tab[]
  childContext: (tab: Tab) => ChildContext | undefined
  sourceAgentOf: (tab: Tab) => Tab | undefined
  revealNested: (tab: Tab, activate?: boolean) => void
  workspaceId: Accessor<string>
  archived: Accessor<boolean | undefined>
  activeTabKey: Accessor<string | null>
  tabItemOps: Accessor<TabItemOps | undefined>
  onTabClick: (type: TabType, id: string) => void
  canClose: () => boolean
  isCollapsed: (key: string) => boolean
  toggleCollapsed: (key: string) => void
  setCollapsedMany: (keys: readonly string[], collapsed: boolean) => void
  isLocalWorker: (workerId: string) => boolean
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
  const sourceAgent = () => sel.sourceAgentOf(props.tab)
  return (
    <TabLeaf
      tab={props.tab}
      childContext={sel.childContext(props.tab)}
      provenanceLabel={sourceAgent()
        ? tabDisplayLabel(sourceAgent()!)
        : undefined}
      onJumpToSourceAgent={sourceAgent()
        ? () => {
            const agent = sourceAgent()
            if (agent)
              sel.revealNested(agent, true)
          }
        : undefined}
      terminalStatus={terminalDisplayStatus(props.tab, sel.isWorkerStreamOnline)}
      workspaceId={sel.workspaceId()}
      depth={props.depth}
      isActive={tabKey(props.tab) === sel.activeTabKey()}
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
      hiddenChildNotification={sel.isCollapsed(`tab:${tabKey(props.tab)}`) && anyTabHasNotification(liveNodes(props.childNodes, sel.liveTab))}
      {...(!sel.archived() && props.tab.parentTabId !== undefined && sel.tabItemOps()?.onChooseParent
        ? {
            onChooseParent: () => sel.tabItemOps()?.onChooseParent?.(props.tab),
          }
        : {})}
      {...(!sel.archived() && props.tab.parentTabId && sel.tabItemOps()?.onDetach
        ? {
            onDetach: () => sel.tabItemOps()?.onDetach?.(props.tab),
          }
        : {})}
      {...(!sel.archived() && canParentTab(props.tab) && sel.tabItemOps()?.onOpenChild
        ? {
            onOpenChild: () => sel.tabItemOps()?.onOpenChild?.(props.tab),
          }
        : {})}
      {...(!sel.archived() && isAgentTab(props.tab) && props.tab.parentTabId !== undefined && sel.tabItemOps()?.onFork
        ? {
            onFork: () => sel.tabItemOps()?.onFork?.(props.tab),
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
            {children => <TabNodeList nodes={children()} depth={props.depth + 1} />}
          </Show>
        </>
      )}
    </KeyedFor>
  )
}

// --- In-place Detach Droppable Hook for Depth-1 Place Headers ---

function usePlaceDetachDrop(workspaceId: string, placeKey: string) {
  const tabDrag = useOptionalTabDrag()
  const dragDrop = useDragDropContext()
  const dropId = `${SIDEBAR_TOP_LEVEL_PREFIX}${workspaceId}:${placeKey}`
  const droppable = dragDrop
    ? createDroppable(dropId)
    : undefined
  const isDetachDrop = () => tabDrag?.parentDropId?.() === dropId
  return {
    attach: (el: HTMLElement) => {
      droppable?.(el)
    },
    isDetachDrop,
  }
}

// --- Depth-1 Place Rows ---

const CheckoutPlaceRow: Component<{ place: Accessor<CheckoutPlace> }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  const stats = createMemo(() => diffStatsFromRepo(props.place()))
  // eslint-disable-next-line solid/reactivity -- keyed once per stable place key
  const detachDrop = usePlaceDetachDrop(sel.workspaceId(), props.place().key)
  const collapseKey = () => props.place().key

  const menuDisabledReason = createMemo(() => {
    const isOnline = actions.isWorkerKnownOnline
    if (!isOnline || isOnline(props.place().workerId))
      return undefined
    return WORKER_OFFLINE_BRANCH_REASON
  })
  const flavorProps = () => {
    const flavor = props.place().flavor
    return flavor !== undefined
      ? { flavor }
      : {}
  }
  const menuDisabledReasonProps = () => {
    const reason = menuDisabledReason()
    return reason !== undefined
      ? { disabledReason: reason }
      : {}
  }

  return (
    <>
      <div
        ref={(el) => {
          setRowEl(el)
          detachDrop.attach(el)
        }}
        class={`${shared.node} ${css.placeRow}`}
        style={{ 'padding-left': '20px' }}
        onClick={() => sel.toggleCollapsed(collapseKey())}
        data-testid="tab-tree-branch-group"
        data-detach-drop={detachDrop.isDetachDrop()
          ? 'true'
          : undefined}
      >
        <ChevronRight
          size={14}
          class={`${shared.chevron} ${!sel.isCollapsed(collapseKey())
            ? shared.chevronExpanded
            : ''}`}
        />
        <WorkingTreeIcon
          isWorktree={props.place().isWorktree}
          size="sm"
          class={css.groupIcon}
          label={workingTreeKindLabel(props.place().isWorktree)}
        />
        <RowLabelWithStats
          label={props.place().displayLabel}
          showWhen="always"
          tooltipContent={(
            <WorkingTreeRows
              isWorktree={props.place().isWorktree}
              name={props.place().branchName ?? NO_BRANCH_LABEL}
              directory={props.place().gitToplevel}
              homeDir={props.place().homeDir}
              {...flavorProps()}
              worker={props.place().workerLabel}
              stats={stats()}
            />
          )}
          stats={stats()}
        />
        <RolledUpNotificationDot
          folded={() => sel.isCollapsed(collapseKey())}
          tabs={() => liveNodes(props.place().nodes, sel.liveTab)}
        />
        <Show when={!sel.archived() && props.place().gitToplevel !== ''
          ? actions.branchActions
          : undefined}
        >
          {branchActions => (
            <div class={sidebarActions}>
              <BranchContextMenu
                contextMenuFor={rowEl}
                isWorktree={props.place().isWorktree}
                workerId={props.place().workerId}
                branchName={props.place().branchName ?? undefined}
                checkoutPath={props.place().gitToplevel}
                repository={() => ({
                  workerId: props.place().workerId,
                  gitToplevel: props.place().gitToplevel,
                  originUrl: repoOriginUrlFromKey(props.place().repoKey),
                  isLocal: sel.isLocalWorker(props.place().workerId),
                })}
                {...menuDisabledReasonProps()}
                {...(props.place().branchName === null
                  ? { branchMutationDisabledReason: 'This repository has no commits yet' }
                  : {})}
                actions={bindBranchActions(
                  branchActions(),
                  () => buildBranchRef(sel.workspaceId(), props.place(), sel.allLiveTabs(), sel.repoGitStore),
                )}
              />
            </div>
          )}
        </Show>
      </div>

      <div class={`${shared.childrenWrapper} ${!sel.isCollapsed(collapseKey())
        ? shared.childrenWrapperExpanded
        : ''}`}
      >
        <div class={shared.childrenInner}>
          <TabNodeList nodes={props.place().nodes} depth={2} />
        </div>
      </div>
    </>
  )
}

const DirectoryPlaceRow: Component<{ place: Accessor<DirectoryPlace> }> = (props) => {
  const sel = useRowSelection()
  const actions = useBranchActions()
  const [rowEl, setRowEl] = createContextMenuAnchor()
  // eslint-disable-next-line solid/reactivity -- keyed once per stable place key
  const detachDrop = usePlaceDetachDrop(sel.workspaceId(), props.place().key)
  const collapseKey = () => props.place().key

  const menuDisabledReason = createMemo(() => {
    const isOnline = actions.isWorkerKnownOnline
    if (!isOnline || isOnline(props.place().workerId))
      return undefined
    return WORKER_OFFLINE_NEW_TAB_REASON
  })
  const folderActions = () => folderMenuActionsFor(
    sel.workspaceId(),
    props.place().workerId,
    props.place().dir,
    actions.startActions,
  )

  return (
    <>
      <div
        ref={(el) => {
          setRowEl(el)
          detachDrop.attach(el)
        }}
        class={`${shared.node} ${css.placeRow}`}
        style={{ 'padding-left': '20px' }}
        onClick={() => sel.toggleCollapsed(collapseKey())}
        data-testid="tab-tree-directory-group"
        data-detach-drop={detachDrop.isDetachDrop()
          ? 'true'
          : undefined}
      >
        <ChevronRight
          size={14}
          class={`${shared.chevron} ${!sel.isCollapsed(collapseKey())
            ? shared.chevronExpanded
            : ''}`}
        />
        <Folder size={14} class={css.groupIcon} />
        <RowLabelWithStats
          label={props.place().displayLabel}
          tooltipLabel={props.place().dir}
          showWhen="always"
          stats={undefined}
        />
        <RolledUpNotificationDot
          folded={() => sel.isCollapsed(collapseKey())}
          tabs={() => liveNodes(props.place().nodes, sel.liveTab)}
        />
        <div class={sidebarActions}>
          <FolderContextMenu
            contextMenuFor={rowEl}
            workerId={props.place().workerId}
            dir={props.place().dir}
            isLocal={sel.isLocalWorker(props.place().workerId)}
            archived={sel.archived()}
            disabledReason={menuDisabledReason()}
            actions={folderActions()}
          />
        </div>
      </div>

      <div class={`${shared.childrenWrapper} ${!sel.isCollapsed(collapseKey())
        ? shared.childrenWrapperExpanded
        : ''}`}
      >
        <div class={shared.childrenInner}>
          <TabNodeList nodes={props.place().nodes} depth={2} />
        </div>
      </div>
    </>
  )
}

const ViewersPlaceRow: Component<{ place: Accessor<ViewersPlace> }> = (props) => {
  const sel = useRowSelection()
  // eslint-disable-next-line solid/reactivity -- keyed once per stable place key
  const detachDrop = usePlaceDetachDrop(sel.workspaceId(), props.place().key)
  const collapseKey = () => props.place().key
  const count = () => props.place().nodes.length

  return (
    <>
      <div
        ref={detachDrop.attach}
        class={`${shared.node} ${css.placeRow}`}
        style={{ 'padding-left': '20px' }}
        onClick={() => sel.toggleCollapsed(collapseKey())}
        data-testid="tab-tree-viewers-group"
        data-detach-drop={detachDrop.isDetachDrop()
          ? 'true'
          : undefined}
      >
        <ChevronRight
          size={14}
          class={`${shared.chevron} ${!sel.isCollapsed(collapseKey())
            ? shared.chevronExpanded
            : ''}`}
        />
        <Sparkles size={14} class={css.groupIcon} />
        <RowLabelWithStats label={props.place().displayLabel} stats={undefined} />
        <Show when={sel.isCollapsed(collapseKey())}>
          <span class={css.collapsedCountBadge}>{count()}</span>
        </Show>
        <RolledUpNotificationDot
          folded={() => sel.isCollapsed(collapseKey())}
          tabs={() => liveNodes(props.place().nodes, sel.liveTab)}
        />
      </div>

      <div class={`${shared.childrenWrapper} ${!sel.isCollapsed(collapseKey())
        ? shared.childrenWrapperExpanded
        : ''}`}
      >
        <div class={shared.childrenInner}>
          <TabNodeList nodes={props.place().nodes} depth={2} />
        </div>
      </div>
    </>
  )
}

const PendingPlaceRow: Component<{ place: Accessor<PendingPlace> }> = (props) => {
  const sel = useRowSelection()
  // eslint-disable-next-line solid/reactivity -- keyed once per stable place key
  const detachDrop = usePlaceDetachDrop(sel.workspaceId(), props.place().key)
  const collapseKey = () => props.place().key

  return (
    <>
      <div
        ref={detachDrop.attach}
        class={`${shared.node} ${css.placeRow}`}
        style={{ 'padding-left': '20px' }}
        onClick={() => sel.toggleCollapsed(collapseKey())}
        data-testid="tab-tree-pending-group"
        data-detach-drop={detachDrop.isDetachDrop()
          ? 'true'
          : undefined}
      >
        <ChevronRight
          size={14}
          class={`${shared.chevron} ${!sel.isCollapsed(collapseKey())
            ? shared.chevronExpanded
            : ''}`}
        />
        <Show
          when={props.place().offline}
          fallback={<Loader size={14} class={css.groupIconMuted} />}
        >
          <WifiOff size={14} class={css.groupIconMuted} />
        </Show>
        <RowLabelWithStats label={props.place().displayLabel} stats={undefined} />
        <RolledUpNotificationDot
          folded={() => sel.isCollapsed(collapseKey())}
          tabs={() => liveNodes(props.place().nodes, sel.liveTab)}
        />
      </div>

      <div class={`${shared.childrenWrapper} ${!sel.isCollapsed(collapseKey())
        ? shared.childrenWrapperExpanded
        : ''}`}
      >
        <div class={shared.childrenInner}>
          <TabNodeList nodes={props.place().nodes} depth={2} />
        </div>
      </div>
    </>
  )
}

// --- Public API ---

export interface WorkspaceTabTreeProps {
  tabs: Tab[]
  activeTabKey: string | null
  onTabClick: (type: TabType, id: string) => void
  tabItemOps?: TabItemOps
  archived?: boolean
  workspaceId: string
  tileOrder?: readonly string[]
  workerInfoFn?: (id: string) => WorkerInfo | null
  isWorkerKnownOnline?: (workerId: string) => boolean
  branchActions?: BranchRefActions
  startActions?: WorkspaceStartActions
  isLocalWorkerFn: (workerId: string) => boolean
  isWorkerStreamOnline: (workerId: string) => boolean
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const WorkspaceTabTree: Component<WorkspaceTabTreeProps> = (props) => {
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
      const ids = new Set<string>()
      for (const t of props.tabs) {
        if (t.workerId)
          ids.add(t.workerId)
      }
      return [...ids].sort().map(id => ({
        id,
        info: fn(id),
      }))
    },
    [],
    { equals: workerProjectionsEqual },
  )
  const tree = createMemo(
    on(
      () => [
        tabsProjection(),
        tileOrderProjection(),
        workersProjection(),
      ] as const,
      () => buildTree(
        props.tabs,
        props.repoGitStore,
        props.tileOrder,
        props.workerInfoFn,
        props.isWorkerKnownOnline,
      ),
    ),
  )

  const { keys: placeKeys, byKey: placeByKey } = createKeyedRows<PlaceGroup>(
    () => tree().places,
    p => p.key,
  )
  const tabByKey = createKeyLookup(() => props.tabs, tabKey)

  // --- Tab rename editing state ---
  const [editingTabKey, setEditingTabKey] = createSignal<string | null>(null)
  const [editingValue, setEditingValue] = createSignal('')
  let editCancelled = false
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
    if (editCancelled) {
      editCancelled = false
      return
    }
    const value = editingValue().trim()
    if (value && value !== tabDisplayLabel(tab))
      props.tabItemOps?.onRename?.(tab, value)
    setEditingTabKey(null)
  }

  const cancelEdit = () => {
    editCancelled = true
    setEditingTabKey(null)
  }

  const isCollapsed = (key: string) => isWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const toggleCollapsed = (key: string) => toggleWorkspaceTreeRowCollapsed(props.workspaceId, key)
  const setCollapsedMany = (keys: readonly string[], value: boolean) =>
    setWorkspaceTreeRowsCollapsed(props.workspaceId, keys, value)

  const displayLocations = createMemo(() => {
    const byKey = new Map<string, { root: string, parent?: string, placeKey: string }>()
    for (const place of tree().places) {
      for (const root of place.nodes) {
        const rootKey = tabKey(root.tab)
        byKey.set(rootKey, { root: rootKey, placeKey: place.key })
        const queue = [root]
        for (let index = 0; index < queue.length; index++) {
          const node = queue[index]!
          const parent = tabKey(node.tab)
          for (const child of node.children) {
            byKey.set(tabKey(child.tab), { root: rootKey, parent, placeKey: place.key })
            queue.push(child)
          }
        }
      }
    }
    return byKey
  })

  let treeElement: HTMLDivElement | undefined
  const revealNested = (tab: Tab, activate = true) => {
    const key = tabKey(tab)
    const locations = displayLocations()
    const loc = locations.get(key)
    const keys: string[] = []
    if (loc?.placeKey)
      keys.push(loc.placeKey)
    for (let parent = loc?.parent; parent; parent = locations.get(parent)?.parent)
      keys.push(`tab:${parent}`)
    setCollapsedMany(keys, false)
    if (activate)
      props.onTabClick(tab.type, tab.id)
    requestAnimationFrame(() => {
      const row = treeElement?.querySelector<HTMLElement>(`[data-tab-id="${CSS.escape(tab.id)}"][data-testid="tab-tree-leaf"]`)
      if (row?.getClientRects().length) {
        row.focus({ preventScroll: true })
        row.scrollIntoView({ block: 'nearest' })
      }
    })
  }

  createEffect(on(() => props.tabItemOps?.sidebarFocusRequest, (request) => {
    if (request?.workspaceId !== props.workspaceId)
      return
    const tab = tabByKey().get(request.tabKey)
    if (tab)
      revealNested(tab, false)
  }))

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
    revealNested,
    workspaceId: () => props.workspaceId,
    archived: () => props.archived,
    activeTabKey: () => props.activeTabKey,
    tabItemOps: () => props.tabItemOps,
    onTabClick: (type, id) => props.onTabClick(type, id),
    canClose,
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
    editingTabKey,
    editingValue,
    setEditingValue,
    canRename,
    startEditing,
    commitEdit,
    cancelEdit,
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

  return (
    <RowSelectionContext.Provider value={selection}>
      <RowEditingContext.Provider value={editing}>
        <BranchActionsContext.Provider value={actions}>
          <div ref={treeElement} class={css.treeWrapper} data-testid="workspace-tab-tree">
            <KeyedFor each={placeKeys()} lookup={key => placeByKey().get(key)}>
              {place => (
                <Switch>
                  <Match when={place().kind === 'checkout'}>
                    <CheckoutPlaceRow place={place as Accessor<CheckoutPlace>} />
                  </Match>
                  <Match when={place().kind === 'directory'}>
                    <DirectoryPlaceRow place={place as Accessor<DirectoryPlace>} />
                  </Match>
                  <Match when={place().kind === 'viewers'}>
                    <ViewersPlaceRow place={place as Accessor<ViewersPlace>} />
                  </Match>
                  <Match when={place().kind === 'pending'}>
                    <PendingPlaceRow place={place as Accessor<PendingPlace>} />
                  </Match>
                </Switch>
              )}
            </KeyedFor>
          </div>
        </BranchActionsContext.Provider>
      </RowEditingContext.Provider>
    </RowSelectionContext.Provider>
  )
}

export { flattenTabNodes }
