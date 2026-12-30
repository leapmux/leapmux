import { style } from '@vanilla-extract/css'
import { compactActionLabelled, compactTextSize } from '~/styles/tokens'

export const panel = style({
  overflow: 'hidden',
  flexShrink: 0,
  color: 'var(--foreground)',
  background: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  boxShadow: 'var(--shadow-medium)',
  fontSize: compactTextSize,
})

export const bar = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  background: 'var(--muted)',
  padding: 'var(--space-2) var(--space-3)',
})

export const heading = style({ outline: 'none' })

export const detail = style({
  marginInlineStart: 'auto',
  color: 'var(--muted-foreground)',
})

export const badge = style({
  background: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  padding: '0 var(--space-1)',
  color: 'var(--primary)',
})

export const question = style({
  background: 'var(--muted)',
  padding: 'var(--space-2) var(--space-3)',
  overflowWrap: 'anywhere',
})

export const body = style({
  maxHeight: 'min(25rem, 38vh)',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const actions = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginInlineStart: 'auto',
})

export const button = style({ ...compactActionLabelled })
