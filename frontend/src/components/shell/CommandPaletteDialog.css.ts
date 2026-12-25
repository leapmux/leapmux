import { globalStyle, style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const palette = style({
  'width': '640px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: { width: 'auto' },
  },
})

// The search field is the header, and the dialog keeps its name for a screen reader.
globalStyle(`${palette} > header`, { display: 'none' })
globalStyle(`${palette} > header + div`, {
  display: 'flex',
  flexDirection: 'column',
  padding: 0,
  overflow: 'hidden',
})
globalStyle(`${palette} [role="menu"]`, { maxHeight: 'min(60vh, 480px)' })

export const searchIcon = style({
  flexShrink: 0,
  marginInlineStart: 'var(--space-1)',
  color: 'var(--muted-foreground)',
})

export const escape = style({
  flexShrink: 0,
  marginInline: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const footer = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const hint = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const preferences = style([
  controlReset,
  {
    color: 'var(--primary)',
    cursor: 'pointer',
    selectors: {
      '&:hover': { textDecoration: 'underline' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '2px' },
    },
  },
])
