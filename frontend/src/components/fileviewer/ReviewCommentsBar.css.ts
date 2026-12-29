import { style } from '@vanilla-extract/css'

export const bar = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-7)',
})

/** The cards scroll on their own, so many drafts leave room for the file. */
export const cards = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  maxHeight: '40vh',
  overflowY: 'auto',
  padding: 'var(--space-2) var(--space-3)',
})

export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  backgroundColor: 'var(--background)',
})

export const cardHeader = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const cardTitle = style({
  flex: 1,
  minWidth: 0,
  fontWeight: 600,
})

export const cardBody = style({
  margin: 0,
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const commentInput = style({
  width: '100%',
  minHeight: '64px',
  resize: 'vertical',
})

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
})

export const summary = style({
  flex: 1,
  minWidth: 0,
  color: 'var(--muted-foreground)',
})

export const toggle = style({
  selectors: {
    '&[aria-pressed="true"]': {
      backgroundColor: 'var(--accent)',
      color: 'var(--accent-foreground)',
    },
  },
})
