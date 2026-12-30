import type { Accessor, JSX } from 'solid-js'
import type { SidebarDropIntent } from './sidebarDropIntent'
import type { WorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { useDragDropContext } from '@thisbeyond/solid-dnd'
import { batch, createMemo, createSignal, onCleanup, Show, untrack, useContext } from 'solid-js'
import { locationSortOrder, tabSortOrder } from '~/components/workspace/workspaceListState'
import { createStableContext } from '~/lib/createStableContext'
import { clippedText } from '~/styles/shared.css'
import { dragPreviewTooltip } from './AppShell.css'
import { useOptionalSectionDrag } from './SectionDragContext'
import { SIDEBAR_LOCATION_PREFIX, SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX, WORKSPACE_DROP_PREFIX } from './sectionDragUtils'
import { resolveSidebarDropIntent } from './sidebarDropIntent'

function parentDropTarget(id: string): { workspaceId: string, parentId: string } | null {
  if (id.startsWith(SIDEBAR_TOP_LEVEL_PREFIX)) {
    const rest = id.slice(SIDEBAR_TOP_LEVEL_PREFIX.length)
    const separator = rest.indexOf(':')
    return {
      workspaceId: separator > 0
        ? rest.slice(0, separator)
        : rest,
      parentId: '',
    }
  }
  if (!id.startsWith(SIDEBAR_PARENT_PREFIX))
    return null
  const value = id.slice(SIDEBAR_PARENT_PREFIX.length)
  const separator = value.indexOf(':')
  return separator > 0
    ? {
        workspaceId: value.slice(0, separator),
        parentId: value.slice(separator + 1),
      }
    : null
}

export function createEligibleParentDropId(
  rawDropId: Accessor<string | null>,
  sourceWorkspaceId: Accessor<string | null>,
  eligibility: Accessor<((parentId: string) => boolean) | undefined>,
): Accessor<string | null> {
  return createMemo(() => {
    const raw = rawDropId()
    const parent = raw
      ? parentDropTarget(raw)
      : null
    const check = eligibility()
    return parent && parent.workspaceId === sourceWorkspaceId() && check?.(parent.parentId)
      ? raw
      : null
  })
}

/**
 * Read back a sidebar tab's draggable id: `sidebar-tab:{workspaceId}:{tabKey}`.
 *
 * `TabLeaf` builds the id (see `tabBuildKey`'s neighbours in the tree module)
 * and this reads it, so the two halves live one export apart and a test can
 * drive the real parser rather than a copy of it.
 *
 * The FIRST colon separates the two parts, and only the first: a `tabKey` is
 * itself `${type}:${id}` and an agent id may hold more colons, so all of it
 * belongs to the second part. Answers null for an id this scheme did not build.
 */
export function parseSidebarTabDragId(id: string): { workspaceId: string, tabKey: string } | null {
  if (!id.startsWith(SIDEBAR_TAB_PREFIX))
    return null
  const rest = id.slice(SIDEBAR_TAB_PREFIX.length)
  const colonIdx = rest.indexOf(':')
  if (colonIdx < 0)
    return null
  return {
    workspaceId: rest.slice(0, colonIdx),
    tabKey: rest.slice(colonIdx + 1),
  }
}

/**
 * The drag image for a sidebar tab, built from the draggable's own data.
 *
 * A sidebar tab can belong to a workspace that is not the active one, so its
 * title comes from the drag payload rather than from the tab store.
 *
 * Wears the same chrome as the tile drag preview, from the same style. That
 * chrome used to be an inline copy here, and it carried `text-overflow` on the
 * flex container, where the property does nothing -- so a long title was cut
 * with no ellipsis. The LABEL carries the clipping, as it does there.
 *
 * Exported for its test: the renderer that calls it is a closure that only the
 * drag provider registers.
 */
export function renderSidebarTabOverlay(title: JSX.Element): JSX.Element {
  const state = useDragDropContext()?.[0]
  const offset = () => {
    const active = state?.active
    if (!active?.sensor || !active.overlay)
      return
    // Keep the original grab offset on the drag layer. Shift only the text
    // beside the pointer and keep it inside the viewport.
    const left = active.overlay.transformed.left
    const desired = active.sensor.coordinates.current.x + 12 - left
    return `translateX(clamp(${4 - left}px, ${desired}px, calc(100vw - ${left + 4}px - 100%)))`
  }
  return (
    <div class={dragPreviewTooltip} style={{ transform: offset() }} data-testid="sidebar-drag-preview">
      <span class={clippedText}>{title}</span>
    </div>
  )
}

interface DragSource {
  workspaceId: string
  key: string
  kind: 'tab' | 'location'
  archived: boolean
  membership: string
}

interface TabDragState {
  draggedTabKey: () => string | null
  draggedLocation: () => string | undefined
  sourceWorkspaceId: () => string | null
  parentDropId: () => string | null
  workspaceDropId: () => string | undefined
  canStartTab: (workspaceId: string, key: string) => boolean
  intent: Accessor<SidebarDropIntent | undefined>
  reorder: (workspaceId: string, kind: 'tab' | 'location', key: string, anchor: string, after: boolean) => void
}

const TabDragContext = createStableContext<TabDragState>('shell/TabDragContext')

export function useOptionalTabDrag(): TabDragState | undefined {
  return useContext(TabDragContext)
}

export function useTabDrag(): TabDragState {
  const ctx = useContext(TabDragContext)
  if (!ctx)
    throw new Error('useTabDrag must be used within TabDragProvider')
  return ctx
}

interface TabDragProviderProps {
  canTransfer?: (sourceWorkspaceId: string, tabKey: string, targetWorkspaceId?: string) => boolean
  onCrossWorkspaceMove?: (targetWorkspaceId: string, tabKey: string, sourceWorkspaceId: string) => void
  onReparent?: (workspaceId: string, tabKey: string, parentId: string) => void
  createReparentEligibility?: (workspaceId: string, tabKey: string) => ((parentId: string) => boolean) | undefined
  getOrder: (workspaceId: string) => WorkspaceTabOrder
  archived: (workspaceId: string) => boolean
  onReorder: TabDragState['reorder']
  announce: (text: string) => void
  children: JSX.Element
}

export function TabDragProvider(props: TabDragProviderProps) {
  const sectionDrag = useOptionalSectionDrag()
  if (!sectionDrag)
    throw new Error('TabDragProvider must be used within SectionDragProvider')
  return <DelegatingTabDragProvider sectionDrag={sectionDrag} {...props} />
}

function DelegatingTabDragProvider(props: TabDragProviderProps & { sectionDrag: NonNullable<ReturnType<typeof useOptionalSectionDrag>> }) {
  const [source, setSource] = createSignal<DragSource>()
  const draggedTabKey = () => source()?.kind === 'tab' ? source()!.key : null
  const sourceWorkspaceId = () => source()?.workspaceId ?? null
  const hit = () => props.sectionDrag.hit()
  const targetRow = createMemo(hit, undefined, { equals: (a, b) => a?.id === b?.id && a?.tabKey === b?.tabKey })
  const eligibility = createMemo(() => {
    const item = source()
    return item?.kind === 'tab' && !item.archived ? props.createReparentEligibility?.(item.workspaceId, item.key) : undefined
  })
  function canStartTab(workspaceId: string, key: string) {
    const order = props.getOrder(workspaceId)
    if (tabSortOrder().key === 'manual' && (order.reorderPeers(key)?.length ?? 0) > 1)
      return true
    if (props.archived(workspaceId))
      return false
    if (props.onCrossWorkspaceMove && props.canTransfer?.(workspaceId, key))
      return true
    const check = props.onReparent && props.createReparentEligibility?.(workspaceId, key)
    if (!check)
      return false
    if (check(''))
      return true
    for (const candidate of order.tabs()) {
      const id = candidate.slice(candidate.indexOf(':') + 1)
      if (candidate !== key && check(id))
        return true
    }
    return false
  }
  function membership(workspaceId: string, kind: DragSource['kind'], key: string) {
    const order = props.getOrder(workspaceId)
    if (kind === 'location')
      return order.locations?.movable(key) ? key : ''
    const row = order.row(key)
    return row ? JSON.stringify([row.parent, row.place, row.pinned, row.known]) : ''
  }
  const capturedTarget = createMemo(() => {
    const target = targetRow()
    if (!source() || !target)
      return
    const workspace = target.id.startsWith(WORKSPACE_DROP_PREFIX)
    const place = target.id.startsWith(SIDEBAR_TOP_LEVEL_PREFIX)
    const endpoint = workspace ? { workspaceId: target.id.slice(WORKSPACE_DROP_PREFIX.length), parentId: '' } : parentDropTarget(target.id)
    if (!endpoint)
      return
    const { workspaceId, parentId } = endpoint
    const anchor = place ? target.id.slice(SIDEBAR_TOP_LEVEL_PREFIX.length + workspaceId.length + 1) : target.tabKey ?? ''
    const kind = workspace ? 'workspace' as const : place ? 'location' as const : 'tab' as const
    return untrack(() => ({
      kind,
      workspaceId,
      parentId,
      anchor,
      archived: props.archived(workspaceId),
      membership: kind === 'workspace' ? undefined : membership(workspaceId, kind, anchor),
    }))
  })
  const intent = createMemo<SidebarDropIntent | undefined>(() => {
    const item = source()
    const target = hit()
    const captured = capturedTarget()
    if (!item || !target || !captured)
      return
    const { workspaceId, parentId, anchor, kind } = captured
    const order = props.getOrder(item.workspaceId)
    const archived = props.archived(workspaceId)
    if (target.replaced || !item.membership || item.archived !== props.archived(item.workspaceId)
      || item.membership !== membership(item.workspaceId, item.kind, item.key)
      || captured.archived !== archived
      || (kind !== 'workspace' && captured.membership !== membership(workspaceId, kind, anchor))) {
      return { kind: 'blocked', reason: 'The row changed. Try moving it again.' }
    }
    const siblings = item.kind === 'location'
      ? !!order.locations?.movable(anchor)
      : !!order.reorderPeers(item.key)?.includes(anchor)
    return resolveSidebarDropIntent({
      source: item.kind,
      target: kind,
      workspaceId,
      anchor,
      parentId,
      fraction: target.fraction,
      archived: item.archived || archived,
      sameWorkspace: workspaceId === item.workspaceId,
      sameRow: item.key === anchor,
      siblings,
      manual: (item.kind === 'tab' ? tabSortOrder() : locationSortOrder()).key === 'manual',
      canParent: !!parentId && !!eligibility()?.(parentId),
      canDetach: !!eligibility()?.(''),
      canTransfer: !!props.onCrossWorkspaceMove && !!props.canTransfer?.(item.workspaceId, item.key, workspaceId),
    })
  })
  const parentDropId = createEligibleParentDropId(() => {
    const action = intent()
    return action?.kind === 'parent' || action?.kind === 'detach' ? hit()?.id ?? null : null
  }, sourceWorkspaceId, eligibility)

  const reorder: TabDragState['reorder'] = (workspaceId, kind, key, anchor, after) => {
    if ((kind === 'tab' ? tabSortOrder() : locationSortOrder()).key !== 'manual') {
      props.announce('Choose Manual to reorder these rows.')
      return
    }
    if (kind === 'tab' && !props.getOrder(workspaceId).reorderPeers(key)?.includes(anchor)) {
      props.announce('Choose a sibling in a known group with the same pin state.')
      return
    }
    props.onReorder(workspaceId, kind, key, anchor, after)
  }

  function preview(title: string) {
    const action = intent()
    const label = hit()?.label ?? ''
    switch (action?.kind) {
      case 'insert':
      case 'location': return `${title} · ${action.after ? 'After' : 'Before'} ${label}`
      case 'parent': return `${title} · Make Child of ${label}`
      case 'detach': return 'Move to Top Level'
      case 'transfer': return `Move to Workspace ${label}`
      case 'blocked': return action.reason
      default: return title
    }
  }

  // oxlint-disable-next-line solid/reactivity -- the provider owns these registrations for its lifetime
  const section = props.sectionDrag
  /* oxlint-disable solid/reactivity -- the drag provider calls each handler at the gesture event */
  onCleanup(section.addExternalDragStartHandler(({ draggable }) => {
    const id = String(draggable.id)
    const location = id.startsWith(SIDEBAR_LOCATION_PREFIX)
    const parsed = parseSidebarTabDragId(location ? SIDEBAR_TAB_PREFIX + id.slice(SIDEBAR_LOCATION_PREFIX.length) : id)
    if (!parsed)
      return
    const { workspaceId, tabKey: key } = parsed
    const kind = location ? 'location' : 'tab'
    if (kind === 'tab' && !canStartTab(workspaceId, key))
      return
    setSource({ key, kind, workspaceId, archived: props.archived(workspaceId), membership: membership(workspaceId, kind, key) })
  }))
  onCleanup(section.addExternalDragHandler(({ draggable, droppable }) => batch(() => {
    const item = source()
    const action = intent()
    setSource(undefined)
    if (!draggable || !item || !action)
      return
    if (action.kind === 'blocked') {
      props.announce(action.reason)
      return
    }
    if (!droppable)
      return
    const { workspaceId, key, kind } = item
    switch (action.kind) {
      case 'insert':
      case 'location':
        reorder(workspaceId, kind, key, action.anchor, action.after)
        break
      case 'parent':
      case 'detach':
        props.onReparent?.(workspaceId, key, action.kind === 'parent' ? action.parentId : '')
        break
      case 'transfer':
        props.onCrossWorkspaceMove?.(action.workspaceId, key, workspaceId)
        break
    }
  })))
  onCleanup(section.addExternalOverlayRenderer((draggable) => {
    if (!draggable || !source())
      return null
    return (
      <Show when={section.pointerInScroller()}>
        {renderSidebarTabOverlay(<>{preview(String(draggable.data.title || 'Tab'))}</>)}
      </Show>
    )
  }))
  /* oxlint-enable solid/reactivity */
  const value: TabDragState = {
    draggedTabKey,
    draggedLocation: () => source()?.kind === 'location' ? source()?.key : undefined,
    sourceWorkspaceId,
    parentDropId,
    workspaceDropId: () => {
      const action = intent()
      const id = hit()?.id
      return (action?.kind === 'transfer' || action?.kind === 'detach') && id?.startsWith(WORKSPACE_DROP_PREFIX)
        ? id.slice(WORKSPACE_DROP_PREFIX.length)
        : undefined
    },
    canStartTab,
    intent,
    reorder,
  }
  return <TabDragContext.Provider value={value}>{props.children}</TabDragContext.Provider>
}
