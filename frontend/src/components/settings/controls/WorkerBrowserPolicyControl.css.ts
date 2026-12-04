import { style } from '@vanilla-extract/css'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

/** One Worker: its status dot and name, then its policy or why it has none. */
export const row = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2) var(--space-3)',
  minWidth: 0,
  fontSize: 'var(--text-7)',
})

export const name = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flex: '1 1 160px',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

/** A Worker that is online: a filled dot. */
export const dotOnline = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--success)',
})

/** A Worker that is offline: a hollow dot. */
export const dotOffline = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  border: '1px solid var(--muted-foreground)',
})

/** A fact in place of the control, such as "unavailable". */
export const note = style({
  color: 'var(--muted-foreground)',
})

/** The place of a failed read or write, under the row; `errorText` gives its color. */
export const rowError = style({
  flexBasis: '100%',
  margin: 0,
  overflowWrap: 'anywhere',
})
