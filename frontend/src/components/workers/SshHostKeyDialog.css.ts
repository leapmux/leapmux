import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const dialog = style({
  'minWidth': '500px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      minWidth: 'unset',
    },
  },
})

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const dangerCallout = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--lm-danger-subtle)',
  border: '1px solid var(--danger)',
  color: 'var(--danger-text)',
  fontSize: 'var(--text-7)',
})

export const detailsList = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  gap: 'var(--space-1) var(--space-3)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
})

export const detailLabel = style({
  color: 'var(--muted-foreground)',
  fontWeight: 'var(--font-medium)',
  whiteSpace: 'nowrap',
})

export const detailValue = style({
  fontFamily: 'var(--font-mono)',
  wordBreak: 'break-all',
  color: 'var(--foreground)',
})

export const resetSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const command = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-7)',
  overflowX: 'auto',
  userSelect: 'all',
})
