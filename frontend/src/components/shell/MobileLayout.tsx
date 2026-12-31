import type { Component, JSX } from 'solid-js'
import type { SwipeDirection } from '~/lib/horizontalSwipe'
import { createEffect, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { assertNever } from '~/lib/assertNever'
import { attachHorizontalSwipe } from '~/lib/horizontalSwipe'
import { cancelSoftKeyboardTransfer, isSoftKeyboardTarget, isSoftKeyboardVisible } from '~/lib/softKeyboard'
import * as styles from './AppShell.css'
import { DraftLauncherLayer } from './DraftLauncherLayer'

/**
 * Which mobile overlay is up. One state owns the exclusion between the two
 * drawers and the tab sheet: a value other than `'none'` IS the open overlay,
 * so two overlays can never be up at once by construction.
 */
export type MobileOverlay = 'none' | 'left' | 'right' | 'sheet' | 'drafts'

/**
 * The overlay a horizontal swipe leaves up.
 *
 * One rule, from either side: **a swipe moves the screen the way the finger
 * goes**. A finger travelling right drags the left edge inward, so it pulls the
 * left drawer in from a clear screen and pushes the right drawer back out. A
 * finger travelling left does the mirror of that.
 *
 * That is why there is no separate "close" direction to state. The swipe that
 * closes a drawer is the same swipe that would have opened the OTHER one, and
 * the open drawer takes it first — which is also what stops one gesture from
 * closing one drawer and opening its opposite in a single flick.
 *
 * Total, and it returns the CURRENT overlay for a swipe that does nothing, so
 * the caller has one assignment and no null case. Setting a signal to the value
 * it already holds is a no-op.
 */
export function nextOverlayForSwipe(current: MobileOverlay, direction: SwipeDirection): MobileOverlay {
  switch (current) {
    case 'none':
      return direction === 'right'
        ? 'left'
        : 'right'
    case 'left':
      return direction === 'left'
        ? 'none'
        : current
    case 'right':
      return direction === 'right'
        ? 'none'
        : current
    case 'sheet':
    case 'drafts':
      // The sheet and drafts drawer cover the swipe region entirely, so a finger
      // under them is not reaching for a sidebar drawer.
      return current
    default:
      return assertNever(current)
  }
}

/**
 * The one owner of the mobile overlay state. Every toggle path — the bar's
 * drawer buttons, the chip, the keyboard shortcuts, workspace selection, a
 * swipe across the content region — routes through these mutators, which is
 * what keeps the exclusion structural instead of a close-the-other call at each
 * site.
 */
export function createMobileOverlayState() {
  const [overlay, setOverlay] = createSignal<MobileOverlay>('none')
  return {
    overlay,
    toggleDrawer: (side: 'left' | 'right') =>
      setOverlay(prev => (prev === side
        ? 'none'
        : side)),
    openDrawer: (side: 'left' | 'right') => setOverlay(side),
    toggleSheet: () =>
      setOverlay(prev => (prev === 'sheet'
        ? 'none'
        : 'sheet')),
    closeSheet: () =>
      setOverlay(prev => (prev === 'sheet'
        ? 'none'
        : prev)),
    toggleDrafts: () =>
      setOverlay(prev => (prev === 'drafts'
        ? 'none'
        : 'drafts')),
    openDrafts: () => setOverlay('drafts'),
    closeDrafts: () =>
      setOverlay(prev => (prev === 'drafts'
        ? 'none'
        : prev)),
    closeAll: () => setOverlay('none'),
    applySwipe: (direction: SwipeDirection) =>
      setOverlay(prev => nextOverlayForSwipe(prev, direction)),
  }
}

interface MobileLayoutProps {
  /**
   * Which overlay is up. The layout derives drawer and scrim classes from
   * this one value, so both drawers open is unrepresentable.
   */
  overlay: MobileOverlay
  onCloseSheet: () => void
  leftSidebarElement: JSX.Element
  rightSidebarElement: JSX.Element
  draftsDrawerElement?: JSX.Element
  setupInvitation?: JSX.Element
  tabBarElement: JSX.Element
  /**
   * Whether to drop the bar from the layout entirely. Owned by the caller,
   * which is the one place that knows both that the soft keyboard is up and
   * that no overlay depends on the bar's toggles.
   */
  tabBarHidden: boolean
  tileContent: JSX.Element
  editorPanel: JSX.Element | false
  /** Center-area Full view overlay for `TabLauncher`, mounted below the mobile top tab bar. */
  launcherFullView?: JSX.Element
  overviewOverlay?: JSX.Element
  overviewOpen?: boolean
  /**
   * See DesktopLayoutProps.quakePanel.
   *
   * Mounted here although nothing on a touch device OPENS a panel: the three
   * routes into the store are the keyboard commands and the Control CLI relay,
   * and a phone has no chord. The mount serves the two cases that DO reach a
   * small viewport -- a tablet with an external keyboard, and a panel another
   * device opened through `leapmux control agent quake open`. The panel carries
   * its own hide control, so a touch user can always dismiss one.
   */
  quakePanel?: JSX.Element
  /**
   * Act on a horizontal swipe across the content region. Wired to the overlay
   * owner's `applySwipe`; see `nextOverlayForSwipe` for what each swipe means.
   */
  onSwipe: (direction: SwipeDirection) => void
  /** Suppress drawer swipe gestures while a modal mobile sheet (such as Search) is open. */
  swipeDisabled?: boolean
}

/**
 * The mobile shell: the tab bar in normal flow, and one content region below
 * it holding everything else. The region's top edge IS the bar's bottom edge,
 * so the drawers and the sheet scrim anchor to it absolutely — flush by
 * construction, with no measured bar height or safe-area arithmetic anywhere.
 * The region owns a stacking context below the bar, so the bar stays bright
 * and tappable over an open drawer, and the sheet panel that drops from the
 * bar covers both.
 */
export const MobileLayout: Component<MobileLayoutProps> = (props) => {
  let bandEl: HTMLDivElement | undefined
  let leftDrawerEl: HTMLDivElement | undefined
  let rightDrawerEl: HTMLDivElement | undefined
  let draftsDrawerEl: HTMLDivElement | undefined

  /**
   * Release soft-keyboard focus when the app backgrounds or returns while a
   * mobile overlay (sidebar drawer or tab sheet) is open. Without this,
   * Android Chrome and iOS Safari restore IME focus to whatever editable still
   * held `document.activeElement` (typically the hidden composer or terminal
   * behind the drawer) and raise the soft keyboard over the open sidebar.
   */
  const releaseFocusOnAppSwitch = () => {
    if (props.overlay === 'none')
      return
    cancelSoftKeyboardTransfer()
    const active = document.activeElement
    if (active instanceof HTMLElement && isSoftKeyboardTarget(active))
      active.blur()
  }

  onMount(() => {
    document.addEventListener('visibilitychange', releaseFocusOnAppSwitch)
    window.addEventListener('pageshow', releaseFocusOnAppSwitch)
    onCleanup(() => {
      document.removeEventListener('visibilitychange', releaseFocusOnAppSwitch)
      window.removeEventListener('pageshow', releaseFocusOnAppSwitch)
    })
  })

  // Opening a drawer or sheet when no soft keyboard is visible clears any
  // invisible programmatic focus sitting on the covered composer or terminal
  // underneath, while preserving focus for an in-app swipe-peek while the
  // keyboard is already up.
  createEffect(on(() => props.overlay, (overlay, prevOverlay) => {
    if (overlay === 'none' || prevOverlay === overlay)
      return
    cancelSoftKeyboardTransfer()
    if (isSoftKeyboardVisible())
      return
    const active = document.activeElement
    if (
      active instanceof HTMLElement
      && isSoftKeyboardTarget(active)
      && bandEl?.contains(active)
      && !leftDrawerEl?.contains(active)
      && !rightDrawerEl?.contains(active)
      && !draftsDrawerEl?.contains(active)
    ) {
      active.blur()
    }
  }))

  /**
   * Arm the swipe on the content region — the one band that holds the tiles AND
   * both drawers, so the same gesture opens a drawer over the tiles and closes
   * the drawer that covers them. The drawers are full-bleed and leave no strip
   * of scrim to tap, which makes the swipe their only pointer-driven dismissal.
   *
   * NOT on the shell: the tab bar sits above this band and carries the drawer
   * toggles, the tab chip and its own strip. A swipe there belongs to the bar.
   */
  function armSwipe(el: HTMLDivElement) {
    bandEl = el
    onCleanup(attachHorizontalSwipe(el, {
      onSwipe: (direction) => {
        if (!props.overviewOpen && !props.swipeDisabled)
          props.onSwipe(direction)
      },
    }))
  }

  return (
    <div class={styles.mobileShell}>
      <div
        class={styles.mobileTabBar}
        classList={{ [styles.mobileTabBarHidden]: props.tabBarHidden }}
      >
        {props.tabBarElement}
      </div>

      {/* The testid marks the band the gesture is armed ON. `armSwipe` runs as
          this element's ref, so its presence IS the armed state -- and an E2E
          that swipes before it exists loses the gesture silently, because the
          desktop shell has no drawers and therefore looks idle. */}
      <div class={styles.mobileCenter} data-launcher-center="" data-testid="mobile-swipe-band" ref={armSwipe}>
        <div style={{ display: 'contents' }} inert={props.overviewOpen}>
          {props.setupInvitation}
          <div class={styles.mobileTilePaneSlot}>
            <DraftLauncherLayer>{props.tileContent}</DraftLauncherLayer>
          </div>
          {props.editorPanel}
          {props.launcherFullView}
          {props.quakePanel}
        </div>
        {props.overviewOverlay}

        {/* Both panels stay mounted and slide by transform, so an E2E spec
            cannot ask whether they are "visible" — a closed drawer is, off to
            the side. `toBeInViewport` against these two is the oracle. A closed
            drawer is inert, so `Tab` and a screen reader do not enter it. */}
        <div
          ref={leftDrawerEl}
          class={styles.mobileSidebar}
          classList={{ [styles.mobileSidebarOpen]: props.overlay === 'left' }}
          inert={props.overlay !== 'left'}
          data-testid="mobile-drawer-left"
        >
          {props.leftSidebarElement}
        </div>

        <div
          ref={rightDrawerEl}
          class={`${styles.mobileSidebar} ${styles.mobileSidebarRight}`}
          classList={{ [styles.mobileSidebarOpen]: props.overlay === 'right' }}
          inert={props.overlay !== 'right'}
          data-testid="mobile-drawer-right"
        >
          {props.rightSidebarElement}
        </div>

        <div
          class={styles.sheetOverlay}
          classList={{ [styles.sheetOverlayOpen]: props.overlay === 'sheet' }}
          onClick={() => props.onCloseSheet()}
          aria-hidden="true"
          data-testid="tab-sheet-overlay"
        />

        <Show when={props.overlay === 'drafts' ? props.draftsDrawerElement : undefined}>
          {drawer => (
            <div ref={draftsDrawerEl} data-testid="mobile-drawer-drafts">
              {drawer()}
            </div>
          )}
        </Show>
      </div>
    </div>
  )
}
