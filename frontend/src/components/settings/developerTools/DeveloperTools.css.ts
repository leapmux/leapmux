import { globalStyle, style } from '@vanilla-extract/css'
import { fieldTrigger, fieldTriggerChevron, overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const panel = style({
  display: 'grid',
  gap: 'var(--space-4)',
  minWidth: 0,
  maxWidth: '100%',
  overflowWrap: 'anywhere',
  color: 'var(--foreground)',
})

export const machineBar = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const machineBarHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const machineIdentity = style({
  display: 'inline-flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
})

export const machineIdentityTrigger = style([
  fieldTrigger,
  {
    gap: 'var(--space-2)',
    padding: 'var(--space-1) var(--space-2)',
    minWidth: 0,
    maxWidth: '100%',
    cursor: 'pointer',
    whiteSpace: 'normal',
    textAlign: 'start',
  },
])

export const machineChevron = fieldTriggerChevron

export const machineActions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const machineMultiList = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
  paddingBlockStart: 'var(--space-2)',
  borderBlockStart: '1px solid var(--border)',
})

export const calloutCard = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-3)',
  border: '1px solid var(--primary-border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--primary-subtle)',
  fontSize: 'var(--text-7)',
})

export const section = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const sectionHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const sectionTitleGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const sectionTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-bold)',
  lineHeight: 1.4,
})

export const sectionHelp = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const subHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  marginBlockStart: 'var(--space-1)',
})

export const overlineLabel = style({
  ...overlineProperties,
  margin: 0,
})

export const quietLinkButton = style({
  padding: '0 var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'normal',
})

export const listCard = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  minWidth: 0,
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
  overflow: 'hidden',
})

export const listRow = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-3)',
  selectors: {
    '& + &': {
      borderBlockStart: '1px solid var(--border)',
    },
  },
})

export const listRowHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const choiceGrid = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(auto-fit, minmax(180px, 1fr))',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const choiceCard = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
  cursor: 'pointer',
})

export const choiceCardActive = style({
  borderColor: 'var(--primary-border)',
  background: 'var(--primary-subtle)',
})

export const choiceCardBody = style({
  display: 'grid',
  gap: '2px',
  minWidth: 0,
  flex: 1,
})

export const choice = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  cursor: 'pointer',
})

// Oat draws the checked mark. Mixed needs its own mark.
globalStyle(`${choice} input[type="checkbox"]:indeterminate, ${choiceCard} input[type="checkbox"]:indeterminate`, {
  backgroundColor: 'var(--primary)',
  borderColor: 'var(--primary)',
})
globalStyle(`${choice} input[type="checkbox"]:indeterminate::after, ${choiceCard} input[type="checkbox"]:indeterminate::after`, {
  content: '""',
  position: 'absolute',
  insetBlockStart: '50%',
  insetInline: '20%',
  blockSize: '2px',
  transform: 'translateY(-50%)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--primary-foreground)',
})

export const switchRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const switchMeta = style({
  display: 'grid',
  gap: '2px',
  minWidth: 0,
  flex: 1,
})

export const inlineCheckRow = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const detailsPanel = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
  paddingBlockStart: 'var(--space-2)',
  borderBlockStart: '1px solid var(--border)',
})

export const fileRow = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-1)',
  minWidth: 0,
  paddingBlock: 'var(--space-1)',
  selectors: {
    '& + &': {
      borderBlockStart: '1px solid var(--border)',
      paddingBlockStart: 'var(--space-2)',
    },
  },
})

export const fileRowHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const monoPath = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
  minWidth: 0,
})

export const metadata = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-normal)',
  margin: 0,
})

export const profileList = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
  marginBlockStart: 'var(--space-1)',
  paddingInlineStart: 'var(--space-4)',
})

export const actions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const inlineAction = style({
  alignSelf: 'flex-start',
  whiteSpace: 'normal',
})

export const diffBox = style({
  display: 'grid',
  minWidth: 0,
  maxWidth: '100%',
  overflowX: 'auto',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--muted)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
})

export const diffLine = style({
  display: 'block',
  padding: '0 var(--space-2)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const diffAdd = style({
  background: 'var(--lm-success-subtle)',
  color: 'var(--success-text)',
})

export const diffRemove = style({
  background: 'var(--lm-danger-subtle)',
  color: 'var(--danger-text)',
})

export const diffMeta = style({
  color: 'var(--muted-foreground)',
})

export const commandBox = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--muted)',
})

export const commandCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
  minWidth: 0,
  flex: 1,
})

export const stickyBar = style({
  position: 'sticky',
  bottom: 0,
  zIndex: 1,
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--primary-border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--background)',
  boxShadow: 'var(--shadow-medium)',
})

export const dialogBody = style({
  display: 'grid',
  gap: 'var(--space-3)',
  minWidth: 0,
  maxWidth: '100%',
  overflowWrap: 'anywhere',
})

export const changeCard = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const resultHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-medium)',
  minWidth: 0,
})

export const technicalDetails = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  minWidth: 0,
})

export const warningDot = style({
  width: '6px',
  height: '6px',
  borderRadius: '50%',
  background: 'var(--warning)',
  flexShrink: 0,
})

export const statusDotWarning = style({
  background: 'var(--warning)',
})

export const focusHeading = style({
  justifySelf: 'start',
  maxWidth: '100%',
  margin: 0,
  fontSize: 'var(--text-6)',
  lineHeight: 1.4,
})

export const summaryTrigger = style({
  cursor: 'pointer',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
})
