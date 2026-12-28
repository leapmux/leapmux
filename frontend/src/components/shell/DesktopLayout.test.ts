import type { AutoCollapseInput } from './DesktopLayout'
import { createComponent, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  deliverStorageChangeForTests,
  KEY_SIDEBAR,
  localStorageGet,
  localStorageSet,
  resetBrowserStorageForTests,
  setStorageAccountForTests,
  storedKeyFor,
} from '~/lib/browserStorage'
import { decideAutoCollapse, DesktopLayout, useSidebarSide } from './DesktopLayout'

type DesktopLayoutProps = Parameters<typeof DesktopLayout>[0]
type SidebarFactoryOpts = Parameters<DesktopLayoutProps['createLeftSidebar']>[0]

function input(overrides: Partial<AutoCollapseInput> = {}): AutoCollapseInput {
  return {
    viewportWidth: 1280,
    leftCollapsed: false,
    rightCollapsed: false,
    leftWidth: 250,
    rightWidth: 250,
    autoCollapsedLeft: false,
    autoCollapsedRight: false,
    leftWidthBeforeCollapse: 250,
    rightWidthBeforeCollapse: 250,
    ...overrides,
  }
}

describe('decideAutoCollapse', () => {
  it('is a no-op when sidebars fit comfortably within half the viewport', () => {
    // 250 + 250 = 500 < 1280 / 2 = 640
    expect(decideAutoCollapse(input())).toEqual({})
  })

  it('auto-collapses both sidebars when total exceeds half the viewport', () => {
    // 400 + 400 = 800 > 1024 / 2 = 512
    const decision = decideAutoCollapse(input({
      viewportWidth: 1024,
      leftWidth: 400,
      rightWidth: 400,
    }))
    expect(decision).toEqual({ collapseLeft: true, collapseRight: true })
  })

  it('only auto-collapses uncollapsed sides', () => {
    // Left already collapsed; right needs to be collapsed
    const decision = decideAutoCollapse(input({
      viewportWidth: 600,
      leftCollapsed: true,
      leftWidth: 250,
      rightCollapsed: false,
      rightWidth: 400,
    }))
    expect(decision).toEqual({ collapseRight: true })
    expect(decision.collapseLeft).toBeUndefined()
  })

  it('does not auto-collapse when both sides are already collapsed', () => {
    const decision = decideAutoCollapse(input({
      viewportWidth: 400,
      leftCollapsed: true,
      rightCollapsed: true,
    }))
    expect(decision).toEqual({})
  })

  it('auto-expands a sidebar that was previously auto-collapsed and now fits', () => {
    // Viewport widened to 1280 (half = 640); restoring 250+250 = 500 fits.
    const decision = decideAutoCollapse(input({
      viewportWidth: 1280,
      leftCollapsed: true,
      rightCollapsed: true,
      leftWidth: 250,
      rightWidth: 250,
      autoCollapsedLeft: true,
      autoCollapsedRight: true,
      leftWidthBeforeCollapse: 250,
      rightWidthBeforeCollapse: 250,
    }))
    expect(decision.expandLeft).toEqual({ newWidth: 250 })
    expect(decision.expandRight).toEqual({ newWidth: 250 })
  })

  it('does not auto-expand sidebars the user manually collapsed', () => {
    // leftCollapsed=true but autoCollapsedLeft=false → user-collapsed; never auto-expand.
    const decision = decideAutoCollapse(input({
      viewportWidth: 1920,
      leftCollapsed: true,
      autoCollapsedLeft: false,
      rightCollapsed: true,
      autoCollapsedRight: false,
    }))
    expect(decision).toEqual({})
  })

  it('does not auto-expand if the restored size would still exceed half the viewport', () => {
    // Viewport 800 → half = 400. Restoring 300 + 300 = 600 still too big.
    const decision = decideAutoCollapse(input({
      viewportWidth: 800,
      leftCollapsed: true,
      rightCollapsed: true,
      autoCollapsedLeft: true,
      autoCollapsedRight: true,
      leftWidthBeforeCollapse: 300,
      rightWidthBeforeCollapse: 300,
    }))
    expect(decision).toEqual({})
  })

  it('expands only the side that was auto-collapsed', () => {
    // Left was auto-collapsed; right is still expanded. Restore left only.
    const decision = decideAutoCollapse(input({
      viewportWidth: 1280,
      leftCollapsed: true,
      autoCollapsedLeft: true,
      leftWidthBeforeCollapse: 200,
      rightCollapsed: false,
      rightWidth: 200,
    }))
    expect(decision.expandLeft).toEqual({ newWidth: 200 })
    expect(decision.expandRight).toBeUndefined()
  })

  it('mixed expand+stay-expanded check uses live width for the uncollapsed side', () => {
    // Left auto-collapsed (would expand to 200); right currently expanded at 350.
    // Half-viewport 350 → restored total 200 + 350 = 550 > 350 → no expand.
    const decision = decideAutoCollapse(input({
      viewportWidth: 700,
      leftCollapsed: true,
      autoCollapsedLeft: true,
      leftWidthBeforeCollapse: 200,
      rightCollapsed: false,
      rightWidth: 350,
    }))
    expect(decision).toEqual({})
  })

  it('does not auto-collapse when both sidebars are already at zero visible width', () => {
    // visibleTotal = 0 short-circuits the collapse branch.
    const decision = decideAutoCollapse(input({
      viewportWidth: 100,
      leftCollapsed: true,
      rightCollapsed: true,
      autoCollapsedLeft: false,
      autoCollapsedRight: false,
    }))
    expect(decision).toEqual({})
  })

  it('preserves widths when viewport widens with sidebars open and fitting', () => {
    // Viewport 1920, half=960; sidebars 300+300=600 fit. No-op (widths unchanged).
    const decision = decideAutoCollapse(input({
      viewportWidth: 1920,
      leftWidth: 300,
      rightWidth: 300,
    }))
    expect(decision).toEqual({})
  })

  it('handles asymmetric widths (only one sidebar exceeds threshold)', () => {
    // Viewport 1280, half=640; left=700 alone exceeds.
    const decision = decideAutoCollapse(input({
      viewportWidth: 1280,
      leftWidth: 700,
      rightWidth: 0, // simulate right at minimum (already-collapsed scenario)
      rightCollapsed: true,
    }))
    expect(decision).toEqual({ collapseLeft: true })
  })
})

