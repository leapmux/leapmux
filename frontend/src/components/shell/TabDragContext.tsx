import type { Accessor, JSX } from 'solid-js'
import { createMemo, createSignal, onCleanup, useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'
import { clippedText } from '~/styles/shared.css'
import { dragPreviewTooltip } from './AppShell.css'
import { useOptionalSectionDrag } from './SectionDragContext'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX, TABBAR_ZONE_PREFIX } from './sectionDragUtils'

/** Prefix used for workspace drop target IDs in sidebar. */
export const WORKSPACE_DROP_PREFIX = 'workspace-drop:'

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
export function renderSidebarTabOverlay(title: string): JSX.Element {
  return (
    <div class={dragPreviewTooltip}>
      <span class={clippedText}>{title}</span>
    </div>
  )
}

interface TabDragState {
  /** Tile ID where the drag started. */
  dragSourceTileId: () => string | null
  /** Tile ID currently being hovered over. */
  dragOverTileId: () => string | null
  /** Key of the tab being dragged. */
  draggedTabKey: () => string | null
  sourceWorkspaceId?: () => string | null
  parentDropId?: () => string | null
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
  onIntraTileReorder: (tileId: string, fromKey: string, toKey: string) => void
  onCrossTileMove: (fromTileId: string, toTileId: string, tabKey: string, nearTabKey: string | null) => void
  onCrossWorkspaceMove?: (targetWorkspaceId: string, tabKey: string, sourceWorkspaceId?: string, targetTileId?: string) => void
  onReparent?: (workspaceId: string, tabKey: string, parentId: string) => void
  createReparentEligibility?: (workspaceId: string, tabKey: string) => ((parentId: string) => boolean) | undefined
  lookupTileIdForTab: (tabKey: string) => string | undefined
  lookupWorkspaceIdForTab?: (tabKey: string) => string | undefined
  renderDragOverlay: (tabKey: string) => JSX.Element
  children: JSX.Element
}

/**
 * Tab drag-and-drop context that delegates to the unified SectionDragProvider.
 *
 * Instead of creating its own DragDropProvider (which would shadow the outer
 * SectionDragProvider and prevent cross-scope interactions), this component
 * registers its drag handlers as external handlers on SectionDragProvider.
 * Tab draggables and droppables register with the single shared provider,
 * enabling tabs to be dragged between the main area, floating windows, and
 * workspace items in the sidebar.
 */
export function TabDragProvider(props: TabDragProviderProps) {
  const sectionDrag = useOptionalSectionDrag()
  if (!sectionDrag)
    throw new Error('TabDragProvider must be used within SectionDragProvider')
  return <DelegatingTabDragProvider sectionDrag={sectionDrag} {...props} />
}

/**
 * Registers tab drag handlers on the parent SectionDragProvider.
 * Used in the main layout where a SectionDragProvider exists.
 */
