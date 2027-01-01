import { globalStyle, style } from '@vanilla-extract/css'
import { appUiSurfaceReset } from '~/styles/appUiSurface.css'
import { frostedOverlayProperties } from '~/styles/popover.css'

export const SIDE_CHAT_CARD_WIDTH = 430

/** The element with the `popover` attribute. The layer sets its place and its greatest height. */
export const surface = style({
  ...appUiSurfaceReset,
  ...frostedOverlayProperties,
  position: 'fixed',
  inset: 'auto',
  margin: 0,
  zIndex: 40,
  width: `min(${SIDE_CHAT_CARD_WIDTH}px, calc(100vw - 24px))`,
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
  color: 'var(--foreground)',
})

/** The phone layout: a sheet at the bottom edge. */
export const sheet = style({
  width: '100vw',
  maxWidth: 'none',
  borderInline: 'none',
  borderBottom: 'none',
  borderRadius: 'var(--radius-large) var(--radius-large) 0 0',
  paddingBottom: 'max(var(--space-3), env(safe-area-inset-bottom))',
})

globalStyle(`${surface}:not(${sheet}) [data-side-chat-header]`, {
  cursor: 'grab',
  touchAction: 'none',
  userSelect: 'none',
})