describe('useSidebarSide', () => {
  it('preserves dragged width and skips saving when expand is called on an already-expanded sidebar', () => {
    createRoot((dispose) => {
      const onSave = vi.fn()
      const side = useSidebarSide({
        side: 'left',
        initWidth: 250,
        initCollapsed: false,
        initAutoCollapsed: false,
        minWidth: 250,
        collapsedSizePx: 45,
        onSave,
      })

      // Widen the open sidebar from 250px to 360px via pointer drag.
      const handle = document.createElement('div')
      const down = new PointerEvent('pointerdown', { clientX: 250, cancelable: true })
      Object.defineProperty(down, 'currentTarget', { value: handle })
      side.drag(down)
      document.dispatchEvent(new PointerEvent('pointermove', { clientX: 360 }))
      document.dispatchEvent(new PointerEvent('pointerup', { clientX: 360 }))

      expect(side.width()).toBe(360)
      const saveCountAfterDrag = onSave.mock.calls.length

      // Calling expand() while already expanded must be a no-op.
      side.expand()
      expect(side.width()).toBe(360)
      expect(side.collapsed()).toBe(false)
      expect(onSave).toHaveBeenCalledTimes(saveCountAfterDrag)

      // Collapsing and expanding later restores the dragged 360px width.
      side.collapse()
      expect(side.collapsed()).toBe(true)
      side.expand()
      expect(side.collapsed()).toBe(false)
      expect(side.width()).toBe(360)

      dispose()
    })
  })
})

