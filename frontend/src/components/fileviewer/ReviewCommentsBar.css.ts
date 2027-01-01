import { style } from '@vanilla-extract/css'

export const bar = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-7)',
})

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
})

export const summary = style({
  flex: 1,
  minWidth: 0,
  color: 'var(--muted-foreground)',
})

export const controls = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginLeft: 'auto',
})

export const toggle = style({
  selectors: {
    '&[aria-pressed="true"]': {
      backgroundColor: 'var(--accent)',
      color: 'var(--accent-foreground)',
    },
  },
})

export const draftsButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
})

export const hiddenCards = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  color: 'var(--muted-foreground)',
})
