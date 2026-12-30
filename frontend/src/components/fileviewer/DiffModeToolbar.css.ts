import { style } from '@vanilla-extract/css'
import { floatingToolbarButtonSize } from '~/styles/tokens'

export const toolbar = style({
  display: 'flex',
  gap: '1px',
  minWidth: 0,
  overflowX: 'auto',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  scrollbarWidth: 'thin',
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

export const markViewed = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  boxSizing: 'border-box',
  height: floatingToolbarButtonSize,
  margin: 0,
  paddingInline: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
  cursor: 'pointer',
})
