import { style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { controlReset, overlineProperties } from '~/styles/shared.css'

export const container = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const lead = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  lineHeight: 1.5,
  color: 'var(--foreground)',
})

export const hint = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  lineHeight: 1.5,
  color: 'var(--muted-foreground)',
})

export const inlineCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  color: 'var(--foreground)',
})

export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  padding: 'var(--space-3) var(--space-4)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const cardHeader = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const actions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const statusRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const statusWarningDot = style({
  backgroundColor: 'var(--warning)',
})

export const statusConnectedDot = style({
  backgroundColor: 'var(--success)',
})

export const altRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-1)',
})

export const compactButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const iconButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const linkButton = style([
  controlReset,
  {
    color: 'var(--primary)',
    textDecoration: 'underline',
    cursor: 'pointer',
    font: 'inherit',
    borderRadius: 'var(--radius-small)',
    selectors: {
      '&:hover': {
        color: 'var(--primary-hover)',
      },
      '&:focus-visible': {
        outline: `${DESIGN_TOKENS.focus.inputHaloWidthPx}px solid var(--ring)`,
        outlineOffset: '2px',
      },
    },
  },
])

export const disclosure = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
})

export const disclosureToggle = style([
  controlReset,
  {
    boxSizing: 'border-box',
    width: '100%',
    display: 'flex',
    alignItems: 'center',
    gap: 'var(--space-2)',
    padding: 'var(--space-2) var(--space-3)',
    fontSize: 'var(--text-7)',
    fontWeight: 'var(--font-medium)',
    color: 'var(--foreground)',
    cursor: 'pointer',
    textAlign: 'left',
    selectors: {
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

export const disclosureBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
})

export const cliRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const command = style({
  flex: 1,
  minWidth: 0,
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  border: '1px solid var(--border)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
  overflowX: 'auto',
  userSelect: 'all',
})

export const copyButtonCopied = style({
  color: 'var(--success-text)',
  borderColor: 'var(--success)',
})

export const competingRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

/* Compact inline local-Worker offer shown inside Desktop RegisterWorkerDialog (Option 2A). */
export const localOffer = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-3)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const localOfferText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  flex: '1 1 240px',
  minWidth: 0,
})

export const localOfferTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const localOfferAction = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const dividerLabel = style({
  ...overlineProperties,
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  selectors: {
    '&::before': {
      content: '""',
      flex: 1,
      height: '1px',
      backgroundColor: 'var(--border)',
    },
    '&::after': {
      content: '""',
      flex: 1,
      height: '1px',
      backgroundColor: 'var(--border)',
    },
  },
})

export const onlineBanner = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  borderInlineStart: '3px solid var(--success)',
  backgroundColor: 'var(--lm-success-subtle)',
  color: 'var(--success-text)',
  fontSize: 'var(--text-7)',
})
