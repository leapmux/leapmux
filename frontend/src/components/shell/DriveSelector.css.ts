import { style } from '@vanilla-extract/css'
import { fieldTrigger } from '~/styles/shared.css'

export const trigger = style([
  fieldTrigger,
  {
    gap: 'var(--space-1)',
    // Never shrinks: the input beside it takes the slack instead, so a long path
    // cannot push the drive off the row.
    flexShrink: 0,
    padding: 'var(--space-1) var(--space-2)',
  },
])

export const triggerValue = style({
  whiteSpace: 'nowrap',
})

// Width override only; surface chrome comes from `popoverMenuClamp`.
export const menu = style({
  minWidth: '10rem',
})
