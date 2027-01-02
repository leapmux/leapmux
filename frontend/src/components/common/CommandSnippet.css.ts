import { style } from '@vanilla-extract/css'

export const commandBox = style({
  flexWrap: 'wrap',
  maxWidth: '100%',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--card)',
  minWidth: 0,
})

/** When Run in Terminal appears beside Copy, place both buttons right-aligned on the next line. */
export const commandBoxStacked = style({
  flexDirection: 'column',
  alignItems: 'stretch',
})

export const commandCode = style({
  fontFamily: 'var(--font-mono)',
  background: 'transparent',
  padding: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  flex: '1 1 16rem',
  userSelect: 'all',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  minWidth: 0,
})

export const commandCodeStacked = style({
  flex: '0 0 auto',
})

export const actions = style({
  display: 'flex',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  justifyContent: 'flex-end',
})
