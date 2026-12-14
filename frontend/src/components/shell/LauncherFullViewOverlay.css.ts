import { style } from '@vanilla-extract/css'
import { chipBase } from '~/styles/shared.css'
import {
  SLIDE_PANEL_EDGE_SHADOW_BLUR_PX,
  SLIDE_PANEL_EDGE_SHADOW_COLOR,
  SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX,
  SLIDE_PANEL_EDGE_SHADOW_REACH_PX,
  slideClosedTransform,
  slidePanelTransition,
} from '~/styles/slidePanel'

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
  'boxShadow': `0 ${SLIDE_PANEL_EDGE_SHADOW_OFFSET_PX}px ${SLIDE_PANEL_EDGE_SHADOW_BLUR_PX}px ${SLIDE_PANEL_EDGE_SHADOW_COLOR}`,
  'transform': 'none',
  'transition': slidePanelTransition(),
  'selectors': {
    '&[data-launcher-overlay-open="false"]': {
      transform: slideClosedTransform('top', SLIDE_PANEL_EDGE_SHADOW_REACH_PX),
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

/** Top-right labeled exit control for center-area Full view. */
export const overlayClose = style([
  chipBase,
  {
    'position': 'absolute',
    'top': 'var(--space-2)',
    'right': 'var(--space-3)',
    'zIndex': 2,
    'gap': 'var(--space-1)',
    'padding': 'var(--space-1) var(--space-2)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'color': 'var(--muted-foreground)',
    ':hover': {
      color: 'var(--foreground)',
      borderColor: 'var(--ring)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const overlayBody = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
})
