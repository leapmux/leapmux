import { style } from '@vanilla-extract/css'
import { clippedText, fullWidthFieldTrigger, menuSectionHeader, overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

/**
 * The Preferences dialog layout: a fixed nav column and a scrolling panel
 * column, each its own scroll container. Written from scratch for the
 * category-navigation dialog (the old two-tab layout's styles are gone with
 * its components).
 */
export const layout = style({
  'display': 'grid',
  'gridTemplateColumns': '260px 1fr',
  'gap': 'var(--space-6)',
  'flex': 1,
  'minHeight': 0,
  // Grid items default to min-width: auto (min-content). Phone-band
  // controls and number inputs are wider than the dialog; without this the
  // layout grows past the dialog's right edge instead of shrinking.
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridTemplateColumns: '1fr',
      // Nav sizes to its content; the panel fills what is left and scrolls.
      // Default align-content:stretch grew BOTH auto rows and left a gap
      // between the section picker and a short settings list (the list
      // looked vertically centered in the dialog).
      gridTemplateRows: 'auto 1fr',
      gap: 'var(--space-3)',
    },
  },
})

/**
 * The nav column: its own scroll container on desktop.
 *
 * A flex column so the tab list below the search box can claim the height
 * that is left, however few tabs it holds. As a block container the list
 * ended at its last tab and the rest of the column was dead space.
 */
export const navColumn = style({
  'display': 'flex',
  'flexDirection': 'column',
  'minHeight': 0,
  'minWidth': 0,
  'overflowY': 'auto',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      overflowY: 'visible',
    },
  },
})

/** The panel column: its own scroll container. */
export const panelColumn = style({
  minHeight: 0,
  minWidth: 0,
  overflowY: 'auto',
  overflowX: 'hidden',
  paddingRight: 'var(--space-2)',
})

export const nav = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: 'var(--space-1)',
  // Clear space around the inset pill list: Oat's `[role="tablist"]` centers
  // children horizontally by default, so stretch them to fill the rail and
  // inset the column with `--overlay-inset`.
  padding: 'var(--space-2) var(--overlay-inset)',
  // Fill the column's remaining height rather than ending at the last tab.
  // A list longer than the column still overflows and scrolls, because the
  // default `min-height: auto` refuses to shrink a flex item below its
  // content.
  flex: 1,
})

/** Phone-band section picker: oat-styled trigger (mirrors form select chrome). */
export const navSelect = style([
  fullWidthFieldTrigger,
  {
    marginBottom: 'var(--space-1)',
    gap: 'var(--space-3)',
  },
])

export const navSelectValue = clippedText

/** Compact section menu width limits; surface chrome comes from `popoverMenuClamp`. */
export const navMenu = style({
  minWidth: '16rem',
  maxWidth: 'min(24rem, calc(100vw - 2rem))',
})

export const navButton = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'flex-start',
  'width': '100%',
  'textAlign': 'start',
  'padding': 'var(--space-2) 9px',
  'backgroundColor': 'transparent',
  'color': 'var(--muted-foreground)',
  'border': 'none',
  'borderRadius': 'var(--radius-pill)',
  'fontSize': 'var(--text-chrome)',
  'letterSpacing': 'var(--tracking-chrome)',
  'cursor': 'pointer',
  ':hover': {
    backgroundColor: 'var(--card)',
  },
})

export const navButtonActive = style({
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
})

/**
 * A section header in the desktop tab list, drawn as a dropdown menu draws
 * one. The typography comes from `menuSectionHeader` rather than a second
 * copy of it, so this list and the compact DropdownMenu that replaces it
 * below `sm` cannot drift apart -- that menu already uses the shared style
 * for the same two headers.
 *
 * The header carries its own padding, so the leading Preferences header
 * sits flush under the search box with no margin to reset. `navSeparator`
 * supplies the space above Administration.
 */
export const navDivider = style([
  menuSectionHeader,
  {
    userSelect: 'none',
  },
])

/**
 * The rule above a section header, matching the `<hr>` a dropdown menu
 * draws between its sections.
 *
 * The margin is stated here because the global `ot-dropdown hr` override
 * cannot reach it: this list is a `role="tablist"`, not a dropdown, so
 * without this it would inherit Oat's base `hr` margin of `var(--space-8)`
 * (2rem) and push the admin sections far down the column.
 *
 * It is one step SMALLER than the `var(--space-2)` that override uses,
 * because `nav` is a flex column whose `var(--space-1)` gap adds to each
 * side. The rule lands at the same `var(--space-2)` of clear space as the
 * menu's. Retune this if that gap changes.
 */
export const navSeparator = style({
  margin: 'var(--space-1) 0',
})

export const searchInput = style({
  width: '100%',
  marginBottom: 'var(--space-3)',
  // A flex item shrinks along the main axis by default, and the column's
  // main axis is vertical. Without this a short dialog squashes the search
  // box instead of scrolling the tab list under it.
  flexShrink: 0,
})

export const searchResults = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const searchGroupTitle = style({
  ...overlineProperties,
  marginTop: 'var(--space-2)',
})

export const searchResultButton = style({
  'display': 'block',
  'width': '100%',
  'textAlign': 'start',
  'padding': 'var(--space-2) var(--space-3)',
  'backgroundColor': 'transparent',
  'color': 'var(--foreground)',
  'border': 'none',
  'borderRadius': 'var(--radius-pill)',
  'fontSize': 'var(--text-chrome)',
  'letterSpacing': 'var(--tracking-chrome)',
  'cursor': 'pointer',
  ':hover': {
    backgroundColor: 'var(--card)',
  },
})

export const searchResultHelp = style({
  display: 'block',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
