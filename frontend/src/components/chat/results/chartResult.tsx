import type { JSX } from 'solid-js'
import type { ChartResult } from '../model/chartResult'
import { createMemo, For, Show } from 'solid-js'
import { CHART_MAX_POINTS, CHART_MAX_SERIES, chartHasData, chartSeriesId, chartSeriesName, seriesPoints, seriesValues } from '../model/chartResult'
import {
  chartAxisLabel,
  chartAxisLine,
  chartBody,
  chartCanvas,
  chartDescription,
  chartHeading,
  chartLegend,
  chartLegendEntry,
  chartLegendSwatch,
  chartNotice,
  chartSeriesLine,
  chartTable,
  linkedChart,
  selectedChartCategory,
  SERIES_COLORS,
} from './chartResult.css'

import {
  CARTESIAN_CHART_SHAPES,
  CHART_HEIGHT,
  CHART_PAD,
  CHART_PLOT,
  CHART_WIDTH,
  chartArcPath,
  chartAxisNumber,
  chartCircularArcs,
  chartPointBlock,
  chartPointRange,
  chartPointRows,
  chartShapeOf,
  chartValueBlock,
  chartValueColumns,
  chartValueRange,
  CIRCULAR_CHART_SHAPES,
} from './chartSvgGeometry'

export function chartCopyableText(source: ChartResult): string {
  if (source.error)
    return source.error
  return [
    chartValueBlock(source),
    chartPointBlock(source),
  ]
    .filter(block => block.length > 0)
    .map(block => block.map(line => line.join('\t')).join('\n'))
    .join('\n\n')
}

function color(index: number): string {
  // The modulo keeps the index inside the table; `?? ''` is the type-level guard alone.
  return SERIES_COLORS[index % SERIES_COLORS.length] ?? ''
}

/**
 * The legend of a pie or a doughnut, which identifies its SLICES.
 *
 * `CircularChart` colours each wedge by the value's index and draws no text of its
 * own, so the series legend below identifies neither the wedges nor their colours: a
 * three-region pie drew one swatch captioned with the dataset's name, in the first
 * region's colour. The slice labels live in `source.labels`, and this is the only
 * surface that states them.
 */
function CircularLegend(props: { source: ChartResult }): JSX.Element {
  const values = () => {
    const first = props.source.series[0]
    return first
      ? seriesValues(first)
      : []
  }
  return (
    <Show when={values().length > 0 && props.source.labels.length > 0}>
      <div class={chartLegend}>
        <For each={values()}>
          {(value, index) => (
            // A zero draws no wedge, so it earns no swatch either.
            <Show when={value > 0}>
              <span class={chartLegendEntry}>
                <span
                  class={chartLegendSwatch}
                  style={{
                    'background-color': color(index()),
                  }}
                />
                {props.source.labels[index()] ?? `#${index() + 1}`}
              </span>
            </Show>
          )}
        </For>
      </div>
    </Show>
  )
}

function ChartLegend(props: { source: ChartResult }): JSX.Element {
  return (
    <Show when={props.source.series.length > 1 || props.source.series.some(series => series.label)}>
      <div class={chartLegend}>
        <For each={props.source.series}>
          {(series, index) => (
            <Show when={series.label}>
              <span class={chartLegendEntry} data-artifact-element={series.label} data-artifact-element-id={chartSeriesId(series, index())}>
                <span
                  class={chartLegendSwatch}
                  style={{
                    'background-color': color(index()),
                  }}
                />
                {series.label}
              </span>
            </Show>
          )}
        </For>
      </div>
    </Show>
  )
}

interface ChartCategorySelection {
  selectedIndex: number | undefined
  select: (index: number) => void
}

/**
 * A bar, line, area, scatter or bubble chart.
 *
 * One plane serves all five, because they differ only in what they put at each
 * coordinate: a rectangle, a vertex, a filled polygon or a dot.
 */
