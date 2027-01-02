import { globalStyle, style } from '@vanilla-extract/css'

export const tab = style({
  display: 'flex',
  flexDirection: 'column',
  width: '100%',
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  maxWidth: '54rem',
  marginInline: 'auto',
  padding: 'var(--space-3)',
  gap: 'var(--space-3)',
  overflow: 'auto',
  containerType: 'inline-size',
})

export const header = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const title = style({
  flex: '1 1 14rem',
  minWidth: 0,
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-semibold)',
})

export const panel = style({
  flex: '1 1 auto',
  minHeight: 0,
  overflow: 'auto',
})

export const configuration = style({
  display: 'flex',
  flexDirection: 'column',
  flex: '1 1 auto',
  minHeight: 0,
  gap: 'var(--space-3)',
})

globalStyle(`${configuration} > section`, {
  overflow: 'auto',
  padding: 'var(--space-1)',
})

globalStyle(`${tab}[hidden], ${configuration}[hidden], ${configuration} > section[hidden]`, {
  display: 'none',
})
