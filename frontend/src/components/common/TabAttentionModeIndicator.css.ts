import { style } from '@vanilla-extract/css'

export const indicator = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  color: 'var(--sidebar-meta, var(--muted-foreground))',
})
