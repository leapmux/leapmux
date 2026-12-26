import { style } from '@vanilla-extract/css'
import { iconButtonHover } from '~/styles/tokens'

export const refRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  maxWidth: '100%',
})

export const iconPair = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '3px',
  flexShrink: 0,
})

export const label = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const iconButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  padding: '2px',
  margin: '-2px',
  border: 'none',
  borderRadius: 'var(--radius-small)',
  background: 'transparent',
  cursor: 'pointer',
  flexShrink: 0,
  transition: 'background var(--transition-fast)',
  selectors: {
    '&:hover:not(:disabled)': iconButtonHover,
  },
})
