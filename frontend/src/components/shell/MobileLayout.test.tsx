import type { MobileOverlay } from './MobileLayout'
import type { SwipeDirection } from '~/lib/horizontalSwipe'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SWIPE_MIN_PX } from '~/lib/horizontalSwipe'
import { cancelSoftKeyboardTransfer, hasPendingSoftKeyboardTransfer, primeSoftKeyboardForFocusTransfer, setSoftKeyboardVisible } from '~/lib/softKeyboard'
import { pointerEvent } from '~/test-support/pointer'
import * as styles from './AppShell.css'
import { createMobileOverlayState, MobileLayout, nextOverlayForSwipe } from './MobileLayout'

interface RenderOpts {
  overlay?: MobileOverlay
  tabBarHidden?: boolean
  onSwipe?: (direction: SwipeDirection) => void
}

function renderMobile(opts: RenderOpts = {}, onCloseSheet: () => void = () => {}) {
  return render(() => (
    <MobileLayout
      overlay={opts.overlay ?? 'none'}
      tabBarHidden={opts.tabBarHidden ?? false}
      onCloseSheet={onCloseSheet}
      onSwipe={opts.onSwipe ?? (() => {})}
      leftSidebarElement={<div data-testid="sidebar-left">left</div>}
      rightSidebarElement={<div data-testid="sidebar-right">right</div>}
      tabBarElement={<div data-testid="tab-bar">tab-bar</div>}
      tileContent={<div data-testid="tile-content">tiles</div>}
      editorPanel={<div data-testid="editor-panel">editor</div>}
    />
  ))
}

/** Drag a finger across `target` by `dx`, in four samples, and lift. */
function swipeAcross(target: HTMLElement, dx: number) {
  const y = 300
  target.dispatchEvent(pointerEvent('pointerdown', { x: 200, y, pointerType: 'touch' }))
  for (let step = 1; step <= 4; step++)
    target.dispatchEvent(pointerEvent('pointermove', { x: 200 + (dx * step) / 4, y, pointerType: 'touch' }))
  target.dispatchEvent(pointerEvent('pointerup', { x: 200 + dx, y, pointerType: 'touch' }))
}

/** The wrapper the bar element sits in, which is what carries the hide class. */
function tabBarWrapper(): HTMLElement {
  const wrapper = screen.getByTestId('tab-bar').parentElement
  if (!wrapper)
    throw new Error('the tab bar element has no wrapper')
  return wrapper
}

/** The drawer panel wrapper, which is what carries the open class. */
function findSidebarPanel(side: 'left' | 'right'): HTMLElement {
  return screen.getByTestId(`mobile-drawer-${side}`)
}

