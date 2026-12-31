import { globalStyle, style } from '@vanilla-extract/css'
import { scrollbarThumb, scrollbarThumbHover } from '~/styles/tokens'
import { CHAT_RAIL_WIDTH_VAR } from './chatChromeVars'
import {
  RAIL_ATTENTION_LEFT_PX,
  RAIL_DENSITY_HEIGHT_PX,
  RAIL_DENSITY_LEFT_PX,
  RAIL_DENSITY_WIDTH_PX,
  RAIL_MARK_SIZE_PX,
  RAIL_READER_LEFT_PX,
  RAIL_TRACK_INSET_PX,
  RAIL_TRACK_WIDTH_PX,
} from './timeline/railDimensions'

// Fixed px here are scrollbar-like dimensions (mark/density/thumb heights and line widths),
// not spacing-scale values.

const RAIL_WIDTH = `var(${CHAT_RAIL_WIDTH_VAR}, var(--space-4))`

export const railShell = style({
  position: 'absolute',
  top: 0,
  bottom: 0,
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

/**
 * Right-aligned painted track inside the interactive rail box. On fine pointers with
 * the default 16 px gutter this fills `rail` exactly; on coarse pointers the extra
 * width on the left stays a transparent touch hit apron so marks stay square and the
 * thumb does not widen over message content.
 */
export const railTrack = style({
  position: 'absolute',
  top: 0,
  bottom: 0,
  right: 0,
  width: `${RAIL_TRACK_WIDTH_PX}px`,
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

export const densityCell = style({
  position: 'absolute',
  left: `${RAIL_DENSITY_LEFT_PX}px`,
  width: `${RAIL_DENSITY_WIDTH_PX}px`,
  height: `${RAIL_DENSITY_HEIGHT_PX}px`,
  backgroundColor: 'var(--muted-foreground)',
  zIndex: 0,
  pointerEvents: 'none',
})

export const densityLevel1 = style({
  opacity: 0.14,
})

export const densityLevel2 = style({
  opacity: 0.22,
})

export const densityLevel3 = style({
  opacity: 0.30,
})

export const densityError = style({
  backgroundColor: 'var(--danger-text)',
  opacity: 0.85,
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
  width: `${RAIL_MARK_SIZE_PX}px`,
  height: `${RAIL_MARK_SIZE_PX}px`,
  borderRadius: '1px',
  zIndex: 2,
})

export const markReader = style({
  left: `${RAIL_READER_LEFT_PX}px`,
})

export const markAttention = style({
  left: `${RAIL_ATTENTION_LEFT_PX}px`,
})

export const dayTick = style({
  position: 'absolute',
  left: `${RAIL_TRACK_INSET_PX}px`,
  right: `${RAIL_TRACK_INSET_PX}px`,
  height: '1px',
  backgroundColor: 'var(--border)',
  zIndex: 2,
  pointerEvents: 'none',
})

export const readLine = style({
  position: 'absolute',
  left: `${RAIL_TRACK_INSET_PX}px`,
  right: `${RAIL_TRACK_INSET_PX}px`,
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

export const searchTick = style({
  position: 'absolute',
  left: '2px',
  right: '2px',
  height: '2px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--warning)',
  transform: 'translateY(-50%)',
  zIndex: 3,
  pointerEvents: 'none',
})

export const searchTickActive = style({
  height: '3px',
  backgroundColor: 'var(--primary)',
  zIndex: 4,
})
