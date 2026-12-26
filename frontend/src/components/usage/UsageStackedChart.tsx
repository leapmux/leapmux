import type { SceneNode } from '@tanstack/charts'
import type { JSX } from 'solid-js'
import type { StackedBarRow } from '~/components/charts/buildStackedBarChartDefinition'
import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { niceAxisCeil } from '~/components/charts/chartFormatters'
import { useChartRuntime } from '~/components/charts/chartRuntime'
import { formatShortMonthDay, formatUsdMicros } from '~/lib/usageAggregation'
import { formatCompactTokens } from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export type UsageChartMetric = 'tokens' | 'cost'
export type UsageSeriesKey = 'cacheRead' | 'cacheWrite' | 'uncachedInput' | 'output' | 'reasoning'

interface SeriesSpec {
  key: UsageSeriesKey
  label: string
  color: string
  fill: string
  readTokens: (t: TokenBucketTotals) => bigint
}

/** Bottom-to-top stacking order (Cache read sits on top so toggling it cleanly rescales the rest). */
const STACK_ORDER: readonly SeriesSpec[] = [
  {
    key: 'uncachedInput',
    label: 'Uncached input',
    color: 'var(--usage-series-input)',
    fill: 'var(--usage-series-input)',
    readTokens: t => t.uncachedInputTokens,
  },
  {
    key: 'output',
    label: 'Output',
    color: 'var(--usage-series-output)',
    fill: 'var(--usage-series-output)',
    readTokens: t => t.nonReasoningOutputTokens,
  },
  {
    key: 'reasoning',
    label: 'Reasoning',
    color: 'var(--usage-series-reasoning)',
    fill: 'var(--usage-series-reasoning)',
    readTokens: t => t.reasoningTokens,
  },
  {
    key: 'cacheWrite',
    label: 'Cache write',
    color: 'var(--usage-series-cache-write)',
    fill: 'var(--usage-series-cache-write)',
    readTokens: t => t.cacheWriteTokens,
  },
  {
    key: 'cacheRead',
    label: 'Cache read',
    color: 'var(--usage-series-cache-read)',
    fill: 'color-mix(in srgb, var(--usage-series-cache-read) 60%, transparent)',
    readTokens: t => t.cacheReadTokens,
  },
]

const TOKEN_SERIES_ORDER: readonly string[] = STACK_ORDER.map(spec => spec.key)
const COST_SERIES_ORDER: readonly string[] = ['cost']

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

interface UsageStackedBarRow extends StackedBarRow {
  readonly bucket: MergedTimeSeriesBucket
}

const CHART_HEIGHT_PX = 220

/**
 * Format a numeric Usage chart Y-axis or peak value for either token counts
 * (delegating to `formatCompactTokens`) or estimated USD micro-dollars.
 */
