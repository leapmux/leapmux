import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'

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

export const librarySelect = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  height: '28px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  cursor: 'pointer',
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
    '&:hover': {
      backgroundColor: 'var(--faint)',
    },
  },
})

export const libraryRowSelected = style({
  backgroundColor: 'var(--accent)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
  },
})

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

const catalogPillBadgeBase = style({
  display: 'inline-flex',
  alignItems: 'center',
  borderRadius: 'var(--radius-full)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

const catalogStatusBadge = style([
  catalogPillBadgeBase,
  { whiteSpace: 'nowrap' },
])

export const libraryOpenBadge = style([
  catalogStatusBadge,
  {
    gap: 'var(--space-1)',
    height: '18px',
    padding: '0 6px',
    backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
    color: 'var(--primary)',
    fontWeight: 500,
    marginLeft: 'var(--space-1)',
  },
])

export const libraryWorkerLabel = style({
  ':focus-visible': {
    outline: '2px solid var(--ring)',
    outlineOffset: '1px',
  },
})

export const libraryWorkerBadge = style([
  catalogPillBadgeBase,
  {
    boxSizing: 'border-box',
    minHeight: '18px',
    minWidth: 0,
    maxWidth: '100%',
    flexShrink: 1,
    whiteSpace: 'normal',
    overflowWrap: 'anywhere',
    lineHeight: 1.25,
    padding: 'calc(var(--space-1) / 2) 6px',
    borderRadius: 'var(--radius-medium)',
    backgroundColor: 'var(--muted)',
    color: 'var(--muted-foreground)',
  },
])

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

export const libraryHiddenBadge = style([
  catalogStatusBadge,
  {
    height: '18px',
    padding: '0 6px',
    backgroundColor: 'var(--faint)',
    border: '1px solid var(--border)',
    color: 'var(--muted-foreground)',
    marginLeft: 'var(--space-1)',
  },
])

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
  padding: 'var(--space-1) 0',
  display: 'flex',
  flexDirection: 'column',
})

export const sectionRow = style({
  'position': 'relative',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'padding': 'var(--space-1) var(--space-2)',
  'minWidth': 0,
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': {
          backgroundColor: 'var(--card)',
        },
      },
    },
  },
})

export const sectionRowMain = style([
  controlReset,
  {
    'display': 'flex',
    'flexDirection': 'column',
    'gap': '1px',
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
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  color: 'var(--foreground)',
})

export const sectionRowTitleRow = style({
  width: '100%',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

// Declared after both `libraryMobileCard` and `sectionRow` so active fill wins
// at equal specificity across table rows, mobile cards, and sidebar rows.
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
export const sectionRowActive = catalogRowActive

// Declared after `catalogRowActive` and `sectionRow` with matching `:hover`
// so locating a row keeps its highlight even while the pointer rests on it.
// Mixed against `--card` (the sidebar surface) so the background stays opaque
// when `sidebarActions` inherits it to cover text under the floating trigger.
export const sectionRowLocated = style({
  'backgroundColor': 'color-mix(in srgb, var(--primary) 16%, var(--card))',
  'boxShadow': 'inset 0 0 0 1.5px var(--primary)',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': {
          backgroundColor: 'color-mix(in srgb, var(--primary) 16%, var(--card))',
        },
      },
    },
  },
})

export const sectionRowOpenBadge = style([
  catalogStatusBadge,
  {
    height: '16px',
    padding: '0 5px',
    backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
    color: 'var(--primary)',
    fontWeight: 600,
  },
])

export const sectionRowWorkerBadge = style([
  catalogPillBadgeBase,
  {
    display: 'inline-block',
    flexShrink: 1,
    minWidth: 0,
    maxWidth: '40%',
    lineHeight: '16px',
    height: '16px',
    padding: '0 5px',
    backgroundColor: 'var(--muted)',
    color: 'var(--muted-foreground)',
  },
])

export const sectionRowMeta = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})
