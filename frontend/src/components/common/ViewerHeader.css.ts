import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const header = style({
  'display': 'flex',
  'flexDirection': 'row',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'flexWrap': 'wrap',
  'gap': 'var(--space-1) var(--space-2)',
  'flexShrink': 0,
  'minHeight': '40px',
  'padding': 'var(--space-1) var(--space-3)',
  'borderBottom': '1px solid var(--border)',
  'background': 'var(--background)',
  'position': 'relative',
  'zIndex': 10,
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.md - 1}px)`]: {
      padding: 'var(--space-1) var(--space-2)',
      gap: 'var(--space-1)',
    },
  },
})

export const leading = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  // Reserve space for the title before the controls move to their own row.
  'flex': '1 1 min(5rem, 25%)',
  'selectors': {
    // Include the version buttons beside the title when deciding whether the controls fit.
    '&:has(> h2 + *)': {
      minWidth: 'auto',
      maxWidth: '100%',
    },
    '&:has(nav)': {
      flexBasis: 'min(16rem, 100%)',
      flexWrap: 'wrap',
    },
  },
  '@media': {
    [`(max-width: ${breakpoints.md - 1}px)`]: {
      gap: 'var(--space-1)',
    },
  },
})

export const title = style({
  display: 'flex',
  // The width contributes to the minimum size of the row. Grow only to the full title.
  width: '1.25rem',
  flexGrow: 1,
  maxWidth: 'max-content',
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  lineHeight: 1.25,
  color: 'var(--foreground)',
  margin: 0,
  minWidth: 0,
})

export const controls = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  maxWidth: '100%',
  justifyContent: 'flex-end',
  marginInlineStart: 'auto',
  gap: 'var(--space-1)',
  flexShrink: 0,
})