describe('MobileLayout', () => {
  it('renders both sidebars closed by default', () => {
    renderMobile({})

    const leftPanel = findSidebarPanel('left')
    const rightPanel = findSidebarPanel('right')
    expect(leftPanel.classList.contains(styles.mobileSidebarOpen)).toBe(false)
    expect(rightPanel.classList.contains(styles.mobileSidebarOpen)).toBe(false)
  })

  it('applies the open class to the left sidebar when overlay is left', () => {
    renderMobile({ overlay: 'left' })

    const leftPanel = findSidebarPanel('left')
    const rightPanel = findSidebarPanel('right')
    expect(leftPanel.classList.contains(styles.mobileSidebarOpen)).toBe(true)
    expect(rightPanel.classList.contains(styles.mobileSidebarOpen)).toBe(false)
    expect(screen.getByTestId('tab-sheet-overlay')).not.toHaveClass(styles.sheetOverlayOpen)
  })

  it('applies the open class to the right sidebar when overlay is right', () => {
    renderMobile({ overlay: 'right' })

    const leftPanel = findSidebarPanel('left')
    const rightPanel = findSidebarPanel('right')
    expect(leftPanel.classList.contains(styles.mobileSidebarOpen)).toBe(false)
    expect(rightPanel.classList.contains(styles.mobileSidebarOpen)).toBe(true)
    expect(screen.getByTestId('tab-sheet-overlay')).not.toHaveClass(styles.sheetOverlayOpen)
  })

  it.each([
    ['none', true, true],
    ['left', false, true],
    ['right', true, false],
    ['sheet', true, true],
    ['drafts', true, true],
  ] as const)('makes each closed drawer inert while the overlay is %s', (overlay, left, right) => {
    renderMobile({ overlay })
    expect(findSidebarPanel('left').hasAttribute('inert')).toBe(left)
    expect(findSidebarPanel('right').hasAttribute('inert')).toBe(right)
  })

  it('instantiates draftsDrawerElement only once when overlay is drafts', () => {
    let mounts = 0
    const CountingDrawer = () => {
      mounts += 1
      return <div data-testid="counting-drafts-drawer">drawer</div>
    }
    render(() => (
      <MobileLayout
        overlay="drafts"
        tabBarHidden={false}
        onCloseSheet={() => {}}
        onSwipe={() => {}}
        leftSidebarElement={<div data-testid="sidebar-left">left</div>}
        rightSidebarElement={<div data-testid="sidebar-right">right</div>}
        draftsDrawerElement={<CountingDrawer />}
        tabBarElement={<div data-testid="tab-bar">tab-bar</div>}
        tileContent={<div data-testid="tile-content">tiles</div>}
        editorPanel={<div data-testid="editor-panel">editor</div>}
      />
    ))
    expect(screen.getByTestId('counting-drafts-drawer')).toBeInTheDocument()
    expect(mounts).toBe(1)
  })

  it('renders the sheet scrim inert while closed and active when the sheet is open', () => {
    const closed = renderMobile({})
    expect(screen.getByTestId('tab-sheet-overlay')).not.toHaveClass(styles.sheetOverlayOpen)
    closed.unmount()

    renderMobile({ overlay: 'sheet' })
    expect(screen.getByTestId('tab-sheet-overlay')).toHaveClass(styles.sheetOverlayOpen)
    expect(findSidebarPanel('left').classList.contains(styles.mobileSidebarOpen)).toBe(false)
    expect(findSidebarPanel('right').classList.contains(styles.mobileSidebarOpen)).toBe(false)
  })

  // With the soft keyboard up the bar carries nothing reachable, and the body
  // is pinned to the visible region, so a bar left in place re-seats itself at
  // the top of the screen on every focus and blur.
  it('drops the tab bar from the layout when tabBarHidden is set', () => {
    const shown = renderMobile({})
    expect(tabBarWrapper()).not.toHaveClass(styles.mobileTabBarHidden)
    shown.unmount()

    renderMobile({ tabBarHidden: true })
    expect(tabBarWrapper()).toHaveClass(styles.mobileTabBarHidden)
    // Still rendered, so the bar keeps its state and returns intact on blur.
    expect(screen.getByTestId('tab-bar')).toBeInTheDocument()
  })

  it('a tap on the sheet scrim asks the overlay owner to close the sheet', () => {
    const onCloseSheet = vi.fn()
    renderMobile({ overlay: 'sheet' }, onCloseSheet)

    fireEvent.click(screen.getByTestId('tab-sheet-overlay'))

    expect(onCloseSheet).toHaveBeenCalledOnce()
  })

  // The gesture itself is covered in ~/lib/horizontalSwipe.test.ts. What is
  // this layout's own is WHERE it is armed: the content region, so one gesture
  // reaches both the tiles and the full-bleed drawers over them.
  it('reports a swipe across the tile content', () => {
    const onSwipe = vi.fn()
    renderMobile({ onSwipe })

    swipeAcross(screen.getByTestId('tile-content'), SWIPE_MIN_PX + 40)
    expect(onSwipe).toHaveBeenCalledExactlyOnceWith('right')
  })

  it('reports a swipe across an open drawer', () => {
    const onSwipe = vi.fn()
    renderMobile({ overlay: 'left', onSwipe })

    swipeAcross(screen.getByTestId('sidebar-left'), -SWIPE_MIN_PX - 40)
    expect(onSwipe).toHaveBeenCalledExactlyOnceWith('left')
  })

  // The bar carries the drawer toggles, the tab chip and the tab strip. A
  // finger there is working the bar, not reaching past it for a drawer.
  it('ignores a swipe across the tab bar', () => {
    const onSwipe = vi.fn()
    renderMobile({ onSwipe })

    swipeAcross(screen.getByTestId('tab-bar'), SWIPE_MIN_PX + 40)
    expect(onSwipe).not.toHaveBeenCalled()
  })

  // The gesture holds a NON-PASSIVE touch listener, which the desktop layout
  // must not inherit. A layout that leaked one would keep blocking this
  // region's touches on the main thread after the viewport widened.
  it('drops the gesture when the layout unmounts', () => {
    const onSwipe = vi.fn()
    const rendered = renderMobile({ onSwipe })
    const tiles = screen.getByTestId('tile-content')

    rendered.unmount()
    swipeAcross(tiles, SWIPE_MIN_PX + 40)
    expect(onSwipe).not.toHaveBeenCalled()
  })

  describe('soft keyboard focus isolation while an overlay is open', () => {
    afterEach(() => {
      setSoftKeyboardVisible(false)
      cancelSoftKeyboardTransfer()
      vi.restoreAllMocks()
    })

    it('blurs focused soft-keyboard targets and cancels bridges on visibilitychange and pageshow while a sidebar is open', () => {
      const [overlay, setOverlay] = createSignal<MobileOverlay>('left')
      const originalMatchMedia = window.matchMedia
      window.matchMedia = vi.fn().mockReturnValue({ matches: true }) as unknown as typeof window.matchMedia
      const visibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')

      try {
        render(() => (
          <MobileLayout
            overlay={overlay()}
            tabBarHidden={false}
            onCloseSheet={() => {}}
            onSwipe={() => {}}
            leftSidebarElement={<input data-testid="sidebar-filter" type="text" />}
            rightSidebarElement={<div data-testid="sidebar-right">right</div>}
            tabBarElement={<div data-testid="tab-bar">tab-bar</div>}
            tileContent={<div data-testid="tile-content">tiles</div>}
            editorPanel={<textarea data-testid="bg-composer" />}
          />
        ))

        const bgComposer = screen.getByTestId('bg-composer')
        const sidebarFilter = screen.getByTestId('sidebar-filter')

        // Leaving the app with the sidebar open blurs a focused background editable and cancels any bridge.
        setSoftKeyboardVisible(true)
        bgComposer.focus()
        expect(document.activeElement).toBe(bgComposer)
        primeSoftKeyboardForFocusTransfer()
        expect(hasPendingSoftKeyboardTransfer()).toBe(true)

        Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
        document.dispatchEvent(new Event('visibilitychange'))
        expect(hasPendingSoftKeyboardTransfer()).toBe(false)
        expect(document.activeElement).not.toBe(bgComposer)

        // Returning from another app while the sidebar is open also blurs a focused sidebar input.
        sidebarFilter.focus()
        expect(document.activeElement).toBe(sidebarFilter)
        Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
        document.dispatchEvent(new Event('visibilitychange'))
        expect(document.activeElement).not.toBe(sidebarFilter)

        // Returning via bfcache (`pageshow`) while the sidebar is open blurs a focused editable too.
        bgComposer.focus()
        window.dispatchEvent(new Event('pageshow'))
        expect(document.activeElement).not.toBe(bgComposer)

        // When no mobile overlay is open, switching apps does not interfere with normal editor focus.
        setOverlay('none')
        bgComposer.focus()
        Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
        document.dispatchEvent(new Event('visibilitychange'))
        expect(document.activeElement).toBe(bgComposer)
      }
      finally {
        window.matchMedia = originalMatchMedia
        if (visibilityDescriptor)
          Object.defineProperty(document, 'visibilityState', visibilityDescriptor)
        else
          Reflect.deleteProperty(document, 'visibilityState')
      }
    })

    it('blurs an invisible background editable when opening a drawer while no soft keyboard is up, but preserves focus during an in-app keyboard-up peek', () => {
      const [overlay, setOverlay] = createSignal<MobileOverlay>('none')
      render(() => (
        <MobileLayout
          overlay={overlay()}
          tabBarHidden={false}
          onCloseSheet={() => {}}
          onSwipe={() => {}}
          leftSidebarElement={<div data-testid="sidebar-left">left</div>}
          rightSidebarElement={<div data-testid="sidebar-right">right</div>}
          tabBarElement={<div data-testid="tab-bar">tab-bar</div>}
          tileContent={<div data-testid="tile-content">tiles</div>}
          editorPanel={<textarea data-testid="bg-composer" />}
        />
      ))

      const bgComposer = screen.getByTestId('bg-composer')

      // Programmatic focus with no keyboard up: opening the drawer blurs the hidden composer.
      setSoftKeyboardVisible(false)
      bgComposer.focus()
      expect(document.activeElement).toBe(bgComposer)
      setOverlay('left')
      expect(document.activeElement).not.toBe(bgComposer)

      // Closing and re-opening while a soft keyboard is actively up (in-app peek): keeps focus
      // until the user switches apps or taps elsewhere.
      setOverlay('none')
      setSoftKeyboardVisible(true)
      bgComposer.focus()
      setOverlay('left')
      expect(document.activeElement).toBe(bgComposer)
    })

    it('preserves non-editable focus on visibilitychange, preserves focus inside an opening drawer, and detaches listeners on unmount', () => {
      const [overlay, setOverlay] = createSignal<MobileOverlay>('none')
      const visibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState')
      try {
        const view = render(() => (
          <MobileLayout
            overlay={overlay()}
            tabBarHidden={false}
            onCloseSheet={() => {}}
            onSwipe={() => {}}
            leftSidebarElement={(
              <div>
                <button type="button" data-testid="sidebar-btn">Action</button>
                <input type="text" data-testid="sidebar-input" />
              </div>
            )}
            rightSidebarElement={<div data-testid="sidebar-right">right</div>}
            tabBarElement={<div data-testid="tab-bar">tab-bar</div>}
            tileContent={<div data-testid="tile-content">tiles</div>}
            editorPanel={<textarea data-testid="bg-composer" />}
          />
        ))

        const sidebarBtn = screen.getByTestId('sidebar-btn')
        const sidebarInput = screen.getByTestId('sidebar-input')
        const bgComposer = screen.getByTestId('bg-composer')

        // Focus already inside an open drawer is not blurred by the overlay-change effect.
        setSoftKeyboardVisible(false)
        setOverlay('left')
        sidebarInput.focus()
        expect(document.activeElement).toBe(sidebarInput)
        setOverlay('sheet')
        expect(document.activeElement).toBe(sidebarInput)
        setOverlay('left')

        // Non-editable buttons inside the open drawer keep focus across visibilitychange.
        sidebarBtn.focus()
        Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
        document.dispatchEvent(new Event('visibilitychange'))
        expect(document.activeElement).toBe(sidebarBtn)

        // Unmounting removes visibilitychange and pageshow listeners cleanly.
        view.unmount()
        const outsideInput = document.createElement('input')
        document.body.appendChild(outsideInput)
        try {
          outsideInput.focus()
          document.dispatchEvent(new Event('visibilitychange'))
          window.dispatchEvent(new Event('pageshow'))
          expect(document.activeElement).toBe(outsideInput)
        }
        finally {
          outsideInput.remove()
        }
        expect(bgComposer.isConnected).toBe(false)
      }
      finally {
        if (visibilityDescriptor)
          Object.defineProperty(document, 'visibilityState', visibilityDescriptor)
        else
          Reflect.deleteProperty(document, 'visibilityState')
      }
    })
  })
})

