import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const header = style({
  'display': 'flex',
  'flexDirection': 'row',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'flexWrap': 'nowrap',
  'gap': 'var(--space-2)',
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
  'flex': '1 1 auto',
  '@media': {
    [`(max-width: ${breakpoints.md - 1}px)`]: {
      gap: 'var(--space-1)',
    },
  },
})

export const title = style({
  display: 'flex',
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
  flexWrap: 'nowrap',
  gap: 'var(--space-1)',
  flexShrink: 0,
})
