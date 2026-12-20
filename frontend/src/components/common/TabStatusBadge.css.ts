import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const status = style({
  // Keep the compact badge's minimum width for the dot and its padding.
  // The space before the text must disappear when only the dot fits.
  gap: 0,
  flex: '0 2 auto',
  maxWidth: '96px',
})

/** The tooltip shows the full text when the label shrinks. */
export const text = style([clippedText, {}])

/**
 * The dot that stands for a status without a progress, so a tile too small to
 * show the text still shows that the tab has a status, in its tone. When a
 * status carries a progress percentage, `TabProgressWash` already fills the
 * compact tile, so no dot is drawn beside the text.
 */
export const dot = style({
  flexShrink: 0,
  width: '6px',
  height: '6px',
  borderRadius: '50%',
  backgroundColor: 'currentColor',
})

// Space the text away from the dot when both fit; omitting the dot on progress
// statuses leaves no leading gap inside the pill.
globalStyle(`${dot} + ${text}`, {
  textIndent: 'var(--space-1)',
})

// A compact tile hides the tab's title, and the status text with it: a
// text-only status collapses down to its dot, while a progress status hides
// the empty pill because `TabProgressWash` already fills the compact tile.
globalStyle(`[data-tile-size="compact"] ${text}`, {
  display: 'none',
})

globalStyle(`[data-tile-size="compact"] ${status}:not(:has(${dot}))`, {
  display: 'none',
})
