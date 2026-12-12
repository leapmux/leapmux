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
  justifyContent: 'flex-end',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const subtitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const tableWrap = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  containerType: 'inline-size',
  background: 'var(--card)',
})

export const fleetTable = style({
  width: '100%',
  minWidth: 0,
  tableLayout: 'fixed',
  borderCollapse: 'collapse',
  fontSize: 'var(--text-7)',
})

export const capabilityCol = style({
  width: '34%',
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
  overflowWrap: 'anywhere',
  whiteSpace: 'normal',
})

export const machineMeta = style({
  flexWrap: 'wrap',
  maxWidth: '100%',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginTop: '2px',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const switchCell = style({
  flexWrap: 'wrap',
  maxWidth: '100%',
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
  border: 'none',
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
  flexWrap: 'wrap',
  maxWidth: '100%',
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
})

export const detailHeaderMain = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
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

export const resultMessages = style({
  display: 'grid',
  gap: 'var(--space-1)',
  overflowWrap: 'anywhere',
})

export const resultError = style({
  color: 'var(--danger-text)',
})

export const resultWarning = style({
  color: 'var(--warning-text)',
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
  flexWrap: 'wrap',
  maxWidth: '100%',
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
  overflowX: 'auto',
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

export const mobileLabel = style({ display: 'none' })
export const pill = style({
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

globalStyle(`${panel} button`, {
  maxWidth: '100%',
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
  height: 'auto',
})
globalStyle(`${panel} button > span`, { minWidth: 0 })
globalStyle(`${panel} button:focus-visible, ${sectionHeading}:focus`, {
  outline: '2px solid var(--ring)',
  outlineOffset: '2px',
})
globalStyle(`${fleetTable} td`, { overflowWrap: 'anywhere', whiteSpace: 'normal' })

const compact = '(width < 40rem)'
for (const selector of ['tbody', 'tfoot', 'tr', 'td']) {
  globalStyle(`${fleetTable} ${selector}`, {
    '@container': {
      [compact]: { display: 'block', width: '100%' },
    },
  })
}
globalStyle(`${tableWrap} ${fleetTable}`, {
  '@container': {
    [compact]: { display: 'block' },
  },
})
globalStyle(`${fleetTable} thead, ${fleetTable} colgroup`, {
  '@container': {
    [compact]: { display: 'none' },
  },
})
globalStyle(`${fleetTable} ${switchCell}`, {
  '@container': {
    [compact]: { display: 'flex' },
  },
})
globalStyle(`${fleetTable} ${mobileLabel}`, {
  '@container': {
    [compact]: { display: 'inline', flex: 1, fontWeight: 500 },
  },
})
globalStyle(`${footerRow} td:empty`, {
  '@container': {
    [compact]: { display: 'none' },
  },
})

globalStyle(`${fleetTable} button > span > span[aria-hidden="true"]`, { display: 'none' })
globalStyle(`${switchCell} button.outline`, {
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
})
