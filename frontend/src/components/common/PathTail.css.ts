import { style } from '@vanilla-extract/css'

/**
 * Single-line path display that truncates the parent prefix first so the final
 * path segment (file or folder name) stays visible in narrow containers.
 */
export const pathTail = style({
  display: 'inline-flex',
  alignItems: 'baseline',
  minWidth: 0,
  maxWidth: '100%',
})

export const pathTailPrefix = style({
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
})

export const pathTailPrefixMuted = style({
  color: 'var(--muted-foreground)',
})

export const pathTailSep = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const pathTailName = style({
  flexShrink: 0,
  maxWidth: '100%',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const pathTailNameStrong = style({
  fontWeight: 'var(--font-medium)',
})
