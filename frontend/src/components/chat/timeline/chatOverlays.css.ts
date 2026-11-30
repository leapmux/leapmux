import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { CHAT_RAIL_WIDTH_VAR } from '../chatChromeVars'

export const backChip = style({
  position: 'absolute',
  left: 'var(--space-3)',
  bottom: 'var(--space-3)',
  zIndex: 10,
  display: 'inline-flex',
  alignItems: 'stretch',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  overflow: 'hidden',
  touchAction: 'manipulation',
})

export const backButton = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    paddingBlock: 'var(--space-1)',
    paddingInline: 'var(--space-2)',
    color: 'var(--foreground)',
    fontFamily: 'inherit',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-normal)',
    lineHeight: 'var(--leading-normal)',
    cursor: 'pointer',
    touchAction: 'manipulation',
    transition: 'background-color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--accent)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const backDismiss = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    paddingBlock: 'var(--space-1)',
    paddingInline: 'var(--space-2)',
    borderLeft: '1px solid var(--border)',
    color: 'var(--muted-foreground)',
    cursor: 'pointer',
    touchAction: 'manipulation',
    transition: 'background-color var(--transition-fast), color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--accent)',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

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
  selectors: {
    '&:focus-within': {
      opacity: 1,
      pointerEvents: 'auto',
    },
  },
})

export const stepButton = style({
  width: '36px',
  height: '36px',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  opacity: 1,
  touchAction: 'manipulation',
  transition: 'background-color var(--transition-fast)',
})
