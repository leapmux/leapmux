import { globalStyle, style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const label = style({
  ...overlineProperties,
  marginBottom: 'var(--space-1)',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const details = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  gap: 'var(--space-2) var(--space-4)',
  margin: 0,
  fontSize: 'var(--text-7)',
})

export const term = style({ color: 'var(--muted-foreground)' })
export const value = style({ margin: 0 })

export const actions = style({
  'display': 'flex',
  'flexWrap': 'wrap',
  'gap': 'var(--space-2)',
  '@container': {
    '(width < 24rem)': { flexDirection: 'column' },
  },
})

globalStyle(`${actions} button`, {
  '@container': {
    '(width < 24rem)': { width: '100%' },
  },
})
