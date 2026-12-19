import { globalStyle, style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { floatingToolbarButtonSize, floatingToolbarClearance, iconButtonHover } from '~/styles/tokens'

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

/**
 * Unscaled stage wrapper that owns the asymmetric floating-toolbar clearance
 * padding so the Panzoom-transformed `surface` inside stays centered on its
 * true transform origin at every zoom level.
 */
export const stage = style({
  width: '100%',
  height: '100%',
  boxSizing: 'border-box',
  padding: `${floatingToolbarClearance} var(--space-4) var(--space-4)`,
  overflow: 'hidden',
})

export const surface = style({
  width: '100%',
  height: '100%',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
})

/**
 * Applied only once `contentSize` is known. Prevents oversized direct children
 * (`<img>`) and wrapper-nested Mermaid `<svg>` elements (whose inline style carries
 * `max-width: 100%; height: auto`) from double-shrinking in `fit` mode or clamping
 * in `actual` mode, while leaving `contentSize === null` fallback containment intact.
 */
export const surfaceSized = style({})

globalStyle(`${surfaceSized} > *, ${surfaceSized} svg`, {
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

const toolbarControlBase = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    height: floatingToolbarButtonSize,
    cursor: 'pointer',
    color: 'var(--muted-foreground)',
    transition: 'color 0.1s, background-color 0.1s',
    selectors: {
      '&:last-child': {
        borderRadius: '0 var(--radius-small) var(--radius-small) 0',
      },
      '&:hover:not(:disabled)': iconButtonHover,
      '&:focus-visible': {
        outline: '2px solid var(--ring, var(--foreground))',
        outlineOffset: '-2px',
      },
    },
  },
])

export const toolbarButton = style([
  toolbarControlBase,
  {
    width: floatingToolbarButtonSize,
    selectors: {
      '&:first-child': {
        borderRadius: 'var(--radius-small) 0 0 var(--radius-small)',
      },
    },
  },
])

export const toolbarLabel = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  minWidth: '48px',
  height: floatingToolbarButtonSize,
  paddingInline: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  userSelect: 'none',
  whiteSpace: 'nowrap',
})

export const toolbarTextButton = style([
  toolbarControlBase,
  {
    paddingInline: 'var(--space-2)',
    fontSize: 'var(--text-8)',
  },
])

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

// Keep the transparency checkerboard on the unscaled stage instead of the
// transformed <img>: a gradient background on a scaled full-resolution <img>
// disables WebKit's direct image-layer fast path and forces a large tiled
// backing store that can exhaust iOS WebContent memory during pinch-zoom.
export const stageCheckerboard = style({
  backgroundImage: 'linear-gradient(45deg, rgba(128,128,128,0.12) 25%, transparent 25%), linear-gradient(-45deg, rgba(128,128,128,0.12) 25%, transparent 25%), linear-gradient(45deg, transparent 75%, rgba(128,128,128,0.12) 75%), linear-gradient(-45deg, transparent 75%, rgba(128,128,128,0.12) 75%)',
  backgroundSize: '16px 16px',
  backgroundPosition: '0 0, 0 8px, 8px -8px, -8px 0',
})

// Hairline frame around the rendered <img> so transparent or edge-blending
// rasters and SVGs remain distinct from the full-stage checkerboard without
// putting a gradient background on the scaled image layer.
export const imageFrame = style({
  border: '1px solid var(--border)',
})
