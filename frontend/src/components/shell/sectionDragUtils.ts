import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import { headerHeightPx } from '~/styles/tokens'

/** Prefix for section draggable IDs. */
export const SECTION_DRAG_PREFIX = 'sidebar-section:'

/** Prefix for sidebar drop-zone droppable IDs. */
export const SIDEBAR_ZONE_PREFIX = 'sidebar-zone:'
export const SIDEBAR_PARENT_PREFIX = 'sidebar-parent:'
export const SIDEBAR_TOP_LEVEL_PREFIX = 'sidebar-top-level:'
export const SIDEBAR_TAB_PREFIX = 'sidebar-tab:'
export const SIDEBAR_LOCATION_PREFIX = 'sidebar-location:'
/** Prefix for the droppable of a workspace row. */
export const WORKSPACE_DROP_PREFIX = 'workspace-drop:'

export type SidebarDraggableId
  = | { kind: 'tab', workspaceId: string, key: string }
    | { kind: 'location', workspaceId: string, key: string }

export type SidebarDropTargetId
  = | { kind: 'workspace', workspaceId: string }
    | { kind: 'location', workspaceId: string, anchor: string }
    | { kind: 'tab', workspaceId: string, parentId: string }

function splitPrefixPair(id: string, prefix: string): { first: string, rest: string } | null {
  if (!id.startsWith(prefix))
    return null
  const value = id.slice(prefix.length)
  const colonIdx = value.indexOf(':')
  if (colonIdx < 0)
    return null
  return {
    first: value.slice(0, colonIdx),
    rest: value.slice(colonIdx + 1),
  }
}

export function parseSidebarDraggable(id: string): SidebarDraggableId | null {
  const tab = splitPrefixPair(id, SIDEBAR_TAB_PREFIX)
  if (tab)
    return { kind: 'tab', workspaceId: tab.first, key: tab.rest }
  const location = splitPrefixPair(id, SIDEBAR_LOCATION_PREFIX)
  if (location)
    return { kind: 'location', workspaceId: location.first, key: location.rest }
  return null
}

export function parseSidebarDropTarget(id: string): SidebarDropTargetId | null {
  if (id.startsWith(WORKSPACE_DROP_PREFIX))
    return { kind: 'workspace', workspaceId: id.slice(WORKSPACE_DROP_PREFIX.length) }
  if (id.startsWith(SIDEBAR_TOP_LEVEL_PREFIX)) {
    const rest = id.slice(SIDEBAR_TOP_LEVEL_PREFIX.length)
    const separator = rest.indexOf(':')
    return {
      kind: 'location',
      workspaceId: separator > 0 ? rest.slice(0, separator) : rest,
      anchor: separator > 0 ? rest.slice(separator + 1) : '',
    }
  }
  const parent = splitPrefixPair(id, SIDEBAR_PARENT_PREFIX)
  if (parent && parent.first.length > 0)
    return { kind: 'tab', workspaceId: parent.first, parentId: parent.rest }
  return null
}

/** Horizontal tolerance so the indicator still activates over the resize handle. */
export const X_TOLERANCE = 4

/**
 * Vertical buffer for the gap between section droppables (pane resize handle).
 * When the cursor is in this gap, we still attribute it to the nearest section
 * rather than letting the sidebar zone win the distance comparison.
 */
export const INTER_SECTION_GAP = 2

/** Extra buffer above/below the header for proximity activation. */
export const PROXIMITY_BUFFER = Math.round(headerHeightPx / 2)

/** Droppable layout shape used by collision detection and proximity checks. */
export interface DroppableLayout {
  top: number
  bottom: number
  left: number
  right: number
  center: { x: number, y: number }
}

/** Minimal droppable shape used by collision detection. */
export interface Droppable {
  id: string | number
  layout: DroppableLayout
}

export interface SidebarDroppable {
  node: HTMLElement
  data: { sidebarTarget?: string | undefined }
}

/** Use paint hit testing for clipping, visibility and overlapping sidebar copies. */
export function findTabDroppableUnderPointer<Drop extends SidebarDroppable>(
  droppables: readonly Drop[],
  pointer: { x: number, y: number },
  painted: Element | null,
): { target: Drop, id: string, rect: DOMRect } | undefined {
  if (!painted || painted.closest('[hidden], [inert]'))
    return
  // Map only the painted element's ancestor chain (typically ~10 nodes) instead
  // of allocating a Map across every registered droppable on each pointer move.
  const ancestorDepth = new Map<Element, number>()
  let depth = 0
  for (let node: Element | null = painted; node; node = node.parentElement)
    ancestorDepth.set(node, depth++)

  let best: Drop | undefined
  let bestId = ''
  let bestDepth = Infinity
  for (const d of droppables) {
    const id = d.data.sidebarTarget
    if (!id)
      continue
    const nodeDepth = ancestorDepth.get(d.node)
    if (nodeDepth !== undefined && nodeDepth < bestDepth) {
      bestDepth = nodeDepth
      best = d
      bestId = id
    }
  }
  if (!best)
    return undefined
  // A visible grip or decorative icon can itself be aria-hidden.
  if (best.node.closest('[aria-hidden="true"]'))
    return undefined
  const rect = best.node.getBoundingClientRect()
  if (pointer.x >= rect.left && pointer.x < rect.right && pointer.y >= rect.top && pointer.y < rect.bottom)
    return { target: best, id: bestId, rect }
  return undefined
}

