import { globalStyle, style } from '@vanilla-extract/css'
import { hideNativeScrollbar } from '~/styles/scrollbar'
import { clippedText } from '~/styles/shared.css'
import { SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX, slideClosedTransform, slidePanelTransition } from '~/styles/slidePanel'
import { bodyContentHeight, closingTabSelectors, closingTabTransition, headerHeightPx } from '~/styles/tokens'

export const tooltipTrigger = style({
  display: 'inline-flex',
})

export const tabBar = style({
  display: 'flex',
  alignItems: 'stretch',
  gap: '1px',
  padding: '0 var(--space-2)',
  backgroundColor: 'var(--background)',
  flexShrink: 0,
  minHeight: `${headerHeightPx - 1}px`,
})

export const tabList = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'stretch',
  gap: 'var(--space-2)',
  flex: 1,
  minWidth: 0,
  overflowX: 'auto',
  scrollbarWidth: 'none',
  WebkitOverflowScrolling: 'touch',
  touchAction: 'pan-x',
  padding: 0,
  backgroundColor: 'inherit',
  borderRadius: 0,
})

hideNativeScrollbar(tabList)

export const tab = style({
  'all': 'unset',
  'position': 'relative',
  'display': 'flex',
  'alignItems': 'center',
  'gap': '6px',
  'padding': 'var(--space-1) var(--space-1) var(--space-1) var(--space-2)',
  'marginBlock': 'var(--overlay-inset)',
  'borderRadius': 'var(--radius-pill)',
  'fontSize': 'var(--text-7)',
  'color': 'var(--muted-foreground)',
  'cursor': 'pointer',
  'whiteSpace': 'nowrap',
  'maxWidth': '200px',
  'boxSizing': 'border-box',
  'transition': `background-color 150ms ease, ${closingTabTransition}`,
  '@media': {
    '(hover: hover)': {
      ':hover': {
        color: 'var(--faint-foreground)',
        backgroundColor: 'var(--lm-bg-translucent)',
      },
      // The fill is the only mark of the active tab, so it stays below the pointer.
      'selectors': {
        '&[data-selected="true"]:hover': {
          color: 'var(--foreground)',
          backgroundColor: 'var(--sidebar-selected-hover)',
        },
      },
    },
  },
  'selectors': {
    '&[data-selected="true"]': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--sidebar-selected)',
      fontWeight: 'var(--font-medium)',
    },
    ...closingTabSelectors,
  },
})

/**
 * Shared trailing cell for a tab's notification dot, pin marker, and close button.
 * On the desktop strip (`tab`), the dot and the close button occupy the same 16px square so hovering
 * or focusing swaps the dot for `X` without shifting tab width. On touch
 * surfaces (`sheetRow`, and the coarse-pointer active tab), both stay in flow
 * side by side so the enlarged close button never overlaps the dot.
 */
export const tabTrailingSlot = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  width: '16px',
  height: '16px',
})

export const tabTrailingResting = style({
  transition: 'opacity var(--transition)',
  pointerEvents: 'none',
})

// The size of the `Pin` icon that it holds. The box must state it, because Oat
// gives every `svg` `max-width: 100%`, and such an `svg` adds nothing to the
// smallest width of the elements around it. A full strip then shrinks the tab by
// the width of the pin, and draws the notification dot over the tab icon.
export const tabPin = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  width: '12px',
  height: '12px',
  color: 'var(--muted-foreground)',
  lineHeight: 0,
})

export const pinnedDivider = style({
  width: '1px',
  height: '16px',
  alignSelf: 'center',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
  pointerEvents: 'none',
})

export const sheetPinnedDivider = style({
  height: '1px',
  width: '100%',
  backgroundColor: 'var(--border)',
  marginBlock: 'var(--space-1)',
  flexShrink: 0,
  pointerEvents: 'none',
})

// A pinned tab never renders `tabClose`. When a strip tab also has a
// notification dot, widen the slot so that the dot and the pin sit side by
// side. `sheetRow` sets its own width and gap for the slot below.
globalStyle(`${tab} ${tabTrailingSlot}:has(${tabTrailingResting}):has(${tabPin})`, {
  width: 'auto',
  gap: 'var(--space-1)',
})

// In an icon-only strip, the slot of an unpinned tab centers the dot in 16px, so
// 5px lie on each side of it. A pinned tab gives its dot the same room, or the
// dot looks like a part of the tab icon.
globalStyle(`:is([data-tile-size="compact"], [data-tile-size="minimal"], [data-tile-size="micro"]) ${tab} ${tabTrailingSlot}:has(${tabPin}) ${tabTrailingResting}`, {
  marginInline: '5px',
})

