import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const dialog = style({
  width: 'min(540px, 100%)',
})

export const content = style({
  gap: 'var(--space-3)',
})

export const createRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'stretch',
  gap: 'var(--space-2)',
})

export const row = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const field = style({
  flex: 1,
  minWidth: '120px',
  margin: 0,
})

export const description = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})

export const profileName = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--foreground)',
})

export const profileStatus = style({
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})

export const list = style({
  display: 'grid',
  gap: 'var(--space-2)',
})

export const profile = style([row, {
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-large)',
  'padding': 'var(--space-3)',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: { alignItems: 'flex-start' },
  },
}])

export const details = style({
  display: 'grid',
  gap: 'var(--space-1)',
  flex: 1,
  minWidth: '120px',
  overflowWrap: 'anywhere',
})
