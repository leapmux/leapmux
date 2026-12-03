import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const dialog = style({
  'width': 'min(520px, 92vw)',
  'minWidth': '460px',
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
  gap: 'var(--space-3)',
  paddingBlock: 'var(--space-1)',
})

export const contextBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
})

export const contextRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const contextLabel = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const contextValue = style({
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const remoteNoticeBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
})

export const remoteNoticeHeader = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--muted-foreground)',
})

export const remoteNoticeBody = style({
  margin: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
  maxHeight: '10rem',
  overflowY: 'auto',
})

export const fieldGroup = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const fieldLabel = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  wordBreak: 'break-word',
})

export const secretInputRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const secretInput = style({
  flex: 1,
  minWidth: 0,
  margin: 0,
})

export const revealButton = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    width: '2.25rem',
    height: '2.25rem',
    flexShrink: 0,
    borderRadius: 'var(--radius-medium)',
    border: '1px solid var(--border)',
    backgroundColor: 'var(--card)',
    color: 'var(--muted-foreground)',
    cursor: 'pointer',
    selectors: {
      '&:hover:not(:disabled)': {
        color: 'var(--foreground)',
        borderColor: 'var(--muted-foreground)',
      },
      '&:disabled': {
        opacity: 0.6,
        cursor: 'default',
      },
    },
  },
])

export const helperNote = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const touchBody = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-3)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
})

export const touchText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})
