import { style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { controlReset, fieldTrigger } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const dialog = style({
  'width': 'min(560px, 92vw)',
  'minWidth': '560px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      width: 'auto',
      minWidth: 'unset',
    },
  },
})

export const form = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
  gap: 'var(--space-3)',
  paddingBlock: 'var(--space-1)',
})

export const helperText = style({
  marginTop: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const gatewayTrigger = style([
  controlReset,
  fieldTrigger,
  {
    boxSizing: 'border-box',
    width: '100%',
    justifyContent: 'space-between',
    gap: 'var(--space-2)',
    padding: 'var(--space-2) var(--space-3)',
    cursor: 'pointer',
    textAlign: 'left',
    selectors: {
      '&:hover:not(:disabled)': {
        borderColor: 'var(--muted-foreground)',
      },
      '&:disabled': {
        cursor: 'default',
        opacity: 0.6,
      },
    },
  },
])

export const gatewayTriggerLabel = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const gatewayMenu = style({
  minWidth: '16rem',
  padding: 'var(--space-1)',
  boxShadow: 'var(--shadow-medium)',
})

export const discoverySection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const discoveryHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const discoveryTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const discoveryControls = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const discoveryFilter = style({
  width: '160px',
  fontSize: 'var(--text-8)',
  padding: 'var(--space-1) var(--space-2)',
})

export const discoveryList = style({
  display: 'flex',
  flexDirection: 'column',
  maxHeight: '148px',
  overflowY: 'auto',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
})

export const discoveryItem = style([
  controlReset,
  {
    boxSizing: 'border-box',
    width: '100%',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 'var(--space-2)',
    padding: 'var(--space-2) var(--space-3)',
    cursor: 'pointer',
    fontSize: 'var(--text-7)',
    color: 'var(--foreground)',
    textAlign: 'left',
    borderBottom: '1px solid var(--border)',
    selectors: {
      '&:last-child': {
        borderBottom: 'none',
      },
      '&:hover': {
        backgroundColor: 'var(--muted)',
      },
      '&:focus-visible': {
        outline: `${DESIGN_TOKENS.focus.inputHaloWidthPx}px solid var(--ring)`,
        outlineOffset: '-2px',
      },
    },
  },
])

export const discoveryItemSelected = style({
  backgroundColor: 'var(--accent)',
  color: 'var(--accent-foreground)',
})

export const discoveryAlias = style({
  fontWeight: 'var(--font-medium)',
  whiteSpace: 'nowrap',
})

export const discoveryMeta = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const savedBadge = style({
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-sans)',
})

export const discoveryEmpty = style({
  padding: 'var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const alertRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
})

export const footerLeft = style({
  marginRight: 'auto',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const srOnly = style({
  position: 'absolute',
  width: '1px',
  height: '1px',
  padding: 0,
  margin: '-1px',
  overflow: 'hidden',
  clip: 'rect(0, 0, 0, 0)',
  whiteSpace: 'nowrap',
  border: 0,
})

export const advancedToggle = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    cursor: 'pointer',
    fontSize: 'var(--text-7)',
    fontWeight: 'var(--font-medium)',
    color: 'var(--muted-foreground)',
    alignSelf: 'flex-start',
    padding: 'var(--space-1) 0',
    borderRadius: 'var(--radius-small)',
    selectors: {
      '&:hover': {
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: `${DESIGN_TOKENS.focus.inputHaloWidthPx}px solid var(--ring)`,
        outlineOffset: '2px',
      },
    },
  },
])

export const chevron = style({
  transition: 'transform var(--transition-fast)',
})

export const chevronOpen = style({
  transform: 'rotate(90deg)',
})

export const advancedPanel = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
})

export const twoColumn = style({
  'display': 'grid',
  'gridTemplateColumns': '1fr 120px',
  'gap': 'var(--space-3)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridTemplateColumns: '1fr',
    },
  },
})

export const checkboxRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  cursor: 'pointer',
})

export const checkboxNote = style({
  display: 'block',
  fontSize: 'var(--text-8)',
  color: 'var(--warning-text)',
  marginTop: 'var(--space-1)',
})

export const testSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const testActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const testSuccess = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--lm-success-subtle)',
  border: '1px solid var(--success)',
  color: 'var(--success-text)',
  fontSize: 'var(--text-7)',
})

export const testSuccessHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontWeight: 'var(--font-medium)',
})

export const testAgents = style({
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const parkedReadyBadge = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--success-text)',
})

export const agentHintBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const agentHintCode = style({
  margin: 0,
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  overflowX: 'auto',
})

export const agentHintActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const progressBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
})

export const progressHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const progressTrack = style({
  width: '100%',
  height: '6px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  overflow: 'hidden',
})

export const progressFill = style({
  height: '100%',
  backgroundColor: 'var(--primary)',
  transition: 'width var(--transition-fast)',
})
