import { style } from '@vanilla-extract/css'
import { menuSectionHeader, overlineProperties } from '~/styles/shared.css'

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
 * because the list is a flex column whose `var(--space-1)` gap adds to each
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
