import { style } from '@vanilla-extract/css'

export const slot = style({
  position: 'absolute',
  inset: 0,
  pointerEvents: 'none',
})

export const layer = style({
  position: 'absolute',
  inset: 0,
  overflow: 'hidden',
  pointerEvents: 'none',
})

export const host = style({
  position: 'absolute',
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  pointerEvents: 'auto',
})
