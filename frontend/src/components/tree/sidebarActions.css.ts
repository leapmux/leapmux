import { globalStyle, style } from '@vanilla-extract/css'

/** Container for action buttons (e.g., context menu trigger) that sticks to the right edge. */
export const sidebarActions = style({
  display: 'flex',
  alignItems: 'center',
  flexShrink: 0,
  marginLeft: 'auto',
  position: 'sticky',
  right: 'var(--space-2)',
  backgroundColor: 'transparent',
})

/** Menu trigger button — hidden until parent hover or menu open. */
export const menuTrigger = style({
  'opacity': 0,
  'transition': 'opacity var(--transition)',
  'selectors': {
    '&[aria-expanded="true"]': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
  '@media': {
    // On coarse pointers, an invisible opacity-0 kebab still receives taps and
    // can intercept taps aimed at the trailing edge of an unselected row.
    // Disable hit-testing unless the row is selected or its menu is open.
    '(pointer: coarse)': {
      pointerEvents: 'none',
    },
  },
})

/**
 * A slot where a resting indicator and the row's `menuTrigger` share ONE cell.
 *
 * Both children sit in the same grid area, so swapping them cannot change the
 * row's width -- side-by-side would make every row jump sideways on hover. The
 * indicator rests where the trigger will appear, which is also why it is the
 * right edge that stays visually stable.
 */
export const actionSlot = style({
  display: 'grid',
  gridTemplateAreas: '"slot"',
  alignItems: 'center',
  justifyItems: 'center',
})

// The trigger paints above the resting indicator whatever the source order, so
// its whole hit area stays live while the indicator fades out over it.
globalStyle(`${actionSlot} ${menuTrigger}`, {
  position: 'relative',
  zIndex: 1,
})

/**
 * The resting indicator inside an `actionSlot`: visible until the row is
 * hovered or its menu is open, at which point the trigger takes the cell.
 * Exactly the inverse of `menuTrigger`, so the two are never both visible and
 * never both absent.
 */
export const actionSlotResting = style({
  transition: 'opacity var(--transition)',
  // NEVER a click target. It shares its cell with the trigger, and an element
  // at `opacity: 0` still receives pointer events -- so without this the faded
  // indicator sits in front of the trigger and swallows the click aimed at it,
  // which reads as a three-dot menu that is visible but does not open. The
  // indicator is decorative (the row also carries its state as data-status), so
  // it gives up hit-testing at no cost.
  pointerEvents: 'none',
})

// Place every grid item inside the single `slot` cell. `<DropdownMenu>`
// (`ot-dropdown`) and `<Tooltip>` use `display: contents`, so the trigger
// `<button>` (or a disabled tooltip's `[data-tooltip-box]` wrapper) becomes a
// grid item of `actionSlot` without matching `> *`. Targeting `actionSlotResting`,
// `menuTrigger`, and `[data-tooltip-box]` alongside `> *` keeps the resting
// indicator and trigger overlaid in one cell instead of stacking into two
// implicit grid rows.
globalStyle(
  `${actionSlot} > *, ${actionSlot} ${actionSlotResting}, ${actionSlot} ${menuTrigger}, ${actionSlot} [data-tooltip-box]`,
  {
    gridArea: 'slot',
  },
)

globalStyle(`:hover > ${sidebarActions} ${actionSlotResting}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 0,
    },
  },
})

// The menu can be open without a hover (opened by keyboard, or the pointer
// moved away while it is up). `:has` keeps the pair in step for that case too.
globalStyle(`${actionSlot}:has([aria-expanded="true"]) ${actionSlotResting}`, {
  opacity: 0,
})

/** Give sidebarActions a background on hover so it covers scrolled text underneath. */
globalStyle(`:hover > ${sidebarActions}`, {
  '@media': {
    '(hover: hover)': {
      backgroundColor: 'inherit',
    },
  },
})

globalStyle(`:hover > ${sidebarActions} ${menuTrigger}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 1,
    },
  },
})

/**
 * The kebab on a COARSE pointer, where the hover rule above can never fire.
 *
 * Without this, a touch user's only way into a row menu is the long press, and
 * nothing on screen says so. Revealing every row's kebab would say it, at the cost
 * of one button per row and clutter in a phone-width sidebar.
 *
 * So the SELECTED row only. Exactly one kebab is visible at a time, on the row the
 * user just tapped and the one they are most likely to act on. It teaches the
 * gesture by example without ever crowding the list.
 *
 * Every row that HAS a selection states it with the one `data-active` marker:
 * the workspace row, the file-tree node, and the file-tree root. Tab leaves
 * hide their close button on coarse pointers instead (see
 * `~/components/workspace/workspaceTabTree.css`) so taps cannot close a tab
 * by mistake. A worker, tunnel or branch-group row has no selection state --
 * selecting one means nothing -- so those keep the long-press gesture alone.
 */
globalStyle(`[data-active="true"] > ${sidebarActions} ${menuTrigger}`, {
  '@media': {
    '(pointer: coarse)': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

// The resting indicator and the trigger are exact inverses wherever they share a
// cell, so the coarse-pointer reveal has to hide the indicator too -- otherwise
// the indicator would paint underneath the revealed kebab.
globalStyle(`[data-active="true"] > ${sidebarActions} ${actionSlotResting}`, {
  '@media': {
    '(pointer: coarse)': {
      opacity: 0,
    },
  },
})
