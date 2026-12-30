import { createContainer, globalStyle, style } from '@vanilla-extract/css'
import { base as iconButton } from '~/components/common/IconButton.css'
import { collapsibleTrigger, sidebarHeaderActions } from '~/components/shell/CollapsibleSidebar.css'
import { childrenWrapper, node, rowBadges } from '~/components/tree/sharedTree.css'
import { actionSlotResting, menuTrigger, primaryAction, sidebarActions } from '~/components/tree/sidebarActions.css'
import { clippedText, warningBanner } from '~/styles/shared.css'
import { iconSize, sidebarActionRight, sidebarRowSurface } from '~/styles/tokens'
import { bell } from './needsAttentionSection.css'
import { CONTENT_START_VAR, contentStart, GROUP_LEVEL_VAR } from './workspaceIndent'
import { childDisclosure, leafNode, placeRow } from './workspaceTabTree.css'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  padding: 'var(--space-1) 0',
})

const headerContainer = createContainer()

/**
 * The workspace tree's row container, constrained to the sidebar width.
 *
 * Keeping `width: 100%` (instead of `max-content`) lets long checkout labels
 * and directory paths ellipsize cleanly inside the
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

/** The row of a workspace. It has no indent, also below the header of its repository. A Worker has the plain row. */
export const workspaceItem = style([
  item,
  {
    vars: { [CONTENT_START_VAR]: contentStart('0') },
    paddingLeft: `var(${CONTENT_START_VAR})`,
  },
])

/**
 * What stands below a workspace that stands below the header of its repository. Each row adds the indent to its own left
 * padding, so the highlight of a row still covers the whole width.
 */
export const inRepositoryGroup = style({
  vars: { [GROUP_LEVEL_VAR]: '1' },
})

export const itemActive = style({
  backgroundColor: 'var(--card)',
})

export const currentCheck = style({ flexShrink: 0, color: 'var(--sidebar-text)' })

// The workspace and its tree are adjacent siblings. The tree marks a tab
// current only when every disclosure on its path is open.
const hasCurrentTab = `:has(+ ${childrenWrapper} ${leafNode}[data-active="true"])`
globalStyle(`${itemActive}${hasCurrentTab} ${currentCheck}`, { display: 'none' })

const selectedWorkspace = `${itemActive}:not(${hasCurrentTab}):not([data-located])`
globalStyle(selectedWorkspace, sidebarRowSurface('var(--sidebar-selected)'))
globalStyle(`${selectedWorkspace}:hover`, {
  '@media': {
    '(hover: hover)': sidebarRowSurface('var(--sidebar-selected-hover)'),
  },
})

globalStyle(`${item}, ${placeRow}, ${leafNode}`, {
  '@media': {
    '(pointer: coarse)': { minHeight: '36px' },
  },
})

// The tooltip includes the Git stats. flex: 0 1 auto keeps the wrapper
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

globalStyle(`${itemLabel}:focus-visible`, {
  outline: '2px solid var(--sidebar-focus)',
  outlineOffset: '-2px',
})

export const itemTitle = style([
  clippedText,
  {
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    fontWeight: 'var(--font-semibold)',
    color: 'var(--sidebar-text)',
  },
])

/** The tabs in the place of a title that nobody can give. They describe the workspace, and they are not its name. */
export const unavailableTitle = style({
  fontWeight: 'var(--font-normal)',
  color: 'var(--sidebar-meta)',
})

/** The notice above the rows, on the line of their selection. */
export const titlesNotice = style({ padding: 'var(--space-2)' })

/**
 * The title of a workspace, and its only place after it.
 *
 * The title gets the room first. The place takes the rest of the line, and it asks for the room of
 * about five characters. Without that room, it wraps to a second line, which this box cuts off, so
 * the title then has the whole line. The tooltip of the row shows both.
 */
export const titleAndPlace = style({
  display: 'flex',
  flexWrap: 'wrap',
  flex: '0 1 auto',
  minWidth: 0,
  // The size of its two texts. `lh` follows the font of this box, and with the larger font of the
  // button, the title would stand above the center of the row.
  fontSize: 'var(--text-chrome)',
  height: '1lh',
  overflow: 'hidden',
})

export const placeLabel = style([
  clippedText,
  {
    whiteSpace: 'pre',
    flex: '1 1 3.75em',
    maxWidth: 'max-content',
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    color: 'var(--sidebar-meta)',
  },
])

