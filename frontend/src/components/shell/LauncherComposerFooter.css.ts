import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const bar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-1)',
  width: '100%',
  minHeight: '30px',
})

export const left = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  flex: '1 1 auto',
  overflow: 'hidden',
})

export const right = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const iconBtn = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '26px',
  height: '26px',
  padding: 0,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  flexShrink: 0,
  transition: 'background-color 120ms ease, color 120ms ease, border-color 120ms ease',
  selectors: {
    '&:hover:not(:disabled)': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
      borderColor: 'var(--border)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    '&:disabled': {
      opacity: 0.45,
      cursor: 'default',
    },
  },
})

export const hiddenFileInput = style({
  display: 'none',
})

export const keepDraftToggle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  height: '28px',
  margin: 0,
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-medium)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 1,
  cursor: 'pointer',
  userSelect: 'none',
  whiteSpace: 'nowrap',
  flexShrink: 0,
  transition: 'background-color 120ms ease, color 120ms ease',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    '&[data-checked="true"]': {
      color: 'var(--foreground)',
    },
  },
})

export const keepDraftInput = style({
  margin: 0,
  flexShrink: 0,
  cursor: 'pointer',
})

export const primaryBtn = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-1)',
  height: '28px',
  padding: '0 7px',
  borderRadius: 'var(--radius-medium)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const shortcutHint = style({
  fontFamily: 'var(--font-mono)',
  fontSize: '10px',
  opacity: 0.8,
})

// Never set bare `display: flex` on a `[popover]` panel: `popoverBase` in
// `DropdownMenu` already applies `display: flex` under `&:popover-open`.
export const moreMenu = style({
  minWidth: '240px',
  maxWidth: '320px',
  padding: 'var(--space-2)',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const moreSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const moreSectionTitle = style({
  ...overlineProperties,
  padding: '0 var(--space-1)',
})

export const moreOptionRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1)',
  borderRadius: 'var(--radius-medium)',
  fontSize: 'var(--text-8)',
})

export const morePresetBtn = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
  padding: 'var(--space-1) var(--space-2)',
  border: 'none',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
    },
    '&[data-active="true"]': {
      backgroundColor: 'var(--secondary)',
      fontWeight: 'var(--font-medium)',
    },
  },
})

export const checkIcon = style({
  color: 'var(--primary)',
  flexShrink: 0,
})
