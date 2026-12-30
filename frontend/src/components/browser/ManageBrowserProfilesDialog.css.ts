import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

export const dialog = style({
  width: 'min(540px, 100%)',
})

export const content = style({
  display: 'grid',
  gap: '12px',
})

export const row = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: '8px',
})

export const field = style({
  flex: 1,
  minWidth: '120px',
})

export const description = style({
  margin: 0,
  color: 'var(--muted-foreground)',
})

export const list = style({
  display: 'grid',
  gap: '8px',
})

export const profile = style([row, {
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-large)',
  'padding': '10px 12px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: { alignItems: 'flex-start' },
  },
}])

export const details = style({
  display: 'grid',
  gap: '4px',
  flex: 1,
  minWidth: '120px',
  overflowWrap: 'anywhere',
})

export const footer = style({
  display: 'flex',
  justifyContent: 'flex-end',
  gap: '8px',
})
