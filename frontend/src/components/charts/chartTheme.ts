// Browser-only TanStack Charts motion and Warm Precision tooltip factories.
// Imported strictly inside the lazy chart runtime chunk (`chartRuntimeBundle.ts`).

import type { ChartRenderer, ChartTooltipInput, ChartTooltipOptions, ChartValue } from '@tanstack/charts'
import { motion } from '@tanstack/charts/motion'
import { tooltip } from '@tanstack/charts/tooltip'
import { portal } from '@tanstack/charts/tooltip/portal'
import { chartCustomTooltipHost, chartTooltipSurface } from './chartSurface.css'
import { WARM_PRECISION_MOTION_TRANSITION } from './chartThemeTokens'

/**
 * Create a Warm Precision keyed SVG motion renderer.
 *
 * Uses `initial: 'always'` when entrance motion is requested so the entrance
 * transition still runs after `adapter.prerender()` populates `<svg class="ts-chart">`.
 */
export function createChartMotionRenderer<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
>(initial: boolean): ChartRenderer<TDatum, TXValue, TYValue> {
  return motion<TDatum, TXValue, TYValue>({
    initial: initial ? 'always' : false,
    transition: WARM_PRECISION_MOTION_TRANSITION,
    respectReducedMotion: true,
    resize: false,
  })
}

export type WarmPrecisionTooltipOverrides<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
> = Partial<ChartTooltipOptions<TDatum, TXValue, TYValue>> & {
  /**
   * Set to `true` when the host supplies `renderTooltipBody` so the outer
   * tooltip element uses the neutral host class while the inner body composes
   * `floatingCardSurface`.
   */
  customBody?: boolean | undefined
}

/**
 * Build Warm Precision tooltip extension options backed by `@tanstack/charts/tooltip`
 * and top-layer `popover="manual"` portaling (`@tanstack/charts/tooltip/portal`).
 */
export function createWarmPrecisionTooltipOptions<
  TDatum = unknown,
  TXValue extends ChartValue = ChartValue,
  TYValue extends ChartValue = ChartValue,
>(
  overrides?: WarmPrecisionTooltipOverrides<TDatum, TXValue, TYValue>,
): ChartTooltipInput<TDatum, TXValue, TYValue, 'dom'> {
  const { customBody, ...restOverrides } = overrides ?? {}
  return {
    use: tooltip,
    portal,
    className: customBody ? chartCustomTooltipHost : chartTooltipSurface,
    showDelay: 40,
    hideDelay: 80,
    motion: false,
    ...restOverrides,
  }
}