describe('nextOverlayForSwipe', () => {
  it.each<[MobileOverlay, SwipeDirection, MobileOverlay]>([
    // A clear screen: the swipe pulls in the drawer it moves away from.
    ['none', 'right', 'left'],
    ['none', 'left', 'right'],
    // An open drawer: the swipe that pushes it back out closes it...
    ['left', 'left', 'none'],
    ['right', 'right', 'none'],
    // ...and the swipe that would open it again changes nothing. This is also
    // what stops one flick from closing one drawer and opening its opposite.
    ['left', 'right', 'left'],
    ['right', 'left', 'right'],
    // The sheet covers the swipe region and closes through its own chip.
    ['sheet', 'left', 'sheet'],
    ['sheet', 'right', 'sheet'],
    // The drafts drawer covers the swipe region and closes through its own control.
    ['drafts', 'left', 'drafts'],
    ['drafts', 'right', 'drafts'],
  ])('%s + a swipe %s leaves %s up', (current, direction, expected) => {
    expect(nextOverlayForSwipe(current, direction)).toBe(expected)
  })
})

describe('createMobileOverlayState', () => {
  it('starts with nothing open', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      expect(s.overlay()).toBe('none')
      dispose()
    })
  })

  it('opens and closes its own drawer on toggleDrawer', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.toggleDrawer('left')
      expect(s.overlay()).toBe('left')
      s.toggleDrawer('left')
      expect(s.overlay()).toBe('none')
      dispose()
    })
  })

  it('opening one drawer replaces the other, and the sheet', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.toggleDrawer('left')
      s.toggleDrawer('right')
      expect(s.overlay()).toBe('right')

      s.toggleSheet()
      expect(s.overlay()).toBe('sheet')

      s.toggleDrawer('left')
      expect(s.overlay()).toBe('left')
      dispose()
    })
  })

  it('toggles with toggleSheet, and closes only the sheet with closeSheet', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.toggleSheet()
      s.toggleSheet()
      expect(s.overlay()).toBe('none')

      // closeSheet must not disturb an open drawer.
      s.toggleDrawer('right')
      s.closeSheet()
      expect(s.overlay()).toBe('right')
      dispose()
    })
  })

  it('makes applySwipe drive the drawers through the same one owner', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.applySwipe('right')
      expect(s.overlay()).toBe('left')
      s.applySwipe('left')
      expect(s.overlay()).toBe('none')

      s.applySwipe('left')
      expect(s.overlay()).toBe('right')
      // A swipe with nothing to do leaves the state alone rather than clearing it.
      s.applySwipe('left')
      expect(s.overlay()).toBe('right')

      // A swipe under the sheet never disturbs it.
      s.toggleSheet()
      s.applySwipe('right')
      expect(s.overlay()).toBe('sheet')
      dispose()
    })
  })

  it('closes whichever overlay is open when closeAll runs', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.toggleSheet()
      s.closeAll()
      expect(s.overlay()).toBe('none')

      s.toggleDrawer('left')
      s.closeAll()
      expect(s.overlay()).toBe('none')
      dispose()
    })
  })

  it('opens a drawer idempotently on openDrawer and replaces any other overlay', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.openDrawer('right')
      expect(s.overlay()).toBe('right')

      // Unlike toggleDrawer, calling openDrawer twice keeps the drawer open.
      s.openDrawer('right')
      expect(s.overlay()).toBe('right')

      // Replaces the opposite drawer directly.
      s.openDrawer('left')
      expect(s.overlay()).toBe('left')
      s.openDrawer('right')
      expect(s.overlay()).toBe('right')

      // Replaces an open sheet directly.
      s.toggleSheet()
      expect(s.overlay()).toBe('sheet')
      s.openDrawer('right')
      expect(s.overlay()).toBe('right')
      dispose()
    })
  })

  it('excludes drafts overlay against left/right drawers and tab sheet', () => {
    createRoot((dispose) => {
      const s = createMobileOverlayState()
      s.toggleDrafts()
      expect(s.overlay()).toBe('drafts')
      s.toggleDrawer('left')
      expect(s.overlay()).toBe('left')
      s.openDrafts()
      expect(s.overlay()).toBe('drafts')
      s.openDrafts()
      expect(s.overlay()).toBe('drafts')
      s.closeDrafts()
      expect(s.overlay()).toBe('none')
      dispose()
    })
  })
})
