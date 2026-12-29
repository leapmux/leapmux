import { style } from '@vanilla-extract/css'

/** One line that says who wrote or asked something, and when. */
export const source = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

/** The age of something. The clock stands on the baseline of the text otherwise, and so too high. */
export const age = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  whiteSpace: 'nowrap',
})

/** One part of the line, such as an icon with its name. */
export const sourcePart = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})
