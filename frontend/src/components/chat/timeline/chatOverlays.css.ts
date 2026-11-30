import { style } from '@vanilla-extract/css'
import { CHAT_RAIL_WIDTH_VAR } from '../chatChromeVars'

export const backChip = style({
  position: 'absolute',
  left: 'var(--space-3)',
  bottom: 'var(--space-3)',
  zIndex: 10,
  display: 'inline-flex',
  alignItems: 'center',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-small)',
  overflow: 'hidden',
  touchAction: 'manipulation',
})

export const backButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  margin: 0,
  border: 'none',
  background: 'transparent',
  color: 'var(--foreground)',
  font: 'inherit',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  cursor: 'pointer',
  touchAction: 'manipulation',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
  },
})

export const backDismiss = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  margin: 0,
  border: 'none',
  borderLeft: '1px solid var(--border)',
  background: 'transparent',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  touchAction: 'manipulation',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
      color: 'var(--foreground)',
    },
  },
})

export const stepButtons = style({
  'position': 'absolute',
  'right': `calc(var(${CHAT_RAIL_WIDTH_VAR}) + var(--space-2))`,
  'bottom': 'var(--space-3)',
  'zIndex': 10,
  'display': 'none',
  'flexDirection': 'column',
  'gap': 'var(--space-1)',
  '@media': {
    '(pointer: coarse)': {
      display: 'flex',
    },
    '(prefers-reduced-motion: no-preference)': {
      transition: 'opacity var(--transition)',
    },
  },
})

export const stepButtonsIdle = style({
  opacity: 0,
  pointerEvents: 'none',
})

export const stepButton = style({
  width: '36px',
  height: '36px',
  backgroundColor: 'var(--background)',
  opacity: 0.85,
  touchAction: 'manipulation',
  selectors: {
    '&:hover': {
      opacity: 1,
    },
  },
})
