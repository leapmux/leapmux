import { globalStyle, style } from '@vanilla-extract/css'

/** Class name excluded from Panzoom pointer panning (toolbar controls and interactive overlays). */
export const PANZOOM_EXCLUDE_CLASS = 'panzoom-exclude'

const toolbarClearance = 'calc(28px + var(--space-2) * 2)'

export const viewport = style({
  position: 'relative',
  width: '100%',
  height: '100%',
  overflow: 'hidden',
  outline: 'none',
  selectors: {
    '&:focus-visible': {
      outline: '2px solid var(--ring, var(--foreground))',
      outlineOffset: '-2px',
    },
  },
})

export const surface = style({
  width: '100%',
  height: '100%',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  boxSizing: 'border-box',
  padding: `${toolbarClearance} var(--space-4) var(--space-4)`,
})

/**
 * Applied only once `contentSize` is known. Prevents oversized direct children
 * (`<img>`) and wrapper-nested Mermaid `<svg>` elements (whose inline style carries
 * `max-width: 100%; height: auto`) from double-shrinking in `fit` mode or clamping
 * in `actual` mode, while leaving `contentSize === null` fallback containment intact.
 */
export const surfaceSized = style({})

globalStyle(`${surfaceSized} > *`, {
  flexShrink: 0,
  maxWidth: 'none !important',
  maxHeight: 'none !important',
})

globalStyle(`${surfaceSized} svg`, {
  flexShrink: 0,
  maxWidth: 'none !important',
  maxHeight: 'none !important',
})

/** Applied when `allowTextSelection` is enabled so SVG text nodes remain selectable. */
export const surfaceSelectable = style({})

globalStyle(`${surfaceSelectable} svg text, ${surfaceSelectable} svg tspan`, {
  userSelect: 'text',
  cursor: 'text',
})

export const toolbar = style({
  'position': 'absolute',
  'top': 'var(--space-2)',
  'left': 'var(--space-3)',
  'zIndex': 10,
  'display': 'flex',
  'alignItems': 'center',
  'borderRadius': 'var(--radius-small)',
  'border': '1px solid var(--border)',
  'backgroundColor': 'var(--card)',
  'opacity': 0.85,
  'transition': 'opacity var(--transition)',
  ':hover': {
    opacity: 1,
  },
  ':focus-within': {
    opacity: 1,
  },
})

export const toolbarButton = style({
  all: 'unset',
  boxSizing: 'border-box',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '28px',
  height: '28px',
  cursor: 'pointer',
  color: 'var(--muted-foreground)',
  transition: 'color 0.1s, background-color 0.1s',
  selectors: {
    '&:first-child': {
      borderRadius: 'var(--radius-small) 0 0 var(--radius-small)',
    },
    '&:last-child': {
      borderRadius: '0 var(--radius-small) var(--radius-small) 0',
    },
    '&:hover': {
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring, var(--foreground))',
      outlineOffset: '-2px',
    },
  },
})

export const toolbarLabel = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  minWidth: '48px',
  height: '28px',
  paddingInline: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  userSelect: 'none',
  whiteSpace: 'nowrap',
})

export const toolbarTextButton = style({
  all: 'unset',
  boxSizing: 'border-box',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '28px',
  paddingInline: 'var(--space-2)',
  cursor: 'pointer',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  transition: 'color 0.1s, background-color 0.1s',
  selectors: {
    '&:last-child': {
      borderRadius: '0 var(--radius-small) var(--radius-small) 0',
    },
    '&:hover': {
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring, var(--foreground))',
      outlineOffset: '-2px',
    },
  },
})

export const toolbarDivider = style({
  width: '1px',
  height: '16px',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
  marginInline: 'var(--space-1)',
})

export const toolbarExtra = style({
  display: 'flex',
  alignItems: 'center',
})

export const imageCheckerboard = style({
  backgroundImage: 'repeating-conic-gradient(rgba(128,128,128,0.15) 0% 25%, transparent 0% 50%)',
  backgroundSize: '16px 16px',
  border: '1px solid var(--border)',
})
