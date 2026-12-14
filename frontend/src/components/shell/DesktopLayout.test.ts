import type { AutoCollapseInput } from './DesktopLayout'
import { createComponent, createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  KEY_SIDEBAR,
  localStorageGet,
  resetBrowserStorageForTests,
  setStorageAccountForTests,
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
      layoutStore: {
        state: { root: null },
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
})