/** The row of an Automation uses the whole line, because its state stands at the right end. */
export const automationLabel = style({ flex: '1 1 auto' })
globalStyle(`${automationLabel} ${titleAndPlace}`, { flex: '1 1 auto', columnGap: 'var(--space-2)' })

/** The title, and in the row of an Automation also the mark of the current workspace, so that nothing stands behind its state. */
export const titleAndMark = style({ display: 'contents' })
globalStyle(`${automationLabel} ${titleAndMark}`, {
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  maxWidth: '100%',
})

export const automationItem = style({})
// On a phone, the handle stands behind the state, so each state ends at the same place.
globalStyle(`${automationItem} > [data-drag-handle]`, { order: 1 })

export const automationIcon = style({ flexShrink: 0, color: 'var(--sidebar-meta)' })
/** One of its runs works. */
export const automationWorks = style({ flexShrink: 0, color: 'var(--primary)' })

/**
 * The event count shows only beside the complete name. Otherwise it wraps to the second line,
 * which the box of the title cuts off, and the tooltip of the row has it.
 */
export const automationEvents = style({
  marginInlineStart: 'auto',
  flexShrink: 0,
  whiteSpace: 'nowrap',
  fontSize: 'var(--text-8)',
  color: 'var(--sidebar-meta)',
  transition: 'opacity var(--transition)',
})

/** The rows stay in the layout of the whole list. */
export const pinnedGroup = style({ display: 'contents' })

// The heading scrolls away with the pinned rows.
export const pinnedHeading = style({
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--sidebar-meta)',
})

export const pinnedDivider = style({
  height: '1px',
  flexShrink: 0,
  margin: 'var(--space-1) var(--space-2)',
  backgroundColor: 'var(--border)',
})

/** The row above the workspaces of one repository. */
export const repositoryGroup = style([node, {
  paddingLeft: 'var(--space-1)',
  // It looks like the heading of the list. In the bold type of a workspace, it would look like one, in the same column.
  color: 'var(--sidebar-meta)',
}])

/** The closed group that holds the current workspace looks like a selected row. */
export const repositoryGroupCurrent = style({})
globalStyle(`${repositoryGroupCurrent}`, sidebarRowSurface('var(--sidebar-selected)'))

export const repositoryGroupToggle = style({
  'display': 'flex',
  'alignItems': 'center',
  // A button centers its content otherwise.
  'justifyContent': 'flex-start',
  'gap': 'var(--space-1)',
  'flex': 1,
  'minWidth': 0,
  'minHeight': 0,
  'alignSelf': 'stretch',
  'padding': 0,
  'background': 'transparent',
  'border': 'none',
  'color': 'inherit',
  'textAlign': 'start',
  'cursor': 'pointer',
  ':focus-visible': { outline: '2px solid var(--sidebar-focus)', outlineOffset: '-2px' },
})

export const repositoryGroupName = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
})

globalStyle(`${repositoryGroup} > .badge`, {
  minWidth: iconSize.container.md,
  textAlign: 'center',
  flexShrink: 0,
})

export const groupButton = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'gap': 'var(--space-1)',
  'flexShrink': 0,
  'padding': '1px var(--space-1)',
  'minWidth': '26px',
  'minHeight': '22px',
  'fontSize': 'var(--text-8)',
  'whiteSpace': 'nowrap',
  '@media': {
    '(pointer: coarse)': { minWidth: '32px', minHeight: '32px' },
  },
})

// The header also holds the update count, locator, menu and disclosure arrow.
const wideHeader = `${headerContainer} (min-width: 400px)`

export const createButton = style({
  'minWidth': iconSize.container.md,
  'minHeight': iconSize.container.md,
  'gap': 'var(--space-1)',
  'whiteSpace': 'nowrap',
  '@media': {
    '(pointer: coarse)': { minWidth: iconSize.container.xl, minHeight: iconSize.container.xl },
  },
  '@container': {
    [wideHeader]: { paddingInline: 'var(--space-1)', fontSize: 'var(--text-8)' },
  },
})

export const createButtonLabel = style({
  'display': 'none',
  'lineHeight': 'var(--leading-normal)',
  '@container': { [wideHeader]: { display: 'inline' } },
})

globalStyle(`${collapsibleTrigger}:has(${createButton})`, {
  containerType: 'inline-size',
  containerName: headerContainer,
})

const narrowHeader = `${headerContainer} (max-width: 249px)`
globalStyle(sidebarHeaderActions, {
  '@container': { [narrowHeader]: { gap: 0 } },
})

