import { style } from '@vanilla-extract/css'

export const content = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  maxHeight: '60dvh',
  overflowY: 'auto',
  minWidth: 0,
})

export const tabs = style({
  marginBlock: 0,
  paddingInlineStart: 'var(--space-4)',
})

export const checkout = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  padding: 'var(--space-3)',
  minWidth: 0,
})

export const path = style({
  overflowWrap: 'anywhere',
  marginBlock: 0,
  color: 'var(--muted-foreground)',
})

export const note = style({
  marginBlock: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})
