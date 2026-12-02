import { style } from '@vanilla-extract/css'

export const banner = style({
  boxSizing: 'border-box',
  width: '100%',
  margin: 0,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  textAlign: 'left',
})

export const messageRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
})

export const icon = style({
  flexShrink: 0,
  marginTop: '2px',
})

export const message = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  lineHeight: 1.5,
})

export const actionRow = style({
  display: 'flex',
  alignItems: 'center',
  paddingLeft: 'calc(16px + var(--space-2))',
})

export const retryButton = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'padding': 'var(--space-1) var(--space-3)',
  'fontSize': 'var(--text-8)',
  'backgroundColor': 'var(--card)',
  'color': 'var(--foreground)',
  'borderColor': 'var(--border)',
  ':hover': {
    backgroundColor: 'var(--accent)',
  },
})
