import { style } from '@vanilla-extract/css'
import { fullWidthFieldTrigger } from '~/styles/shared.css'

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

export const trigger = fullWidthFieldTrigger

export const empty = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
