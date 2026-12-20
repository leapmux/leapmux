import { globalStyle, style } from '@vanilla-extract/css'
import { floatingActionSurface, iconSize, sidebarActionRight } from '~/styles/tokens'

/**
 * Container for hover-revealed row action buttons (primary action, three-dot
 * context menu, tab close button) that floats over the right edge of the row
 * without taking flex layout width away from the row title.
 */
export const sidebarActions = style({
  position: 'absolute',
  top: 0,
  bottom: 0,
  right: sidebarActionRight,
  display: 'flex',
  alignItems: 'center',
  borderRadius: 'var(--radius-pill)',
  backgroundColor: 'transparent',
  pointerEvents: 'none',
})

/**
 * First-line floating action tray for multi-line sidebar rows (such as
 * `ArtifactsSection`'s two-line entries). Keeps the tray compact at one icon
 * button height (`iconSize.container.md`) and centers it vertically on the
 * first text line (`var(--text-8) * var(--leading-normal)` below
 * `var(--space-1)` top padding) instead of stretching across the whole row.
 */
export const sidebarActionsTop = style([
  sidebarActions,
  {
    top: `calc(var(--space-1) + (var(--text-8) * var(--leading-normal) - ${iconSize.container.md}) / 2)`,
    bottom: 'auto',
    height: iconSize.container.md,
    borderRadius: 'var(--radius-small)',
  },
])

/**
 * Floating action tray on fine pointers that becomes an in-flow right-aligned
 * slot on coarse pointers so a row's persistent primary action (e.g. `+` on
 * branch/folder rows) stays visible and tappable while `menuTrigger` hides.
 */
export const sidebarActionsCluster = style([
  sidebarActions,
  {
    '@media': {
      '(pointer: coarse)': {
        position: 'static',
        top: 'auto',
        bottom: 'auto',
        right: 'auto',
        marginLeft: 'auto',
        flexShrink: 0,
        pointerEvents: 'auto',
      },
    },
  },
])

/**
 * Sticky variant for horizontally scrolling trees (`DirectoryTree`, where
 * `treeInner` expands to `max-content`), so the trigger stays pinned to the
 * visible right edge of the scrollport as the user scrolls horizontally.
 */
export const sidebarActionsSticky = style([
  sidebarActions,
  {
    position: 'sticky',
    top: 'auto',
    bottom: 'auto',
    marginLeft: 'auto',
    flexShrink: 0,
  },
])

/**
 * In-flow right-aligned variant for rows whose resting indicator (`StatusDot`
 * or spinner inside `actionSlot`) must stay visible at rest without colliding
 * with the row title. Only the compact resting indicator occupies flex width;
 * `menuTrigger` floats absolutely centered over `actionSlot`.
 */
export const sidebarActionsSlot = style([
  sidebarActions,
  {
    position: 'static',
    top: 'auto',
    bottom: 'auto',
    right: 'auto',
    marginLeft: 'auto',
    flexShrink: 0,
  },
])

