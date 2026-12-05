import { style } from '@vanilla-extract/css'

export const previewRegion = style({
  contain: 'layout paint style',
  isolation: 'isolate',
  position: 'relative',
  display: 'block',
  minHeight: '4rem',
  maxHeight: 'min(65vh, 40rem)',
  overflow: 'auto',
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
  color: 'var(--foreground)',
})
