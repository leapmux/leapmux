import type { LucideIcon } from 'lucide-solid'
import type { Accessor, Component, JSX } from 'solid-js'
import { createDraggable, createDroppable, useDragDropContext } from '@thisbeyond/solid-dnd'
import GripVertical from 'lucide-solid/icons/grip-vertical'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { attachDragActivators } from '~/lib/dragActivators'
import { attachScrollbarWidthObserver } from '~/lib/scrollbarWidth'
import * as styles from './CollapsibleSidebar.css'
import { useOptionalSectionDrag } from './SectionDragContext'
import { SECTION_DRAG_PREFIX, SIDEBAR_ZONE_PREFIX } from './sectionDragUtils'
import { SidebarRail } from './SidebarRail'
import { useResizeHandle } from './useResizeHandle'
import { useSectionToggle } from './useSectionToggle'

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

/** What a section body can learn about the pane that holds it. */
export interface SectionContentContext {
  visible: Accessor<boolean>
  /** The box that scrolls the body, once it is mounted. */
  scroller: Accessor<HTMLElement | undefined>
}

export interface SidebarSectionDef {
  id: string
  title: string
  /** Icon component for the collapsed rail button. */
  railIcon: LucideIcon
  /** Tooltip for the rail icon button. */
  railTitle?: string
  /** Optional badge below the rail icon (e.g., todo count). */
  railBadge?: () => JSX.Element | undefined
  /**
   * Optional mark beside the section title, rendered ONLY while the section is
   * folded. The sibling of {@link railBadge} one fold level down: the rail
   * answers for a sidebar the user collapsed, and this answers for a section
   * the user closed inside an open sidebar.
   *
   * Folded only, deliberately. An open section shows every row it holds, and
   * each row carries its own mark, so a second one on the header would repeat
   * what is already on screen below it.
   */
  foldedBadge?: () => JSX.Element | undefined
  /**
   * Section body content factory.  Called once when the section first mounts;
   * the returned JSX persists for the lifetime of the section.  Reactive props
   * inside the JSX still update fine-grainedly via SolidJS getters.
   */
  content: (ctx?: SectionContentContext) => JSX.Element
  /** Content that stays below the header while the section body scrolls. */
  pinnedContent?: () => JSX.Element
  /** Whether section can be collapsed/expanded. Default: true. */
  collapsible?: boolean
  /** Whether the section is currently visible. Default: true. */
  visible?: boolean
  /** Default open state when no persisted state exists. Default: true. */
  defaultOpen?: boolean
  /**
   * Section header actions factory.  Called once when the section first
   * mounts, exactly like {@link content}, and for the same reason: the
   * returned node must survive every reactive update of the section list.
   *
   * A plain `JSX.Element` in this slot re-evaluated on every `sectionById()`
   * change, and `buildSectionDefs()` is a plain function rather than a memo --
   * so each workspace create, rename or move minted a fresh trigger element and
   * killed any popover anchored to the old one.
   *
   * Solid's `JSX.Element` union excludes functions, so a producer that forgets
   * the `() =>` is a compile error rather than a menu that closes itself.
   */
  headerActions?: (pane?: { open: Accessor<boolean> }) => JSX.Element
  /**
   * Rail-only section: no expandable content panel; only shows in the rail.
   * In the expanded sidebar it renders `content` at the bottom without a collapsible header.
   */
  railOnly?: boolean
  /**
   * Full custom element factory for the rail (overrides default icon button).
   * Called once per mounted section ID so reactive updates never remount an
   * open popover anchored to the rail trigger.
   */
  railElement?: () => JSX.Element
  /** Rail position: 'top' (default) or 'bottom'. */
  railPosition?: 'top' | 'bottom'
  /** data-testid for the section container element. */
  testId?: string
  /** Whether the section can be dragged/reordered. Default: false. */
  draggable?: boolean
  /**
   * Default fractional size when no persisted size exists.
   * Used instead of equal distribution (1/N) for initial layout.
   */
  defaultSize?: number
}

