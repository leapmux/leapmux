import { style } from '@vanilla-extract/css'
import { motion } from '~/styles/tokens'

/**
 * Same shadow reach derivation as `QuakeTerminalPanel.css.ts` so the closed
 * panel clears the center clip completely with no residual shade.
 */
const SHADOW_OFFSET_PX = 2
const SHADOW_BLUR_PX = 8
const SHADOW_REACH_PX = SHADOW_OFFSET_PX + SHADOW_BLUR_PX
const SHADOW_COLOR = 'rgb(from var(--shadow-color) r g b / 0.25)'

/**
 * Center-area clip matching `QuakeTerminalPanel`'s `quakeClip`: sits inside
 * `styles.center` (desktop) and `styles.mobileCenter` (mobile) so the titlebar,
 * sidebars, and mobile top tab bar stay visible and interactive.
 *
 * `zIndex: 9` clears tile resize handles (5) while letting the Quake terminal
 * (10) and mobile drawers (100) slide over it.
 */
export const overlayClip = style({
  position: 'absolute',
  inset: 0,
  overflow: 'hidden',
  pointerEvents: 'none',
  zIndex: 9,
})

/**
 * Sliding full-view surface using the same animation curve and open `transform: none`
 * invariant as `QuakeTerminalPanel` (so `position: fixed` popovers inside never
 * jump on WKWebView).
 */
export const overlayPanel = style({
  'position': 'absolute',
  'inset': 0,
  'display': 'flex',
  'flexDirection': 'column',
  'overflow': 'hidden',
  'pointerEvents': 'auto',
  'outline': 'none',
  'backgroundColor': 'var(--background)',
  'borderBottom': '1px solid var(--border)',
  'boxShadow': `0 ${SHADOW_OFFSET_PX}px ${SHADOW_BLUR_PX}px ${SHADOW_COLOR}`,
  'transform': 'none',
  'transition': `transform var(--launcher-overlay-duration, ${motion.medium}ms) ease`,
  'selectors': {
    '&[data-launcher-overlay-open="false"]': {
      transform: `translateY(calc(-100% - ${SHADOW_REACH_PX}px))`,
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

/** Top-right close button matching `QuakeTerminalPanel`'s `quakeClose`. */
export const overlayClose = style({
  position: 'absolute',
  top: 6,
  right: 6,
  zIndex: 2,
  opacity: 0.65,
  selectors: {
    '&:hover, &:focus-visible': { opacity: 1 },
  },
})

export const overlayBody = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
})
