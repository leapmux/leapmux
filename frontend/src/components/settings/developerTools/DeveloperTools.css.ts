import { globalStyle, style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'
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

export const subtitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const tableWrap = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  overflowX: 'auto',
  background: 'var(--card)',
})

export const fleetTable = style({
  width: '100%',
  minWidth: '500px',
  tableLayout: 'fixed',
  borderCollapse: 'collapse',
  fontSize: 'var(--text-7)',
})

export const capabilityCol = style({
  width: '172px',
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
  minWidth: 0,
})

export const machineButton = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'flex-start',
  'gap': 'var(--space-2)',
  'width': '100%',
  'minWidth': 0,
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

export const machineIcon = style({
  flexShrink: 0,
})

export const machineLabel = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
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

export const okBadge = style({
  color: 'var(--success-text)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
})

export const noteBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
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
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const detailTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const detailCloseButton = style({
  flexShrink: 0,
})

export const detailSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const sectionHeading = style({
  ...overlineProperties,
  margin: 0,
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

export const rowHeader = style({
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

export const diffSurface = style({
  minWidth: 0,
})

globalStyle(`${diffSurface} [data-file-diff]`, {
  maxHeight: '360px',
})

export const diffFallback = style({
  margin: 0,
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
  overflowX: 'auto',
  maxHeight: '360px',
})