describe('DesktopLayout sidebar persistence', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('sidebar-u-1')
  })

  afterEach(() => {
    resetBrowserStorageForTests()
  })

  function mountDesktopLayout(overrides: Partial<DesktopLayoutProps> = {}) {
    let leftOpts: SidebarFactoryOpts | undefined
    let rightOpts: SidebarFactoryOpts | undefined
    const props = {
      activeWorkspaceId: null,
      warmWorkspaceIds: [],
      layoutStore: {
        state: { root: null },
        rootForWorkspace: () => undefined,
      },
      centerReady: true,
      centerNoWorkspace: false,
      bootstrapTimedOut: false,
      launcher: {},
      view: {},
      repoGitStore: {},
      activity: () => undefined,
      getInProgressSectionId: () => null,
      setCenterPanelHeight: () => {},
      renderTile: () => document.createElement('div'),
      onRatioChange: () => {},
      createLeftSidebar: (opts: SidebarFactoryOpts) => {
        leftOpts = opts
        return document.createElement('div')
      },
      createRightSidebar: (opts: SidebarFactoryOpts) => {
        rightOpts = opts
        return document.createElement('div')
      },
      editorPanel: false,
      ...overrides,
    } as unknown as DesktopLayoutProps

    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      createComponent(DesktopLayout, props)
    })
    return {
      get leftOpts() { return leftOpts! },
      get rightOpts() { return rightOpts! },
      dispose,
    }
  }

  it('persists open sections and widths in account-scoped IndexedDB and restores when activeWorkspaceId is null at mount', () => {
    const first = mountDesktopLayout({ activeWorkspaceId: null })
    first.leftOpts.onStateChange?.({ archived: true, workers: false }, { archived: 0.4, in_progress: 0.6 })
    first.rightOpts.onStateChange?.({ files: false }, { files: 1 })
    first.dispose()

    expect(localStorageGet(KEY_SIDEBAR)).toMatchObject({
      leftOpenSections: { archived: true, workers: false },
      leftSectionSizes: { archived: 0.4, in_progress: 0.6 },
      rightOpenSections: { files: false },
      rightSectionSizes: { files: 1 },
    })

    // Remounting with activeWorkspaceId === null (the real reload boot path) restores saved state.
    const second = mountDesktopLayout({ activeWorkspaceId: null })
    expect(second.leftOpts.initialOpenSections).toEqual({ archived: true, workers: false })
    expect(second.leftOpts.initialSectionSizes).toEqual({ archived: 0.4, in_progress: 0.6 })
    expect(second.rightOpts.initialOpenSections).toEqual({ files: false })
    expect(second.rightOpts.initialSectionSizes).toEqual({ files: 1 })
    second.dispose()

    // A second account sees no saved sidebar state from the first account.
    setStorageAccountForTests('sidebar-u-2')
    const otherAccount = mountDesktopLayout({ activeWorkspaceId: null })
    expect(otherAccount.leftOpts.initialOpenSections).toBeUndefined()
    expect(otherAccount.rightOpts.initialOpenSections).toBeUndefined()
    otherAccount.dispose()
  })

  it('does not flush outgoing account sidebar state into the incoming account on switch or unmount', () => {
    vi.useFakeTimers()
    try {
      let toggleLeft: (() => void) | undefined
      const layout = mountDesktopLayout({
        setToggleLeftSidebar: (fn) => { toggleLeft = fn },
      })

      // Trigger a debounced save (300ms trailing) on account 1.
      toggleLeft?.()
      expect(layout.leftOpts.isCollapsed()).toBe(true)

      // Account 2 has its own saved state; switch before the 300ms timer fires.
      setStorageAccountForTests('sidebar-u-2')
      localStorageSet(KEY_SIDEBAR, {
        leftSize: 320,
        rightSize: 280,
        leftCollapsed: false,
        rightCollapsed: false,
        autoCollapsedLeft: false,
        autoCollapsedRight: false,
        leftOpenSections: { in_progress: true },
        leftSectionSizes: {},
        rightOpenSections: {},
        rightSectionSizes: {},
      })

      // Disposing the old layout flushes its debounced save; it must not clobber account 2.
      layout.dispose()
      vi.advanceTimersByTime(500)

      expect(localStorageGet(KEY_SIDEBAR)).toMatchObject({
        leftSize: 320,
        leftCollapsed: false,
        leftOpenSections: { in_progress: true },
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('syncs peer-tab KEY_SIDEBAR updates so a later right-sidebar edit preserves peer left-sidebar changes', () => {
    const layout = mountDesktopLayout({ activeWorkspaceId: null })
    layout.leftOpts.onStateChange?.({ in_progress: true, archived: false }, { in_progress: 1 })

    // Simulate a peer tab opening the archived section in IndexedDB.
    localStorageSet(KEY_SIDEBAR, {
      leftSize: 250,
      rightSize: 250,
      leftCollapsed: false,
      rightCollapsed: false,
      autoCollapsedLeft: false,
      autoCollapsedRight: false,
      leftOpenSections: { in_progress: true, archived: true },
      leftSectionSizes: { in_progress: 0.5, archived: 0.5 },
      rightOpenSections: {},
      rightSectionSizes: {},
    })
    deliverStorageChangeForTests(new Set([
      storedKeyFor(KEY_SIDEBAR)!,
    ]))

    // Editing the right sidebar in this tab must keep the peer tab's leftOpenSections.
    layout.rightOpts.onStateChange?.({ files: true }, { files: 1 })
    layout.dispose()

    expect(localStorageGet(KEY_SIDEBAR)).toMatchObject({
      leftOpenSections: { in_progress: true, archived: true },
      rightOpenSections: { files: true },
    })
  })

  it('keeps warm workspace layers mounted with inert and hidden styling on inactive layers', () => {
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-1')
    const [warmWorkspaceIds, setWarmWorkspaceIds] = createSignal<readonly string[]>(['ws-1', 'ws-2'])
    const roots = new Map<string, { type: 'leaf', id: string }>([
      ['ws-1', { type: 'leaf', id: 'tile-1' }],
      ['ws-2', { type: 'leaf', id: 'tile-2' }],
    ])
    const renderCalls: Array<{ tileId: string, workspaceId: string }> = []
    const container = document.createElement('div')
    document.body.appendChild(container)

    let dispose!: () => void
    try {
      createRoot((d) => {
        dispose = d
        const node = createComponent(DesktopLayout, {
          get activeWorkspaceId() { return activeWorkspaceId() },
          get warmWorkspaceIds() { return warmWorkspaceIds() },
          layoutStore: {
            state: { root: roots.get('ws-1') },
            rootForWorkspace: (wsId: string) => roots.get(wsId),
          },
          centerReady: true,
          centerNoWorkspace: false,
          bootstrapTimedOut: false,
          launcher: {},
          view: {},
          repoGitStore: {},
          activity: () => undefined,
          getInProgressSectionId: () => null,
          setCenterPanelHeight: () => {},
          renderTile: (tileId: string, workspaceId: string) => {
            renderCalls.push({ tileId, workspaceId })
            const el = document.createElement('div')
            el.dataset.renderedTile = `${workspaceId}:${tileId}`
            return el
          },
          onRatioChange: () => {},
          createLeftSidebar: () => document.createElement('div'),
          createRightSidebar: () => document.createElement('div'),
          editorPanel: false,
          fileDropMode: 'refuse',
        } as unknown as DesktopLayoutProps)
        if (Array.isArray(node)) {
          for (const child of node) {
            if (child instanceof Node)
              container.appendChild(child)
          }
        }
        else if (node instanceof Node) {
          container.appendChild(node)
        }
      })

      expect(renderCalls).toEqual([
        { tileId: 'tile-1', workspaceId: 'ws-1' },
        { tileId: 'tile-2', workspaceId: 'ws-2' },
      ])

      const layer1 = container.querySelector<HTMLElement>('[data-workspace-id="ws-1"]')!
      const layer2 = container.querySelector<HTMLElement>('[data-workspace-id="ws-2"]')!
      expect(layer1.getAttribute('data-workspace-active')).toBe('true')
      expect(layer1.hasAttribute('inert')).toBe(false)
      expect(layer1.className).not.toMatch(/warmWorkspaceLayerHidden/)
      expect(layer2.getAttribute('data-workspace-active')).toBe('false')
      expect(layer2.hasAttribute('inert')).toBe(true)
      expect(layer2.className).toMatch(/warmWorkspaceLayerHidden/)

      // Flipping activeWorkspaceId between already-warm workspaces does not remount either tile.
      setActiveWorkspaceId('ws-2')
      expect(renderCalls).toHaveLength(2)
      expect(layer1.getAttribute('data-workspace-active')).toBe('false')
      expect(layer1.hasAttribute('inert')).toBe(true)
      expect(layer1.className).toMatch(/warmWorkspaceLayerHidden/)
      expect(layer2.getAttribute('data-workspace-active')).toBe('true')
      expect(layer2.hasAttribute('inert')).toBe(false)
      expect(layer2.className).not.toMatch(/warmWorkspaceLayerHidden/)

      // Evicting ws-1 removes its layer while keeping ws-2 mounted.
      setWarmWorkspaceIds(['ws-2'])
      expect(container.querySelector('[data-workspace-id="ws-1"]')).toBeNull()
      expect(container.querySelector('[data-workspace-id="ws-2"]')).toBe(layer2)
    }
    finally {
      dispose?.()
      container.remove()
    }
  })
})
