import { style } from '@vanilla-extract/css'

export const option = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  columnGap: 'var(--space-2)',
  alignItems: 'baseline',
  marginBlockStart: 'var(--space-3)',
})

export const advice = style({
  gridColumn: 2,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const path = style({ gridColumn: 2, minWidth: 0 })

export const checking = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-3)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})
