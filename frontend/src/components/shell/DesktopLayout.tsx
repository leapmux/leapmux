import type { Accessor, Component, JSX } from 'solid-js'
import type { Launcher } from './useLauncher'
import type { LayoutRetry } from './useWorkspaceCreation'
import type { FileDropMode } from '~/components/chat/ChatDropZone'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { createLayoutStore, GridAxis } from '~/stores/layout.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TabView } from '~/stores/tabView'
import { useDragDropContext } from '@thisbeyond/solid-dnd'
import { createEffect, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js'
import { ChatDropZone } from '~/components/chat/ChatDropZone'
import { dismissPopoversInSubtree } from '~/components/common/dismissPopovers'
import { useShortcutContext } from '~/hooks/useShortcutContext'
import {
  hasStorageAccount,
  KEY_SIDEBAR,
  localStorageGet,
  localStorageSet,
  onBeforeStorageFlush,
  onStorageAccountChange,
  onStorageChanged,
  storageAccountId,
  storedKeyFor,
} from '~/lib/browserStorage'
import { trailingDebounce } from '~/lib/debounce'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './AppShell.css'
import { DraftLauncherLayer } from './DraftLauncherLayer'
import { TilingLayout } from './TilingLayout'
import { useWindowPointerDrag } from './windowPointerDrag'
import { WorkspaceCenterFallback } from './WorkspaceCenterFallback'

const DEFAULT_SIDEBAR_PX = 250
const MIN_SIDEBAR_PX = 250
const COLLAPSED_SIZE_PX = 45

/** Snapshot of sidebar state needed to compute an auto-collapse / auto-expand decision. */
export interface AutoCollapseInput {
  viewportWidth: number
  leftCollapsed: boolean
  rightCollapsed: boolean
  leftWidth: number
  rightWidth: number
  autoCollapsedLeft: boolean
  autoCollapsedRight: boolean
  leftWidthBeforeCollapse: number
  rightWidthBeforeCollapse: number
}

/**
 * Decision produced by {@link decideAutoCollapse}. Each field is undefined
 * unless that side should be transitioned. `collapseLeft: true` means the
 * caller should collapse the left sidebar (recording the current width as
 * "before collapse" first); `expandLeft.newWidth` means the caller should
 * restore the left sidebar to that width.
 */
export interface AutoCollapseDecision {
  collapseLeft?: true
  collapseRight?: true
  expandLeft?: { newWidth: number }
  expandRight?: { newWidth: number }
}

/**
 * Decide whether to auto-collapse or auto-expand sidebars based on the
 * current viewport. Pure function — does not read the DOM, so it can be
 * unit-tested exhaustively without rendering.
 *
 * Rules (mirroring the original DesktopLayout behavior):
 *
 * - If the visible sidebar pixels exceed half the viewport, auto-collapse
 *   any uncollapsed side (recording its width to be restored later).
 * - Otherwise, if a side was previously *auto*-collapsed and restoring it
 *   would still fit within half the viewport, auto-expand it back to its
 *   pre-collapse width. User-initiated collapses are not auto-expanded.
 */
export function decideAutoCollapse(input: AutoCollapseInput): AutoCollapseDecision {
  const halfViewport = input.viewportWidth / 2
  const leftPx = input.leftCollapsed ? 0 : input.leftWidth
  const rightPx = input.rightCollapsed ? 0 : input.rightWidth
  const visibleTotal = leftPx + rightPx

  if (visibleTotal > halfViewport && visibleTotal > 0) {
    const decision: AutoCollapseDecision = {}
    if (!input.leftCollapsed)
      decision.collapseLeft = true
    if (!input.rightCollapsed)
      decision.collapseRight = true
    return decision
  }

  const wantExpandLeft = input.autoCollapsedLeft && input.leftCollapsed
  const wantExpandRight = input.autoCollapsedRight && input.rightCollapsed
  if (!wantExpandLeft && !wantExpandRight)
    return {}

  let wouldUse = 0
  if (wantExpandLeft)
    wouldUse += input.leftWidthBeforeCollapse
  else if (!input.leftCollapsed)
    wouldUse += input.leftWidth
  if (wantExpandRight)
    wouldUse += input.rightWidthBeforeCollapse
  else if (!input.rightCollapsed)
    wouldUse += input.rightWidth

  if (wouldUse > halfViewport)
    return {}

  const decision: AutoCollapseDecision = {}
  if (wantExpandLeft)
    decision.expandLeft = { newWidth: input.leftWidthBeforeCollapse }
  if (wantExpandRight)
    decision.expandRight = { newWidth: input.rightWidthBeforeCollapse }
  return decision
}

interface SidebarFactoryOpts {
  isCollapsed: Accessor<boolean>
  onExpand: () => void
  initialOpenSections?: Record<string, boolean>
  initialSectionSizes?: Record<string, number>
  onStateChange?: (open: Record<string, boolean>, sizes: Record<string, number>) => void
}

interface SidebarState {
  leftSize?: number
  rightSize?: number
  leftCollapsed?: boolean
  rightCollapsed?: boolean
  autoCollapsedLeft?: boolean
  autoCollapsedRight?: boolean
  leftOpenSections?: Record<string, boolean>
  leftSectionSizes?: Record<string, number>
  rightOpenSections?: Record<string, boolean>
  rightSectionSizes?: Record<string, number>
}

interface DesktopLayoutProps {
  layoutStore: ReturnType<typeof createLayoutStore>
  activeWorkspaceId: string | null | undefined
  /** Desktop warm workspace LRU IDs kept mounted in stable insertion order. */
  warmWorkspaceIds: readonly string[]
  /**
   * The center's render gate, derived once in AppShell and shared with the
   * mobile center: true only when the active workspace exists AND its tree
   * arrived in the projection.
   *
   * The watchdog cannot make a local placeholder into a valid destination.
   * Wait for the Hub to project a real leaf before allowing a launch.
   */
  centerReady: boolean
  /** No workspace selected at all — paints the welcome New Tab launcher. */
  centerNoWorkspace: boolean
  /** The watchdog fired and the bootstrap still has not delivered a workspace. */
  bootstrapTimedOut: boolean
  layoutRetry?: LayoutRetry | undefined
  launcher: Launcher
  view: TabView
  repoGitStore: ReturnType<typeof createRepoGitStore>
  activity: (id: string) => AgentActivityState | undefined
  getInProgressSectionId: () => string | null
  setCenterPanelHeight: (v: number) => void
  // Tiling
  renderTile: (tileId: string, workspaceId: string) => JSX.Element
  onRatioChange: (splitId: string, ratios: number[]) => void
  onGridRatiosChange?: (gridId: string, axis: GridAxis, ratios: number[]) => void
  // Sidebar factories
  createLeftSidebar: (opts: SidebarFactoryOpts) => JSX.Element
  createRightSidebar: (opts: SidebarFactoryOpts) => JSX.Element
  editorPanel: JSX.Element | false
  /** Center-area Full view overlay for `TabLauncher`, beside the quake panel. */
  launcherFullView?: JSX.Element
  overviewOverlay?: JSX.Element
  overviewOpen?: boolean
  /**
   * The quake terminal panel, mounted inside the centre area so it spans every
   * tile and stops at the sidebars. A sibling of the tiling layout rather than
   * a child, because it belongs to an agent TAB and not to a tile.
   */
  quakePanel?: JSX.Element
  /** Window-local docked Global Search panel mounted beside the desktop tile tree. */
  dockedSearchPanel?: JSX.Element
  floatingWindowLayer?: JSX.Element
  onFileDrop?: (dataTransfer: DataTransfer, shiftKey: boolean) => void
  /** What a file drop on the chat area does. */
  fileDropMode: FileDropMode
  setToggleLeftSidebar?: (fn: () => void) => void
  setToggleRightSidebar?: (fn: () => void) => void
  setExpandLeftSidebar?: (fn: (() => void) | undefined) => void
  setExpandRightSidebar?: (fn: (() => void) | undefined) => void
  setLeftSidebarVisible?: (visible: boolean) => void
  setRightSidebarVisible?: (visible: boolean) => void
}

function useSidebarDrag(opts: {
  getWidth: () => number
  setWidth: (px: number) => void
  minWidth: number
  direction: 'left' | 'right'
}) {
  const drag = useWindowPointerDrag()
  return (e: PointerEvent) => {
    e.preventDefault()
    const handle = e.currentTarget as HTMLElement
    const startX = e.clientX
    const startWidth = opts.getWidth()
    const sign = opts.direction === 'left'
      ? 1
      : -1
    let claimed = false
    drag.start({
      onMove: (ev) => {
        // Claim the handle/body cursor lazily on first move so a bare click
        // (no movement → no `onUp`) leaves no dataset/cursor/userSelect
        // residue. The helper's `onUp` only fires when at least one move
        // dispatched, so the cleanup symmetry holds.
        if (!claimed) {
          claimed = true
          handle.dataset.dragging = ''
          document.body.style.cursor = 'col-resize'
          document.body.style.userSelect = 'none'
        }
        const delta = (ev.clientX - startX) * sign
        opts.setWidth(Math.max(opts.minWidth, startWidth + delta))
      },
      onUp: () => {
        delete handle.dataset.dragging
        document.body.style.removeProperty('cursor')
        document.body.style.removeProperty('user-select')
      },
    })
  }
}

/**
 * Per-side sidebar state + handlers. Both sidebars need width,
 * collapsed/auto-collapsed flags, collapse/expand/toggle handlers,
 * the pointer-drag binding, and a way to apply an auto-collapse
 * decision from {@link decideAutoCollapse}. Encapsulating one
 * side's state here lets DesktopLayout call this hook twice
 * instead of mirroring every signal/handler per side.
 *
 * `onSave` is invoked whenever side state changes; the caller owns
 * the cross-side serialization (the IndexedDB payload includes both
 * sides' fields together) so the hook does not directly touch
 * storage.
 */
export function useSidebarSide(opts: {
  side: 'left' | 'right'
  initWidth: number
  initCollapsed: boolean
  initAutoCollapsed: boolean
  minWidth: number
  collapsedSizePx: number
  onSave: () => void
}) {
  const [width, setWidth] = createSignal(opts.initWidth)
  const [collapsed, setCollapsed] = createSignal(opts.initCollapsed)
  const [autoCollapsed, setAutoCollapsed] = createSignal(opts.initAutoCollapsed)
  let widthBeforeCollapse = opts.initWidth

  const collapse = () => {
    widthBeforeCollapse = width()
    setAutoCollapsed(false)
    setCollapsed(true)
    opts.onSave()
  }
  const expand = () => {
    if (!collapsed())
      return
    setAutoCollapsed(false)
    setCollapsed(false)
    setWidth(widthBeforeCollapse)
    opts.onSave()
  }
  const toggle = () => (collapsed()
    ? expand()
    : collapse())

  const drag = useSidebarDrag({
    getWidth: width,
    setWidth: (px) => {
      setWidth(px)
      opts.onSave()
    },
    minWidth: opts.minWidth,
    direction: opts.side,
  })

  const pxStyle = () => `${collapsed()
    ? opts.collapsedSizePx
    : width()}px`

  const applyAutoCollapseDecision = (decision: AutoCollapseDecision) => {
    const wantCollapse = opts.side === 'left'
      ? decision.collapseLeft
      : decision.collapseRight
    const wantExpand = opts.side === 'left'
      ? decision.expandLeft
      : decision.expandRight
    if (wantCollapse) {
      widthBeforeCollapse = width()
      setAutoCollapsed(true)
      setCollapsed(true)
    }
    if (wantExpand) {
      setAutoCollapsed(false)
      setCollapsed(false)
      setWidth(wantExpand.newWidth)
    }
  }

  const restore = (next: { width: number, collapsed: boolean, autoCollapsed: boolean }) => {
    widthBeforeCollapse = next.width
    setWidth(next.width)
    setCollapsed(next.collapsed)
    setAutoCollapsed(next.autoCollapsed)
  }

  return {
    width,
    collapsed,
    autoCollapsed,
    collapse,
    expand,
    toggle,
    drag,
    pxStyle,
    applyAutoCollapseDecision,
    restore,
    getWidthBeforeCollapse: () => widthBeforeCollapse,
  }
}

export const DesktopLayout: Component<DesktopLayoutProps> = (props) => {
  const dragDrop = useDragDropContext()
  // Track the account whose sidebar state is currently loaded so a pending
  // debounce flushed during an account switch or unmount never overwrites
  // another account's `KEY_SIDEBAR`.
  let sidebarAccount: StorageAccount | null = storageAccountId()
  const readSavedSidebar = (): SidebarState | null => (
    hasStorageAccount()
      ? localStorageGet<SidebarState>(KEY_SIDEBAR) ?? null
      : null
  )
  const savedSidebar = readSavedSidebar()

  // Sidebar widths stored as pixels. Clamp to minimum.
  const initLeftPx = Math.max(savedSidebar?.leftSize ?? DEFAULT_SIDEBAR_PX, MIN_SIDEBAR_PX)
  const initRightPx = Math.max(savedSidebar?.rightSize ?? DEFAULT_SIDEBAR_PX, MIN_SIDEBAR_PX)

  let leftOpenSections: Record<string, boolean> = savedSidebar?.leftOpenSections ?? {}
  let leftSectionSizes: Record<string, number> = savedSidebar?.leftSectionSizes ?? {}
  let rightOpenSections: Record<string, boolean> = savedSidebar?.rightOpenSections ?? {}
  let rightSectionSizes: Record<string, number> = savedSidebar?.rightSectionSizes ?? {}

  // --- Persistence ---
  // Forward-declare so the side hooks can call into it before their
  // own state is constructed; the closures read at fire time.
  let leftSide!: ReturnType<typeof useSidebarSide>
  let rightSide!: ReturnType<typeof useSidebarSide>
  const doSaveSidebarState = () => {
    if (!sidebarAccount || storageAccountId() !== sidebarAccount)
      return
    const state: SidebarState = {
      leftSize: leftSide.collapsed()
        ? leftSide.getWidthBeforeCollapse()
        : leftSide.width(),
      rightSize: rightSide.collapsed()
        ? rightSide.getWidthBeforeCollapse()
        : rightSide.width(),
      leftCollapsed: leftSide.collapsed(),
      rightCollapsed: rightSide.collapsed(),
      autoCollapsedLeft: leftSide.autoCollapsed(),
      autoCollapsedRight: rightSide.autoCollapsed(),
      leftOpenSections,
      leftSectionSizes,
      rightOpenSections,
      rightSectionSizes,
    }
    localStorageSet(KEY_SIDEBAR, state)
  }
  const saveSidebarState = trailingDebounce(doSaveSidebarState, 300)

  const applySavedSidebar = (saved: SidebarState | null) => {
    const nextLeftPx = Math.max(saved?.leftSize ?? DEFAULT_SIDEBAR_PX, MIN_SIDEBAR_PX)
    const nextRightPx = Math.max(saved?.rightSize ?? DEFAULT_SIDEBAR_PX, MIN_SIDEBAR_PX)
    leftOpenSections = saved?.leftOpenSections ?? {}
    leftSectionSizes = saved?.leftSectionSizes ?? {}
    rightOpenSections = saved?.rightOpenSections ?? {}
    rightSectionSizes = saved?.rightSectionSizes ?? {}
    leftSide.restore({
      width: nextLeftPx,
      collapsed: saved?.leftCollapsed ?? false,
      autoCollapsed: saved?.autoCollapsedLeft ?? false,
    })
    rightSide.restore({
      width: nextRightPx,
      collapsed: saved?.rightCollapsed ?? false,
      autoCollapsed: saved?.autoCollapsedRight ?? false,
    })
  }

  leftSide = useSidebarSide({
    side: 'left',
    initWidth: initLeftPx,
    initCollapsed: savedSidebar?.leftCollapsed ?? false,
    initAutoCollapsed: savedSidebar?.autoCollapsedLeft ?? false,
    minWidth: MIN_SIDEBAR_PX,
    collapsedSizePx: COLLAPSED_SIZE_PX,
    onSave: saveSidebarState,
  })
  rightSide = useSidebarSide({
    side: 'right',
    initWidth: initRightPx,
    initCollapsed: savedSidebar?.rightCollapsed ?? false,
    initAutoCollapsed: savedSidebar?.autoCollapsedRight ?? false,
    minWidth: MIN_SIDEBAR_PX,
    collapsedSizePx: COLLAPSED_SIZE_PX,
    onSave: saveSidebarState,
  })

  useShortcutContext('sidebarVisible', () => !leftSide.collapsed())

  onMount(() => {
    props.setToggleLeftSidebar?.(leftSide.toggle)
    props.setToggleRightSidebar?.(rightSide.toggle)
    props.setExpandLeftSidebar?.(leftSide.expand)
    props.setExpandRightSidebar?.(rightSide.expand)
  })
  createEffect(() => props.setLeftSidebarVisible?.(!leftSide.collapsed()))
  createEffect(() => props.setRightSidebarVisible?.(!rightSide.collapsed()))

  // A window-local Preferences tab changes the space for the workspace without resizing the window.
  const applyViewportResize = (viewportWidth: number) => {
    const decision = decideAutoCollapse({
      viewportWidth,
      leftCollapsed: leftSide.collapsed(),
      rightCollapsed: rightSide.collapsed(),
      leftWidth: leftSide.width(),
      rightWidth: rightSide.width(),
      autoCollapsedLeft: leftSide.autoCollapsed(),
      autoCollapsedRight: rightSide.autoCollapsed(),
      leftWidthBeforeCollapse: leftSide.getWidthBeforeCollapse(),
      rightWidthBeforeCollapse: rightSide.getWidthBeforeCollapse(),
    })
    if (!decision.collapseLeft && !decision.collapseRight && !decision.expandLeft && !decision.expandRight)
      return
    leftSide.applyAutoCollapseDecision(decision)
    rightSide.applyAutoCollapseDecision(decision)
    saveSidebarState()
  }

  const observeLayout = (element: HTMLElement) => {
    // Keep the saved sidebars on first paint. Observe only changes to the available width.
    let lastWidth = window.innerWidth
    const observer = createRafResizeObserver(([entry]) => {
      const width = entry?.contentRect.width
      if (width && width !== lastWidth) {
        lastWidth = width
        applyViewportResize(width)
      }
    })
    observer?.observe(element)
    onCleanup(() => observer?.disconnect())
  }

  onCleanup(onStorageAccountChange(() => {
    saveSidebarState.cancel()
    sidebarAccount = storageAccountId()
    applySavedSidebar(readSavedSidebar())
  }))
  onCleanup(onStorageChanged((storedKeys) => {
    if (!sidebarAccount || storageAccountId() !== sidebarAccount)
      return
    const expected = storedKeyFor(KEY_SIDEBAR)
    if (expected === null || (storedKeys !== null && !storedKeys.has(expected)))
      return
    saveSidebarState.cancel()
    applySavedSidebar(readSavedSidebar())
  }))

  onCleanup(onBeforeStorageFlush(() => saveSidebarState.flush()))
  onCleanup(() => {
    saveSidebarState.flush()
    props.setExpandLeftSidebar?.(undefined)
    props.setExpandRightSidebar?.(undefined)
  })

  // Computed widths for CSS.
  const leftPxStyle = leftSide.pxStyle
  const rightPxStyle = rightSide.pxStyle

  return (
    <>
      <div ref={observeLayout} class={styles.shell} style={{ display: 'flex' }}>
        {/* Left sidebar */}
        <div
          class={styles.sidebar}
          style={{ flex: `0 0 ${leftPxStyle()}` }}
        >
          {props.createLeftSidebar({
            isCollapsed: leftSide.collapsed,
            onExpand: leftSide.expand,
            ...(savedSidebar?.leftOpenSections !== undefined
              ? { initialOpenSections: savedSidebar.leftOpenSections }
              : {}),
            ...(savedSidebar?.leftSectionSizes !== undefined
              ? { initialSectionSizes: savedSidebar.leftSectionSizes }
              : {}),
            onStateChange: (open, sizes) => {
              leftOpenSections = open
              leftSectionSizes = sizes
              doSaveSidebarState()
            },
          })}
        </div>

        {/* Left resize handle */}
        <div
          class={styles.resizeHandle}
          data-testid="resize-handle"
          onPointerDown={leftSide.drag}
        />

        {/* Center panel */}
        <div
          class={styles.center}
          data-launcher-center=""
          style={{ 'flex': '1 1 0px', 'min-width': '0px' }}
          ref={(el) => {
            const observer = createRafResizeObserver((entries) => {
              for (const entry of entries)
                props.setCenterPanelHeight(entry.contentRect.height)
              // A banner can move both sidebars during a drag. Refresh the
              // cached drop targets even if the pointer stays still.
              if (!dragDrop)
                return
              const [state, actions] = dragDrop
              if (state.active.draggable && actions.recomputeLayouts())
                actions.detectCollisions()
            })
            observer?.observe(el)
            onCleanup(() => observer?.disconnect())
          }}
        >
          <div style={{ display: 'contents' }} inert={props.overviewOpen}>
            <Show
              when={props.centerReady}
              fallback={(
                <WorkspaceCenterFallback
                  noWorkspace={props.centerNoWorkspace}
                  bootstrapTimedOut={props.bootstrapTimedOut}
                  layoutRetry={props.layoutRetry}
                  launcher={props.launcher}
                  view={props.view}
                  repoGitStore={props.repoGitStore}
                  activity={props.activity}
                />
              )}
            >
              <ChatDropZone
                {...(props.onFileDrop !== undefined
                  ? { onDrop: props.onFileDrop }
                  : {})}
                mode={props.fileDropMode}
              >
                {/*
                    Keep up to 3 warm workspaces mounted in a stacked layer host.
                    Each layer renders its own TilingLayout bound immutably to
                    `wsId` and `renderTile(tileId, wsId)`, avoiding cross-workspace
                    tile reuse while letting workspace switches flip visibility in
                    a single frame.
                  */}
                <div class={styles.warmWorkspaceStack}>
                  <For each={props.warmWorkspaceIds}>
                    {(wsId) => {
                      const isActive = () => wsId === props.activeWorkspaceId
                      let layerEl: HTMLDivElement | undefined
                      createEffect(on(isActive, (active) => {
                        if (!active)
                          dismissPopoversInSubtree(layerEl)
                      }, { defer: true }))
                      return (
                        <div
                          ref={layerEl}
                          class={styles.warmWorkspaceLayer}
                          classList={{ [styles.warmWorkspaceLayerHidden]: !isActive() }}
                          data-workspace-id={wsId}
                          data-workspace-active={isActive()
                            ? 'true'
                            : 'false'}
                          inert={!isActive()}
                        >
                          <DraftLauncherLayer>
                            <Show when={props.layoutStore.rootForWorkspace(wsId)}>
                              {root => (
                                <TilingLayout
                                  root={root()}
                                  renderTile={tileId => props.renderTile(tileId, wsId)}
                                  onRatioChange={props.onRatioChange}
                                  {...(props.onGridRatiosChange !== undefined
                                    ? { onGridRatiosChange: props.onGridRatiosChange }
                                    : {})}
                                />
                              )}
                            </Show>
                          </DraftLauncherLayer>
                        </div>
                      )
                    }}
                  </For>
                </div>
                {props.editorPanel}
              </ChatDropZone>
            </Show>
            {props.launcherFullView}
            {/* Outside the centre-ready gate: the panel belongs to an agent tab
                that already exists, and the fallback is the no-workspace empty
                state, which has no tab to own a panel. */}
            {props.quakePanel}
          </div>
          {props.overviewOverlay}
        </div>

        {props.dockedSearchPanel}

        {/* Right resize handle */}
        <div
          class={styles.resizeHandle}
          data-testid="resize-handle"
          onPointerDown={rightSide.drag}
        />

        {/* Right sidebar */}
        <div
          class={styles.rightPanel}
          style={{ flex: `0 0 ${rightPxStyle()}` }}
        >
          {props.createRightSidebar({
            isCollapsed: rightSide.collapsed,
            onExpand: rightSide.expand,
            ...(savedSidebar?.rightOpenSections !== undefined
              ? { initialOpenSections: savedSidebar.rightOpenSections }
              : {}),
            ...(savedSidebar?.rightSectionSizes !== undefined
              ? { initialSectionSizes: savedSidebar.rightSectionSizes }
              : {}),
            onStateChange: (open, sizes) => {
              rightOpenSections = open
              rightSectionSizes = sizes
              doSaveSidebarState()
            },
          })}
        </div>
      </div>
      {props.floatingWindowLayer}
    </>
  )
}
