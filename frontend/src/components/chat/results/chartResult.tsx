import type { JSX } from 'solid-js'
import type { ChartResult } from '../model/chartResult'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { claimChartEntrance } from '~/components/charts/chartAnimationPolicy'
import { useChartRuntime } from '~/components/charts/chartRuntime'
import { chartStagePlaceholder } from '~/components/charts/chartSurface.css'
import { chartSeriesColor } from '~/styles/chartPalette'
import { chartHasData, chartSeriesId, chartSeriesName, seriesValues } from '../model/chartResult'
import {
  chartBody,
  chartDescription,
  chartHeading,
  chartLegend,
  chartLegendEntry,
  chartLegendSwatch,
  chartNotice,
  chartStage,
  chartTable,
} from './chartResult.css'
import {
  chartPointBlock,
  chartPointRows,
  chartTruncationNotice,
  chartValueBlock,
  chartValueColumns,
  SLICE_CHART_SHAPES,
} from './chartTableData'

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

/**
 * Legend for slice-colored charts (`pie`, `doughnut`, `polarArea`).
 *
 * Each positive wedge takes its color by slice index and displays its matching
 * category label (or `#N` when `source.labels` omits an entry).
 */
function SliceLegend(props: { source: ChartResult }): JSX.Element {
  const values = () => {
    const first = props.source.series[0]
    return first
      ? seriesValues(first)
      : []
  }
  const hasPositiveSlice = () => values().some(value => value > 0)
  return (
    <Show when={hasPositiveSlice()}>
      <div class={chartLegend}>
        <For each={values()}>
          {(value, index) => (
            // A zero or negative value draws no wedge, so it earns no swatch.
            <Show when={value > 0}>
              {(() => {
                const label = () => props.source.labels[index()] ?? `#${index() + 1}`
                return (
                  <span
                    class={chartLegendEntry}
                    data-artifact-element={label()}
                    data-artifact-element-id={`slice-${index() + 1}`}
                  >
                    <span
                      class={chartLegendSwatch}
                      style={{
                        'background-color': chartSeriesColor(index()),
                      }}
                    />
                    {label()}
                  </span>
                )
              })()}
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
              <span
                class={chartLegendEntry}
                data-artifact-element={series.label}
                data-artifact-element-id={chartSeriesId(series, index())}
              >
                <span
                  class={chartLegendSwatch}
                  style={{
                    'background-color': chartSeriesColor(index()),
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

function ChartResultStage(props: {
  source: ChartResult
  animationKey?: string | undefined
  premeasureMode?: boolean | undefined
  visible?: boolean | undefined
}): JSX.Element {
  const { runtime, failed } = useChartRuntime()
  const [activated, setActivated] = createSignal(false)
  const [animateInitial, setAnimateInitial] = createSignal(false)

  // Latch once on first visible appearance after the lazy chunk resolves so
  // off-screen overscan rows, inactive tabs, hidden premeasurement, and rows
  // scrolled away during load never consume `animationKey`, and once mounted
  // the chart stays mounted across `visible: true -> false -> true` transitions.
  createEffect(() => {
    if (activated())
      return
    if (runtime() !== undefined && props.visible !== false && !props.premeasureMode) {
      setAnimateInitial(claimChartEntrance(props.animationKey, { premeasureMode: false }))
      setActivated(true)
    }
  })

  const definition = createMemo(() => {
    const rt = runtime()
    if (!rt)
      return undefined
    return rt.buildChartResultDefinition(props.source, {
      interactive: true,
      tooltip: rt.createWarmPrecisionTooltipOptions(),
    })
  })

  return (
    <Show
      when={!failed()}
      fallback={(
        <>
          <div class={chartNotice.plain}>Could not load the chart renderer. Showing the chart data instead.</div>
          <ChartDataTables source={props.source} />
        </>
      )}
    >
      <div class={chartStage}>
        <Show
          when={activated() && !props.premeasureMode && runtime()}
          fallback={<div class={chartStagePlaceholder} aria-hidden="true" />}
        >
          {(rt) => {
            const Surface = rt().ChartSurface
            return (
              <Show when={definition()}>
                {def => (
                  <Surface
                    definition={def()}
                    height="100%"
                    ariaLabel={props.source.title || 'Chart'}
                    animate={true}
                    animateInitial={animateInitial()}
                  />
                )}
              </Show>
            )
          }}
        </Show>
      </div>
      <Show when={SLICE_CHART_SHAPES.has(props.source.shape)} fallback={<ChartLegend source={props.source} />}>
        <SliceLegend source={props.source} />
      </Show>
    </Show>
  )
}

/**
 * Unified chart body rendered for chat tool results and Artifact documents
 * across all 9 `CHART_SHAPES` (`bar`, `line`, `area`, `scatter`, `bubble`,
 * `pie`, `doughnut`, `radar`, `polarArea`) via the lazy TanStack Charts runtime.
 */
export function ChartResultBody(props: {
  source: ChartResult
  dataOnly?: boolean | undefined
  sectionTitle?: string | undefined
  animationKey?: string | undefined
  premeasureMode?: boolean | undefined
  visible?: boolean | undefined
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
            {chartTruncationNotice()}
          </div>
        </Show>
        <Show
          when={chartHasData(props.source)}
          fallback={<div class={chartNotice.plain}>The chart carries no data.</div>}
        >
          <Show when={!props.dataOnly} fallback={<ChartDataTables source={props.source} />}>
            <ChartResultStage
              source={props.source}
              animationKey={props.animationKey}
              premeasureMode={props.premeasureMode}
              visible={props.visible}
            />
          </Show>
        </Show>
      </Show>
    </div>
  )
}