function CartesianChart(props: { source: ChartResult, selection?: ChartCategorySelection | undefined }): JSX.Element {
  // MEMOS, not plain functions. Every mark reads several of these, and a `<rect>`
  // read `valueRange` six times, `categories` three times and `barSeries` four times
  // -- each one a full walk of the chart. The cost was the point count times the
  // SQUARE of the series count, paid again on every reactive read and on every
  // remount the virtual list performs.
  const range = createMemo(() => chartValueRange(props.source))
  const xRange = createMemo(() => chartPointRange(props.source))
  const y = (value: number) => {
    const { min, max } = range()
    return CHART_PAD.top + CHART_PLOT.h - ((value - min) / (max - min)) * CHART_PLOT.h
  }
  const categories = createMemo(() => Math.max(
    props.source.labels.length,
    ...props.source.series.map(series => seriesValues(series).length),
    1,
  ))
  // The centre of category `index`, which every categorical shape shares.
  const centre = (index: number) => CHART_PAD.left + (CHART_PLOT.w / categories()) * (index + 0.5)
  const px = (value: number) => {
    const { min, max } = xRange()
    const fraction = min === max
      ? 0.5
      : (value - min) / (max - min)
    return CHART_PAD.left + fraction * CHART_PLOT.w
  }
  const barSeries = createMemo(() => props.source.series.filter(series => chartShapeOf(props.source, series) === 'bar'))
  // The position each bar series holds inside that group, by identity. A rectangle
  // needs its own offset, and `indexOf` answered it with a scan per rectangle.
  const barSlots = createMemo(() => new Map(barSeries().map((series, index) => [series, index] as const)))
  const barWidth = createMemo(() => (CHART_PLOT.w / categories()) * 0.7 / Math.max(barSeries().length, 1))
  // How many category names the axis draws, thinned so they never overlap.
  const labelStep = createMemo(() => Math.ceil(props.source.labels.length / 8) || 1)
  const categoryWidth = () => CHART_PLOT.w / categories()
  const selected = () => props.selection?.selectedIndex
  const accessibleTitle = () => {
    const title = props.source.title || 'Chart'
    if (!props.selection)
      return title
    const index = selected()
    return index === undefined
      ? `${title}. Use the arrow keys to select a data row.`
      : `${title}. Selected ${props.source.labels[index] ?? `row ${index + 1}`}.`
  }
  function selectFromPointer(event: MouseEvent & { currentTarget: SVGSVGElement }) {
    const selection = props.selection
    const chart = event.currentTarget
    const transform = chart.getScreenCTM()
    if (selection === undefined || transform === null)
      return
    const point = chart.createSVGPoint()
    point.x = event.clientX
    point.y = event.clientY
    const local = point.matrixTransform(transform.inverse())
    const index = Math.floor((local.x - CHART_PAD.left) / categoryWidth())
    if (index >= 0 && index < categories() && local.y >= CHART_PAD.top && local.y <= CHART_PAD.top + CHART_PLOT.h)
      selection.select(index)
  }
  function selectFromKeyboard(event: KeyboardEvent) {
    const selection = props.selection
    if (selection === undefined)
      return
    const current = selection.selectedIndex
    const last = categories() - 1
    let next: number
    switch (event.key) {
      case 'Home':
        next = 0
        break
      case 'End':
        next = last
        break
      case 'ArrowLeft':
        next = Math.max(0, (current ?? 0) - 1)
        break
      case 'ArrowRight':
        next = Math.min(last, (current ?? -1) + 1)
        break
      case 'Enter':
      case ' ':
        next = current ?? 0
        break
      default:
        return
    }
    event.preventDefault()
    selection.select(next)
  }

  return (
    <svg
      class={chartCanvas}
      classList={{ [linkedChart]: props.selection !== undefined }}
      viewBox={`0 0 ${CHART_WIDTH} ${CHART_HEIGHT}`}
      role={props.selection === undefined
        ? 'img'
        : 'group'}
      tabindex={props.selection === undefined
        ? undefined
        : 0}
      aria-label={accessibleTitle()}
      onClick={selectFromPointer}
      onKeyDown={selectFromKeyboard}
    >
      <Show when={selected() !== undefined && selected()! < categories()}>
        <rect class={selectedChartCategory} x={CHART_PAD.left + selected()! * categoryWidth()} y={CHART_PAD.top} width={categoryWidth()} height={CHART_PLOT.h} aria-hidden="true" />
      </Show>
      {/* The baseline sits at zero when the data crosses it, and at the floor otherwise. */}
      <line class={chartAxisLine} x1={CHART_PAD.left} y1={y(Math.max(range().min, 0))} x2={CHART_WIDTH - CHART_PAD.right} y2={y(Math.max(range().min, 0))} />
      <line class={chartAxisLine} x1={CHART_PAD.left} y1={CHART_PAD.top} x2={CHART_PAD.left} y2={CHART_PAD.top + CHART_PLOT.h} />
      <text class={chartAxisLabel} x={CHART_PAD.left - 4} y={CHART_PAD.top + 4} text-anchor="end">{chartAxisNumber(range().max)}</text>
      <text class={chartAxisLabel} x={CHART_PAD.left - 4} y={CHART_PAD.top + CHART_PLOT.h} text-anchor="end">{chartAxisNumber(range().min)}</text>

      <For each={props.source.series}>
        {(series, index) => {
          const shape = () => chartShapeOf(props.source, series)
          const stroke = () => color(index())
          const barIndex = () => barSlots().get(series) ?? 0
          return (
            <>
              <Show when={shape() === 'bar'}>
                <For each={seriesValues(series)}>
                  {(value, category) => {
                    const left = () => centre(category()) - (barWidth() * barSeries().length) / 2 + barWidth() * barIndex()
                    const zero = () => y(Math.max(range().min, 0))
                    return (
                      <rect
                        x={left()}
                        y={Math.min(y(value), zero())}
                        width={Math.max(barWidth() - 1, 1)}
                        height={Math.max(Math.abs(zero() - y(value)), 1)}
                        fill={stroke()}
                      />
                    )
                  }}
                </For>
              </Show>

              <Show when={shape() === 'line' || shape() === 'area'}>
                <Show when={shape() === 'area' && seriesValues(series).length > 0}>
                  <polygon
                    fill={stroke()}
                    fill-opacity="0.18"
                    points={[
                      `${centre(0)},${y(Math.max(range().min, 0))}`,
                      ...seriesValues(series).map((value, category) => `${centre(category)},${y(value)}`),
                      `${centre(seriesValues(series).length - 1)},${y(Math.max(range().min, 0))}`,
                    ].join(' ')}
                  />
                </Show>
                <polyline
                  class={chartSeriesLine}
                  stroke={stroke()}
                  points={seriesValues(series).map((value, category) => `${centre(category)},${y(value)}`).join(' ')}
                />
              </Show>

              <Show when={shape() === 'scatter' || shape() === 'bubble'}>
                <For each={seriesPoints(series)}>
                  {point => (
                    <circle
                      cx={px(point.x)}
                      cy={y(point.y)}
                      r={shape() === 'bubble'
                        ? (point.r === 0
                            ? 0
                            : Math.max(Math.min(point.r ?? 3, 20), 2))
                        : 3}
                      fill={stroke()}
                      fill-opacity={shape() === 'bubble'
                        ? 0.55
                        : 1}
                    />
                  )}
                </For>
              </Show>
            </>
          )
        }}
      </For>

      {/* Category names, thinned so they never overlap at a narrow width. */}
      <For each={props.source.labels}>
        {(label, index) => (
          <Show when={index() % labelStep() === 0}>
            <text class={chartAxisLabel} x={centre(index())} y={CHART_HEIGHT - 6} text-anchor="middle">{label}</text>
          </Show>
        )}
      </For>
    </svg>
  )
}

