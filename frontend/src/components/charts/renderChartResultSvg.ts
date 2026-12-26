// Synchronous, DOM-free static SVG serializer for portable HTML chart export.
//
// Compiles the exact same `ChartDefinition` used by live `ChartResultBody`
// with `interactive: false` so exported SVGs contain zero `<script>` tags and
// keep CSS custom property references (`var(--chart-series-*)`, `var(--border)`).

import type { ChartResult } from '~/components/chat/model/chartResult'
import { createChartScene } from '@tanstack/charts'
import { renderChartSvg } from '@tanstack/charts/svg'
import { buildChartResultDefinition } from './buildChartResultDefinition'

export const EXPORT_CHART_WIDTH = 560
export const EXPORT_CHART_HEIGHT = 315

export function renderChartResultSvg(
  source: ChartResult,
  options?: {
    width?: number | undefined
    height?: number | undefined
    idPrefix?: string | undefined
  },
): string {
  const width = options?.width ?? EXPORT_CHART_WIDTH
  const height = options?.height ?? EXPORT_CHART_HEIGHT
  const definition = buildChartResultDefinition(source, { interactive: false })
  const scene = createChartScene(definition, { width, height })
  return renderChartSvg(scene, {
    ariaLabel: source.title || 'Chart',
    className: 'export-chart-svg',
    tabIndex: -1,
    ...(options?.idPrefix !== undefined ? { idPrefix: options.idPrefix } : {}),
  })
}
