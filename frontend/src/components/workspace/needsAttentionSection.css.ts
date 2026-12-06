import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  padding: 'var(--space-1) 0',
})

export const row = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  margin: '0 var(--space-1)',
  borderRadius: 'var(--radius-sm)',
  cursor: 'pointer',
  minWidth: 0,
  textAlign: 'left',
  background: 'transparent',
  border: 'none',
  color: 'var(--foreground)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--card)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--primary)',
      outlineOffset: '-2px',
    },
  },
})

export const dot = style({
  width: '8px',
  height: '8px',
  borderRadius: '9999px',
  flexShrink: 0,
})

export const dotAction = style({
  backgroundColor: 'var(--warning)',
})

export const dotError = style({
  backgroundColor: 'var(--danger)',
})

export const dotReady = style({
  backgroundColor: 'var(--success)',
})

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  flex: 1,
  gap: '1px',
})

export const titleRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const title = style([
  clippedText,
  {
    fontSize: 'var(--text-sm)',
    fontWeight: 500,
    flex: '0 1 auto',
  },
])

export const reason = style([
  clippedText,
  {
    fontSize: 'var(--text-xs)',
    color: 'var(--muted-foreground)',
    flex: '0 1 auto',
  },
])

export const reasonAction = style({
  color: 'var(--warning)',
  fontWeight: 500,
})

export const reasonError = style({
  color: 'var(--danger)',
  fontWeight: 500,
})

export const subtitle = style([
  clippedText,
  {
    fontSize: 'var(--text-xs)',
    color: 'var(--muted-foreground)',
  },
])

export const dismissAction = style({
  flexShrink: 0,
  opacity: 0,
  selectors: {
    [`${row}:hover &, ${row}:focus-within &`]: {
      opacity: 1,
    },
  },
})

export const showMoreButton = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  margin: 'var(--space-1) var(--space-2) 0',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-sm)',
  border: 'none',
  background: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-xs)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--card)',
    },
  },
})
