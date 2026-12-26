import { style } from '@vanilla-extract/css'

export const box = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
})

/** A box of its own, because an icon on the baseline of a text line stands too high. */
export const label = style({
  display: 'inline-flex',
  alignItems: 'center',
})

export const circle = style({
  position: 'absolute',
  inset: 0,
  display: 'grid',
  placeItems: 'center',
})
