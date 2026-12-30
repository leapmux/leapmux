import { globalStyle, style } from '@vanilla-extract/css'
import { chipBase, clippedText } from '~/styles/shared.css'
import { breakpoints, iconButtonHover } from '~/styles/tokens'

/**
 * Styles for the simplified composer: the input box's `[+]` button, the
 * status-bar chips (branch / model / effort / mode), and the popovers/submenus
 * the `[+]` menu and chips open. The status bar itself lives outside the box
 * (full-width, unbordered); the box's own border/hover styling continues to
 * come from the `container` style in `../markdownEditor/MarkdownEditor.css.ts`.
 */

// --- Status bar ---

export const statusBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: '0 var(--space-3) var(--space-2)',
  flexShrink: 0,
})

export const statusBarLeft = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  // Reserve one axis-chip row so the composer does not jump when Worker option chips hydrate.
  minHeight: 'calc(var(--text-8) + 4px)',
  // Allow shrinking so the right cluster (limit/context) is always visible.
  // Chips truncate via their own maxWidth/ellipsis rather than wrapping.
  minWidth: 0,
  overflow: 'hidden',
})

export const statusBarRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

// Hide lower-priority chips on narrow screens. Two tiers, not a ladder: Branch
// and Model always stay, and Mode and Effort both drop at the `sm` breakpoint.
// The chips that drop carry `data-chip-optional`.
//
// The rule hooks that attribute, not a `data-testid`: a test id is not a layout
// contract, so renaming one would disable the responsive rule with no compile
// error and no failing test.
globalStyle(`${statusBar} [data-chip-optional]`, {
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: { display: 'none' },
  },
})

// --- Chips (branch / model / effort / mode) ---

// A chip is a small, muted, hover-affordant button that opens a popover. It
// reuses the visual register of the old fused settings trigger (faint text,
// hover -> foreground + card bg) so the status bar reads as the same surface,
// just split into independent axes.
export const axisChip = style([
  chipBase,
  {
    gap: 'var(--space-1)',
    padding: '2px var(--space-1)',
    fontSize: 'var(--text-8)',
    lineHeight: 1,
    whiteSpace: 'nowrap',
    userSelect: 'none',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
    },
  },
])

/** 28px composer-bar chip matching `LauncherModelPicker`'s trigger metrics in Draft Tab. */
export const axisChipBar = style([
  chipBase,
  {
    gap: 'var(--space-1)',
    height: '28px',
    padding: '2px var(--space-2)',
    borderRadius: 'var(--radius-medium)',
    color: 'var(--foreground)',
    fontFamily: 'var(--font-sans)',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-medium)',
    lineHeight: 1,
    whiteSpace: 'nowrap',
    userSelect: 'none',
    transition: 'background-color var(--transition-fast), color var(--transition-fast)',
    selectors: {
      '&:hover:not(:disabled)': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
      '&:disabled': {
        opacity: 0.65,
        cursor: 'default',
      },
    },
  },
])

// `clippedText` restates the `nowrap` that `axisChip` above already passes down
// by inheritance, and adds the `min-width: 0` this was missing. The chip is a
// flex container, so without it the label kept the width of its own text and
// the ellipsis declared here waited on `max-width` alone to trigger.
export const axisChipLabel = style([
  clippedText,
  {
    maxWidth: '14em',
  },
])

// --- Popovers ---
//
// Surface, border, radius, elevation, padding, and viewport clamping all come
// from `popoverMenuClamp` (and `popoverStructuredMenu`) in `~/styles/popover.css.ts`.
// Each composer popover declares only its stacking order and minimum width.

export const axisPopover = style({
  zIndex: 300,
  minWidth: '200px',
})

// --- `[+]` button ---

export const plusButton = style({
  all: 'unset',
  boxSizing: 'border-box',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  // Sized to match the single-line text area height (--editor-btn-h, defined
  // on the MarkdownEditor container), kept square.
  width: 'var(--editor-btn-h)',
  height: 'var(--editor-btn-h)',
  borderRadius: 'var(--radius-small)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--muted)',
  cursor: 'pointer',
  flexShrink: 0,
  selectors: {
    '&:hover': iconButtonHover,
  },
})

export const plusPopover = style({
  zIndex: 300,
  minWidth: '220px',
})

export const subPopover = style({
  zIndex: 310,
  minWidth: '200px',
})

// The `[+]` menu's "Agent Info" submenu has no style here. Its content is a card
// of labelled rows rather than a list of menu items, so it uses the shared
// `popoverCard` class from `~/styles/popover.css.ts` -- the same one the status
// bar's copy of that card uses, which is what keeps the two insets equal.
