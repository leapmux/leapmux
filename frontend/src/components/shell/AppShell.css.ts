import { style } from '@vanilla-extract/css'
import { BOOT_SPLASH_ENTER_MS } from '~/lib/bootSplashTheme'
import { resizeHandleSelectors } from '~/styles/resizeHandle'
import { slideScrimTransition } from '~/styles/slidePanel'
import { motion } from '~/styles/tokens'
import { tileContent } from './Tile.css'

export const shell = style({
  height: '100%',
  width: '100%',
  overflow: 'hidden',
})

export const sidebar = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  backgroundColor: 'var(--card)',
  borderRight: '1px solid var(--border)',
  overflow: 'hidden',
})

export const resizeHandle = style({
  all: 'unset',
  boxSizing: 'border-box',
  width: '4px',
  background: 'transparent',
  borderRadius: 0,
  position: 'relative',
  flexShrink: 0,
  margin: '0 -2px',
  zIndex: 5,
  cursor: 'col-resize',
  selectors: resizeHandleSelectors('horizontal'),
})

export const center = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  overflow: 'hidden',
  // The quake panel's clip anchors to THIS box, so the panel spans the centre
  // area and stops at the sidebars. `position: relative` establishes a
  // containing block for ABSOLUTE descendants only, so it does not disturb the
  // `position: fixed` popovers the centre holds -- that hazard belongs to
  // `transform`, which is why the panel settles its open state on `none`.
  position: 'relative',
})

export const rightPanel = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  backgroundColor: 'var(--card)',
  borderLeft: '1px solid var(--border)',
  overflow: 'hidden',
})

/**
 * Tile content pane — agent, terminal, or file viewer. Sits in the
 * `position: relative` slot established by `tileContent` (in Tile.css)
 * and absolutely fills it. Multiple panes can share the same slot; only
 * the active one is visible. Keeping inactive panes laid out (instead
 * of `display: none`) preserves their dimensions across tab switches —
 * critical for xterm, whose renderer reads container size and can land
 * in a degenerate state when the parent collapses to zero.
 */
export const tilePane = style({
  position: 'absolute',
  inset: 0,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  // Beat Oat's `@layer components` `[role="tabpanel"]` padding and `fade-in-up`
  // fill-mode transform (same reason as SettingsPanel and TabLauncher): top and
  // bottom padding otherwise insets every tile pane by 16px, and the 400ms
  // `translateY(4px) -> translateY(0)` animation shifts mounting panes and
  // retains an identity transform that breaks `position: fixed` popovers.
  padding: 0,
  animation: 'none',
})

export const tilePaneHidden = style({
  visibility: 'hidden',
  pointerEvents: 'none',
  contain: 'layout style paint',
})

export const warmWorkspaceStack = style({
  position: 'relative',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
})

export const warmWorkspaceLayer = style({
  position: 'absolute',
  inset: 0,
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  minHeight: 0,
})

export const warmWorkspaceLayerHidden = style({
  visibility: 'hidden',
  pointerEvents: 'none',
  contain: 'strict',
})

export const placeholder = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  flex: 1,
  color: 'var(--faint-foreground)',
  textAlign: 'center',
  padding: '0 var(--space-6)',
})

export const emptyTileActions = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-3)',
  flex: 1,
})

export const noWorkspaceLauncher = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  width: '100%',
  height: '100%',
})

export const emptyTileActionContent = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const emptyTileHint = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  flex: 1,
  color: 'var(--faint-foreground)',
  textAlign: 'center',
  padding: '0 var(--space-6)',
  cursor: 'default',
})

// --- Mobile layout styles ---

export const mobileShell = style({
  height: '100%',
  width: '100%',
  overflow: 'hidden',
  position: 'relative',
  // One column: the bar in normal flow, the content region below it. The
  // region's top edge IS the bar's bottom edge — flush by construction, with
  // no measured height or safe-area arithmetic to keep in step with the bar.
  display: 'flex',
  flexDirection: 'column',
})

