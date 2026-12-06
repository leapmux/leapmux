import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const banner = style({
  'display': 'grid',
  'gridTemplateColumns': '1fr auto 1fr',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minHeight': '32px',
  'padding': 'var(--space-1) var(--space-3)',
  'color': 'var(--foreground)',
  'background': 'var(--primary-subtle)',
  'borderBlockEnd': '1px solid var(--primary-border)',
  'fontSize': 'var(--text-8)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr) auto',
    },
  },
})

export const content = style({
  'gridColumn': 2,
  'display': 'flex',
  'alignItems': 'center',
  'flexWrap': 'wrap',
  'justifyContent': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridColumn: 1,
      justifyContent: 'flex-start',
    },
  },
})

export const icon = style({
  color: 'var(--primary)',
  flexShrink: 0,
})

export const copy = style({
  minWidth: 0,
})

export const setupButton = style({
  height: '24px',
  padding: '0 var(--space-2)',
  fontSize: 'var(--text-8)',
  lineHeight: 1,
  flexShrink: 0,
})

export const dismissButton = style({
  'gridColumn': 3,
  'justifySelf': 'end',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      gridColumn: 2,
    },
  },
})
