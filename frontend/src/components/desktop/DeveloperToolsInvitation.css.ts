import { style } from '@vanilla-extract/css'

export const banner = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  color: 'var(--foreground)',
  background: 'var(--card)',
  borderBlockEnd: '1px solid var(--border)',
})
