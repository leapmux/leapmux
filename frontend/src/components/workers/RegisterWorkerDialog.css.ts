import { style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { breakpoints } from '~/styles/tokens'

// Keep the dialog wide enough for long registration commands and a single-row
// footer (Connect over SSH / Send email / Cancel).
export const dialog = style({
  'width': 'min(600px, 92vw)',
  'minWidth': '560px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      width: 'auto',
      minWidth: 'unset',
    },
  },
})

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
})

export const intro = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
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

export const shellRow = style({
  display: 'flex',
  alignItems: 'center',
})

export const steps = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
})

export const step = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const stepHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
})

export const stepTitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const copyButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const copyButtonCopied = style({
  color: 'var(--success-text)',
  borderColor: 'var(--success)',
})

export const command = style({
  margin: 0,
  backgroundColor: 'var(--muted)',
  border: '1px solid var(--border)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
  overflowX: 'auto',
  userSelect: 'all',
})

export const approval = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const codeInput = style({
  width: '12ch',
  fontFamily: 'var(--font-mono)',
  textTransform: 'uppercase',
})

/** The error of a lookup, with the button that tries it again at its end. */
export const failedLookup = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
})

export const approvalRequest = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const approvalActions = style({
  display: 'flex',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
})

export const footer = style([
  actionsFooter,
  { alignItems: 'center' },
])

export const connectSshLink = style({
  marginRight: 'auto',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const emailButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const continueSshButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const notice = style({
  margin: 0,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--success-text)',
})
