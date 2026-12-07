import { style } from '@vanilla-extract/css'
import { compactTextSize } from '~/styles/tokens'

export const panel = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
  minWidth: 0,
})

export const header = style({
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const headerText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const title = style({
  margin: 0,
  fontSize: 'var(--text-4)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const subtitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const tableWrap = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  overflow: 'hidden',
  background: 'var(--card)',
})

export const fleetTable = style({
  width: '100%',
  borderCollapse: 'collapse',
  fontSize: 'var(--text-7)',
})

export const tableHeadCell = style({
  textAlign: 'left',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
  borderBlockEnd: '1px solid var(--border)',
  background: 'var(--muted)',
  verticalAlign: 'top',
})

export const tableHeadSub = style({
  display: 'block',
  fontWeight: 400,
  fontSize: compactTextSize,
  color: 'var(--muted-foreground)',
  marginTop: '2px',
})

export const tableRow = style({
  'borderBlockEnd': '1px solid var(--border)',
  ':last-child': {
    borderBlockEnd: 'none',
  },
})

export const tableRowSelected = style({
  background: 'var(--primary-subtle)',
})

export const tableCell = style({
  padding: 'var(--space-2) var(--space-3)',
  verticalAlign: 'middle',
})

export const machineButton = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'background': 'transparent',
  'border': 'none',
  'padding': 0,
  'margin': 0,
  'color': 'var(--foreground)',
  'fontWeight': 500,
  'fontSize': 'var(--text-7)',
  'cursor': 'pointer',
  'textAlign': 'left',
  ':hover': {
    color: 'var(--primary)',
  },
})

export const machineMeta = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginTop: '2px',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const switchCell = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const switchButton = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  width: '36px',
  height: '20px',
  padding: '2px',
  borderRadius: '9999px',
  border: '1px solid var(--border)',
  background: 'var(--muted)',
  cursor: 'pointer',
  transition: 'background-color 120ms ease, border-color 120ms ease',
  flexShrink: 0,
  selectors: {
    '&[aria-checked="true"]': {
      background: 'var(--primary)',
      borderColor: 'var(--primary)',
    },
    '&:disabled': {
      opacity: 0.55,
      cursor: 'not-allowed',
    },
  },
})

export const switchThumb = style({
  display: 'block',
  width: '14px',
  height: '14px',
  borderRadius: '9999px',
  background: 'var(--background)',
  transform: 'translateX(0)',
  transition: 'transform 120ms ease',
  selectors: {
    [`${switchButton}[aria-checked="true"] &`]: {
      transform: 'translateX(16px)',
    },
  },
})

export const okBadge = style({
  color: 'var(--success)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
})

export const noteBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  background: 'color-mix(in srgb, var(--warning) 14%, transparent)',
  color: 'var(--warning-text)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  whiteSpace: 'nowrap',
})

export const mutedState = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const footerRow = style({
  background: 'var(--muted)',
  borderBlockStart: '1px solid var(--border)',
})

export const detailPanel = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const detailHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const detailHeaderMain = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const detailTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const detailSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const sectionHeading = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  textTransform: 'uppercase',
  letterSpacing: '0.04em',
  color: 'var(--muted-foreground)',
})

export const shellRow = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
})

export const shellRowTop = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const shellMeta = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const noteCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
})

export const noteHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const noteActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const emptyCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  padding: 'var(--space-4)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const metadata = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  wordBreak: 'break-all',
})

export const commandBox = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--muted)',
  minWidth: 0,
})

export const commandCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  overflowX: 'auto',
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-all',
  minWidth: 0,
})

export const diffBox = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
  overflowX: 'auto',
  maxHeight: '280px',
})

export const diffLine = style({
  display: 'block',
  whiteSpace: 'pre',
})

export const diffMeta = style({
  color: 'var(--muted-foreground)',
})

export const diffAdd = style({
  color: 'var(--success)',
})

export const diffRemove = style({
  color: 'var(--danger)',
})
