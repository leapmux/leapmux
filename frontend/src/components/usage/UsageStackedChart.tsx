import type { JSX } from 'solid-js'
import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { createEffect, createMemo, createSignal, For, Index, on, onCleanup, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { formatShortMonthDay, formatUsdMicros } from '~/lib/usageAggregation'
import { formatCompactTokens } from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export type UsageChartMetric = 'tokens' | 'cost'
export type UsageSeriesKey = 'cacheRead' | 'cacheWrite' | 'uncachedInput' | 'output' | 'reasoning'

interface SeriesSpec {
  key: UsageSeriesKey
  label: string
  color: string
  opacity?: number
  readTokens: (t: TokenBucketTotals) => bigint
}

/** Bottom-to-top stacking order (Cache Read sits on top so toggling it cleanly rescales the rest). */
const STACK_ORDER: readonly SeriesSpec[] = [
  {
    key: 'uncachedInput',
    label: 'Uncached Input',
    color: 'var(--usage-series-input)',
    readTokens: t => t.uncachedInputTokens,
  },
  {
    key: 'output',
    label: 'Output',
    color: 'var(--usage-series-output)',
    readTokens: t => t.nonReasoningOutputTokens,
  },
  {
    key: 'reasoning',
    label: 'Reasoning',
    color: 'var(--usage-series-reasoning)',
    readTokens: t => t.reasoningTokens,
  },
  {
    key: 'cacheWrite',
    label: 'Cache Write',
    color: 'var(--usage-series-cache-write)',
    readTokens: t => t.cacheWriteTokens,
  },
  {
    key: 'cacheRead',
    label: 'Cache Read',
    color: 'var(--usage-series-cache-read)',
    opacity: 0.6,
    readTokens: t => t.cacheReadTokens,
  },
]

/** Legend chip display order matching the Warm Precision mockup. */
const LEGEND_ORDER: readonly SeriesSpec[] = [
  STACK_ORDER[4]!,
  STACK_ORDER[3]!,
  STACK_ORDER[0]!,
  STACK_ORDER[1]!,
  STACK_ORDER[2]!,
]

export interface UsageStackedChartProps {
  timeSeries: readonly MergedTimeSeriesBucket[]
  totals: TokenBucketTotals
  metric: UsageChartMetric
  granularity: 'day' | 'hour'
  hiddenSeries?: ReadonlySet<UsageSeriesKey> | undefined
  onToggleSeries?: ((series: UsageSeriesKey) => void) | undefined
}

const CHART_WIDTH = 640
const CHART_HEIGHT = 220
const PLOT_LEFT = 46
const PLOT_RIGHT = 628
const PLOT_TOP = 20
const PLOT_BOTTOM = 180
const PLOT_HEIGHT = PLOT_BOTTOM - PLOT_TOP

function niceCeil(maxValue: number): number {
  if (!Number.isFinite(maxValue) || maxValue <= 0)
    return 1
  const exp = 10 ** Math.floor(Math.log10(maxValue))
  const fraction = maxValue / exp
  let nice: number
  if (fraction <= 1)
    nice = 1
  else if (fraction <= 1.2)
    nice = 1.2
  else if (fraction <= 1.5)
    nice = 1.5
  else if (fraction <= 2)
    nice = 2
  else if (fraction <= 3)
    nice = 3
  else if (fraction <= 5)
    nice = 5
  else if (fraction <= 6)
    nice = 6
  else if (fraction <= 9)
    nice = 9
  else
    nice = 10
  return nice * exp
}

function formatAxisValue(value: number, metric: UsageChartMetric): string {
  if (value <= 0) {
    return metric === 'cost'
      ? '$0'
      : '0'
  }
  if (metric === 'cost') {
    const usd = value / 1_000_000
    if (usd >= 10_000)
      return `$${(usd / 1_000).toFixed(1)}K`
    if (usd >= 100)
      return `$${Math.round(usd).toLocaleString('en-US')}`
    if (usd >= 1) {
      return `$${usd.toFixed(usd >= 10
        ? 0
        : 1)}`
    }
    return `$${usd.toFixed(2)}`
  }
  return formatCompactTokens(value)
}

/**
 * The transform that draws a segment spanning [y, y + height]: the plot's full height, scaled about
 * the baseline and moved up. A CSS transition on `transform` then animates a change of either, and
 * every engine applies it to SVG, WebKit in the desktop shell included. A transition of the `y` and
 * `height` attributes themselves does not work in every engine.
 */
function segmentTransform(y: number, height: number): string {
  return `translateY(${y + height - PLOT_BOTTOM}px) scaleY(${height / PLOT_HEIGHT})`
}

/** A segment collapsed onto the baseline, where the bars grow from. */
const COLLAPSED_SEGMENT = 'translateY(0px) scaleY(0)'

function shortBucketLabel(bucket: MergedTimeSeriesBucket, granularity: 'day' | 'hour'): string {
  if (granularity === 'hour')
    return bucket.label.slice(0, 5)
  return formatShortMonthDay(bucket.localDayKey)
}

/**
 * Hand-rolled inline SVG stacked bar chart for the 5 disjoint token buckets
 * with clickable legend chips that dynamically rescale the Y-axis and
 * `<Tooltip>` hover readouts on every bar column.
 */
export function UsageStackedChart(props: UsageStackedChartProps): JSX.Element {
  const [localHidden, setLocalHidden] = createSignal<Set<UsageSeriesKey>>(new Set())

  const hiddenSet = (): ReadonlySet<UsageSeriesKey> => props.hiddenSeries ?? localHidden()

  const toggleSeries = (key: UsageSeriesKey) => {
    if (props.onToggleSeries) {
      props.onToggleSeries(key)
      return
    }
    setLocalHidden((prev) => {
      const next = new Set(prev)
      if (next.has(key))
        next.delete(key)
      else
        next.add(key)
      return next
    })
  }

  // The bars grow from the baseline when the chart first has data. The first of two frames paints
  // them collapsed, so the change after it transitions.
  const [grown, setGrown] = createSignal(false)
  createEffect(on(() => props.timeSeries.length > 0, (hasData) => {
    if (!hasData) {
      setGrown(false)
      return
    }
    // Declared before the first request: an animation frame may run its callback at once, as in a
    // test, and the callback assigns this variable.
    let frame: number | undefined
    frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => setGrown(true))
    })
    onCleanup(() => {
      if (frame !== undefined)
        cancelAnimationFrame(frame)
    })
  }))

  const computed = createMemo(() => {
    const hidden = hiddenSet()
    const metric = props.metric
    const series = props.timeSeries

    let rawMax = 0
    let peakVal = 0
    let peakLabel = ''

    const columns = series.map((bucket) => {
      if (metric === 'cost') {
        const costMicros = bucket.costUsdMicros !== null
          ? Number(bucket.costUsdMicros)
          : 0
        if (costMicros > rawMax) {
          rawMax = costMicros
          peakVal = costMicros
          peakLabel = shortBucketLabel(bucket, props.granularity)
        }
        return {
          bucket,
          shortLabel: shortBucketLabel(bucket, props.granularity),
          colSum: costMicros,
          segValues: [
            {
              key: 'cost',
              color: 'var(--primary)',
              opacity: undefined as number | undefined,
              value: costMicros,
            },
          ],
        }
      }

      let colSum = 0
      const segValues = STACK_ORDER.map((spec) => {
        const value = hidden.has(spec.key)
          ? 0
          : Number(spec.readTokens(bucket.tokens))
        colSum += value
        return {
          key: spec.key as string,
          color: spec.color,
          opacity: spec.opacity,
          value,
        }
      })
      if (colSum > rawMax) {
        rawMax = colSum
        peakVal = colSum
        peakLabel = shortBucketLabel(bucket, props.granularity)
      }
      return {
        bucket,
        shortLabel: shortBucketLabel(bucket, props.granularity),
        colSum,
        segValues,
      }
    })

    const yMax = niceCeil(rawMax)
    const count = Math.max(1, columns.length)
    const plotWidth = PLOT_RIGHT - PLOT_LEFT
    const slotWidth = plotWidth / count
    const barWidth = Math.max(4, Math.min(34, Math.floor(slotWidth * 0.68)))
    const labelStep = Math.max(1, Math.ceil(count / 12))

    const bars = columns.map((col, idx) => {
      const centerX = PLOT_LEFT + slotWidth * idx + slotWidth / 2
      const x = centerX - barWidth / 2
      let curY = PLOT_BOTTOM
      const rects = col.segValues.map(({ key, color, opacity, value }) => {
        const h = yMax > 0 && value > 0
          ? Math.max(1, Math.round((value / yMax) * PLOT_HEIGHT))
          : 0
        curY -= h
        return {
          key,
          color,
          opacity,
          x,
          y: curY,
          width: barWidth,
          height: h,
        }
      })
      return {
        bucket: col.bucket,
        shortLabel: col.shortLabel,
        showLabel: idx % labelStep === 0 || idx === count - 1,
        centerX,
        colSum: col.colSum,
        rects,
      }
    })

    return {
      yMax,
      yMid2: (yMax * 2) / 3,
      yMid1: yMax / 3,
      peakVal,
      peakLabel,
      bars,
    }
  })

  const buildBucketTooltip = (bucket: MergedTimeSeriesBucket): string => {
    const t = bucket.tokens
    const costPart = bucket.costUsdMicros !== null
      ? ` · ${bucket.isEstimatedCost ? '~' : ''}${formatUsdMicros(bucket.costUsdMicros)}${bucket.isPartialCost ? '+' : ''}`
      : ''
    return `${shortBucketLabel(bucket, props.granularity)}: ${formatCompactTokens(bucket.totalTokens)} tok${costPart} (In ${formatCompactTokens(t.uncachedInputTokens)}, Cache R ${formatCompactTokens(t.cacheReadTokens)}, Cache W ${formatCompactTokens(t.cacheWriteTokens)}, Out ${formatCompactTokens(t.nonReasoningOutputTokens)}, Rsn ${formatCompactTokens(t.reasoningTokens)})`
  }

  const titleText = () => `${props.granularity === 'hour'
    ? 'Hourly'
    : 'Daily'} ${props.metric === 'cost'
    ? 'Estimated Cost · Aggregate Per Bucket'
    : 'Token Usage · Disjoint Categories'}`

  return (
    <div class={styles.chartCard} data-testid="usage-stacked-chart">
      <div class={styles.sectionHead}>
        <div>
          <p class={styles.overline}>{titleText()}</p>
          <span class={styles.sectionMeta}>
            {props.metric === 'cost'
              ? 'Total API-equivalent estimated cost per bucket (unpriced tokens excluded)'
              : 'Click Cache Read below to rescale and inspect uncached input, output & reasoning'}
          </span>
        </div>
        <Show when={computed().peakVal > 0}>
          <span class={`${styles.tag} ${styles.tagPrimary} ${styles.tabular}`} data-testid="usage-chart-peak">
            Peak:
            {' '}
            {formatAxisValue(computed().peakVal, props.metric)}
            {' '}
            (
            {computed().peakLabel}
            )
          </span>
        </Show>
      </div>

      <Show
        when={props.timeSeries.length > 0}
        fallback={<div class={styles.emptyPane}>No usage recorded in this period.</div>}
      >
        <div class={styles.chartStage}>
          <svg
            class={styles.chartSvg}
            viewBox={`0 0 ${CHART_WIDTH} ${CHART_HEIGHT}`}
            role="img"
            aria-label={titleText()}
            data-testid="usage-chart-svg"
          >
            {/* Horizontal gridlines */}
            <line x1={PLOT_LEFT} y1={PLOT_TOP} x2={PLOT_RIGHT} y2={PLOT_TOP} stroke="var(--border)" stroke-dasharray="3 3" />
            <line x1={PLOT_LEFT} y1={PLOT_TOP + PLOT_HEIGHT / 3} x2={PLOT_RIGHT} y2={PLOT_TOP + PLOT_HEIGHT / 3} stroke="var(--border)" stroke-dasharray="3 3" />
            <line x1={PLOT_LEFT} y1={PLOT_TOP + (PLOT_HEIGHT * 2) / 3} x2={PLOT_RIGHT} y2={PLOT_TOP + (PLOT_HEIGHT * 2) / 3} stroke="var(--border)" stroke-dasharray="3 3" />
            <line x1={PLOT_LEFT} y1={PLOT_BOTTOM} x2={PLOT_RIGHT} y2={PLOT_BOTTOM} stroke="var(--border)" />

            {/* Y-axis labels */}
            <text x={PLOT_LEFT - 6} y={PLOT_TOP + 4} text-anchor="end" fill="var(--muted-foreground)" font-size="10" data-testid="usage-chart-y-max">
              {formatAxisValue(computed().yMax, props.metric)}
            </text>
            <text x={PLOT_LEFT - 6} y={PLOT_TOP + PLOT_HEIGHT / 3 + 4} text-anchor="end" fill="var(--muted-foreground)" font-size="10" data-testid="usage-chart-y-mid2">
              {formatAxisValue(computed().yMid2, props.metric)}
            </text>
            <text x={PLOT_LEFT - 6} y={PLOT_TOP + (PLOT_HEIGHT * 2) / 3 + 4} text-anchor="end" fill="var(--muted-foreground)" font-size="10" data-testid="usage-chart-y-mid1">
              {formatAxisValue(computed().yMid1, props.metric)}
            </text>
            <text x={PLOT_LEFT - 6} y={PLOT_BOTTOM + 4} text-anchor="end" fill="var(--muted-foreground)" font-size="10">
              {formatAxisValue(0, props.metric)}
            </text>

            {/*
              Stacked bars. Index, not For: the memo builds new bar objects on every change, and a
              For keyed on them would replace every element, so no transition could run. By
              position, a column keeps its elements, and a series toggle or a rescale animates.
            */}
            <g data-testid="usage-chart-bars">
              <Index each={computed().bars}>
                {(bar, colIdx) => (
                  <g data-col={colIdx}>
                    <Index each={bar().rects}>
                      {rect => (
                        <rect
                          class={styles.chartSegment}
                          data-series-rect={rect().key}
                          data-height={rect().height}
                          x={rect().x}
                          y={PLOT_TOP}
                          width={rect().width}
                          height={PLOT_HEIGHT}
                          rx={(rect().key === 'cacheRead' || rect().key === 'cost') && rect().height > 2
                            ? 2
                            : 0}
                          fill={rect().color}
                          opacity={rect().opacity}
                          style={{
                            'transform': grown()
                              ? segmentTransform(rect().y, rect().height)
                              : COLLAPSED_SEGMENT,
                            'transform-origin': `0 ${PLOT_BOTTOM}px`,
                          }}
                        />
                      )}
                    </Index>
                    <Show when={bar().showLabel}>
                      <text
                        x={bar().centerX}
                        y={PLOT_BOTTOM + 18}
                        text-anchor="middle"
                        fill="var(--muted-foreground)"
                        font-size="10"
                      >
                        {bar().shortLabel}
                      </text>
                    </Show>
                  </g>
                )}
              </Index>
            </g>
          </svg>

          {/* Accessible HTML overlay for <Tooltip> hover & keyboard readouts */}
          <div
            class={styles.chartHitOverlay}
            style={{ 'grid-template-columns': `repeat(${computed().bars.length}, minmax(0, 1fr))` }}
          >
            <Index each={computed().bars}>
              {bar => (
                <Tooltip text={buildBucketTooltip(bar().bucket)}>
                  <button
                    type="button"
                    class={styles.chartHitCol}
                    aria-label={buildBucketTooltip(bar().bucket)}
                  />
                </Tooltip>
              )}
            </Index>
          </div>
        </div>
      </Show>

      {/* Clickable Series Filter Chips (Tokens mode only — per-bucket cost is aggregate) */}
      <Show when={props.metric === 'tokens'}>
        <div class={styles.legendChips} role="group" aria-label="Token categories">
          <For each={LEGEND_ORDER}>
            {(spec) => {
              const isHidden = () => hiddenSet().has(spec.key)
              return (
                <button
                  type="button"
                  class={isHidden()
                    ? `${styles.legendChip} ${styles.legendChipOff}`
                    : styles.legendChip}
                  aria-pressed={!isHidden()}
                  data-series={spec.key}
                  onClick={() => toggleSeries(spec.key)}
                >
                  <span class={styles.swatch} style={{ 'background-color': spec.color }} />
                  <span>{spec.label}</span>
                  <span class={`${styles.mutedText} ${styles.tabular}`}>
                    {formatCompactTokens(spec.readTokens(props.totals))}
                  </span>
                </button>
              )
            }}
          </For>
        </div>
      </Show>
    </div>
  )
}
