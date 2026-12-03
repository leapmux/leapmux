import { globalStyle, style } from '@vanilla-extract/css'

export const panel = style({
  display: 'grid',
  gap: 'var(--space-4)',
  minWidth: 0,
  maxWidth: '100%',
  overflowWrap: 'anywhere',
  color: 'var(--foreground)',
})
export const card = style({
  display: 'grid',
  gap: 'var(--space-2)',
  minWidth: 0,
  margin: 0,
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
})
export const actions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})
export const choice = style({
  display: 'flex',
  alignItems: 'baseline',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  cursor: 'pointer',
})
export const metadata = style({ color: 'var(--muted-foreground)', fontSize: 'var(--text-7)' })
export const pre = style({
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  maxWidth: '100%',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--muted)',
  color: 'var(--foreground)',
})
export const item = style({ minWidth: 0, borderBlockStart: '1px solid var(--border)', paddingBlock: 'var(--space-2)' })
globalStyle(`${panel} :is(h3,h4,p,ul,pre)`, { marginBlock: 0 })
globalStyle(`${panel} :is(h3,h4)`, { fontSize: 'var(--text-6)', lineHeight: 1.4 })
globalStyle(`${panel} summary`, { cursor: 'pointer' })
globalStyle(`${panel} button`, { whiteSpace: 'normal' })

export const controls = style({
  display: 'grid',
  gap: 'var(--space-3)',
  minWidth: 0,
  margin: 0,
  padding: 0,
  border: 0,
})
