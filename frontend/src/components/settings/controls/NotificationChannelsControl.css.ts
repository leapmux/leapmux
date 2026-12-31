import { globalStyle, style } from '@vanilla-extract/css'
import { fieldTrigger } from '~/components/common/SelectMenu.css'

export const section = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  width: '100%',
  minWidth: 0,
})

export const toolbar = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  width: '100%',
})

export const workerField = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flex: '1 1 12rem',
  minWidth: 0,
})

export const workerLabel = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  whiteSpace: 'nowrap',
})

export const workerPicker = style({
  flex: '1 1 10rem',
  maxWidth: '16rem',
  minWidth: 0,
})

export const primaryAction = style({
  'marginInlineStart': 'auto',
  '@media': {
    '(max-width: 560px)': {
      marginInlineStart: 0,
    },
  },
})

export const cardList = style({
  display: 'flex',
  flexDirection: 'column',
  width: '100%',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  overflow: 'hidden',
})

export const row = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(0, 1fr) auto',
  'alignItems': 'center',
  'gap': 'var(--space-3)',
  'padding': 'var(--space-3)',
  'selectors': {
    '& + &': {
      borderTop: '1px solid var(--border)',
    },
  },
  '@media': {
    '(max-width: 560px)': {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const rowInfo = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const rowHeader = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const rowTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  minWidth: 0,
})

export const rowMeta = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const rowError = style({
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
  overflowWrap: 'anywhere',
})

export const rowActions = style({
  'display': 'flex',
  'flexWrap': 'wrap',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'justifyContent': 'flex-end',
  '@media': {
    '(max-width: 560px)': {
      justifyContent: 'flex-start',
    },
  },
})

export const badge = style({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '1px var(--space-2)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 1.4,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const badgeSuccess = style({
  backgroundColor: 'var(--lm-success-subtle)',
  color: 'var(--success-text)',
  borderColor: 'var(--border)',
})

export const badgeWarning = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
  borderColor: 'var(--border)',
})

export const badgeDanger = style({
  backgroundColor: 'var(--lm-danger-subtle)',
  color: 'var(--danger-text)',
  borderColor: 'var(--border)',
})

export const emptyState = style({
  padding: 'var(--space-3)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
})

export const dialog = style({
  width: 'min(40rem, calc(100vw - var(--space-6)))',
})

export const dialogFields = style({
  gap: 'var(--space-2)',
})

export const dialogSubtitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  lineHeight: 'var(--leading-normal)',
})

export const formGrid = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  'gap': 'var(--space-2) var(--space-3)',
  '@media': {
    '(max-width: 560px)': {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const field = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

// `field` owns the label-to-control gap, and `workerPicker` sits inline beside `primaryAction`.
// Remove `fieldTrigger`'s top margin so `SelectMenu` shares the exact vertical alignment and height
// of `PillGroup` and sibling buttons.
globalStyle(`${field} .${fieldTrigger}, ${workerPicker} .${fieldTrigger}`, {
  marginBlockStart: 0,
})

export const fieldFull = style({
  gridColumn: '1 / -1',
})

export const fieldLabel = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const fieldInput = style({
  width: '100%',
  margin: 0,
})

export const checksGroup = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const checksRow = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  'gap': 'var(--space-2) var(--space-4)',
  '@media': {
    '(max-width: 560px)': {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const checkLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  cursor: 'pointer',
  margin: 0,
})

globalStyle(`${checkLabel} code`, {
  fontSize: 'var(--text-8)',
  lineHeight: 1.2,
  padding: '1px var(--space-1)',
})

export const dialogFooter = style({
  justifyContent: 'space-between',
})

export const dialogFooterRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginInlineStart: 'auto',
})
