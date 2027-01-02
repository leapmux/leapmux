import { globalStyle, style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

const phone = `(max-width: ${breakpoints.sm - 1}px)`

export const runsDialog = style({})
globalStyle(`dialog.${runsDialog}`, { width: 'min(48rem, 94vw)' })

export const settingDialog = style({})
globalStyle(`dialog.${settingDialog}`, { width: 'min(30rem, 92vw)' })

export const subheader = style({
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
  marginBlockEnd: 'var(--space-3)',
})

export const subheaderMeta = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: '1 1 240px',
})

export const schedule = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  gap: 'var(--space-1) var(--space-3)',
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

globalStyle(`${schedule} dt`, { color: 'var(--muted-foreground)', fontWeight: 'var(--font-normal)' })
globalStyle(`${schedule} dd`, { margin: 0 })

export const subheaderDetails = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const headerActions = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'flexWrap': 'wrap',
  'flexShrink': 0,
  '@media': {
    [phone]: { width: '100%' },
  },
})

export const bannerStack = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginBlockEnd: 'var(--space-3)',
})

export const banner = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
  fontSize: 'var(--text-7)',
})

export const bannerRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flexWrap: 'wrap',
})

export const bannerTitle = style({
  fontWeight: 'var(--font-semibold)',
  flex: '1 1 auto',
  minWidth: 0,
})

export const bannerMeta = style({
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const bannerOutput = style({
  margin: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const bannerFooter = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const bannerHint = style({
  flex: '1 1 auto',
  fontSize: 'var(--text-8)',
})

export const section = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginBlockEnd: 'var(--space-3)',
})

export const sectionLabel = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--background)',
  minWidth: 0,
  selectors: {
    '&[aria-current="true"]': { backgroundColor: 'var(--muted)' },
  },
})

export const cardHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flexWrap: 'wrap',
})

export const cardTitle = style({
  fontWeight: 'var(--font-semibold)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const statusText = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const statusWarning = style([statusText, { color: 'var(--warning-text)' }])
export const statusDanger = style([statusText, { color: 'var(--danger-text)' }])

export const spacer = style({
  'flex': '1 1 0',
  'minWidth': 0,
  '@media': {
    [phone]: { display: 'none' },
  },
})

export const diffStat = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  display: 'inline-flex',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const diffAdded = style({ color: 'var(--success-text)' })
export const diffDeleted = style({ color: 'var(--danger-text)' })

export const commandLine = style({
  display: 'flex',
  gap: 'var(--space-2)',
  alignItems: 'center',
  flexWrap: 'wrap',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  minWidth: 0,
})

export const cardControls = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'flexShrink': 0,
  '@media': {
    [phone]: { width: '100%' },
  },
})

export const plainBody = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  lineHeight: 1.45,
})

export const detailLine = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

export const metaLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexWrap: 'wrap',
})

export const metaTime = style({
  color: 'var(--foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const outputBox = style({
  margin: 0,
  padding: 'var(--space-1) var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const outputClamped = style([outputBox, {
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 3,
  overflow: 'hidden',
}])

export const linkButton = style({
  alignSelf: 'flex-start',
  padding: 0,
  border: 0,
  background: 'transparent',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  cursor: 'pointer',
})

export const childrenSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  marginBlockStart: 'var(--space-1)',
})

export const childRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  minWidth: 0,
})

export const childTitle = style({
  color: 'var(--foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
})

export const childState = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const emptyBox = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-6) var(--space-4)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  textAlign: 'center',
})

export const emptyTitle = style({
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const emptyHint = style({
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const loadingBox = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  fontSize: 'var(--text-7)',
})

export const footerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
  marginBlockStart: 'var(--space-3)',
  paddingBlockStart: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
})

export const footerText = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flex: '1 1 220px',
})

export const showMoreWrap = style({
  display: 'flex',
  justifyContent: 'center',
  marginBlockStart: 'var(--space-2)',
})

export const settingBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const settingControls = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'flexWrap': 'wrap',
  '@media': {
    [phone]: { flexDirection: 'column', alignItems: 'stretch' },
  },
})

export const settingSelect = style({
  minWidth: '170px',
  margin: 0,
})

export const settingNumber = style({
  width: '96px',
  margin: 0,
})

export const settingHelp = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const settingWarning = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--warning-text)',
})

export const settingTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const iconPrimary = style({ color: 'var(--primary)', display: 'inline-flex', flexShrink: 0 })
export const iconSuccess = style({ color: 'var(--success-text)', display: 'inline-flex', flexShrink: 0 })
export const iconWarning = style({ color: 'var(--warning-text)', display: 'inline-flex', flexShrink: 0 })
export const iconDanger = style({ color: 'var(--danger-text)', display: 'inline-flex', flexShrink: 0 })
export const iconMuted = style({ color: 'var(--muted-foreground)', display: 'inline-flex', flexShrink: 0 })
