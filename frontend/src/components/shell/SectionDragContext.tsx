import type { CollisionDetector, DragEvent, DragEventHandler, Draggable, Droppable } from '@thisbeyond/solid-dnd'
import type { Accessor, JSX } from 'solid-js'
import type { DroppableLayout } from './sectionDragUtils'
import type { SidebarHit } from './sidebarDropIntent'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import { closestCenter, createDroppable, DragDropProvider, DragOverlay } from '@thisbeyond/solid-dnd'
import { createSignal, createUniqueId, useContext } from 'solid-js'
import { Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { createStableContext } from '~/lib/createStableContext'
import { scrollableAncestor } from '~/lib/dragAutoScroll'
import { mid } from '~/lib/lexorank'
import { dragOverlayAboveFloating } from './FloatingWindowContainer.css'
import { GuardedPointerSensor } from './guardedPointerSensor'
import {
  computeInsertPosition,
  findClosestSectionDroppable,
  findTabDroppableUnderPointer,
  isNearIndicator as isNearIndicatorFn,
  SECTION_DRAG_PREFIX,
  SIDEBAR_ZONE_PREFIX,
} from './sectionDragUtils'

export { SECTION_DRAG_PREFIX, SIDEBAR_ZONE_PREFIX }

/** Keep independently mounted rows registered even when they represent the same target. */
export function createSidebarDroppable(sidebarTarget: string) {
  return createDroppable(`sidebar-row:${createUniqueId()}`, { sidebarTarget })
}

type ExternalOverlayRenderer = (draggable: Draggable | null) => JSX.Element | null

export interface DropIndicator {
  /** The section ID being hovered, or `__zone_left__` / `__zone_right__` for sidebar zones. */
  targetSectionId: string
  position: 'before' | 'after'
}

interface SectionDragState {
  hit: Accessor<SidebarHit | undefined>
  pointerInScroller: Accessor<boolean>
  draggedSectionId: () => string | null
  /** Current drop indicator position (null when not dragging a section). */
  dropIndicator: () => DropIndicator | null
  /** Add an external drag end handler. Returns a dispose function. */
  addExternalDragHandler: (handler: DragEventHandler) => () => void
  /** Add an external drag start handler. Returns a dispose function. */
  addExternalDragStartHandler: (handler: DragEventHandler) => () => void
  /** Add an external drag over handler. Returns a dispose function. */
  addExternalDragOverHandler: (handler: DragEventHandler) => () => void
  /** Add an external drag overlay renderer. Returns a dispose function. */
  addExternalOverlayRenderer: (renderer: ExternalOverlayRenderer) => () => void
}

const SectionDragCtx = createStableContext<SectionDragState>('shell/SectionDragContext')

export function useSectionDrag(): SectionDragState {
  const ctx = useContext(SectionDragCtx)
  if (!ctx)
    throw new Error('useSectionDrag must be used within SectionDragProvider')
  return ctx
}

/** Non-throwing version of useSectionDrag for components that may render outside the provider. */
export function useOptionalSectionDrag(): SectionDragState | undefined {
  return useContext(SectionDragCtx)
}

interface SectionDragProviderProps {
  /** All sections (both sidebars), sorted by position within each sidebar. */
  sections: () => Section[]
  /** Active workspace ID used to ignore droppables belonging to hidden warm workspace layers. */
  activeWorkspaceId: Accessor<string | null | undefined>
  /** Optimistic UI update for moving a section. */
  onMoveSection: (sectionId: string, sidebar: Sidebar, position: string) => void
  /** Persist the move to the server. */
  onMoveSectionServer: (sectionId: string, sidebar: Sidebar, position: string) => void
  children: JSX.Element
}

export function SectionDragProvider(props: SectionDragProviderProps) {
  const [draggedSectionId, setDraggedSectionId] = createSignal<string | null>(null)
  // Pointermove updates this on every tick; an `equals` comparator suppresses
  // notifications when the (targetSectionId, position) pair is unchanged so
  // downstream consumers don't re-render on every cursor pixel.
  const [dropIndicator, setDropIndicator] = createSignal<DropIndicator | null>(null, {
    equals: (a, b) => {
      if (a === b)
        return true
      if (!a || !b)
        return false
      return a.targetSectionId === b.targetSectionId && a.position === b.position
    },
  })
  const externalHandlers: DragEventHandler[] = []
  const externalStartHandlers: DragEventHandler[] = []
  const externalOverHandlers: DragEventHandler[] = []
  const externalRenderers: ExternalOverlayRenderer[] = []

  function addToArray<T>(arr: T[], item: T): () => void {
    arr.push(item)
    return () => {
      const idx = arr.indexOf(item)
      if (idx >= 0)
        arr.splice(idx, 1)
    }
  }

  // Track the last pointer position during a drag. solid-dnd resets
  // draggable.transformed before firing onDragEnd, so we cannot rely
  // on the transform for position computation. We track the raw
  // pointer ourselves to determine before/after in handleDragEnd
  // and for proximity-based indicator visibility.
  let lastPointerX: number | null = null
  let lastPointerY: number | null = null
  const [hit, setHit] = createSignal<SidebarHit>()
  const [pointerInScroller, setPointerInScroller] = createSignal(false)
  let anchor: { x: number, y: number, scroller: HTMLElement | undefined, scrollTop: number, registration: string, hit: SidebarHit } | undefined
  let dragCancelled = false

  // The current droppable target (set by handleDragOver).
  // Used by the pointermove handler for proximity-based indicator visibility.
  let currentDropTarget: {
    droppable: Droppable
    targetSectionId: string
    /** Zone targets use X-bounds check only; section targets use full proximity. */
    isZone: boolean
  } | null = null

  /**
   * Custom collision detector that filters droppables based on drag type.
   * For section drags, uses the tracked pointer position (when available)
   * as the reference point instead of the element's transformed center.
   * This avoids mis-hits when the element center is offset from the cursor
   * during cross-sidebar drags.
   */
  const collisionDetector: CollisionDetector = (draggable, droppables, context) => {
    const dragId = String(draggable?.id ?? '')
    const activeWsId = props.activeWorkspaceId()
    // Ignore droppables belonging to hidden warm workspace layers uniformly across
    // all drag kinds (section, workspace, and tab drags).
    const visibleDroppables = droppables.filter((d) => {
      const dropWsId = d.data?.workspaceId
      return typeof dropWsId !== 'string' || dropWsId === activeWsId
    })

    if (dragId.startsWith(SECTION_DRAG_PREFIX)) {
      // Prefer the actual cursor position. Fall back to element top-center
      // when the pointer hasn't moved yet (drag just started).
      const ref = lastPointerX !== null && lastPointerY !== null
        ? { x: lastPointerX, y: lastPointerY }
        : {
            x: draggable.transformed.center.x,
            y: draggable.transformed.center.y - (draggable.layout.height / 2),
          }
      return findClosestSectionDroppable(dragId, visibleDroppables, ref)
    }

    if (dragId.startsWith('ws-')) {
      const filtered = visibleDroppables.filter((d) => {
        const id = String(d.id)
        return id.startsWith('ws-') || id.startsWith('section-')
      })
      return closestCenter(draggable, filtered, context)
    }

    const pointer = lastPointerX === null || lastPointerY === null ? undefined : { x: lastPointerX, y: lastPointerY }
    if (!pointer)
      return null
    const painted = document.elementFromPoint(pointer.x, pointer.y)
    const scrollerAtPointer = painted?.closest('[data-sidebar-scroller]')
    setPointerInScroller(!!scrollerAtPointer && !scrollerAtPointer.closest('[hidden], [inert], [aria-hidden="true"]'))
    const match = findTabDroppableUnderPointer(visibleDroppables, pointer, painted)
    const samePoint = anchor?.x === pointer.x && anchor.y === pointer.y
      && anchor.scrollTop === (anchor.scroller?.scrollTop ?? 0)
    if (!match) {
      // Moving into whitespace clears the intent. A disappearing row under a
      // stationary pointer leaves an invalidated anchor that release can explain.
      setHit(samePoint && anchor ? { ...anchor.hit, replaced: true } : undefined)
      if (!samePoint)
        anchor = undefined
      return null
    }
    const { target, id, rect } = match
    const registration = String(target.id)
    const scroller = scrollableAncestor(target.node)
    const current = {
      id,
      fraction: (pointer.y - rect.top) / rect.height,
      tabKey: target.node.dataset.tabKey,
      label: target.node.dataset.dropLabel,
    }
    if (!samePoint || !anchor)
      anchor = { ...pointer, scroller, scrollTop: scroller?.scrollTop ?? 0, registration, hit: current }
    setHit({ ...current, replaced: anchor.registration !== registration })
    return target
  }

  /** Check if the cursor is within the proximity zone of the drop indicator line. */
  function isNearIndicator(droppableLayout: DroppableLayout, position: 'before' | 'after'): boolean {
    if (lastPointerY === null || lastPointerX === null)
      return false
    return isNearIndicatorFn(droppableLayout, position, lastPointerX, lastPointerY)
  }

  const onPointerMove = (e: PointerEvent) => {
    lastPointerX = e.clientX
    lastPointerY = e.clientY

    // Update drop indicator visibility based on proximity.
    // handleDragOver fires only on collision target changes, so this
    // handler provides continuous proximity feedback for both section
    // and zone targets.
    if (currentDropTarget) {
      const { droppable, targetSectionId, isZone } = currentDropTarget
      if (isZone) {
        const near = lastPointerX >= droppable.layout.left && lastPointerX <= droppable.layout.right
        if (near)
          setDropIndicator({ targetSectionId, position: 'after' })
        else
          setDropIndicator(null)
      }
      else {
        // Determine position by which proximity zone(s) the cursor is in,
        // rather than using a fixed threshold. This avoids showing the
        // 'after' indicator at the section bottom when the cursor is at
        // the header — for expanded sections the zones don't overlap so
        // each zone maps to exactly one position; for collapsed sections
        // the zones overlap and we pick the closer indicator line.
        const nearBefore = isNearIndicator(droppable.layout, 'before')
        const nearAfter = isNearIndicator(droppable.layout, 'after')
        if (nearBefore && nearAfter) {
          const distBefore = Math.abs(lastPointerY! - droppable.layout.top)
          const distAfter = Math.abs(lastPointerY! - droppable.layout.bottom)
          setDropIndicator({
            targetSectionId,
            position: distBefore <= distAfter
              ? 'before'
              : 'after',
          })
        }
        else if (nearBefore) {
          setDropIndicator({ targetSectionId, position: 'before' })
        }
        else if (nearAfter) {
          setDropIndicator({ targetSectionId, position: 'after' })
        }
        else {
          setDropIndicator(null)
        }
      }
    }
  }

  const handleDragStart = ({ draggable }: DragEvent) => {
    if (!draggable)
      return
    dragCancelled = false
    const id = String(draggable.id)
    if (id.startsWith(SECTION_DRAG_PREFIX)) {
      setDraggedSectionId(id.slice(SECTION_DRAG_PREFIX.length))
    }
    else {
      for (const handler of externalStartHandlers)
        handler({ draggable })
    }
    setDropIndicator(null)
    lastPointerX = null
    lastPointerY = null
    anchor = undefined
    currentDropTarget = null
    setHit(undefined)
    setPointerInScroller(false)
  }

  const handleDragOver = ({ draggable, droppable }: DragEvent) => {
    if (!draggable || !droppable) {
      currentDropTarget = null
      setDropIndicator(null)
      if (draggable && !String(draggable.id).startsWith(SECTION_DRAG_PREFIX)) {
        for (const handler of externalOverHandlers)
          handler({ draggable, droppable: droppable ?? null })
      }
      return
    }

    const dragId = String(draggable.id)
    const dropId = String(droppable.id)

    if (!dragId.startsWith(SECTION_DRAG_PREFIX)) {
      currentDropTarget = null
      setDropIndicator(null)
      for (const handler of externalOverHandlers)
        handler({ draggable, droppable })
      return
    }

    const sectionId = dragId.slice(SECTION_DRAG_PREFIX.length)

    if (dropId.startsWith(SECTION_DRAG_PREFIX)) {
      const targetSectionId = dropId.slice(SECTION_DRAG_PREFIX.length)
      if (targetSectionId === sectionId) {
        currentDropTarget = null
        setDropIndicator(null)
        return
      }

      currentDropTarget = { droppable, targetSectionId, isZone: false }
      // Don't set the indicator here — onPointerMove manages visibility
      // and computes position from cursor Y on every pointer move.
    }
    else if (dropId.startsWith(SIDEBAR_ZONE_PREFIX)) {
      const sideStr = dropId.slice(SIDEBAR_ZONE_PREFIX.length)
      // Only show the zone indicator for cross-sidebar moves.
      // Same-sidebar zone drops are no-ops, so showing an indicator is misleading.
      const targetSidebar = sideStr === 'left'
        ? Sidebar.LEFT
        : Sidebar.RIGHT
      const draggedSection = props.sections().find(s => s.id === sectionId)
      if (draggedSection && draggedSection.sidebar === targetSidebar) {
        currentDropTarget = null
        setDropIndicator(null)
      }
      else {
        currentDropTarget = { droppable, targetSectionId: `__zone_${sideStr}__`, isZone: true }
        // Don't set the indicator here — onPointerMove manages visibility
        // based on whether the cursor is within the sidebar's X bounds.
      }
    }
    else {
      currentDropTarget = null
      setDropIndicator(null)
    }
  }

  const handleDragEnd = ({ draggable, droppable: released }: DragEvent) => {
    if (dragCancelled)
      setHit(undefined)
    const droppable = dragCancelled ? null : released
    const dragId = String(draggable?.id ?? '')
    const lastIndicator = dropIndicator()

    currentDropTarget = null
    setDropIndicator(null)

    if (dragId.startsWith(SECTION_DRAG_PREFIX)) {
      // Section drag handling
      const sectionId = draggedSectionId()
      setDraggedSectionId(null)

      if (!draggable || !droppable || !sectionId)
        return

      const dropId = String(droppable.id)

      const sections = props.sections()
      const draggedSection = sections.find(s => s.id === sectionId)
      if (!draggedSection)
        return

      let targetSidebar: Sidebar
      let position: string

      if (dropId.startsWith(SECTION_DRAG_PREFIX)) {
        // Dropped on another section header
        const targetSectionId = dropId.slice(SECTION_DRAG_PREFIX.length)
        if (targetSectionId === sectionId)
          return

        const targetSection = sections.find(s => s.id === targetSectionId)
        if (!targetSection)
          return

        targetSidebar = targetSection.sidebar

        // Use the indicator position shown to the user so the drop matches
        // the visual. Falls back to cursor-based computation when the
        // indicator target doesn't match (e.g., collision changed at the
        // last moment), and to index-based comparison as a last resort.
        let insertPos: 'before' | 'after'
        if (lastIndicator && lastIndicator.targetSectionId === targetSectionId) {
          insertPos = lastIndicator.position
        }
        else if (lastPointerY !== null) {
          const distBefore = Math.abs(lastPointerY - droppable.layout.top)
          const distAfter = Math.abs(lastPointerY - droppable.layout.bottom)
          insertPos = distBefore <= distAfter
            ? 'before'
            : 'after'
        }
        else {
          insertPos = computeInsertPosition(sectionId, targetSectionId, sections)
        }

        // Reject the drop if the cursor is not near any indicator line.
        if (lastPointerY !== null && !isNearIndicator(droppable.layout, 'before') && !isNearIndicator(droppable.layout, 'after')) {
          return
        }

        const sidebarSections = sections
          .filter(s => s.sidebar === targetSidebar && s.id !== sectionId)
          .sort((a, b) => a.position.localeCompare(b.position))

        const targetIdx = sidebarSections.findIndex(s => s.id === targetSectionId)
        if (targetIdx < 0)
          return

        if (insertPos === 'after') {
          // Insert after target
          // findIndex proved targetIdx valid and the ternary bounds targetIdx + 1;
          // the '' defaults are the type-level guard alone.
          const nextPos = targetIdx + 1 < sidebarSections.length
            ? sidebarSections[targetIdx + 1]?.position ?? ''
            : ''
          position = mid(sidebarSections[targetIdx]?.position ?? '', nextPos)
        }
        else {
          // Insert before target
          // findIndex proved targetIdx valid and the ternary bounds targetIdx - 1;
          // the '' defaults are the type-level guard alone.
          const prevPos = targetIdx > 0
            ? sidebarSections[targetIdx - 1]?.position ?? ''
            : ''
          position = mid(prevPos, sidebarSections[targetIdx]?.position ?? '')
        }
      }
      else if (dropId.startsWith(SIDEBAR_ZONE_PREFIX)) {
        // Dropped on a sidebar zone — append at end
        const sideStr = dropId.slice(SIDEBAR_ZONE_PREFIX.length)
        targetSidebar = sideStr === 'left'
          ? Sidebar.LEFT
          : Sidebar.RIGHT

        if (draggedSection.sidebar === targetSidebar)
          return // Same sidebar zone without a target — no-op

        // Reject the drop if the cursor is not within the sidebar's X bounds.
        if (lastPointerX !== null && (lastPointerX < droppable.layout.left || lastPointerX > droppable.layout.right))
          return

        const sidebarSections = sections
          .filter(s => s.sidebar === targetSidebar && s.id !== sectionId)
          .sort((a, b) => a.position.localeCompare(b.position))

        const lastSection = sidebarSections.at(-1)
        position = lastSection
          ? mid(lastSection.position, '')
          : mid('', '')
      }
      else {
        return
      }

      // Optimistic update
      props.onMoveSection(sectionId, targetSidebar, position)
      // Persist to server
      props.onMoveSectionServer(sectionId, targetSidebar, position)
    }
    else {
      // Non-section drag — delegate to external handlers (workspace DnD, tab DnD)
      setDraggedSectionId(null)
      if (draggable) {
        for (const handler of externalHandlers)
          handler({ draggable, droppable: droppable ?? null })
      }
      setHit(undefined)
      setPointerInScroller(false)
    }
  }

  const ctxValue: SectionDragState = {
    hit,
    pointerInScroller,
    draggedSectionId,
    dropIndicator,
    addExternalDragHandler: h => addToArray(externalHandlers, h),
    addExternalDragStartHandler: h => addToArray(externalStartHandlers, h),
    addExternalDragOverHandler: h => addToArray(externalOverHandlers, h),
    addExternalOverlayRenderer: r => addToArray(externalRenderers, r),
  }

  return (
    <SectionDragCtx.Provider value={ctxValue}>
      <DragDropProvider
        onDragStart={handleDragStart}
        onDragOver={handleDragOver}
        onDragEnd={handleDragEnd}
        collisionDetector={collisionDetector}
      >
        {/* The stock upstream sensor plus the guards this app needs (see
            ./guardedPointerSensor.ts): presses inside embedded UI (rename
            inputs, open menus) never arm it, only the primary pointer drives
            a press, a `pointercancel` unwinds it, a superseding press clears
            the previous one, and a stationary touch hold never lifts a row —
            a touch drag needs travel, and only dedicated drag handles
            (`data-drag-handle`, `touch-action: none`, raw activators) offer
            touch that travel. Row bodies forward fine-pointer presses only,
            and only presses that start on the row itself
            (~/lib/dragActivators.ts), so a swipe scrolls the list and a
            hold opens the 500ms context menu. */}
        <GuardedPointerSensor onPointer={onPointerMove} onCancel={() => { dragCancelled = true }} />
        {props.children}
        <DragOverlay class={dragOverlayAboveFloating}>
          {(draggable) => {
            if (!draggable)
              return <></>
            const id = String(draggable.id)
            if (id.startsWith(SECTION_DRAG_PREFIX)) {
              // Section drag overlay
              const sectionId = id.slice(SECTION_DRAG_PREFIX.length)
              const section = props.sections().find(s => s.id === sectionId)
              if (!section)
                return <></>
              return (
                <div style={{
                  'padding': '4px 12px',
                  'background': 'var(--card)',
                  'border': '1px solid var(--border)',
                  'border-radius': '4px',
                  'font-size': 'var(--text-7)',
                  'font-weight': 'var(--font-bold)',
                  'color': 'var(--muted-foreground)',
                  'text-transform': 'uppercase',
                  'letter-spacing': '0.5px',
                  'opacity': '0.9',
                }}
                >
                  {section.name}
                </div>
              )
            }
            else {
              // External drag overlay — try each renderer in order
              for (const renderer of externalRenderers) {
                const result = renderer(draggable)
                if (result)
                  return result
              }
              return <></>
            }
          }}
        </DragOverlay>
      </DragDropProvider>
    </SectionDragCtx.Provider>
  )
}
