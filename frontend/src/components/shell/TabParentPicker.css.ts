import { style } from '@vanilla-extract/css'

export const fields = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const field = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  gap: 'var(--space-1)',
})

export const label = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const trigger = style({
  alignItems: 'center',
  display: 'flex',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
})

export const menu = style({
  minWidth: 0,
  maxHeight: 'min(22rem, 45dvh)',
  overflowY: 'auto',
})

export const empty = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
