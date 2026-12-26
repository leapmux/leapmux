import { style } from '@vanilla-extract/css'

/**
 * The address itself, and the text that the terminal shows for it.
 *
 * Monospace, because the whole point of the prompt is that the reader compares
 * two strings character by character: a proportional font hides the difference
 * between `rn` and `m`, and between `l` and `I`. `break-all` keeps a long
 * address inside the dialog instead of widening it off the screen.
 */
export const linkValue = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  wordBreak: 'break-all',
  userSelect: 'text',
})

/** The second-order warning under the two addresses. */
export const note = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const rememberBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const checkboxRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  cursor: 'pointer',
  margin: 0,
})

export const scopeList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  paddingInlineStart: 'var(--space-6)',
})

export const radioRow = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-normal)',
  cursor: 'pointer',
  margin: 0,
})

export const domainCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '1px var(--space-1)',
  wordBreak: 'break-all',
})

export const rememberNote = style({
  margin: 0,
  paddingInlineStart: 'var(--space-6)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})