function DelegatingTabDragProvider(props: TabDragProviderProps & { sectionDrag: NonNullable<ReturnType<typeof useOptionalSectionDrag>> }) {
  const [dragSourceTileId, setDragSourceTileId] = createSignal<string | null>(null)
  const [dragOverTileId, setDragOverTileId] = createSignal<string | null>(null)
  const [draggedTabKey, setDraggedTabKey] = createSignal<string | null>(null)
  /** Source workspace ID when dragging a sidebar tab from a non-active workspace. */
  const [dragSourceWorkspaceId, setDragSourceWorkspaceId] = createSignal<string | null>(null)
  const [rawParentDropId, setRawParentDropId] = createSignal<string | null>(null)
  const reparentEligibility = createMemo(() => {
    const workspaceId = dragSourceWorkspaceId()
    const key = draggedTabKey()
    return workspaceId && key
      ? props.createReparentEligibility?.(workspaceId, key)
      : undefined
  })
  const parentDropId = createEligibleParentDropId(rawParentDropId, dragSourceWorkspaceId, reparentEligibility)

  // eslint-disable-next-line solid/reactivity -- sectionDrag is a context value passed once, never changes
  const { addExternalDragHandler, addExternalDragStartHandler, addExternalDragOverHandler, addExternalOverlayRenderer } = props.sectionDrag

  /* eslint-disable solid/reactivity -- handler callbacks are stable, invoked by SectionDragProvider events */

  // Register tab drag start handler.
  const disposeStartHandler = addExternalDragStartHandler(({ draggable }) => {
    if (!draggable)
      return
    const id = String(draggable.id)
    // Only handle tab drags (not workspace drags which start with 'ws-')
    if (id.startsWith('ws-'))
      return

    // Sidebar tab drag: sidebar-tab:{workspaceId}:{tabType}:{tabId}
    const sidebarDrag = parseSidebarTabDragId(id)
    if (sidebarDrag) {
      setDraggedTabKey(sidebarDrag.tabKey)
      setDragSourceWorkspaceId(sidebarDrag.workspaceId)
      setDragSourceTileId(null) // sidebar tabs have no tile
      setDragOverTileId(null)
      return
    }

    const tileId = props.lookupTileIdForTab(id)
    setDraggedTabKey(id)
    setDragSourceWorkspaceId(props.lookupWorkspaceIdForTab?.(id) ?? null)
    setDragSourceTileId(tileId ?? null)
    setDragOverTileId(null)
  })

  // Register tab drag over handler.
  const disposeOverHandler = addExternalDragOverHandler(({ draggable, droppable }) => {
    const dragId = String(draggable?.id ?? '')
    if (dragId.startsWith('ws-'))
      return
    if (!droppable) {
      setDragOverTileId(null)
      setRawParentDropId(null)
      return
    }
    const droppableId = String(droppable.id)
    const parent = parentDropTarget(droppableId)
    setRawParentDropId(parent ? droppableId : null)
    if (droppableId.startsWith(TABBAR_ZONE_PREFIX)) {
      setDragOverTileId(droppableId.slice(TABBAR_ZONE_PREFIX.length))
    }
    else if (droppableId.startsWith(WORKSPACE_DROP_PREFIX)) {
      setDragOverTileId(null)
    }
    else {
      const tileId = props.lookupTileIdForTab(droppableId)
      setDragOverTileId(tileId ?? null)
    }
  })

  // Register tab drag end handler.
  const disposeDragHandler = addExternalDragHandler(({ draggable, droppable }) => {
    const dragId = String(draggable?.id ?? '')

    // Don't handle workspace drags — they're handled by the workspace handler.
    if (dragId.startsWith('ws-'))
      return

    const tabKeyVal = draggedTabKey()
    const sourceTileId = dragSourceTileId()
    const sourceWsId = dragSourceWorkspaceId()
    const canReparent = reparentEligibility()

    // Reset state
    setDraggedTabKey(null)
    setDragSourceTileId(null)
    setDragOverTileId(null)
    setDragSourceWorkspaceId(null)
    setRawParentDropId(null)

    if (!draggable || !droppable || !tabKeyVal)
      return

    const droppableId = String(droppable.id)
    const parent = parentDropTarget(droppableId)
    if (parent) {
      if (sourceWsId === parent.workspaceId && canReparent?.(parent.parentId))
        props.onReparent?.(parent.workspaceId, tabKeyVal, parent.parentId)
      return
    }

    // Workspace row drop: detach to top level on same workspace, or cross-workspace move.
    if (droppableId.startsWith(WORKSPACE_DROP_PREFIX)) {
      const targetWsId = droppableId.slice(WORKSPACE_DROP_PREFIX.length)
      if (targetWsId === sourceWsId) {
        if (canReparent?.(''))
          props.onReparent?.(targetWsId, tabKeyVal, '')
      }
      else {
        props.onCrossWorkspaceMove?.(targetWsId, tabKeyVal, sourceWsId ?? undefined)
      }
      return
    }

    // Sidebar tab dropped onto tabbar zone or tabbar tab → move to active workspace.
    if (!sourceTileId && sourceWsId) {
      // Determine target tile from the drop target.
      let targetTileId: string | undefined
      if (droppableId.startsWith(TABBAR_ZONE_PREFIX)) {
        targetTileId = droppableId.slice(TABBAR_ZONE_PREFIX.length)
      }
      else {
        targetTileId = props.lookupTileIdForTab(droppableId)
      }
      if (!targetTileId)
        return

      // Check if the tab already exists in the current workspace (same-workspace drag).
      const existingTileId = props.lookupTileIdForTab(tabKeyVal)
      if (existingTileId) {
        // Same workspace: use cross-tile move to relocate the tab.
        if (existingTileId !== targetTileId) {
          props.onCrossTileMove(existingTileId, targetTileId, tabKeyVal, null)
        }
      }
      else {
        // Cross-workspace: move with the specific target tile.
        props.onCrossWorkspaceMove?.('__active__', tabKeyVal, sourceWsId, targetTileId)
      }
      return
    }

    if (!sourceTileId)
      return

    if (droppableId.startsWith(TABBAR_ZONE_PREFIX)) {
      const targetTileId = droppableId.slice(TABBAR_ZONE_PREFIX.length)
      if (targetTileId === sourceTileId)
        return
      props.onCrossTileMove(sourceTileId, targetTileId, tabKeyVal, null)
    }
    else {
      const targetTileId = props.lookupTileIdForTab(droppableId)
      if (!targetTileId)
        return

      if (targetTileId === sourceTileId) {
        if (tabKeyVal !== droppableId) {
          props.onIntraTileReorder(sourceTileId, tabKeyVal, droppableId)
        }
      }
      else {
        props.onCrossTileMove(sourceTileId, targetTileId, tabKeyVal, droppableId)
      }
    }
  })

  // Register tab drag overlay renderer.
  const disposeOverlayRenderer = addExternalOverlayRenderer((draggable: any) => {
    if (!draggable)
      return null
    const id = String(draggable.id)
    // Don't render overlay for workspace drags
    if (id.startsWith('ws-'))
      return null
    // Sidebar tab drag — render overlay from draggable data since the tab
    // may not be in the active workspace's store.
    if (id.startsWith(SIDEBAR_TAB_PREFIX))
      return renderSidebarTabOverlay(String(draggable.data?.title || 'Tab'))
    return props.renderDragOverlay(id)
  })
  /* eslint-enable solid/reactivity */

  onCleanup(() => {
    disposeStartHandler()
    disposeOverHandler()
    disposeDragHandler()
    disposeOverlayRenderer()
  })

  const ctxValue: TabDragState = {
    dragSourceTileId,
    dragOverTileId,
    draggedTabKey,
    sourceWorkspaceId: dragSourceWorkspaceId,
    parentDropId,
  }

  return (
    <TabDragContext.Provider value={ctxValue}>
      {props.children}
    </TabDragContext.Provider>
  )
}