export function formatUsageAxisValue(value: number, metric: UsageChartMetric): string {
  if (!Number.isFinite(value) || value <= 0) {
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

function shortBucketLabel(bucket: MergedTimeSeriesBucket, granularity: 'day' | 'hour'): string {
  if (granularity === 'hour')
    return bucket.label.slice(0, 5)
  return formatShortMonthDay(bucket.localDayKey)
}

function findTopYTickLabelKey(nodes: readonly SceneNode[]): string | undefined {
  let bestKey: string | undefined
  let bestY = Number.POSITIVE_INFINITY

  const walk = (list: readonly SceneNode[]) => {
    for (const node of list) {
      if (node.kind === 'group') {
        walk(node.children)
      }
      else if (node.kind === 'label' && node.key.startsWith('y-tick-label:')) {
        if (node.y < bestY) {
          bestY = node.y
          bestKey = node.key
        }
      }
    }
  }

  walk(nodes)
  return bestKey
}

/**
 * Stacked vertical bar chart for the 5 disjoint token buckets (or aggregate
 * estimated cost) backed by the lazy TanStack Charts runtime, with clickable
 * legend chips that smoothly rescale the Y-axis and a frosted Warm Precision
 * tooltip popover.
 */
export function UsageStackedChart(props: UsageStackedChartProps): JSX.Element {
  const [localHidden, setLocalHidden] = createSignal<Set<UsageSeriesKey>>(new Set())
  const { runtime, failed, retry } = useChartRuntime()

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

  const computed = createMemo(() => {
    const hidden = hiddenSet()
    const metric = props.metric
    const series = props.timeSeries

    let rawMax = 0
    let peakVal = 0
    let peakLabel = ''

    const categories: string[] = []
    const labelByKey = new Map<string, string>()
    const rows: UsageStackedBarRow[] = []

    for (const bucket of series) {
      const shortLabel = shortBucketLabel(bucket, props.granularity)
      categories.push(bucket.key)
      labelByKey.set(bucket.key, shortLabel)

      if (metric === 'cost') {
        const costMicros = bucket.costUsdMicros !== null
          ? Number(bucket.costUsdMicros)
          : 0
        if (costMicros > rawMax) {
          rawMax = costMicros
          peakVal = costMicros
          peakLabel = shortLabel
        }
        if (costMicros > 0) {
          rows.push({
            id: `${bucket.key}:cost`,
            categoryKey: bucket.key,
            seriesKey: 'cost',
            fill: 'var(--primary)',
            value: costMicros,
            bucket,
          })
        }
        continue
      }

      let colSum = 0
      for (const spec of STACK_ORDER) {
        if (hidden.has(spec.key))
          continue
        const value = Number(spec.readTokens(bucket.tokens))
        colSum += value
        if (value > 0) {
          rows.push({
            id: `${bucket.key}:${spec.key}`,
            categoryKey: bucket.key,
            seriesKey: spec.key,
            fill: spec.fill,
            value,
            bucket,
          })
        }
      }
      if (colSum > rawMax) {
        rawMax = colSum
        peakVal = colSum
        peakLabel = shortLabel
      }
    }

    const yMax = niceAxisCeil(rawMax)
    const yTickValues = yMax > 0
      ? [0, yMax / 3, (yMax * 2) / 3, yMax]
      : [0]

    return {
      categories,
      labelByKey,
      rows,
      yMax,
      yTickValues,
      peakVal,
      peakLabel,
    }
  })

  const chartDefinition = createMemo(() => {
    const rt = runtime()
    if (!rt)
      return undefined
    const data = computed()
    const metric = props.metric
    return rt.buildStackedBarChartDefinition<UsageStackedBarRow>({
      categories: data.categories,
      formatCategoryLabel: key => data.labelByKey.get(key) ?? key,
      rows: data.rows,
      seriesOrder: metric === 'cost' ? COST_SERIES_ORDER : TOKEN_SERIES_ORDER,
      yMax: data.yMax,
      yTickValues: data.yTickValues,
      formatYTick: value => formatUsageAxisValue(value, metric),
      crosshairFill: 'var(--hover-veil)',
      tooltip: rt.createWarmPrecisionTooltipOptions({
        customBody: true,
        anchor: 'group-center',
        placement: ['top', 'right', 'left', 'bottom'],
      }),
    })
  })

  const titleText = () => `${props.granularity === 'hour'
    ? 'Hourly'
    : 'Daily'} ${props.metric === 'cost'
    ? 'estimated cost'
    : 'token usage'}`

  return (
    <div class={styles.chartCard} data-testid="usage-stacked-chart">
      <div class={styles.sectionHead}>
        <div>
          <p class={styles.overline}>{titleText()}</p>
          <span class={styles.sectionMeta}>
            {props.metric === 'cost'
              ? 'The estimated cost at API prices, without the tokens that have no price'
              : 'Click Cache read below to hide it, and to see the other parts better'}
          </span>
        </div>
        <Show when={computed().peakVal > 0}>
          <span class={`${styles.tag} ${styles.tagPrimary} ${styles.tabular}`} data-testid="usage-chart-peak">
            Peak:
            {' '}
            {formatUsageAxisValue(computed().peakVal, props.metric)}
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
          <Show
            when={runtime()}
            fallback={(
              <Show
                when={failed()}
                fallback={<div class={styles.usageChartHost} aria-hidden="true" />}
              >
                <div class={styles.usageChartError} role="status">
                  <span>Could not load the chart renderer.</span>
                  <button type="button" class="outline small" onClick={retry}>
                    Retry
                  </button>
                </div>
              </Show>
            )}
          >
            {(rt) => {
              const Surface = rt().ChartSurface
              return (
                <Show when={chartDefinition()}>
                  {definition => (
                    <Surface
                      definition={definition()}
                      height={CHART_HEIGHT_PX}
                      ariaLabel={titleText()}
                      svgTestId="usage-chart-svg"
                      onRender={({ svg, scene }) => {
                        for (const el of svg.querySelectorAll('[data-testid="usage-chart-y-max"]'))
                          el.removeAttribute('data-testid')
                        const activeTopKey = findTopYTickLabelKey(scene.nodes)
                        if (!activeTopKey)
                          return
                        for (const label of svg.querySelectorAll('text[data-ts-key]')) {
                          if (label.getAttribute('data-ts-key') === activeTopKey) {
                            label.setAttribute('data-testid', 'usage-chart-y-max')
                            break
                          }
                        }
                      }}
                      renderTooltipBody={(ctx) => {
                        const bucket = (ctx.primaryPoint ?? ctx.points[0])?.datum.bucket
                        if (!bucket)
                          return null
                        const costText = bucket.costUsdMicros !== null
                          ? `${bucket.isEstimatedCost ? '~' : ''}${formatUsdMicros(bucket.costUsdMicros)}${bucket.isPartialCost ? '+' : ''}`
                          : null
                        return (
                          <div class={styles.usageTooltipCard} data-testid="usage-chart-tooltip">
                            <div class={styles.usageTooltipHeader}>
                              <span>{shortBucketLabel(bucket, props.granularity)}</span>
                              <span class={styles.usageTooltipMeta}>
                                {`${formatCompactTokens(bucket.totalTokens)} tok${costText ? ` · ${costText}` : ''}`}
                              </span>
                            </div>
                            <div class={styles.usageTooltipRows}>
                              <Show
                                when={props.metric === 'tokens'}
                                fallback={(
                                  <div class={styles.usageTooltipRow}>
                                    <span class={styles.swatch} style={{ 'background-color': 'var(--primary)' }} />
                                    <span class={styles.usageTooltipLabel}>Est. cost</span>
                                    <span class={styles.usageTooltipValue}>{costText ?? '$0.00'}</span>
                                  </div>
                                )}
                              >
                                <For each={LEGEND_ORDER}>
                                  {(spec) => {
                                    const hidden = () => hiddenSet().has(spec.key)
                                    return (
                                      <div
                                        class={hidden()
                                          ? `${styles.usageTooltipRow} ${styles.usageTooltipRowHidden}`
                                          : styles.usageTooltipRow}
                                      >
                                        <span class={styles.swatch} style={{ 'background-color': spec.color }} />
                                        <span class={styles.usageTooltipLabel}>{spec.label}</span>
                                        <span class={styles.usageTooltipValue}>
                                          {formatCompactTokens(spec.readTokens(bucket.tokens))}
                                        </span>
                                      </div>
                                    )
                                  }}
                                </For>
                              </Show>
                            </div>
                          </div>
                        )
                      }}
                    />
                  )}
                </Show>
              )
            }}
          </Show>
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
