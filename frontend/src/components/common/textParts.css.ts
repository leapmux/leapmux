import { style } from '@vanilla-extract/css'

/** The label above a text or a field. */
export const textLabel = style({
  display: 'block',
  marginBottom: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

/** A text that the user reads and cannot change here. It scrolls when it is long. */
export const readOnlyText = style({
  margin: 0,
  // As the text field that can stand beside it.
  padding: 'var(--space-3)',
  minHeight: '5.5rem',
  maxHeight: '22rem',
  overflowY: 'auto',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--input)',
  borderRadius: 'var(--radius-medium)',
})