// A trailing slot that holds only the close button, with no marker to show at rest.
const closeOnlyTrailingSlot = `${tabTrailingSlot}:not(:has(${tabTrailingResting}, ${tabPin}))`

export const tabClose = style({
  width: '16px',
  height: '16px',
  minWidth: '16px',
  borderRadius: '3px',
  color: 'var(--faint-foreground)',
  transition: 'opacity var(--transition)',
})

// When a desktop strip tab carries a notification dot, center `tabClose` over
// the dot and hide it at rest so the dot occupies the exact close-button slot
// without changing tab width. Hovering or focusing `tabClose` swaps them
// cleanly in place.
globalStyle(`${tab} ${tabTrailingSlot}:has(${tabTrailingResting}) ${tabClose}`, {
  position: 'absolute',
  top: '50%',
  left: '50%',
  marginTop: '-8px',
  marginLeft: '-8px',
  opacity: 0,
  pointerEvents: 'none',
  zIndex: 1,
})

globalStyle(`${tab}:hover ${tabTrailingSlot}:has(${tabClose}) ${tabTrailingResting}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 0,
    },
  },
})

globalStyle(`${tab}:hover ${tabTrailingSlot}:has(${tabTrailingResting}) ${tabClose}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

globalStyle(
  `${tab} ${tabTrailingSlot}:has(${tabClose}:focus-visible) ${tabTrailingResting}`,
  { opacity: 0 },
)

globalStyle(
  `${tab} ${tabTrailingSlot}:has(${tabTrailingResting}) ${tabClose}:focus-visible`,
  {
    opacity: 1,
    pointerEvents: 'auto',
  },
)

// On coarse pointers (touch tablets showing the horizontal tab strip), hide
// close buttons on inactive tabs so tapping to switch tabs cannot close them
// by mistake, and enlarge the active tab's close button for touch accuracy.
globalStyle(`${tab}:not([data-selected="true"]) ${tabClose}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'none',
    },
  },
})

globalStyle(`${tab}:not([data-selected="true"]) ${closeOnlyTrailingSlot}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'none',
    },
  },
})

globalStyle(`${tab}[data-selected="true"] ${tabTrailingSlot}`, {
  '@media': {
    '(pointer: coarse)': {
      width: 'auto',
      height: 'auto',
      marginTop: 0,
      gap: 'var(--space-1)',
    },
  },
})

globalStyle(`${tab}[data-selected="true"] ${tabClose}`, {
  '@media': {
    '(pointer: coarse)': {
      width: '28px',
      height: '28px',
      minWidth: '28px',
      marginTop: 0,
      borderRadius: 'var(--radius-medium)',
    },
  },
})

