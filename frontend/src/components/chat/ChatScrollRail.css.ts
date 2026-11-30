import { globalStyle, style } from '@vanilla-extract/css'
import { scrollbarThumb, scrollbarThumbHover } from '~/styles/tokens'
import { CHAT_RAIL_WIDTH_VAR } from './chatChromeVars'

// Fixed px here are scrollbar-like dimensions (mark/density/thumb heights and line widths),
// not spacing-scale values. Top/bottom rail insets use the spacing scale.

const RAIL_WIDTH = `var(${CHAT_RAIL_WIDTH_VAR})`

export const railShell = style({
  position: 'absolute',
  top: 'var(--space-2)',
  bottom: 'var(--space-2)',
  right: 0,
  width: RAIL_WIDTH,
  zIndex: 10,
  pointerEvents: 'none',
})

/** Lifts the rail and its active lens above the desktop outline panel while hovering or scrubbing. */
export const railShellActive = style({
  zIndex: 20,
})

export const rail = style({
  'position': 'absolute',
  'inset': 0,
  'cursor': 'pointer',
  'userSelect': 'none',
  'touchAction': 'none',
  'pointerEvents': 'auto',
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      transition: 'opacity var(--transition)',
    },
  },
})

export const railIdle = style({
  'opacity': 0,
  '@media': {
    '(pointer: coarse)': {
      pointerEvents: 'none',
    },
  },
})

globalStyle(`${railIdle} *`, {
  cursor: 'auto',
})

export const track = style({
  position: 'absolute',
  top: 0,
  bottom: 0,
  left: '50%',
  transform: 'translateX(-50%)',
  width: '1px',
  backgroundColor: 'var(--border)',
  opacity: 0.75,
  pointerEvents: 'none',
})

export const densityCell = style({
  position: 'absolute',
  left: '37.5%',
  width: '25%',
  height: '4px',
  backgroundColor: 'var(--muted-foreground)',
  zIndex: 0,
  pointerEvents: 'none',
})

export const densityLevel1 = style({
  opacity: 0.16,
})

export const densityLevel2 = style({
  opacity: 0.34,
})

export const densityLevel3 = style({
  opacity: 0.56,
})

export const densityError = style({
  backgroundColor: 'var(--danger)',
  opacity: 0.72,
})

/**
 * Scrollbar thumb rendered underneath the landmark marks so no mark is obscured.
 * Reuses the app's shared `scrollbarThumb` / `scrollbarThumbHover` geometry so the
 * rail thumb reads as the same native scrollbar family as every other scroller.
 */
export const thumb = style({
  ...scrollbarThumb,
  position: 'absolute',
  left: 0,
  width: '100%',
  boxSizing: 'border-box',
  zIndex: 1,
  cursor: 'grab',
  transition: 'background-color var(--transition-fast)',
  selectors: {
    '&:hover': scrollbarThumbHover,
  },
})

export const thumbDragging = style({
  ...scrollbarThumbHover,
  cursor: 'grabbing',
})

export const mark = style({
  position: 'absolute',
  borderRadius: 'var(--radius-small)',
  zIndex: 2,
})

export const markReader = style({
  right: 'calc(50% + 2px)',
  width: '5px',
  height: '2px',
})

export const markAttention = style({
  left: 'calc(50% + 2px)',
  width: '3px',
  height: '3px',
})

export const dayTick = style({
  position: 'absolute',
  left: '2px',
  right: '2px',
  height: '1px',
  backgroundColor: 'var(--border)',
  zIndex: 2,
  pointerEvents: 'none',
})

export const readLine = style({
  position: 'absolute',
  left: '2px',
  right: '2px',
  height: '2px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
  transform: 'translateY(-50%)',
  zIndex: 3,
  pointerEvents: 'none',
  selectors: {
    '&::before': {
      content: '""',
      position: 'absolute',
      left: '-1px',
      top: '50%',
      width: '4px',
      height: '4px',
      borderRadius: 'var(--radius-full)',
      backgroundColor: 'var(--primary)',
      transform: 'translateY(-50%)',
    },
  },
})

export const caret = style({
  position: 'absolute',
  left: '1px',
  right: '1px',
  height: '2px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--foreground)',
  transform: 'translateY(-50%)',
  zIndex: 4,
  pointerEvents: 'none',
})
