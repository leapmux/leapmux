import { style } from '@vanilla-extract/css'

export const divider = style({
  position: 'absolute',
  top: 0,
  left: 0,
  right: 0,
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  paddingInline: 'var(--space-4)',
  boxSizing: 'border-box',
  pointerEvents: 'none',
  userSelect: 'none',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
})

export const line = style({
  flex: '1 1 auto',
  height: '1px',
  backgroundColor: 'var(--primary)',
  opacity: 0.4,
})

export const label = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
  fontVariantNumeric: 'tabular-nums',
})
