import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const status = style({
  // Keep the compact badge's minimum width for the ring and its padding.
  // The space before the text must disappear when only the ring fits.
  gap: 0,
  flex: '0 2 auto',
  maxWidth: '96px',
})

/** The tooltip shows the full text when the label shrinks. */
export const text = style([
  clippedText,
  { textIndent: 'var(--space-1)' },
])

/**
 * The progress, as a ring that fills clockwise: a conic gradient up to the
 * percentage, masked to a ring. The sizes are a glyph's, not spacing, so the
 * `--space-N` scale does not apply to them.
 */
export const ring = style({
  flexShrink: 0,
  width: '10px',
  height: '10px',
  borderRadius: '50%',
  background: `conic-gradient(currentColor var(--tab-status-progress, 0%), var(--border) 0)`,
  mask: 'radial-gradient(farthest-side, transparent calc(100% - 3px), #000 calc(100% - 3px))',
})

/**
 * The dot that stands for a status without a progress, so a tile too small to
 * show the text still shows that the tab has a status, in its tone.
 */
export const dot = style({
  flexShrink: 0,
  width: '6px',
  height: '6px',
  borderRadius: '50%',
  backgroundColor: 'currentColor',
})

// A compact tile hides the tab's title, and the status text with it: the
// ring or the dot still shows that the tab has a status, in its tone.
globalStyle(`[data-tile-size="compact"] ${text}`, {
  display: 'none',
})
