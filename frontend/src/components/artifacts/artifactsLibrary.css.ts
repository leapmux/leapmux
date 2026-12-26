import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { sidebarActionRight, sidebarRowInsetRight, sidebarRowSurface } from '~/styles/tokens'

export const libraryRoot = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  background: 'var(--background)',
})

export const libraryHeader = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const libraryControls = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const librarySearchInput = style({
  height: '28px',
  minWidth: '12rem',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const libraryCheckboxLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  userSelect: 'none',
})

export const libraryBatchBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-3)',
  backgroundColor: 'var(--accent)',
  borderBottom: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const libraryBody = style({
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  padding: 'var(--space-2) var(--space-3)',
})

export const libraryTable = style({
  width: '100%',
  borderCollapse: 'collapse',
  fontSize: 'var(--text-8)',
})

export const libraryTh = style({
  textAlign: 'left',
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
  fontWeight: 600,
  whiteSpace: 'nowrap',
})

export const libraryTd = style({
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  verticalAlign: 'middle',
})

// Without a cap the automatic table uses the entire unbroken Worker label
// as its minimum width. Let the header and available space size the column.
export const libraryWorkerCell = style([
  libraryTd,
  { maxWidth: 0 },
])

export const libraryNumeric = style({
  whiteSpace: 'nowrap',
  fontVariantNumeric: 'tabular-nums',
})

export const libraryTime = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const libraryRow = style({
  selectors: {
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
    '&:hover': {
      backgroundColor: 'var(--faint)',
    },
  },
})

/** The children of a group sit on a tint, so that the group reads as one block. */
export const libraryChildRow = style({
  backgroundColor: 'color-mix(in srgb, var(--faint) 50%, var(--background))',
})

export const libraryTitleCell = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const libraryEntryIcon = style({
  color: 'var(--muted-foreground)',
})

export const libraryNote = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  color: 'var(--muted-foreground)',
})

export const libraryMobileCardTitle = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const libraryMobileChildren = style({
  margin: 'var(--space-1) calc(-1 * var(--space-2)) calc(-1 * var(--space-2))',
  padding: 'var(--space-1) var(--space-2)',
  listStyle: 'none',
  borderTop: '1px solid var(--border)',
  borderRadius: '0 0 var(--radius-large) var(--radius-large)',
  backgroundColor: 'var(--background)',
})

export const libraryMobileChild = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  margin: 0,
  minHeight: '36px',
  selectors: {
    '& + &': {
      borderTop: '1px solid var(--border)',
    },
  },
})

export const libraryMobileChildMain = style([
  controlReset,
  {
    'display': 'flex',
    'flex': '1 1 auto',
    'alignItems': 'center',
    'gap': 'var(--space-2)',
    'minWidth': 0,
    'minHeight': '36px',
    'fontSize': 'var(--text-7)',
    'color': 'var(--foreground)',
    'textAlign': 'left',
    'overflowWrap': 'anywhere',
    'cursor': 'pointer',
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
      borderRadius: 'var(--radius-small)',
    },
  },
])

export const libraryMobileList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const libraryMobileCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-large)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const libraryRowSelected = style({
  backgroundColor: 'var(--accent)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
  },
})

export const librarySelection = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginInlineStart: 'auto',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const libraryMobileCardHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const libraryMobileCardMeta = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const libraryStatus = style({
  marginLeft: 'var(--space-1)',
})

export const libraryWorkerLabel = style({
  ':focus-visible': {
    outline: '2px solid var(--ring)',
    outlineOffset: '1px',
  },
})

export const libraryWorkerBadge = style({
  minHeight: '18px',
  minWidth: 0,
  maxWidth: '100%',
  flexShrink: 1,
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
})

export const previewDialogBody = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: '60vh',
  height: '75vh',
  minWidth: 0,
  overflow: 'hidden',
})

export const libraryTitleButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'fontSize': 'var(--text-7)',
    'fontWeight': 500,
    'color': 'var(--foreground)',
    'textAlign': 'left',
    'cursor': 'pointer',
    ':hover': {
      color: 'var(--primary)',
      textDecoration: 'underline',
      textUnderlineOffset: '2px',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
      borderRadius: 'var(--radius-small)',
    },
  },
])

export const libraryRowActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
})

/** The actions of a group card, whose labeled buttons can need a second line. */
export const libraryCardActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const libraryEmptyState = style({
  padding: 'var(--space-6) var(--space-4)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})

export const libraryPartialNotice = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  marginBottom: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const libraryFooter = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-3) 0',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

// Compact sidebar section styles
export const sectionRoot = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
})

export const sectionFilters = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  flexShrink: 0,
})

export const sectionFilterRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const sectionSearchInput = style({
  flex: 1,
  minWidth: 0,
  height: '24px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const sectionList = style({
  flex: 1,
  minHeight: 0,
  overflowY: 'auto',
  padding: `var(--space-1) ${sidebarRowInsetRight} var(--space-1) var(--overlay-inset)`,
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
})

export const sectionRow = style({
  'position': 'relative',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'padding': `var(--space-1) ${sidebarActionRight} var(--space-1) var(--space-2)`,
  'borderRadius': 'var(--radius-pill)',
  'minWidth': 0,
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('var(--sidebar-hover)'),
      },
    },
  },
})

export const sectionRowIcon = style({
  color: 'var(--sidebar-meta)',
})

export const sectionRowText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  flex: 1,
  minWidth: 0,
})

export const sectionRowMain = style([
  controlReset,
  {
    'display': 'flex',
    'alignItems': 'center',
    'gap': 'var(--space-2)',
    'flex': 1,
    'minWidth': 0,
    'textAlign': 'left',
    'cursor': 'pointer',
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
      borderRadius: 'var(--radius-small)',
    },
  },
])

export const sectionRowTitle = style({
  fontSize: 'var(--text-chrome)',
  letterSpacing: 'var(--tracking-chrome)',
  fontWeight: 'var(--font-normal)',
  color: 'var(--sidebar-text)',
})

export const sectionRowTitleRow = style({
  width: '100%',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

// The library uses the catalog background. Sidebar rows sit on the card surface.
export const catalogRowActive = style({
  'backgroundColor': 'var(--secondary)',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': {
          backgroundColor: 'var(--muted)',
        },
      },
    },
  },
})

export const libraryRowActive = catalogRowActive
export const sectionRowActive = style({
  ...sidebarRowSurface('var(--sidebar-selected)'),
  '@media': {
    '(hover: hover)': {
      ':hover': sidebarRowSurface('var(--sidebar-selected-hover)'),
    },
  },
})

// Declared after `sectionRowActive` and `sectionRow` with matching `:hover`
// so locating a row keeps its highlight even while the pointer rests on it.
// Mix against the sidebar surface to keep the highlight opaque.
export const sectionRowLocated = style({
  ...sidebarRowSurface('color-mix(in srgb, var(--primary) 16%, var(--card))'),
  'boxShadow': 'inset 0 0 0 1.5px var(--primary)',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('color-mix(in srgb, var(--primary) 16%, var(--card))'),
      },
    },
  },
})

export const sectionRowWorkerBadge = style({
  flexShrink: 1,
  minWidth: 0,
  maxWidth: '40%',
})

export const sectionRowMeta = style({
  fontSize: 'var(--text-8)',
  color: 'var(--sidebar-meta)',
  fontVariantNumeric: 'tabular-nums',
})
