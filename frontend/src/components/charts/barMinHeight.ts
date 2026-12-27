// Post-layout minimum bar height floor for TanStack Charts `barY` marks.
//
// Adjusts `SceneRect` geometry in pixel space via public `createMark`, keeping
// data values untouched, preserving zero-height anchors, and redistributing
// stacked deficits from taller segments in the same column so column tops
// never exceed their true total or `yMax`.

import type {
  ChartMark,
  ChartValue,
  MarkRenderContext,
  MarkScene,
  SceneNode,
  SceneRect,
} from '@tanstack/charts'
import { createMark } from '@tanstack/charts'

export interface MinBarHeightOptions {
  /** Minimum rendered pixel height for non-zero bars. */
  minHeight: number
  /**
   * When `true`, segments in each column stack upward from the baseline and
   * borrow any height deficit proportionally from taller segments with slack.
   */
  stacked: boolean
  /** Y scale identifier used by the wrapped mark (defaults to `'y'`). */
  yScale?: string | undefined
}

function updateRectGeometry(
  rect: SceneRect,
  nextY: number,
  nextHeight: number,
  nextPointY: number,
): SceneRect {
  const existingPoint = rect.interaction?.point
  return {
    ...rect,
    y: nextY,
    height: nextHeight,
    ...(rect.interaction && existingPoint
      ? {
          interaction: {
            ...rect.interaction,
            point: {
              ...existingPoint,
              y: nextPointY,
            },
          },
        }
      : {}),
  }
}

function adjustStackedRects(
  children: readonly SceneNode[],
  context: MarkRenderContext,
  minHeight: number,
  yScaleId: string,
): SceneNode[] {
  const result = [...children]
  const columns = new Map<string, Array<{ index: number, rect: SceneRect }>>()

  for (let i = 0; i < result.length; i++) {
    const node = result[i]!
    if (node.kind !== 'rect')
      continue
    const point = node.interaction?.point
    if (!point || typeof point.yValue !== 'number' || !Number.isFinite(point.yValue) || point.yValue <= 0)
      continue
    const columnKey = String(point.xValue)
    let bucket = columns.get(columnKey)
    if (!bucket) {
      bucket = []
      columns.set(columnKey, bucket)
    }
    bucket.push({ index: i, rect: node })
  }

  const yScale = context.scales[yScaleId]
  const zeroY = yScale ? yScale.map(0) : Number.NaN
  const plotTop = context.chart.y

  for (const entries of columns.values()) {
    const needsFloor = entries.some(entry => entry.rect.height < minHeight)
    if (!needsFloor)
      continue

    // Sort bottom-to-top in SVG screen space (largest y + height is closest to baseline).
    entries.sort((a, b) => {
      const bottomDiff = (b.rect.y + b.rect.height) - (a.rect.y + a.rect.height)
      return bottomDiff !== 0 ? bottomDiff : a.index - b.index
    })

    let totalRaw = 0
    let totalFloored = 0
    let totalSlack = 0
    for (const entry of entries) {
      totalRaw += entry.rect.height
      const floored = Math.max(entry.rect.height, minHeight)
      totalFloored += floored
      if (entry.rect.height > minHeight)
        totalSlack += entry.rect.height - minHeight
    }

    const deficit = totalFloored - totalRaw
    const borrowable = totalSlack > 0 ? Math.min(deficit, totalSlack) : 0
    const firstBottom = entries[0]!.rect.y + entries[0]!.rect.height
    const baseline = Number.isFinite(zeroY) ? zeroY : firstBottom

    let cursor = baseline
    for (const entry of entries) {
      const raw = entry.rect.height
      let adjustedHeight = Math.max(raw, minHeight)
      if (borrowable > 0 && raw > minHeight) {
        const share = ((raw - minHeight) / totalSlack) * borrowable
        adjustedHeight = Math.max(minHeight, raw - share)
      }
      const nextY = Math.max(plotTop, cursor - adjustedHeight)
      const clampedHeight = Math.max(0, cursor - nextY)
      result[entry.index] = updateRectGeometry(entry.rect, nextY, clampedHeight, nextY)
      cursor = nextY
    }
  }

  return result
}

function adjustUnstackedRects(
  children: readonly SceneNode[],
  minHeight: number,
): SceneNode[] {
  let changed = false
  const result = children.map((node) => {
    if (node.kind !== 'rect')
      return node
    const point = node.interaction?.point
    if (!point || typeof point.yValue !== 'number' || !Number.isFinite(point.yValue) || point.yValue === 0)
      return node
    if (node.height >= minHeight)
      return node

    changed = true
    if (point.yValue > 0) {
      const bottom = node.y + node.height
      const nextY = bottom - minHeight
      return updateRectGeometry(node, nextY, minHeight, nextY)
    }
    const top = node.y
    return updateRectGeometry(node, top, minHeight, top + minHeight)
  })
  return changed ? result : [...children]
}

function adjustBarScene<TDatum, TXValue extends ChartValue, TYValue extends ChartValue>(
  scene: MarkScene<TDatum, TXValue, TYValue>,
  context: MarkRenderContext,
  options: MinBarHeightOptions,
): MarkScene<TDatum, TXValue, TYValue> {
  const yScaleId = options.yScale ?? 'y'
  const nodes = scene.nodes.map((node) => {
    if (node.kind !== 'group')
      return node
    const children = options.stacked
      ? adjustStackedRects(node.children, context, options.minHeight, yScaleId)
      : adjustUnstackedRects(node.children, options.minHeight)
    return { ...node, children }
  })
  return { ...scene, nodes }
}

/**
 * Wrap a `barY` mark so tiny non-zero bars stay visible (`>= minHeight` px)
 * while zero-value bars and empty-bucket anchors remain `0px` tall.
 */
export function withMinBarHeight<
  TDatum,
  TXValue extends ChartValue,
  TYValue extends ChartValue,
  TXScaleId extends string = 'x',
  TYScaleId extends string = 'y',
>(
  inner: ChartMark<TDatum, TXValue, TYValue, TXValue, TYValue, TXScaleId, TYScaleId>,
  options: MinBarHeightOptions,
): ChartMark<TDatum, TXValue, TYValue, TXValue, TYValue, TXScaleId, TYScaleId> {
  return createMark<TDatum, TXValue, TYValue, TXScaleId, TYScaleId>(
    (context) => {
      const initialized = inner.initialize(context)
      return {
        ...initialized,
        render: renderCtx => adjustBarScene(initialized.render(renderCtx), renderCtx, options),
        ...(initialized.resolveLayout
          ? {
              resolveLayout: (layoutCtx) => {
                const resolved = initialized.resolveLayout!(layoutCtx)
                return {
                  ...resolved,
                  render: renderCtx => adjustBarScene(resolved.render(renderCtx), renderCtx, options),
                }
              },
            }
          : {}),
      }
    },
    inner.motion,
    inner.renderer,
  )
}