// Keep the title readable when the update count adds a fifth button.
globalStyle(`${sidebarHeaderActions}:has(${bell}) ${iconButton}:not(${bell})`, {
  '@media': {
    '(pointer: fine)': {
      '@container': { [narrowHeader]: { width: iconSize.container.sm, minWidth: iconSize.container.sm } },
    },
  },
})
globalStyle(`${sidebarHeaderActions} ${bell}`, {
  '@container': { [narrowHeader]: { paddingInline: '2px', gap: '2px' } },
})
globalStyle(`${bell} .badge`, {
  '@container': { [narrowHeader]: { padding: 0, minWidth: 0, background: 'none' } },
})

/** The review notice lines up with the pinned heading. */
export const reviewDebtRow = style({
  position: 'relative',
  margin: 'var(--space-1) var(--space-2)',
})

export const reviewDebt = style([warningBanner, {
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'gap': 'var(--space-1)',
  'width': '100%',
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-normal)',
  'textAlign': 'start',
  'whiteSpace': 'normal',
  'cursor': 'pointer',
  ':hover': { backgroundColor: 'color-mix(in srgb, var(--warning-text) 10%, var(--lm-warning-subtle))' },
  ':focus-visible': { outline: '2px solid var(--sidebar-focus)', outlineOffset: '1px' },
}])

/** The tabs in the place of a title, in a menu. They have no colour of their own, because the selected entry has another background. */
export const unavailableInMenu = style({ opacity: 0.7 })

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
  WebkitBackdropFilter: 'none',
  backdropFilter: 'none',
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

export const archiveStatus = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-4)',
  fontSize: 'var(--text-7)',
  color: 'var(--sidebar-meta)',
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

globalStyle(`${workspaceItem} > ${childDisclosure}[aria-hidden="true"]`, {
  pointerEvents: 'none',
})

globalStyle(`${itemActive} > button${childDisclosure} svg`, {
  color: 'var(--sidebar-icon)',
  strokeWidth: 3,
})

export const itemHint = style({
  color: 'var(--sidebar-meta)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

/** A run that needs the user. */
export const automationWarning = style({ color: 'var(--warning-text)' })

export const rowSpinner = style({ display: 'inline-flex' })

// Center the count over the menu button. Wider badges grow toward the title.
globalStyle(`${rowBadges} > ${itemHint}:last-child`, {
  minWidth: iconSize.container.md,
  textAlign: 'center',
})

export const retryPinButton = style({
  fontSize: 'var(--text-8)',
  padding: '1px var(--space-2)',
  minHeight: '22px',
  lineHeight: 1.3,
  flexShrink: 0,
})

// A static cue also works with reduced motion. The current check survives it.
globalStyle(`${item}[data-located="true"], ${leafNode}[data-located="true"]`, {
  ...sidebarRowSurface('color-mix(in srgb, var(--primary) 16%, var(--card))'),
  boxShadow: 'inset 0 0 0 1.5px var(--primary)',
  scrollMarginBlock: 'var(--space-2)',
})

globalStyle(`${repositoryGroup}`, {
  '@media': {
    '(pointer: coarse)': { minHeight: '36px' },
  },
})

export const sortHint = style({
  'padding': 'var(--space-1) 9px var(--space-2)',
  'maxWidth': '30ch',
  'fontSize': 'var(--text-8)',
  'lineHeight': 1.45,
  'letterSpacing': 'var(--tracking-chrome)',
  'color': 'var(--muted-foreground)',
  'whiteSpace': 'normal',
  '@media': {
    '(pointer: coarse)': {
      padding: 'var(--space-1) var(--space-3) var(--space-2)',
      fontSize: 'var(--text-chrome)',
    },
  },
})

const withGrip = `:is(${workspaceItem}, ${placeRow}, ${leafNode}):has(> [data-drag-handle])`

globalStyle(withGrip, {
  '@media': {
    'not (any-pointer: fine)': { paddingRight: `calc(${sidebarActionRight} + 36px + var(--space-1))` },
  },
})
globalStyle(`${withGrip} > ${sidebarActions}`, {
  '@media': {
    'not (any-pointer: fine)': { position: 'static', marginLeft: 'auto', flexShrink: 0 },
  },
})

globalStyle(`${withGrip} > ${sidebarActions}:not(:has(${primaryAction}, ${actionSlotResting}))`, {
  '@media': {
    'not (any-pointer: fine)': { display: 'contents' },
  },
})
globalStyle(`${withGrip} > ${rowBadges}:not(:empty) + ${sidebarActions}`, {
  '@media': {
    'not (any-pointer: fine)': { marginLeft: 0 },
  },
})
