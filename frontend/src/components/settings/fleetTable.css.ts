import { globalStyle, style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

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

export const mutedState = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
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

export const detailSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const sectionHeading = style({
  ...overlineProperties,
  margin: 0,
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

export const mobileLabel = style({ display: 'none' })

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

export const compactFleetQuery = '(width < 40rem)'

for (const selector of ['tbody', 'tfoot', 'tr', 'td']) {
  globalStyle(`${fleetTable} ${selector}`, {
    '@container': {
      [compactFleetQuery]: { display: 'block', width: '100%' },
    },
  })
}
globalStyle(`${tableWrap} ${fleetTable}`, {
  '@container': {
    [compactFleetQuery]: { display: 'block' },
  },
})
globalStyle(`${fleetTable} thead, ${fleetTable} colgroup`, {
  '@container': {
    [compactFleetQuery]: { display: 'none' },
  },
})
globalStyle(`${fleetTable} ${mobileLabel}`, {
  '@container': {
    [compactFleetQuery]: {
      display: 'block',
      fontSize: 'var(--text-8)',
      color: 'var(--muted-foreground)',
      marginBottom: '2px',
    },
  },
})