/**
 * Find the closest section/zone droppable for a section drag.
 * Uses a reference point for containment and distance checks.
 * If the ref is inside a section's bounding box, that section wins immediately.
 * Falls back to distance comparison, preferring sections over zones.
 */
export function findClosestSectionDroppable<Drop extends Droppable>(
  dragId: string,
  droppables: readonly Drop[],
  ref: { x: number, y: number },
): Drop | null {
  // Section whose edge is closest when the cursor is in the inter-section gap
  // (e.g., pane resize handle). Preferred over zones to avoid the sidebar zone
  // winning the distance comparison when its center is closer.
  let gapSection: Drop | null = null
  let gapEdgeDist = Infinity

  let bestSection: Drop | null = null
  let bestSectionDist = Infinity
  let bestZone: Drop | null = null
  let bestZoneDist = Infinity

  for (const d of droppables) {
    const id = String(d.id)
    if (id === dragId)
      continue

    if (id.startsWith(SECTION_DRAG_PREFIX)) {
      const l = d.layout

      // Exact containment: reference point inside the section's bounding box
      if (
        ref.x >= l.left && ref.x <= l.right
        && ref.y >= l.top && ref.y <= l.bottom
      ) {
        return d
      }

      // Gap containment: cursor is just outside the section's Y bounds
      // (within the resize handle gap) but within the section's X bounds.
      // Track the section whose edge is closest.
      if (ref.x >= l.left - X_TOLERANCE && ref.x <= l.right + X_TOLERANCE) {
        const edgeDist = ref.y < l.top
          ? l.top - ref.y
          : ref.y - l.bottom
        if (edgeDist <= INTER_SECTION_GAP && edgeDist < gapEdgeDist) {
          gapSection = d
          gapEdgeDist = edgeDist
        }
      }

      const dc = l.center
      const dist = Math.sqrt((ref.x - dc.x) ** 2 + (ref.y - dc.y) ** 2)
      if (dist < bestSectionDist) {
        bestSectionDist = dist
        bestSection = d
      }
    }
    else if (id.startsWith(SIDEBAR_ZONE_PREFIX)) {
      const dc = d.layout.center
      const dist = Math.sqrt((ref.x - dc.x) ** 2 + (ref.y - dc.y) ** 2)
      if (dist < bestZoneDist) {
        bestZoneDist = dist
        bestZone = d
      }
    }
  }

  // Prefer gap containment: when the cursor is in the inter-section gap,
  // always pick the nearest section rather than falling through to distance
  // comparison where the sidebar zone's center might be closer.
  if (gapSection)
    return gapSection

  if (bestSection && bestSectionDist <= bestZoneDist)
    return bestSection
  if (bestZone && bestZoneDist < bestSectionDist)
    return bestZone
  return bestSection ?? bestZone
}

/**
 * Compute the insertion position (before/after) relative to a target section,
 * given the dragged section and all sections. Used as a fallback when the
 * indicator position is unavailable.
 */
export function computeInsertPosition(
  sectionId: string,
  targetSectionId: string,
  sections: Section[],
  draggable?: { transformed: { center: { y: number } }, layout: { height: number } },
  droppable?: { layout: { top: number } },
): 'before' | 'after' {
  const draggedSection = sections.find(s => s.id === sectionId)
  const targetSection = sections.find(s => s.id === targetSectionId)
  if (!draggedSection || !targetSection)
    return 'before'

  if (draggedSection.sidebar === targetSection.sidebar) {
    // Same sidebar: compare indices to determine direction
    const sidebarSections = sections
      .filter(s => s.sidebar === targetSection.sidebar)
      .sort((a, b) => a.position.localeCompare(b.position))
    const dragIdx = sidebarSections.findIndex(s => s.id === sectionId)
    const dropIdx = sidebarSections.findIndex(s => s.id === targetSectionId)
    return dragIdx < dropIdx
      ? 'after'
      : 'before'
  }

  // Cross-sidebar: compare the drag reference point (top of dragged element)
  // against the target section's header midpoint to determine before/after.
  if (draggable && droppable) {
    const refY = draggable.transformed.center.y - (draggable.layout.height / 2)
    const headerMidY = droppable.layout.top + headerHeightPx / 2
    return refY < headerMidY
      ? 'before'
      : 'after'
  }

  return 'before'
}

/**
 * Check if a pointer position is within the proximity zone of a drop indicator line.
 * The indicator line renders at the section top ('before') or bottom ('after').
 */
export function isNearIndicator(
  droppableLayout: DroppableLayout,
  position: 'before' | 'after',
  pointerX: number,
  pointerY: number,
): boolean {
  let zoneTop: number
  let zoneBottom: number
  if (position === 'before') {
    zoneTop = droppableLayout.top - PROXIMITY_BUFFER
    zoneBottom = droppableLayout.top + headerHeightPx + PROXIMITY_BUFFER
  }
  else {
    zoneBottom = droppableLayout.bottom + PROXIMITY_BUFFER
    zoneTop = droppableLayout.bottom - headerHeightPx - PROXIMITY_BUFFER
  }
  return pointerX >= droppableLayout.left - X_TOLERANCE && pointerX <= droppableLayout.right + X_TOLERANCE
    && pointerY >= zoneTop && pointerY <= zoneBottom
}
