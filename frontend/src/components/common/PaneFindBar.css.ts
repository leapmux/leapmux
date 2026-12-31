import { style } from '@vanilla-extract/css'

export const findBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexWrap: 'wrap',
  flexShrink: 0,
  margin: 'var(--space-2) var(--space-3) 0',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--overlay-surface)',
  color: 'var(--foreground)',
  WebkitBackdropFilter: 'var(--overlay-backdrop)',
  backdropFilter: 'var(--overlay-backdrop)',
  border: '1px solid var(--overlay-border)',
  boxShadow: 'var(--overlay-shadow)',
  selectors: {
    '&:focus-within': {
      borderColor: 'var(--primary)',
      boxShadow: '0 0 0 2px color-mix(in oklab, var(--primary) 18%, transparent), var(--overlay-shadow)',
    },
  },
})

export const findBarSticky = style({
  position: 'sticky',
  top: 'var(--space-2)',
  zIndex: 14,
})

export const inputGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '1 1 180px',
  minWidth: 0,
})

export const leadingIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const input = style({
  flex: '1 1 auto',
  minWidth: '100px',
  height: '26px',
  margin: 0,
  padding: '0 var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  backgroundColor: 'transparent',
  border: 'none',
  borderRadius: 0,
  boxShadow: 'none',
  outline: 'none',
  selectors: {
    '&:focus, &:focus-visible': {
      border: 'none',
      boxShadow: 'none',
      outline: 'none',
    },
    '&::placeholder': {
      color: 'var(--muted-foreground)',
    },
  },
})

export const countBadge = style({
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
  padding: '0 var(--space-1)',
})

export const toggleGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
})

export const toggleButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '24px',
  minWidth: '24px',
  padding: '0 6px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
      color: 'var(--foreground)',
    },
    '&:disabled': {
      opacity: 0.45,
      cursor: 'default',
    },
  },
})

export const toggleButtonActive = style({
  backgroundColor: 'color-mix(in oklab, var(--primary) 16%, transparent)',
  borderColor: 'color-mix(in oklab, var(--primary) 42%, transparent)',
  color: 'var(--primary)',
})

export const divider = style({
  width: '1px',
  height: '16px',
  backgroundColor: 'var(--overlay-border)',
  flexShrink: 0,
})

export const textActionButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  height: '24px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--overlay-border)',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
      color: 'var(--foreground)',
    },
  },
})