/** Menu trigger button — hidden until parent hover, keyboard focus, or menu open. */
export const menuTrigger = style({
  opacity: 0,
  pointerEvents: 'none',
  transition: 'opacity var(--transition)',
  selectors: {
    '&[aria-expanded="true"]': {
      opacity: 1,
      pointerEvents: 'auto',
    },
    '&:focus-visible': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

/**
 * Primary row action button (e.g. `+` "New tab here") that reveals alongside
 * `menuTrigger` on fine pointers and stays visible on coarse pointers where
 * hover is unavailable and `menuTrigger` is hidden.
 */
export const primaryAction = style({
  'opacity': 0,
  'pointerEvents': 'none',
  'transition': 'opacity var(--transition)',
  'selectors': {
    '&:focus-visible': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
  '@media': {
    '(pointer: coarse)': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

/**
 * Hide row action triggers (three-dot menus and tab close buttons) on coarse
 * pointers (mobile/touch). Touch users open every row's context menu by
 * tapping and holding (`contextMenuFor`).
 *
 * Scoped under `sidebarActions` (`(0, 2, 0)`) so `display: none` beats
 * `IconButton`'s `display: inline-flex` (`(0, 1, 0)`) regardless of stylesheet
 * emission order. The `<DropdownMenu>` popover is a sibling of the button
 * inside `<ot-dropdown>`, so hiding the button keeps long-press menus working
 * while removing the button from layout and hit-testing.
 */
globalStyle(`${sidebarActions} ${menuTrigger}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'none',
    },
  },
})

/**
 * A right-edge slot where a resting indicator (`StatusDot`, `NotificationDot`,
 * or spinner) stays aligned to the 24px action rail and the row's `menuTrigger`
 * floats centered over it on hover.
 *
 * Sized to `iconSize.container.md` (24px) so both the resting indicator and
 * the 24px trigger center on the same horizontal column as `sidebarActions`
 * rows and the section header's collapse/expand chevron.
 */
export const actionSlot = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: iconSize.container.md,
  height: iconSize.container.md,
})

// Center the 24px trigger absolutely over the compact resting indicator so
// hovering swaps the two in place without shifting row geometry or widening
// the resting slot.
globalStyle(`${actionSlot} ${menuTrigger}`, {
  position: 'absolute',
  top: '50%',
  left: '50%',
  marginTop: `calc(${iconSize.container.md} / -2)`,
  marginLeft: `calc(${iconSize.container.md} / -2)`,
  zIndex: 1,
})

/**
 * The resting indicator inside an `actionSlot`: visible until the row is
 * hovered, keyboard-focused, or its menu is open, at which point the trigger
 * takes its place.
 */
export const actionSlotResting = style({
  transition: 'opacity var(--transition)',
  // NEVER a click target. It shares its position with the trigger, and an
  // element at `opacity: 0` still receives pointer events -- so without this
  // the faded indicator could interfere with clicks aimed at the trigger.
  pointerEvents: 'none',
})

// On coarse pointers `menuTrigger` is hidden (`display: none`). Collapse an
// empty `actionSlot` with `display: contents` (NEVER `display: none`, which
// would also hide the sibling `<DropdownMenu>` popover inside `<ot-dropdown>`
// and break long-press / right-click context menus) so an in-flow
// `sidebarActionsCluster` keeps its persistent `primaryAction` flush with the
// right alignment rail while preserving the 24px slot whenever a resting
// indicator is shown.
globalStyle(`${sidebarActions} ${actionSlot}:not(:has(${actionSlotResting}))`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'contents',
    },
  },
})

const restingActionReserve = `calc(${sidebarActionRight} + ${iconSize.container.md} + var(--space-1))`

/**
 * Reserves the trailing 24px `actionSlot` column on a row whose floating
 * `sidebarActions` tray currently shows an `actionSlotResting` indicator, so
 * long labels, badges, and touch drag handles stop before the dot without
 * shifting the floating tray's `right` anchor.
 */
export const rowWithRestingAction = style({
  selectors: {
    '&&': {
      paddingRight: restingActionReserve,
    },
  },
})

/**
 * Same reserve for rows whose tray uses `sidebarActionsCluster`: reserves
 * the trailing slot while the cluster floats, and restores `sidebarActionRight`
 * on coarse pointers where the cluster enters flex flow and reserves its own width.
 */
export const rowWithRestingClusterAction = style({
  'selectors': {
    '&&': {
      paddingRight: restingActionReserve,
    },
  },
  '@media': {
    '(pointer: coarse)': {
      selectors: {
        '&&': {
          paddingRight: sidebarActionRight,
        },
      },
    },
  },
})

// Only fade the resting indicator when `actionSlot` actually holds a
// `menuTrigger` to replace it; a dot-only tray (for example on an archived
// branch group or pending group) keeps its indicator visible on hover.
globalStyle(`:hover > ${sidebarActions} ${actionSlot}:has(${menuTrigger}) ${actionSlotResting}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 0,
    },
  },
})

// The menu can be open without a hover (opened by keyboard, or the pointer
// moved away while it is up), and focusing a sibling `primaryAction` reveals
// `menuTrigger` alongside it. `:has` keeps the pair in step for all three cases.
globalStyle(
  `${actionSlot}:has([aria-expanded="true"]) ${actionSlotResting}, ${actionSlot}:has(${menuTrigger}:focus-visible) ${actionSlotResting}, ${sidebarActions}:has(${primaryAction}:focus-visible) ${actionSlot}:has(${menuTrigger}) ${actionSlotResting}`,
  {
    opacity: 0,
  },
)

const visibleActions = {
  ...floatingActionSurface('var(--sidebar-row-surface, var(--card))'),
  pointerEvents: 'auto',
} as const

// Keep the backing when the pointer leaves an open menu or a focused action.
globalStyle(
  `${sidebarActions}:has([aria-expanded="true"]), ${sidebarActions}:has(${menuTrigger}:focus-visible), ${sidebarActions}:has(${primaryAction}:focus-visible)`,
  visibleActions,
)

globalStyle(`:hover > ${sidebarActions}:has(${menuTrigger}, ${primaryAction})`, {
  '@media': { '(hover: hover)': visibleActions },
})

// Keep sibling actions in the tray visible together when one of them holds
// focus or an open menu so the tray never paints an empty gap beside it.
globalStyle(
  `${sidebarActions}:has([aria-expanded="true"]) ${primaryAction}, ${sidebarActions}:has(${menuTrigger}:focus-visible) ${primaryAction}, ${sidebarActions}:has(${primaryAction}:focus-visible) ${menuTrigger}`,
  {
    opacity: 1,
    pointerEvents: 'auto',
  },
)

globalStyle(`:hover > ${sidebarActions} ${menuTrigger}, :hover > ${sidebarActions} ${primaryAction}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})
