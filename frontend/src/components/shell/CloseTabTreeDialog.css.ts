import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const content = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  maxHeight: '60dvh',
  overflowY: 'auto',
  minWidth: 0,
})

export const sectionBlock = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const sectionHeading = style({
  ...overlineProperties,
  margin: 0,
})

export const tabs = style({
  marginBlock: 0,
  paddingInlineStart: 'var(--space-4)',
})

export const checkoutList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const checkoutCard = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3) var(--space-4)',
  minWidth: 0,
})

export const checkoutHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
  minWidth: 0,
})

export const checkoutTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const tabCountTag = style({
  flexShrink: 0,
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  whiteSpace: 'nowrap',
})

export const path = style({
  overflowWrap: 'anywhere',
  marginBlock: 0,
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
})

export const actionRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  width: '100%',
})

export const dangerCallout = style({
  width: '100%',
  marginBlock: 0,
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderInlineStart: '3px solid var(--danger)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--lm-danger-subtle)',
  color: 'var(--danger-text)',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
})

export const note = style({
  marginBlock: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})
