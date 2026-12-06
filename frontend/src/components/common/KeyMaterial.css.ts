import { style } from '@vanilla-extract/css'

export const field = style({
  display: 'grid',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const heading = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const value = style({
  vars: {
    '--lm-key-material-accent': 'color-mix(in oklab, var(--muted-foreground) 80%, var(--foreground))',
  },
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  background: 'transparent',
  padding: 0,
  fontVariantLigatures: 'none',
  lineHeight: 1.55,
  whiteSpace: 'pre-wrap',
  overflowWrap: 'normal',
  userSelect: 'text',
})

export const accent = style({ color: 'var(--lm-key-material-accent)' })
export const group = style({ display: 'inline-block' })
export const gapAfter = style({ marginInlineEnd: '0.48ch' })

export const well = style({
  minWidth: 0,
  padding: 'var(--space-2)',
  background: 'var(--muted)',
  borderRadius: 'var(--radius-small)',
})

export const scrollable = style({
  maxBlockSize: 'calc(6lh + var(--space-4))',
  overflow: 'auto',
})

export const comparison = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 16rem), 1fr))',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const bundle = style({
  display: 'grid',
  alignContent: 'start',
  gap: 'var(--space-2)',
  minWidth: 0,
})
