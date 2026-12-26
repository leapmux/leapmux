// Single lazy dynamic-import chunk entry for all interactive charts.
// Consumers load this module via `~/components/charts/chartRuntime` so
// `@tanstack/charts/*` stays out of the main SPA bundle.

export { buildChartResultDefinition } from './buildChartResultDefinition'
export { buildStackedBarChartDefinition, tagTopYTickLabel } from './buildStackedBarChartDefinition'
export { ChartSurface } from './ChartSurface'
export { createWarmPrecisionTooltipOptions } from './chartTheme'
