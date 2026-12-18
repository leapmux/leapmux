import { style } from '@vanilla-extract/css'

export const list = style({
  display: 'grid',
  gap: 'var(--space-1)',
  maxHeight: 'min(40vh, 20rem)',
  overflowY: 'auto',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

// Name, scope and action on one line. The name takes the free width and
// breaks anywhere, so a long name never pushes the action out of the dialog.
export const row = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr) auto auto',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
})

export const name = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

// Passive metadata stays neutral, as a scope is no action.
export const scope = style({
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-full)',
  background: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const empty = style({
  color: 'var(--muted-foreground)',
})
