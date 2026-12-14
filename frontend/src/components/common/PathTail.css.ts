import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

/**
 * Single-line path display that truncates the parent prefix first so the final
 * path segment (file or folder name) stays visible in narrow containers.
 */
export const pathTail = style({
  display: 'inline-flex',
  alignItems: 'baseline',
  minWidth: 0,
  maxWidth: '100%',
  overflowX: 'clip',
  overflowY: 'visible',
})

export const pathTailPrefix = style([clippedText])

export const pathTailPrefixMuted = style({
  color: 'var(--muted-foreground)',
})

export const pathTailSep = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const pathTailName = style([
  clippedText,
  {
    flexShrink: 0,
    maxWidth: '100%',
  },
])

// Reserve one character for the preceding `/` or `\` separator so a long final
// segment ellipsizes cleanly inside `.pathTail` instead of overflowing by `sep`.
export const pathTailNameWithSep = style({
  maxWidth: 'calc(100% - 1ch)',
})

export const pathTailNameStrong = style({
  fontWeight: 'var(--font-medium)',
})
