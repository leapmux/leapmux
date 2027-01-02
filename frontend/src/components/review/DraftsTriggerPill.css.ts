import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'

export const pillButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'height': '24px',
    'padding': '0 var(--space-2)',
    'borderRadius': 'var(--radius-full)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'color': 'var(--foreground)',
    'fontFamily': 'var(--font-sans)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'lineHeight': 1,
    'cursor': 'pointer',
    'whiteSpace': 'nowrap',
    'flexShrink': 0,
    ':hover': {
      backgroundColor: 'var(--accent)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
])

export const pillButtonActive = style({
  backgroundColor: 'var(--primary-subtle)',
  borderColor: 'var(--primary)',
  color: 'var(--primary)',
})

export const pillButtonCompact = style({
  // The mobile tab bar stretches its items, so a pill with a fixed height would stay at the top edge.
  alignSelf: 'center',
  height: '28px',
  padding: '0 8px',
})

export const countBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  minWidth: '16px',
  height: '16px',
  padding: '0 4px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  lineHeight: 1,
})