/**
 * The setup reminder, tile pane and editor flow below the tab bar, with the
 * drawers and the sheet scrim layered absolutely on top. Owns a stacking
 * context (`z-index: 1`) so its overlays stay BELOW the bar (`z-index: 100`):
 * the bar paints above an open drawer on purpose, keeping its toggles
 * tappable, and the sheet panel that drops from the bar covers the drawer.
 */
export const mobileCenter = style({
  display: 'flex',
  flexDirection: 'column',
  // Fill the shell column below the bar (the shell itself fills the body's
  // *content* area — body consumes safe-area insets via padding +
  // border-box, so the visible region sits inside the system bars).
  // Keyboard-up shrinkage stays the body's business: it sizes to `--vvh`
  // while the keyboard is up, and `--vv-shift` corrects where iOS put it.
  flex: 1,
  minHeight: 0,
  // `clip` instead of `hidden`: the off-screen right drawer (`translateX(100%)`) expands
  // `scrollWidth`, and `overflow: hidden` remains a scroll container that `scrollIntoView()`
  // or `.focus()` can pan horizontally, exposing a strip of the closed drawer.
  overflow: 'clip',
  position: 'relative',
  zIndex: 1,
})

/**
 * A full-bleed drawer. Absolute in the content region, so it starts exactly
 * at the bar's bottom edge and spans the workspace entirely — it closes
 * through the same tab-bar toggle that opened it, and there is deliberately
 * no dimmed strip left over for a tap-outside-to-close gesture.
 */