/** A pie or a doughnut, drawn from the FIRST series -- the only one either shape shows. */
function CircularChart(props: { source: ChartResult }): JSX.Element {
  const values = () => {
    const first = props.source.series[0]
    return (first
      ? seriesValues(first)
      : []).map(value => Math.max(value, 0))
  }
  const radius = 70
  const inner = () => (props.source.shape === 'doughnut'
    ? radius * 0.55
    : 0)
  const centre = { x: CHART_WIDTH / 2, y: CHART_HEIGHT / 2 }

  const arcs = () => chartCircularArcs(values())

  return (
    <svg class={chartCanvas} viewBox={`0 0 ${CHART_WIDTH} ${CHART_HEIGHT}`} role="img" aria-label={props.source.title || 'Chart'}>
      <For each={arcs()}>
        {arc => (
          <Show when={arc.sweep > 0}>
            <path
              fill={color(arc.index)}
              d={chartArcPath(arc, centre, radius, inner())}
            />
          </Show>
        )}
      </For>
    </svg>
  )
}

function ChartDataTables(props: { source: ChartResult }): JSX.Element {
  const columns = createMemo(() => chartValueColumns(props.source))
  const categorical = createMemo(() => chartValueBlock(props.source, columns()).slice(1))
  const coordinates = createMemo(() => chartPointRows(props.source))
  return (
    <>
      <Show when={columns().length > 0}>
        <table class={chartTable} aria-label="Chart values">
          <thead>
            <tr>
              <th scope="col">Category</th>
              <For each={columns()}>
                {({ series, index }) => (
                  <th scope="col" data-artifact-element={chartSeriesName(series, index)} data-artifact-element-id={chartSeriesId(series, index)}>
                    {chartSeriesName(series, index)}
                  </th>
                )}
              </For>
            </tr>
          </thead>
          <tbody>
            <For each={categorical()}>
              {row => (
                <tr>
                  <th scope="row">{row[0]}</th>
                  <For each={columns()}>
                    {({ series, index }, column) => (
                      <td data-artifact-element={chartSeriesName(series, index)} data-artifact-element-id={chartSeriesId(series, index)}>
                        {row[column() + 1]}
                      </td>
                    )}
                  </For>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </Show>
      <Show when={coordinates().rows.length > 0}>
        <table class={chartTable} aria-label="Chart points">
          <thead>
            <tr>
              <th scope="col">Series</th>
              <For each={coordinates().columns}>{column => <th scope="col">{column}</th>}</For>
            </tr>
          </thead>
          <tbody>
            <For each={coordinates().rows}>
              {row => (
                <tr data-artifact-element={row.label} data-artifact-element-id={row.id}>
                  <th scope="row" data-artifact-element-id={row.id}>{row.label}</th>
                  <For each={row.values}>{value => <td>{value}</td>}</For>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </Show>
    </>
  )
}

/**
 * One chart, as the provider's configuration described it.
 *
 * The three layouts below are chosen by SHAPE, and a shape with no picture falls to
 * the table rather than to the configuration itself: a reader who asked for a chart
 * is owed the numbers, not the JSON that would have produced one.
 */
export function ChartResultBody(props: {
  source: ChartResult
  selection?: ChartCategorySelection | undefined
  dataOnly?: boolean | undefined
  sectionTitle?: string | undefined
}): JSX.Element {
  return (
    <div class={chartBody}>
      <Show when={props.source.title !== props.sectionTitle && props.source.title}>
        {title => <div class={chartHeading}>{title()}</div>}
      </Show>
      <Show when={props.source.description}>{text => <div class={chartDescription}>{text()}</div>}</Show>
      <Show
        when={!props.source.error}
        fallback={<div class={chartNotice.error}>{props.source.error}</div>}
      >
        {/* The parser caps what it keeps, so the reader must hear that the picture,
            the table and the copied text all hold a part of the chart. Without this a
            complete-looking chart of the first slice says nothing about the rest. */}
        <Show when={props.source.truncated}>
          <div class={chartNotice.plain}>
            {`This chart carries more than the row draws. It shows at most ${CHART_MAX_SERIES} series, and at most ${CHART_MAX_POINTS} points of each.`}
          </div>
        </Show>
        <Show
          when={chartHasData(props.source)}
          fallback={<div class={chartNotice.plain}>The chart carries no data.</div>}
        >
          <Show when={!props.dataOnly} fallback={<ChartDataTables source={props.source} />}>
            <Show when={CARTESIAN_CHART_SHAPES.has(props.source.shape)}>
              <CartesianChart source={props.source} selection={props.selection} />
            </Show>
            <Show when={CIRCULAR_CHART_SHAPES.has(props.source.shape)}>
              <CircularChart source={props.source} />
            </Show>
            <Show when={!CARTESIAN_CHART_SHAPES.has(props.source.shape) && !CIRCULAR_CHART_SHAPES.has(props.source.shape)}>
              <div class={chartNotice.plain}>{`A ${props.source.shape} chart draws on angular axes, which this build does not plot. Its values:`}</div>
              <ChartDataTables source={props.source} />
            </Show>
            <Show when={CIRCULAR_CHART_SHAPES.has(props.source.shape)} fallback={<ChartLegend source={props.source} />}>
              <CircularLegend source={props.source} />
            </Show>
          </Show>
        </Show>
      </Show>
    </div>
  )
}
