import { style } from '@vanilla-extract/css'

export const transcript = style({
  flex: '1 1 0',
  minHeight: 0,
})

export const controls = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-2)',
})
