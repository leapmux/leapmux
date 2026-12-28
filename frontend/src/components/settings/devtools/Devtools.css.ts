import { globalStyle, style } from '@vanilla-extract/css'
import { compactTextSize } from '~/styles/tokens'
import { compactFleetQuery, fleetTable } from '../fleetTable.css'

export {
  detailHeader,
  detailHeaderMain,
  detailPanel,
  detailSection,
  detailTitle,
  emptyCard,
  fleetTable,
  header,
  machineButton,
  machineIcon,
  machineLabel,
  machineMeta,
  metadata,
  mutedState,
  panel,
  sectionHeading,
  subtitle,
  tableCell,
  tableHeadCell,
  tableRow,
  tableRowSelected,
  tableWrap,
} from '../fleetTable.css'

export const capabilityCol = style({
  width: '34%',
})

export const tableHeadSub = style({
  display: 'block',
  fontWeight: 400,
  fontSize: compactTextSize,
  color: 'var(--muted-foreground)',
  marginTop: '2px',
})

export const switchCell = style({
  flexWrap: 'wrap',
  maxWidth: '100%',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const noteBadge = style({
  border: 'none',
  cursor: 'pointer',
})

export const footerRow = style({
  background: 'var(--muted)',
  borderBlockStart: '1px solid var(--border)',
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

globalStyle(`${fleetTable} ${switchCell}`, {
  '@container': {
    [compactFleetQuery]: { display: 'flex' },
  },
})
globalStyle(`${fleetTable} ${mobileLabel}`, {
  '@container': {
    [compactFleetQuery]: { display: 'inline', flex: 1, fontWeight: 500 },
  },
})
globalStyle(`${footerRow} td:empty`, {
  '@container': {
    [compactFleetQuery]: { display: 'none' },
  },
})
globalStyle(`${switchCell} button.outline`, {
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
})
