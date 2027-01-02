import { style } from '@vanilla-extract/css'

export const slot = style({ display: 'contents' })

export const pane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: '0 0 clamp(640px, 52%, 1080px)',
  minWidth: 0,
  minHeight: 0,
  background: 'var(--background)',
  borderLeft: '1px solid var(--border)',
  outline: 'none',
  marginRight: 'env(safe-area-inset-right, 0px)',
  marginBottom: 'env(safe-area-inset-bottom, 0px)',
})

export const expanded = style({
  position: 'absolute',
  inset: 0,
  marginLeft: 'env(safe-area-inset-left, 0px)',
  zIndex: 20,
})

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  padding: 'var(--space-4)',
  animation: 'none',
  background: 'var(--card)',
  maxWidth: '1120px',
  width: '100%',
  marginInline: 'auto',
})
