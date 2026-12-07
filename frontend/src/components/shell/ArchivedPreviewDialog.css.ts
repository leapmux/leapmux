import { style } from '@vanilla-extract/css'

export const previewNotice = style({
  padding: 'var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const previewBody = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: '60vh',
  height: '75vh',
  minWidth: 0,
  overflow: 'hidden',
})

export const previewPane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  overflow: 'hidden',
})
