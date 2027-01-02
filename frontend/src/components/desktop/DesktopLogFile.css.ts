import { style } from '@vanilla-extract/css'

// The path wraps instead of clipping, so the user can read and select all of it.
export const path = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
  maxWidth: '100%',
  userSelect: 'text',
})

export const location = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  minWidth: 0,
})