export interface CollapsibleSidebarProps {
  /** Section definitions. */
  sections: SidebarSectionDef[]
  /** Which side the sidebar is on (determines collapse icon direction). */
  side: 'left' | 'right'
  /** Whether the outer Resizable panel is collapsed (shows rail). */
  isCollapsed: boolean
  /** Expand the outer Resizable panel. */
  onExpand: () => void
  /** Initial open/closed state per section. Read once on mount. */
  initialOpenSections?: Record<string, boolean>
  /** Initial per-section sizes (fractions). Read once on mount. */
  initialSectionSizes?: Record<string, number>
  /** Called whenever open sections or section sizes change. */
  onStateChange?: (openSections: Record<string, boolean>, sectionSizes: Record<string, number>) => void
  /** Ref callback that exposes the expand-section function to the parent. */
  expandSectionRef?: (expand: (sectionId: string) => void) => void
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

export const CollapsibleSidebar: Component<CollapsibleSidebarProps> = (props) => {
  // Build initial open state: start from provided initial state (preserves
  // state for async-loaded sections), then overlay defaults for sections that
  // are already present but have no saved preference.
  const initialOpen: Record<string, boolean> = {
    ...(props.initialOpenSections ?? {}),
  }
  // eslint-disable-next-line solid/reactivity -- read once for initialization
  for (const s of props.sections) {
    if (s.railOnly)
      continue
    if (!(s.id in initialOpen))
      initialOpen[s.id] = s.defaultOpen ?? true
  }

  const [openSections, setOpenSections] = createSignal<Record<string, boolean>>(initialOpen)
  const [sectionSizes, setSectionSizes] = createSignal<Record<string, number>>(
    props.initialSectionSizes ?? {},
  )
  const [draggingHandleIndex, setDraggingHandleIndex] = createSignal<number | null>(null)
  let containerRef: HTMLDivElement | undefined

  /** Quick lookup for the latest section definition by ID. */
  const sectionById = createMemo(() => {
    const map = new Map<string, SidebarSectionDef>()
    for (const s of props.sections) map.set(s.id, s)
    return map
  })

  // Fall back to the section's defaultOpen preference (instead of always true)
  // so that sections like Archived render correctly before the effect fires.
  const isOpen = (id: string) => {
    const state = openSections()[id]
    if (state !== undefined)
      return state
    const section = sectionById().get(id)
    return section?.defaultOpen ?? true
  }

  // ---------------------------------------------------------------------------
  // Section toggle hook
  // ---------------------------------------------------------------------------

  const {
    expandableSectionIds,
    handleToggle,
    notifyStateChange,
    railOnlySectionIds,
  } = useSectionToggle({
    sections: () => props.sections,
    openSections,
    setOpenSections,
    setSectionSizes,
    onStateChange: (...args) => props.onStateChange?.(...args),
    sectionSizes,
    sectionById,
    isOpen,
  })

  // Expose expand-section function to the parent via ref callback.
  // eslint-disable-next-line solid/reactivity -- ref callback is called once during setup
  props.expandSectionRef?.((sectionId: string) => {
    setOpenSections(prev => ({ ...prev, [sectionId]: true }))
    notifyStateChange()
  })

  // ---------------------------------------------------------------------------
  // Resize handle hook
  // ---------------------------------------------------------------------------

  /** Per-section default fractional sizes from section definitions. */
  const defaultSizes = createMemo(() => {
    const map = new Map<string, number>()
    for (const s of props.sections) {
      if (s.defaultSize !== undefined)
        map.set(s.id, s.defaultSize)
    }
    return map
  })

  const {
    expandedCount,
    expandedSizes,
    handleResetSplit,
    handleResizeStart,
  } = useResizeHandle({
    expandableSectionIds,
    isOpen,
    sectionSizes,
    setSectionSizes,
    setDraggingHandleIndex,
    containerRef: () => containerRef,
    notifyStateChange,
    defaultSizes,
  })

  // ---------------------------------------------------------------------------
  // Rail expand-section helper
  // ---------------------------------------------------------------------------

  const handleExpandSection = (sectionId: string) => {
    setOpenSections(prev => ({ ...prev, [sectionId]: true }))
    notifyStateChange()
  }

  // ---------------------------------------------------------------------------
  // Main render
  // ---------------------------------------------------------------------------

  // Check if we're inside a DragDropProvider (true in real app, false in unit tests).
  // This is safer than checking props.sections for draggable flags, since sections
  // may load asynchronously after the component mounts.
  const hasDndContext = useDragDropContext() !== null

  // Access section drag context for drop indicator (non-throwing: safe in tests).
  const sectionDrag = useOptionalSectionDrag()
  const currentDropIndicator = () => sectionDrag?.dropIndicator() ?? null

  // Create a droppable zone for the whole sidebar (for cross-sidebar drops).

  const sidebarDroppable = hasDndContext
    ? createDroppable(`${SIDEBAR_ZONE_PREFIX}${props.side}`) // eslint-disable-line solid/reactivity -- side is stable for the component lifetime
    : null

  return (
    <>
      <div
        class={styles.sidebarInner}
        style={{
          display: props.isCollapsed ? 'none' : undefined,
        }}
        data-testid={`sidebar-${props.side}`}
        ref={(el) => {
          containerRef = el
          // Attach the droppable ref to the container
          if (sidebarDroppable)
            (sidebarDroppable as any).ref(el)
        }}
      >
        {/*
          Iterate over section IDs (stable strings) so that <For> callbacks
          persist across reactive updates.  Content factories are called once
          per section mount, creating DnD primitives in a stable owner scope.
        */}
        <For each={expandableSectionIds()}>
          {(id, index) => {
            const section = () => sectionById().get(id)!
            const sectionOpen = () => isOpen(id)
            const sectionVisible = () => !props.isCollapsed && sectionOpen()
            // Content is rendered once per section mount. Reactive props inside
            // the returned JSX update fine-grainedly via SolidJS prop getters.
            const renderedPinnedContent = section().pinnedContent?.()
            const [contentEl, setContentEl] = createSignal<HTMLDivElement>()
            const renderedContent = section().content({ visible: sectionVisible, scroller: contentEl })
            // Rendered once per section mount, for the same reason as the
            // content above: a header action holds a popover trigger, and a
            // node rebuilt under an open popover takes the popover with it.
            const renderedHeaderActions = section().headerActions?.({ open: sectionOpen })

            const isStatic = () => section().collapsible === false
            const isDraggable = () => section().draggable === true

            // Create draggable + droppable for the section header (used for
            // DnD reordering).  We use createDraggable + createDroppable
            // instead of createSortable to avoid requiring a SortableProvider
            // ancestor (reorder position logic lives in SectionDragProvider).
            // Only created when inside a DragDropProvider and section is draggable.

            // eslint-disable-next-line solid/reactivity -- a DnD primitive cannot be created conditionally on a later re-render, so this decision is made once per row
            const draggable = hasDndContext && section().draggable
              ? createDraggable(`${SECTION_DRAG_PREFIX}${id}`)
              : null

            // eslint-disable-next-line solid/reactivity -- a DnD primitive cannot be created conditionally on a later re-render, so this decision is made once per row
            const droppable = hasDndContext && section().draggable
              ? createDroppable(`${SECTION_DRAG_PREFIX}${id}`)
              : null

            // The grip element, for the reactive activator binding below. A
            // signal so the binding follows the grip through its `<Show>`.
            const [gripEl, setGripEl] = createSignal<HTMLDivElement | undefined>()
            // eslint-disable-next-line solid/reactivity -- contentEl is read inside attachScrollbarWidthObserver's effect
            attachScrollbarWidthObserver(contentEl)
            // Raw activators on the grip (touch included) — the one place a
            // touch drag of a section may start. Bound reactively, not via a
            // one-shot JSX spread: a spread evaluated at element creation
            // captures sensor-less handlers when the pane mounts in the same
            // tick as the provider (see ~/lib/dragActivators.ts).
            // eslint-disable-next-line solid/reactivity -- gripEl is read inside attachDragActivators' effect
            attachDragActivators(gripEl, () => draggable?.dragActivators, { touch: 'allow' })

            // Whether this section can currently be collapsed.
            // False when marked non-collapsible OR when it's the only section.
            // When it's the last open section, handleToggle swaps to an adjacent
            // section so we still allow collapsing.
            const canCollapse = () => {
              if (isStatic())
                return false
              const ids = expandableSectionIds()
              if (ids.length <= 1)
                return false
              return true
            }

            // Show the resize handle on the first section whose previous
            // section is expanded, as long as at least one expanded section
            // exists at or after this index.  This places the handle right
            // after expanded content -- even when the current section is
            // collapsed -- avoiding an unnatural gap.
            const showResizeHandle = () => {
              if (index() === 0 || expandedCount() < 2)
                return false
              const ids = expandableSectionIds()
              const prevId = ids[index() - 1]
              if (prevId === undefined || !isOpen(prevId))
                return false
              return ids.slice(index()).some(sid => isOpen(sid))
            }

            const flexStyle = () => {
              if (expandedCount() < 2 || !sectionOpen())
                return undefined
              const size = expandedSizes().get(id)
              if (size !== undefined)
                return { flex: `${size} 0 0px` }
              return undefined
            }

            // Compute which handle index this is (position among expanded
            // sections).  Find the last expanded section *before* this one
            // and return its index in the expanded list -- that identifies
            // the pair being resized.
            const handleIdx = () => {
              const ids = expandableSectionIds()
              const expandedIds = ids.filter(sid => isOpen(sid))
              for (let i = index() - 1; i >= 0; i--) {
                const earlierId = ids[i]
                if (earlierId !== undefined && isOpen(earlierId))
                  return expandedIds.indexOf(earlierId)
              }
              return -1
            }

            return (
              <>
                {/* Resize handle between expanded panes */}
                <Show when={showResizeHandle()}>
                  <div
                    class={`${styles.paneResizeHandle} ${draggingHandleIndex() === handleIdx()
                      ? styles.paneResizeHandleActive
                      : ''}`}
                    data-testid="pane-resize-handle"
                    onPointerDown={(e: PointerEvent) => handleResizeStart(handleIdx(), e)}
                    onDblClick={handleResetSplit}
                  />
                </Show>

                {/* Drop indicator: before this section */}
                <Show when={currentDropIndicator()?.targetSectionId === id && currentDropIndicator()?.position === 'before'}>
                  <div class={styles.dropIndicatorLine} data-testid="drop-indicator" />
                </Show>

                <div
                  ref={(el) => {
                    // Attach draggable + droppable refs for DnD
                    if (draggable)
                      draggable.ref(el)
                    if (droppable)
                      (droppable as any).ref(el)
                  }}
                  class={`${styles.collapsiblePane} ${sectionOpen()
                    ? styles.collapsiblePaneExpanded
                    : ''} ${draggable?.isActiveDraggable ? styles.collapsiblePaneDragging : ''}`}
                  style={flexStyle()}
                  data-testid={section().testId}
                  data-closed={sectionOpen()
                    ? undefined
                    : ''}
                >
                  <div
                    role="button"
                    tabIndex={-1}
                    class={`${styles.collapsibleTrigger} ${isStatic() || !canCollapse()
                      ? styles.collapsibleTriggerStatic
                      : ''}`}
                    data-testid={section().testId
                      ? `${section().testId}-summary`
                      : undefined}
                    onClick={() => {
                      if (sectionOpen() && !canCollapse())
                        return
                      handleToggle(id, section().collapsible, !sectionOpen())
                    }}
                  >
                    <Show when={isDraggable()}>
                      <div
                        ref={setGripEl}
                        class={styles.sectionDragHandle}
                        data-drag-handle=""
                        data-testid={`section-drag-handle-${id}`}
                        onMouseDown={(e) => {
                          // Prevent the summary click from toggling open/close
                          e.stopPropagation()
                          e.preventDefault()
                        }}
                      >
                        <Icon icon={GripVertical} size="xs" />
                      </div>
                    </Show>
                    <span class={styles.sidebarTitle}>{section().title}</span>
                    <Show when={!sectionOpen()}>
                      {section().foldedBadge?.()}
                    </Show>
                    {/* Keep header actions available while the section is closed.
                        Archived starts closed and its menu offers both bulk
                        operations. Actions that reveal a row open its section
                        before scrolling. */}
                    <Show when={renderedHeaderActions}>
                      <div
                        class={styles.sidebarHeaderActions}
                        onClick={(e) => {
                          e.stopPropagation()
                          e.preventDefault()
                        }}
                      >
                        {renderedHeaderActions}
                      </div>
                    </Show>
                  </div>
                  <div class={`${styles.collapsibleContent}${sectionOpen()
                    ? ` ${styles.collapsibleContentExpanded}`
                    : ''}`}
                  >
                    <div class={styles.collapsibleContentInner}>
                      {renderedPinnedContent}
                      <div class={styles.sidebarContent} ref={setContentEl} data-testid="sidebar-section-scroll">
                        {renderedContent}
                      </div>
                    </div>
                  </div>
                </div>

                {/* Drop indicator: after this section */}
                <Show when={currentDropIndicator()?.targetSectionId === id && currentDropIndicator()?.position === 'after'}>
                  <div class={styles.dropIndicatorLine} data-testid="drop-indicator" />
                </Show>
              </>
            )
          }}
        </For>

        {/* Drop indicator for sidebar zone (empty sidebar or append at end) */}
        <Show when={currentDropIndicator()?.targetSectionId === `__zone_${props.side}__`}>
          <div class={styles.dropIndicatorLine} data-testid="drop-indicator" />
        </Show>

        {/* Empty drop zone shown when sidebar has no sections */}
        <Show when={expandableSectionIds().length === 0 && hasDndContext}>
          <div
            class={`${styles.emptyDropZone} ${sectionDrag?.draggedSectionId()
              ? styles.emptyDropZoneActive
              : ''}`}
            data-testid={`empty-drop-zone-${props.side}`}
          >
            <Show
              when={sectionDrag?.draggedSectionId()}
              fallback={<span>No sections</span>}
            >
              <span>Drop section here</span>
            </Show>
          </div>
        </Show>

        {/* Rail-only sections rendered at the bottom of the expanded sidebar */}
        <For each={railOnlySectionIds()}>
          {(id) => {
            const renderedContent = sectionById().get(id)!.content()
            return (
              <div class={styles.bottomSection}>
                {renderedContent}
              </div>
            )
          }}
        </For>
      </div>
      <Show when={props.isCollapsed}>
        <SidebarRail
          sections={props.sections}
          side={props.side}
          onExpand={props.onExpand}
          onExpandSection={handleExpandSection}
        />
      </Show>
    </>
  )
}
