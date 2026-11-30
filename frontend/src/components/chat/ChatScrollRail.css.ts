import { globalStyle, style } from '@vanilla-extract/css'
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
  opacity: 0.6,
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
 * Scrollbar thumb outline rendered underneath the landmark marks so no mark is obscured.
 */
export const thumb = style({
  position: 'absolute',
  left: 0,
  width: '100%',
  boxSizing: 'border-box',
  borderRadius: '3px',
  border: '1.5px solid var(--scrollbar-thumb)',
  backgroundColor: 'color-mix(in srgb, var(--scrollbar-thumb) 18%, transparent)',
  zIndex: 1,
  cursor: 'grab',
  transition: 'border-color 0.12s ease, background-color 0.12s ease',
  selectors: {
    '&:hover': {
      borderColor: 'var(--scrollbar-thumb-hover)',
      backgroundColor: 'color-mix(in srgb, var(--scrollbar-thumb-hover) 24%, transparent)',
    },
  },
})

export const thumbDragging = style({
  borderColor: 'var(--scrollbar-thumb-hover)',
  backgroundColor: 'color-mix(in srgb, var(--scrollbar-thumb-hover) 28%, transparent)',
  cursor: 'grabbing',
})

export const mark = style({
  position: 'absolute',
  width: '25%',
  height: '3px',
  borderRadius: '1px',
  zIndex: 2,
})

export const markReader = style({
  left: '12.5%',
})

export const markAttention = style({
  left: '62.5%',
})

export const dayTick = style({
  position: 'absolute',
  left: 0,
  width: '100%',
  height: '1px',
  backgroundColor: 'var(--border)',
  zIndex: 2,
  pointerEvents: 'none',
})

export const readLine = style({
  position: 'absolute',
  left: 0,
  width: '100%',
  height: '2px',
  backgroundColor: 'var(--primary)',
  transform: 'translateY(-50%)',
  zIndex: 3,
  pointerEvents: 'none',
})

export const caret = style({
  position: 'absolute',
  left: 0,
  width: '100%',
  height: '2px',
  backgroundColor: 'var(--foreground)',
  transform: 'translateY(-50%)',
  zIndex: 4,
  pointerEvents: 'none',
})
