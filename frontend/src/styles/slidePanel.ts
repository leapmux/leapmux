import { motion } from '~/styles/tokens'

/**
 * Shared slide-down/up motion and shadow geometry for sliding overlay surfaces:
 * mobile tab list (`TabSheet`), mobile transcript outline (`ChatOutline` sheet),
 * quake terminal (`QuakeTerminalPanel`), and draft tab full view
 * (`LauncherFullViewOverlay`).
 *
 * Keeping duration, easing curve, exit fallback margin, and closed shadow
 * clearance in one module prevents the four surfaces from drifting apart.
 */

export const SLIDE_PANEL_DURATION_MS = motion.medium
export const SLIDE_PANEL_EASING = motion.easingPanel

/** Fallback buffer past `SLIDE_PANEL_DURATION_MS` when `transitionend` does not fire. */
export const SLIDE_PANEL_EXIT_BUFFER_MS = 40

/**
 * Edge drop shadow shared by center-area sliding panels (`QuakeTerminalPanel`
 * and `LauncherFullViewOverlay`).
 *
 * The closed reach is derived from offset + blur so a closed panel translates
 * past `-100%` by the exact distance its shadow extends, leaving no band of
 * shade along the clip edge while closed.
 */
export const SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX = 2
export const SLIDE_PANEL_EDGE_SHADOW_BLUR_PX = 8
export const SLIDE_PANEL_EDGE_SHADOW_REACH_PX = SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX + SLIDE_PANEL_EDGE_SHADOW_BLUR_PX
export const SLIDE_PANEL_EDGE_SHADOW_COLOR = 'rgb(from var(--shadow-color) r g b / 0.25)'

/**
 * Downward reach of `var(--shadow-medium)` from `contracts/design-tokens.json`:
 * light mode `0 10px 26px -4px` (32px) and dark mode `0 12px 30px -4px` (38px).
 * Used to clear the drop shadow of closed mobile sheets (`TabSheet`, `ChatOutline`)
 * completely behind their clip edge.
 */
export const SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX = 38

export type SlidePanelEdge = 'top' | 'bottom' | 'left' | 'right'

/** CSS `transition` value for a sliding panel's `transform`. */
export function slidePanelTransition(duration = `${SLIDE_PANEL_DURATION_MS}ms`): string {
  return `transform ${duration} ${SLIDE_PANEL_EASING}`
}

/** CSS `transition` value for a sliding sheet's scrim `opacity`. */
export function slideScrimTransition(duration = `${SLIDE_PANEL_DURATION_MS}ms`): string {
  return `opacity ${duration} ${SLIDE_PANEL_EASING}`
}

/**
 * Directional edge drop shadow for a center-area sliding panel anchored to
 * `edge` (`QuakeTerminalPanel`, `LauncherFullViewOverlay`).
 */
export function slideEdgeShadow(edge: SlidePanelEdge): string {
  switch (edge) {
    case 'top':
      return `0 ${SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX}px ${SLIDE_PANEL_EDGE_SHADOW_BLUR_PX}px ${SLIDE_PANEL_EDGE_SHADOW_COLOR}`
    case 'bottom':
      return `0 -${SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX}px ${SLIDE_PANEL_EDGE_SHADOW_BLUR_PX}px ${SLIDE_PANEL_EDGE_SHADOW_COLOR}`
    case 'left':
      return `${SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX}px 0 ${SLIDE_PANEL_EDGE_SHADOW_BLUR_PX}px ${SLIDE_PANEL_EDGE_SHADOW_COLOR}`
    case 'right':
      return `-${SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX}px 0 ${SLIDE_PANEL_EDGE_SHADOW_BLUR_PX}px ${SLIDE_PANEL_EDGE_SHADOW_COLOR}`
  }
}

/**
 * Off-screen `transform` for a closed panel anchored to `edge`, clearing both
 * its own box (`100%`) and `shadowReachPx` of drop shadow outside the clip.
 */
export function slideClosedTransform(edge: SlidePanelEdge, shadowReachPx: number): string {
  switch (edge) {
    case 'top':
      return `translateY(calc(-100% - ${shadowReachPx}px))`
    case 'bottom':
      return `translateY(calc(100% + ${shadowReachPx}px))`
    case 'left':
      return `translateX(calc(-100% - ${shadowReachPx}px))`
    case 'right':
      return `translateX(calc(100% + ${shadowReachPx}px))`
  }
}
