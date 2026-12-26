import { globalStyle, style } from '@vanilla-extract/css'

/** Host wrapper around TanStack Charts' `.ts-chart-surface` SVG mount. */
export const chartHost = style({
  width: '100%',
  position: 'relative',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  vars: {
    '--ts-chart-1': 'var(--chart-series-1)',
    '--ts-chart-2': 'var(--chart-series-2)',
    '--ts-chart-3': 'var(--chart-series-3)',
    '--ts-chart-4': 'var(--chart-series-4)',
    '--ts-chart-5': 'var(--chart-series-5)',
    '--ts-chart-6': 'var(--chart-series-6)',
  },
})

/** Applied to `chartHost` when the parent container supplies explicit height/aspect ratio. */
export const chartHostFillHeight = style({
  height: '100%',
})

/**
 * Frosted Warm Precision surface for default TanStack Charts tooltips.
 *
 * All `--ts-chart-tooltip-*` custom properties are declared directly on the
 * tooltip element so they survive `moveToFallback()` when portaled onto
 * `document.body` outside `.ts-chart-host`.
 */
export const chartTooltipSurface = style({
  fontVariantNumeric: 'tabular-nums',
  // `-webkit-backdrop-filter` must precede `backdrop-filter`: LightningCSS
  // drops the unprefixed declaration when the prefixed one comes last.
  WebkitBackdropFilter: 'var(--overlay-backdrop)',
  backdropFilter: 'var(--overlay-backdrop)',
  vars: {
    '--ts-chart-tooltip-background': 'var(--overlay-surface)',
    '--ts-chart-tooltip-color': 'var(--foreground)',
    '--ts-chart-tooltip-border': '1px solid var(--overlay-border)',
    '--ts-chart-tooltip-border-radius': 'var(--radius-overlay)',
    '--ts-chart-tooltip-shadow': 'var(--overlay-shadow)',
    '--ts-chart-tooltip-padding': 'var(--space-2) var(--space-3)',
    '--ts-chart-tooltip-max-width': '280px',
    '--ts-chart-tooltip-font': '500 var(--text-section-header)/1.3 var(--font-sans)',
  },
})

/**
 * Neutral outer wrapper for charts that supply a custom `renderTooltipBody`.
 * TanStack Charts resets this element to transparent/borderless/paddingless
 * while the rendered inner card composes `floatingCardSurface`.
 */
export const chartCustomTooltipHost = style({
  fontVariantNumeric: 'tabular-nums',
})

/** Deterministic placeholder box shown while the lazy charting chunk loads. */
export const chartStagePlaceholder = style({
  width: '100%',
  height: '100%',
})

globalStyle(`.${chartHost} svg.ts-chart`, {
  display: 'block',
  overflow: 'visible',
})

globalStyle(`.${chartHost} svg.ts-chart text`, {
  fontFamily: 'var(--font-sans)',
  fontVariantNumeric: 'tabular-nums',
})

globalStyle(`.${chartHost} svg.ts-chart:focus-visible`, {
  outline: '2px solid var(--ring)',
  outlineOffset: '2px',
  borderRadius: 'var(--radius-medium)',
})
