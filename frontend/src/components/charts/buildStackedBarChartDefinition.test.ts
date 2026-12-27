import type { StackedBarRow } from './buildStackedBarChartDefinition'
import { createChartScene } from '@tanstack/charts'
import { describe, expect, it } from 'vitest'
import { buildStackedBarChartDefinition } from './buildStackedBarChartDefinition'

describe('buildStackedBarChartDefinition', () => {
  it('disables focusRing, configures minGap 16 ends-priority X-axis thinning, and renders spaced 30-day date ticks', () => {
    const categories = Array.from({ length: 30 }, (_, index) => `2026-12-${String(index + 1).padStart(2, '0')}`)
    const rows: StackedBarRow[] = categories.map((categoryKey, index) => ({
      id: `${categoryKey}:cacheRead`,
      categoryKey,
      seriesKey: 'cacheRead',
      fill: 'var(--chart-series-1)',
      value: (index + 1) * 100,
    }))

    const def = buildStackedBarChartDefinition({
      categories,
      formatCategoryLabel: key => `Dec ${Number(key.slice(-2))}`,
      rows,
      seriesOrder: ['cacheRead'],
      yMax: 3000,
      yTickValues: [0, 1000, 2000, 3000],
      formatYTick: value => String(value),
      crosshairFill: 'var(--hover-veil)',
    })

    expect(def.focus).toBe('group-x')
    expect(def.focusRing).toBe(false)

    const xAxis = def.scales?.x && typeof def.scales.x === 'object' && 'axis' in def.scales.x
      ? def.scales.x.axis
      : undefined
    expect(xAxis && typeof xAxis === 'object' && xAxis.tickLabels && typeof xAxis.tickLabels === 'object'
      ? xAxis.tickLabels.thin
      : undefined).toEqual({ minGap: 16, priority: 'ends' })

    const scene = createChartScene(def, { width: 640, height: 220 })
    const xTickLabels: string[] = []
    const walk = (nodes: typeof scene.nodes) => {
      for (const node of nodes) {
        if (node.kind === 'group')
          walk(node.children)
        else if (node.kind === 'label' && node.key.startsWith('x-tick-label:'))
          xTickLabels.push(node.text)
      }
    }
    walk(scene.nodes)

    // Keeps both ends visible while thinning intermediate ticks with comfortable spacing.
    expect(xTickLabels[0]).toBe('Dec 1')
    expect(xTickLabels.at(-1)).toBe('Dec 30')
    expect(xTickLabels.length).toBeLessThan(categories.length)
  })
})
