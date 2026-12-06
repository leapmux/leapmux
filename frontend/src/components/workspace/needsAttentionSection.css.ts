import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  padding: 'var(--space-1) 0',
})

export const row = style({
  position: 'relative',
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr) auto',
  gridTemplateRows: 'auto auto',
  columnGap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  margin: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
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
  gridColumn: 1,
  gridRow: 1,
  alignSelf: 'center',
  width: '7px',
  height: '7px',
  borderRadius: 'var(--radius-full)',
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

export const title = style([
  clippedText,
  {
    gridColumn: 2,
    gridRow: 1,
    fontSize: 'var(--text-7)',
    lineHeight: 'var(--leading-normal)',
    fontWeight: 'var(--font-medium)',
  },
])

export const subtitle = style([
  clippedText,
  {
    gridColumn: 2,
    gridRow: 2,
    fontSize: 'var(--text-8)',
    lineHeight: 'var(--leading-normal)',
    color: 'var(--muted-foreground)',
  },
])

export const dismissAction = style({
  gridColumn: 3,
  gridRow: '1 / -1',
  alignSelf: 'center',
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
  borderRadius: 'var(--radius-small)',
  border: 'none',
  background: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--card)',
      color: 'var(--foreground)',
    },
  },
})
