import { style } from '@vanilla-extract/css'

/** Fixed height (px) of the episode header bar above the transcript. */
const EPISODE_HEADER_HEIGHT_PX = 28

export const header = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  height: `${EPISODE_HEADER_HEIGHT_PX}px`,
  minHeight: `${EPISODE_HEADER_HEIGHT_PX}px`,
  maxHeight: `${EPISODE_HEADER_HEIGHT_PX}px`,
  flexShrink: 0,
  paddingInline: 'var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  boxSizing: 'border-box',
  userSelect: 'none',
})

export const toggle = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flex: '1 1 auto',
  minWidth: 0,
  height: '100%',
  padding: 0,
  margin: 0,
  border: 'none',
  background: 'transparent',
  color: 'inherit',
  font: 'inherit',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
      borderRadius: 'var(--radius-small)',
    },
  },
})

export const stateIcon = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
})

export const label = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  color: 'var(--foreground)',
})

export const meta = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
})

export const chevron = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  color: 'var(--muted-foreground)',
})

export const readPillGroup = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
})

export const readPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  paddingBlock: '2px',
  paddingInline: 'var(--space-2)',
  margin: 0,
  border: 'none',
  background: 'transparent',
  color: 'var(--primary)',
  font: 'inherit',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  whiteSpace: 'nowrap',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
})

export const readDismiss = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  paddingBlock: '2px',
  paddingInline: 'var(--space-1)',
  margin: 0,
  border: 'none',
  borderLeft: '1px solid var(--border)',
  background: 'transparent',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
})
