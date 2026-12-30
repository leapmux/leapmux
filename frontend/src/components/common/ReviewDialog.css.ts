import { style } from '@vanilla-extract/css'

export const dialog = style({ width: 'min(38rem, 90vw)' })

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})
