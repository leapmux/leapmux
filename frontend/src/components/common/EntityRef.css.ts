import { style } from '@vanilla-extract/css'

export const refRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  maxWidth: '100%',
})

export const iconPair = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '3px',
  flexShrink: 0,
})

export const label = style({
  minWidth: 0,
})
