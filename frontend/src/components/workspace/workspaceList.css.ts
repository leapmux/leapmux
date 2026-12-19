import { globalStyle, style } from '@vanilla-extract/css'
import { node } from '~/components/tree/sharedTree.css'
import { menuTrigger, sidebarActions } from '~/components/tree/sidebarActions.css'
import { clippedText, overlineProperties } from '~/styles/shared.css'
import { iconSize } from '~/styles/tokens'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  padding: 'var(--space-1) 0',
})

export const sectionHeader = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'marginInline': 'var(--overlay-inset)',
  'padding': 'var(--space-1) var(--space-2)',
  'borderRadius': 'var(--radius-pill)',
  'cursor': 'pointer',
  'userSelect': 'none',
  '@media': {
    '(hover: hover)': {
      ':hover': {
        backgroundColor: 'var(--card)',
      },
    },
  },
})

export const sectionChevron = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '16px',
  height: '16px',
  flexShrink: 0,
  color: 'var(--faint-foreground)',
  transition: 'transform 0.15s',
})

export const sectionChevronOpen = style([
  sectionChevron,
  {
    transform: 'rotate(90deg)',
  },
])

export const sectionName = style([
  clippedText,
  {
    flex: 1,
    ...overlineProperties,
  },
])

export const sectionActions = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  position: 'relative',
  width: '20px',
  flexShrink: 0,
})

export const sectionCount = style({
  fontSize: 'var(--text-8)',
  color: 'var(--faint-foreground)',
  transition: 'opacity var(--transition)',
  selectors: {
    [`${sectionHeader}:hover &.canToggle`]: {
      opacity: 0,
    },
  },
})

/**
 * The workspace tree's row container, constrained to the sidebar width.
 *
 * Keeping `width: 100%` (instead of `max-content`) lets long checkout labels,
 * directory paths, and child context pills ellipsize cleanly inside the
 * sidebar without shifting hover action buttons or introducing horizontal
 * scrollbar jitter.
 */
export const sectionItems = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  width: '100%',
  minWidth: 0,
})

// Composed on `node`, the ONE definition of a sidebar row's rhythm: the same
// vertical padding and the same reserved action height every tree row uses. A
// second, ad-hoc copy of those values is what made this row 33px next to its own
// 28px leaves -- it had `var(--space-1)` top and bottom and no reserve at all,
// so its content decided its height and the list went ragged at every workspace.
// Only the LEFT padding differs, because this row carries the chevron.
export const item = style([
  node,
  {
    paddingLeft: 'var(--space-1)',
  },
])

export const itemActive = style({
  'backgroundColor': 'var(--secondary)',
  '@media': {
    '(hover: hover)': {
      ':hover': {
        backgroundColor: 'var(--muted)',
      },
    },
  },
})

// Wraps the workspace title, shared-badge, and diff-stats-badge together so
// a single tooltip can cover the pair. flex: 0 1 auto keeps the wrapper
// sized to its content (shrinking with ellipsis when the row is narrow)
// so the tooltip centers over the visible label, not trailing empty space.
export const itemLabel = style({
  background: 'transparent',
  border: 'none',
  padding: 0,
  textAlign: 'left',
  minHeight: 0,

  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '0 1 auto',
  minWidth: 0,
  overflow: 'hidden',
})

export const itemTitle = style([
  clippedText,
  {
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    fontWeight: 'var(--font-normal)',
    color: 'var(--foreground)',
  },
])

export const itemRenameInput = style({
  'flex': 1,
  'fontSize': 'var(--text-7)',
  'fontWeight': 'var(--font-normal)',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--ring)',
  'borderRadius': 'var(--radius-small)',
  'padding': '0 var(--space-1)',
  'outline': 'none',
  'minWidth': 0,
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

export const itemDragging = style({
  opacity: 0.4,
})

export const itemDropTarget = style({
  outline: '2px dashed var(--primary)',
  outlineOffset: '-2px',
})

/** Suppress sidebarActions hover when the item is a drop target. */
globalStyle(`${item}${itemDropTarget}:hover > ${sidebarActions}`, {
  backgroundColor: 'transparent',
  pointerEvents: 'none',
})

globalStyle(`${item}${itemDropTarget}:hover > ${sidebarActions} ${menuTrigger}`, {
  opacity: 0,
  pointerEvents: 'none',
})

/**
 * The per-section filter box, shown by the header menu's "Filter workspaces"
 * toggle.
 *
 * It sits in the section BODY rather than inside the menu popover, which keeps
 * the menu a plain `menu` (a `div` popover would force a per-item close) and
 * leaves the box usable while the menu is closed.
 */
export const filterRow = style({
  padding: 'var(--space-1) var(--space-2)',
})

export const filterInput = style({
  'width': '100%',
  'fontSize': 'var(--text-7)',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-small)',
  'padding': '0 var(--space-2)',
  'outline': 'none',
  'minWidth': 0,
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

export const emptySection = style({
  padding: 'var(--space-2) var(--space-4)',
  paddingLeft: 'var(--space-4)',
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  fontStyle: 'italic',
})

export const sectionHeaderDropTarget = style({
  backgroundColor: 'var(--secondary)',
})

export const dragOverlay = style([
  clippedText,
  {
    padding: 'var(--space-1) var(--space-3)',
    paddingLeft: 'var(--space-4)',
    fontSize: 'var(--text-7)',
    fontWeight: 'var(--font-normal)',
    color: 'var(--foreground)',
    backgroundColor: 'var(--card)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-small)',
    boxShadow: 'var(--shadow-large)',
    maxWidth: '200px',
  },
])

export const disclosureSpace = style({ width: 14, flexShrink: 0 })
export const disclosure = style([
  disclosureSpace,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 0,
    border: 0,
    background: 'transparent',
    minHeight: 0,
  },
])
export const trailingMeta = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginLeft: 'auto',
  flexShrink: 0,
})

export const itemHint = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
  flexShrink: 0,
  transition: 'opacity var(--transition)',
})

// The three dots, including their strokes, span 18 of the icon's 24 units.
// Align the text with the last dot inside the centered button.
globalStyle(`${trailingMeta} > ${itemHint}:last-child`, {
  marginRight: `calc((${iconSize.container.md} - ${iconSize.sm}px * 18 / 24) / 2)`,
})

globalStyle(`${item}:not(${itemDropTarget}):has(> ${sidebarActions}):hover > ${trailingMeta} ${itemHint}`, {
  '@media': {
    '(hover: hover)': {
      opacity: 0,
    },
  },
})

globalStyle(`${item}:has(> ${sidebarActions} :is([aria-expanded="true"], ${menuTrigger}:focus-visible)) > ${trailingMeta} ${itemHint}`, {
  opacity: 0,
})

export const retryPinButton = style({
  fontSize: 'var(--text-8)',
  padding: '1px var(--space-2)',
  minHeight: '22px',
  lineHeight: 1.3,
  flexShrink: 0,
})
