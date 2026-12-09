import { style } from '@vanilla-extract/css'
import { floatingToolbarButtonSize } from '~/styles/tokens'

// Flex item centered inside `FileViewer`'s coordinated `floatingTopBar` so it
// never overlaps the top-right actions when a tile narrows.
export const toolbarWrapper = style({
  display: 'flex',
  justifyContent: 'center',
  marginInline: 'auto',
  maxWidth: '100%',
  pointerEvents: 'none',
})

export const toolbar = style({
  display: 'flex',
  gap: '1px',
  maxWidth: '100%',
  overflowX: 'auto',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-small)',
  pointerEvents: 'auto',
})

export const toolbarButton = style({
  all: 'unset',
  boxSizing: 'border-box',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: floatingToolbarButtonSize,
  paddingInline: 'var(--space-2)',
  cursor: 'pointer',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  transition: 'color var(--transition-fast), background-color var(--transition-fast)',
  whiteSpace: 'nowrap',
  selectors: {
    '&:first-child': {
      borderRadius: 'var(--radius-medium) 0 0 var(--radius-medium)',
    },
    '&:last-child': {
      borderRadius: '0 var(--radius-medium) var(--radius-medium) 0',
    },
    '&:hover': {
      color: 'var(--foreground)',
    },
  },
})

export const toolbarButtonActive = style({
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  selectors: {
    '&:hover': {
      color: 'var(--primary-foreground)',
      backgroundColor: 'var(--primary-hover)',
    },
  },
})

export const separator = style({
  width: '1px',
  alignSelf: 'stretch',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
})
