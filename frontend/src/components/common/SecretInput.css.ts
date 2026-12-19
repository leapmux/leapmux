import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { iconButtonHover } from '~/styles/tokens'

export const row = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const input = style({
  flex: 1,
  minWidth: 0,
  margin: 0,
})

export const revealButton = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    width: '2.25rem',
    height: '2.25rem',
    flexShrink: 0,
    borderRadius: 'var(--radius-medium)',
    border: '1px solid var(--border)',
    backgroundColor: 'var(--card)',
    color: 'var(--muted-foreground)',
    cursor: 'pointer',
    selectors: {
      '&:hover:not(:disabled)': {
        ...iconButtonHover,
        borderColor: 'var(--muted-foreground)',
      },
      '&:disabled': {
        opacity: 0.6,
        cursor: 'default',
      },
    },
  },
])
