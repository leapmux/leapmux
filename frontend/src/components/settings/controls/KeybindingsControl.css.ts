import { style } from '@vanilla-extract/css'

/** The keys of one command. They wrap, because a command can have several. */
export const keys = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1) var(--space-2)',
})

/** One key with its Remove button, which stay on one line. */
export const keyItem = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
  whiteSpace: 'nowrap',
})

/** The "+" of the button that adds a key. It takes the height of a line of text, as the label of a key button does. */
export const addIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  height: '1lh',
})
