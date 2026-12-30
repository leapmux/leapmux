import { style } from '@vanilla-extract/css'

/** The three inline choice chips inside a role agent row. */
export const chips = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: 1,
  minWidth: 0,
})
