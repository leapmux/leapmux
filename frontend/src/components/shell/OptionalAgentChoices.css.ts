import { style } from '@vanilla-extract/css'

export const group = style({
  minWidth: 0,
  margin: 0,
  padding: 0,
  border: 'none',
})

export const legend = style({
  marginBottom: 'var(--space-1)',
  padding: 0,
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

/** The chips have no border of their own, so the row looks like the bar of the launcher. */
export const row = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})