globalStyle(`${tab}[data-selected="true"] ${tabTrailingSlot}:has(${tabTrailingResting}) ${tabClose}`, {
  '@media': {
    '(pointer: coarse)': {
      position: 'static',
      top: 'auto',
      left: 'auto',
      marginTop: 0,
      marginLeft: 0,
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

export const newTabWrapper = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const tabLabel = style({
  fontSize: 'var(--text-8)',
  opacity: 0.6,
  marginRight: '2px',
})

export const tabIcon = style({
  display: 'flex',
  alignItems: 'center',
  flexShrink: 0,
  minWidth: '16px',
  height: '16px',
  marginTop: '2px',
})

/**
 * The tab label, clipped to one line.
 *
 * `clippedText` also supplies the `min-width: 0` this was missing, which is what
 * lets the label shrink inside the tab's 200px cap and reach the ellipsis; the
 * `nowrap` it adds restates what `tab` above already passes down.
 *
 * Composed with an EMPTY rule on purpose. The empty object keeps `tabText` its
 * own class, and the tile-size rules further down hide the label by targeting
 * it. Assigning `clippedText` here instead would point those rules at every
 * clipped label in the app.
 */
export const tabText = style([clippedText, {}])

/** Attention mode icon before the tab label on desktop strips and mobile sheet rows. */
export const attentionModeIndicator = style({
  marginTop: '2px',
})

export const tabEditInput = style({
  'width': '100px',
  'padding': '0 2px',
  'fontSize': 'var(--text-7)',
  'fontFamily': 'inherit',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--ring)',
  'borderRadius': 'var(--radius-small)',
  'outline': 'none',
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

// `providerButton`, `providerIconsRow` and `shellDefault` live in
// `~/components/common/NewTabMenuItems.css.ts`, shared by the tab bar's
// dropdown menu and the branch/repository context menus.

// The narrow, compact and minimal layouts share the collapsed buttons.
export const collapsedNewTab = style({
  display: 'none',
  alignItems: 'center',
})

globalStyle(`${newTabWrapper}, ${collapsedNewTab}`, {
  borderLeft: '1px solid var(--border)',
  // Match `tabBar`'s `var(--space-2)` right padding so the button group sits
  // symmetrically between its left divider and `splitActions`'s left divider.
  paddingLeft: 'var(--space-2)',
})

// --- Collapsed overflow button with tile actions (visible at micro) ---
export const collapsedOverflow = style({
  display: 'none',
  alignItems: 'center',
})

// ======================================================================
// Responsive styles using ancestor [data-tile-size] / [data-tile-height]
// ======================================================================

// --- Narrow (360-479px): full tabs but new-tab buttons collapse into + dropdown ---
globalStyle(`[data-tile-size="narrow"] ${newTabWrapper}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="narrow"] ${collapsedNewTab}`, {
  display: 'flex',
})

// --- Compact (240-359px): icon-only tabs, hide close unless hovered ---
globalStyle(`[data-tile-size="compact"] ${tabBar}`, {
  padding: '0 var(--space-1)',
  gap: '0',
})

globalStyle(`[data-tile-size="compact"] ${tab}`, {
  gap: 'var(--space-1)',
  padding: 'var(--space-1)',
  maxWidth: 'unset',
})

globalStyle(`[data-tile-size="compact"] ${tabText}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${attentionModeIndicator}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${tab} ${closeOnlyTrailingSlot}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${tab}:hover ${tabTrailingSlot}`, {
  '@media': {
    '(hover: hover)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="compact"] ${tab}:has(${tabClose}:focus-visible) ${tabTrailingSlot}`, {
  display: 'inline-flex',
})

globalStyle(`[data-tile-size="compact"] ${tab}[data-selected="true"] ${tabTrailingSlot}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="compact"] ${tabClose}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${tab}:hover ${tabClose}`, {
  '@media': {
    '(hover: hover)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="compact"] ${tab} ${tabClose}:focus-visible`, {
  display: 'inline-flex',
})

globalStyle(`[data-tile-size="compact"] ${tab}[data-selected="true"] ${tabClose}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="compact"] ${newTabWrapper}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${collapsedNewTab}`, {
  display: 'flex',
  paddingLeft: 'var(--space-1)',
})

// --- Minimal (140-239px): also icon-only tabs + collapse new-tab buttons ---
globalStyle(`[data-tile-size="minimal"] ${tabBar}`, {
  padding: '0 var(--space-1)',
  gap: '0',
})

globalStyle(`[data-tile-size="minimal"] ${tab}`, {
  gap: 'var(--space-1)',
  padding: 'var(--space-1)',
  maxWidth: 'unset',
})

globalStyle(`[data-tile-size="minimal"] ${tabText}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="minimal"] ${attentionModeIndicator}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="minimal"] ${tab} ${closeOnlyTrailingSlot}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="minimal"] ${tab}:hover ${tabTrailingSlot}`, {
  '@media': {
    '(hover: hover)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="minimal"] ${tab}:has(${tabClose}:focus-visible) ${tabTrailingSlot}`, {
  display: 'inline-flex',
})

globalStyle(`[data-tile-size="minimal"] ${tabClose}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="minimal"] ${tab}:hover ${tabClose}`, {
  '@media': {
    '(hover: hover)': {
      display: 'inline-flex',
    },
  },
})

globalStyle(`[data-tile-size="minimal"] ${tab} ${tabClose}:focus-visible`, {
  display: 'inline-flex',
})

globalStyle(`[data-tile-size="minimal"] ${newTabWrapper}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="minimal"] ${collapsedNewTab}`, {
  display: 'flex',
  paddingLeft: 'var(--space-1)',
})

// --- Micro (<140px): everything collapses into overflow ---
globalStyle(`[data-tile-size="micro"] ${tabBar}`, {
  padding: `0 2px`,
  gap: '0',
})

globalStyle(`[data-tile-size="micro"] ${tab}`, {
  gap: 'var(--space-1)',
  padding: 'var(--space-1) 2px',
  maxWidth: 'unset',
})

globalStyle(`[data-tile-size="micro"] ${tabText}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="micro"] ${attentionModeIndicator}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="micro"] ${tab} ${closeOnlyTrailingSlot}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="micro"] ${tabClose}`, {
  display: 'none',
})

// `micro` keeps `tabClose` hidden even on hover, so keep the resting dot visible.
globalStyle(`[data-tile-size="micro"] ${tab}:hover ${tabTrailingSlot}:has(${tabClose}) ${tabTrailingResting}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 1,
    },
  },
})

globalStyle(`[data-tile-size="micro"] ${newTabWrapper}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="micro"] ${collapsedNewTab}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="micro"] ${collapsedOverflow}`, {
  display: 'flex',
})

// --- Short height (72-119px): reduced tab bar height ---
globalStyle(`[data-tile-height="short"] ${tabBar}`, {
  minHeight: '28px',
})

globalStyle(`[data-tile-height="short"] ${tab}`, {
  padding: '2px 4px',
})

// ======================================================================
// Mobile: current-tab chip + tab list panel dropping from the tab bar
// ======================================================================

// The chip that replaces the horizontal strip on phones: it shows the name
// of the active tab and opens the sheet that lists them all.
export const tabChip = style({
  'all': 'unset',
  'position': 'relative',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'flex': 1,
  'minWidth': 0,
  'boxSizing': 'border-box',
  'padding': 'var(--space-1) var(--space-2)',
  'borderRadius': 'var(--radius-small)',
  'color': 'var(--muted-foreground)',
  'cursor': 'pointer',
  'transition': closingTabTransition,
  '@media': {
    '(hover: hover)': {
      ':hover': {
        color: 'var(--faint-foreground)',
        backgroundColor: 'var(--lm-bg-translucent)',
      },
    },
  },
  'selectors': {
    ...closingTabSelectors,
  },
})

// Holds the chip's flex role while the chip itself is hidden (a tile with no
// tabs): the chip's `flex: 1` is what fills the bar's middle and lands the
// files toggle at the right end, so without a stand-in the trailing chrome
// collapses against the head of the bar instead.
export const mobileBarSpacer = style({
  flex: 1,
})

/**
 * Clipped single-line label for the mobile surfaces (the chip's tab name,
 * the sheet row's label). Composed with an EMPTY rule on purpose — same
 * trick as `tabText` above.
 */
export const mobileClippedLabel = style([clippedText, {}])

export const tabChipChevron = style({
  flexShrink: 0,
  opacity: 0.6,
})

// The mobile "+" new-tab slot. Distinct from `collapsedNewTab`, which the
// [data-tile-size] rules keep hidden — the standalone mobile bar carries no
// such ancestor, so this variant is simply always flexed when rendered.
export const mobileNewTab = style({
  display: 'flex',
  alignItems: 'center',
})

// (The sheet's scrim lives in AppShell.css now: it anchors to the layout's
// content region below the bar, not to the tab bar.)

// The clip window the tab list drops within. It is ABSOLUTE inside the tab
// bar's own `position: relative` wrapper (AppShell.css), anchored at the
// bar's bottom edge — flush by construction, with no measured-height copy
// to keep in step with the bar. The panel slides in from
// translateY(-100%), i.e. from BEHIND the bar; `overflow: hidden` clips the
// slide to below the bar so it never paints over it (or steals its taps)
// mid-transition. `pointer-events: none` keeps the empty window from
// catching taps meant for the workspace under it — the panel turns them
// back on for itself. The bottom padding leaves room for the panel's drop
// shadow inside the clip.
export const sheetPanelClip = style({
  position: 'absolute',
  top: '100%',
  left: 0,
  right: 0,
  zIndex: 102,
  display: 'flex',
  flexDirection: 'column',
  // The percentage is the bar's height, which also sets the sheet's top.
  // The body already reserves the top inset in its keyboard-aware height.
  maxHeight: `calc(${bodyContentHeight} - 100% - env(safe-area-inset-bottom, 0px))`,
  boxSizing: 'border-box',
  overflow: 'hidden',
  pointerEvents: 'none',
  paddingBottom: 'var(--space-5)',
})

export const sheetPanel = style({
  'display': 'flex',
  'flexDirection': 'column',
  'minHeight': 0,
  'maxHeight': '65dvh',
  'paddingLeft': 'env(safe-area-inset-left, 0px)',
  'paddingRight': 'env(safe-area-inset-right, 0px)',
  'backgroundColor': 'var(--card)',
  'borderTop': '1px solid var(--border)',
  'borderBottomLeftRadius': 'var(--radius-large)',
  'borderBottomRightRadius': 'var(--radius-large)',
  'boxShadow': 'var(--shadow-medium)',
  'overflow': 'hidden',
  'pointerEvents': 'auto',
  'transform': slideClosedTransform('top', SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX),
  'transition': slidePanelTransition(),
  'outline': 'none',
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const sheetPanelOpen = style({
  transform: 'none',
})

export const sheetHeader = style({
  display: 'flex',
  alignItems: 'center',
  flexShrink: 0,
  padding: 'var(--space-2) var(--space-4) var(--space-2)',
})

export const arrange = style({
  'color': 'var(--foreground)',
  'background': 'transparent',
  'border': 'none',
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'minHeight': '36px',
  'marginLeft': 'auto',
  'padding': '0 var(--space-1)',
  ':hover': { background: 'var(--hover-veil)' },
  ':focus-visible': { outline: '2px solid var(--ring)' },
})

export const sheetTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-bold)',
  color: 'var(--muted-foreground)',
})

export const sheetNavActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
  marginLeft: 'var(--space-2)',
})

export const sheetContent = style({
  minHeight: 0,
  overflowY: 'auto',
  // Disable browser scroll anchoring so `createRowWindow` spacer updates never
  // fight the user's scroll position.
  overflowAnchor: 'none',
  overscrollBehavior: 'contain',
  WebkitOverflowScrolling: 'touch',
  touchAction: 'pan-y',
})

export const sheetList = style({
  // `role="tablist"` pulls in Oat's global pill styling (inline-flex, gap,
  // muted background, rounded corners) — this list is a plain full-bleed
  // column, so every one of those is overridden here.
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: 0,
  backgroundColor: 'transparent',
  borderRadius: 0,
  // Full-bleed horizontally: the rows carry their own padding, so the list
  // itself adds none on the sides.
  padding: '0 0 var(--space-2)',
})

export const sheetRowHeight = 44

export const sheetRow = style({
  // `all: unset` first: the Oat design system styles every [role="tab"]
  // globally (inline-flex, centered content, its own padding and font) — the
  // same conflict the strip's `tab` style settles the same way.
  all: 'unset',
  position: 'relative',
  isolation: 'isolate',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  boxSizing: 'border-box',
  width: '100%',
  // A touch target, not a mouse row.
  minHeight: `${sheetRowHeight}px`,
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-pill)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  cursor: 'pointer',
  transition: closingTabTransition,
  selectors: {
    '&[data-selected="true"]': {
      color: 'var(--foreground)',
      fontWeight: 'var(--font-medium)',
    },
    // The context menu animates ::before from zero opacity during a long press.
    // Paint selection below it and keep the whole row tappable.
    '&[data-selected="true"]::after': {
      content: '""',
      position: 'absolute',
      inset: '0 var(--overlay-inset)',
      zIndex: -2,
      backgroundColor: 'var(--sidebar-selected)',
      borderRadius: 'var(--radius-pill)',
    },
    ...closingTabSelectors,
  },
})

export const sheetCheck = style({
  color: 'var(--sidebar-icon)',
  flexShrink: 0,
  selectors: {
    [`${sheetRow}:not([data-selected="true"]) &`]: { display: 'none' },
  },
})

/** Keep the check beside the label. The select button fills the space before the badge. */
export const sheetRowLabel = style([clippedText, {}])

globalStyle(`${sheetRow} ${tabTrailingSlot}`, {
  width: 'auto',
  height: 'auto',
  marginTop: 0,
  gap: 'var(--space-2)',
})

// Give the sheet close button a full 36px touch target inside the 44px row
// (36px + 2 * 4px vertical padding = 44px) instead of the 16px desktop icon.
// The pin of a pinned row takes the same box, so that the pins and the close
// buttons form one column.
globalStyle(`${sheetRow} ${tabClose}, ${sheetRow} ${tabPin}`, {
  width: '36px',
  height: '36px',
})

globalStyle(`${sheetRow} ${tabClose}`, {
  minWidth: '36px',
  marginTop: 0,
  borderRadius: 'var(--radius-medium)',
})

// `tabIcon` and `attentionModeIndicator` carry `marginTop: 2px` to offset the
// desktop `tab`'s 2px bottom border; neither `tabChip` nor `sheetRow` has that
// border, so reset it there.
globalStyle(`${tabChip} ${tabIcon}, ${sheetRow} ${tabIcon}, ${sheetRow} ${attentionModeIndicator}`, {
  marginTop: 0,
})

export const sheetEmpty = style({
  padding: 'var(--space-4)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const selectTab = style({
  'all': 'unset',
  'display': 'inline-flex',
  'flex': '1 1 auto',
  'alignItems': 'center',
  'gap': 'inherit',
  'minWidth': 0,
  'cursor': 'pointer',
  ':focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '-2px' },
})

export const draftTabIcon = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  width: '16px',
  height: '16px',
  color: 'var(--muted-foreground)',
})

export const draftDirtyDot = style({
  width: '6px',
  height: '6px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
  flexShrink: 0,
})