export const mobileSidebar = style({
  'position': 'absolute',
  'top': 0,
  'bottom': 0,
  'left': 0,
  'right': 0,
  'width': '100%',
  'zIndex': 100,
  'backgroundColor': 'var(--card)',
  // The drawer's top edge sits directly under the bar — give it a boundary.
  'borderTop': '1px solid var(--border)',
  'transform': 'translateX(-100%)',
  'transition': `transform ${motion.medium}ms ease`,
  'overflow': 'hidden',
  'display': 'flex',
  'flexDirection': 'column',
  '@media': {
    // The drawer slide is the largest motion on the mobile screen; the same
    // reduce-motion override the tab sheet's scrim and panel carry.
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const mobileSidebarRight = style({
  left: 'auto',
  right: 0,
  transform: 'translateX(100%)',
})

export const mobileSidebarOpen = style({
  transform: 'translateX(0)',
})

export const mobileTabBar = style({
  position: 'relative',
  zIndex: 100,
})

/**
 * The bar, gone while the soft keyboard is up.
 *
 * `display: none`, not a transform or `visibility`: the point is to give the
 * bar's height back to the transcript, and to take its controls out of the
 * a11y tree while none of them can be reached anyway. The body is pinned to
 * the visible region with the keyboard up (see `~/styles/global.css.ts`), so a
 * bar that stayed would re-place itself at the top of the screen on every
 * focus and blur -- motion that says nothing, over a strip that does nothing.
 *
 * `AppShell` withholds this while a drawer or the tab sheet is open: those
 * overlays close through the bar's own toggles, and the sheet holds text
 * fields of its own, so hiding the bar there would strand the user in an
 * overlay with no way out.
 */
export const mobileTabBarHidden = style({
  display: 'none',
})

// The tab sheet's scrim. Rendered unconditionally by MobileLayout; opacity +
// pointer-events flip via `sheetOverlayOpen` so the dim fades in AND out
// alongside the sheet's own slide. Anchored to the content region — the same
// band the drawers start at — so the bar stays bright and tappable while the
// sheet is open, and the bar's chip is the toggle that closes the sheet again.
export const sheetOverlay = style({
  'position': 'absolute',
  'top': 0,
  'left': 0,
  'right': 0,
  'bottom': 0,
  'backgroundColor': 'var(--scrim)',
  // Above the drawers (z-index 100) inside the region's stacking context,
  // which itself sits below the bar — so the sheet experience dims an open
  // drawer but never the bar.
  'zIndex': 101,
  'opacity': 0,
  'pointerEvents': 'none',
  'transition': slideScrimTransition(),
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const sheetOverlayOpen = style({
  opacity: 1,
  pointerEvents: 'auto',
})

// Positioning + flex slot for the absolutely-positioned tilePane fragment
// returned by `renderTileContent`. Without this wrapper the tilePanes fall
// out of flow (`position: absolute; inset: 0`) and only the tab bar +
// composer end up in mobileCenter's flex flow — collapsing the composer
// up against the tab bar at the top of the viewport. Composes the desktop
// `tileContent` class at `./Tile.css.ts` so the shared flex facts have one
// definition; `minHeight: 0` is the one mobile delta — the slot is a
// shrinking child of mobileCenter's column, while the desktop slot sits in
// `tile` which already carries it. The in-flow empty states
// (`emptyTileActions`, `placeholder`) center their content by growing with
// `flex: 1`, which only fills this pane when the slot itself is a flex
// container — without it they pinned to the top.
export const mobileTilePaneSlot = style([
  tileContent,
  {
    minHeight: 0,
    // The mobile layout has no `tile` around the content, so the content is its
    // own stacking context here. See `tile` in `./Tile.css.ts`.
    isolation: 'isolate',
  },
])

// --- End mobile layout styles ---

export const dragPreviewTooltip = style({
  display: 'flex',
  alignItems: 'center',
  gap: '6px',
  padding: '4px 6px',
  fontSize: '13px',
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium) var(--radius-medium) 0 0',
  boxShadow: 'var(--shadow-medium)',
  whiteSpace: 'nowrap',
  width: 'max-content',
  maxWidth: 'min(320px, 80vw)',
  overflow: 'hidden',
  // No `text-overflow` here: this box is a flex container, and the property
  // acts on a block container's own inline content, never on a flex item. The
  // label inside carries `clippedText` and ellipsizes itself.
})

export const workspaceShell = style({
  display: 'flex',
  flexDirection: 'column',
  position: 'relative',
  height: '100%',
  width: '100%',
})

export const windowContent = style({
  display: 'flex',
  position: 'relative',
  flex: 1,
  minHeight: 0,
})

export const workspaceShellContent = style({
  // A mobile tab bar or a floating window stays below maximized Preferences.
  isolation: 'isolate',
  minWidth: 0,
  overflow: 'hidden',
  flex: 1,
  minHeight: 0,
  position: 'relative',
})

export const recoveredDrafts = style({
  padding: 'var(--space-3)',
  paddingBottom: 'max(var(--space-3), env(safe-area-inset-bottom, 0px))',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  maxHeight: '45%',
  overflow: 'auto',
})

export const recoveredDraftRow = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  maxWidth: '680px',
  margin: 'var(--space-2) auto 0',
})

/**
 * Host for the shell + BootSplash overlay stack. `position: relative` anchors
 * the absolute splash; height fills the tunnel provider.
 */
export const bootShellHost = style({
  position: 'relative',
  height: '100%',
})

/**
 * Shell chrome under the splash. Stays `visibility:hidden` while lists/CRDT
 * load (layout still runs), then `data-ready` reveals it as the splash fades.
 */
export const bootShellContent = style({
  height: '100%',
  visibility: 'hidden',
  selectors: {
    '&[data-ready]': {
      visibility: 'visible',
    },
  },
})

/**
 * Absolute overlay that holds BootSplash until the shell is ready, then fades
 * out over the revealed chrome. Duration matches {@link BOOT_SPLASH_ENTER_MS}
 * so AppShell's unmount timer and this transition stay one number.
 */
export const bootSplashOverlay = style({
  'position': 'absolute',
  'inset': 0,
  'opacity': 1,
  'transition': `opacity ${BOOT_SPLASH_ENTER_MS}ms ease-out`,
  'selectors': {
    '&[data-exiting]': {
      opacity: 0,
      pointerEvents: 'none',
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const realPanels = style({
  display: 'contents',
  selectors: {
    '&[hidden]': { display: 'none' },
  },
})
