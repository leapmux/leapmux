import type { JSX } from 'solid-js'
import type { ChartResult } from '../model/chartResult'
import type { RenderReadiness } from '../renderReadiness'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { claimChartEntrance } from '~/components/charts/chartAnimationPolicy'
import { useChartRuntime } from '~/components/charts/chartRuntime'
import { chartStagePlaceholder } from '~/components/charts/chartSurface.css'
import { chartHasData, chartSeriesId, chartSeriesName } from '../model/chartResult'
import { useRenderReadiness } from '../renderReadiness'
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
  chartCanPlotSvg,
  chartLegendEntries,
  chartPointBlock,
  chartPointRows,
  chartPolarMultiSeriesNotice,
  chartTruncationNotice,
  chartValueBlock,
  chartValueColumns,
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

function ChartLegend(props: { source: ChartResult }): JSX.Element {
  const entries = createMemo(() => chartLegendEntries(props.source))
  return (
    <Show when={entries().length > 0}>
      <div class={chartLegend}>
        <For each={entries()}>
          {entry => (
            <span
              class={chartLegendEntry}
              data-artifact-element={entry.label}
              data-artifact-element-id={entry.id}
            >
              <span
                class={chartLegendSwatch}
                style={{
                  'background-color': entry.color,
                }}
              />
              {entry.label}
            </span>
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
  visible?: boolean | undefined
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const { runtime, failed, retry } = useChartRuntime()
  // Single latch: `undefined` before first visible activation with loaded runtime,
  // then `true` or `false` locking in whether mount entrance motion should run.
  const [entranceAnimate, setEntranceAnimate] = createSignal<boolean | undefined>(undefined)

  useRenderReadiness(() => ({ readiness: props.readiness }), () => runtime() === undefined && !failed())

  // Latch once on first visible appearance after the lazy chunk resolves so
  // off-screen overscan rows, inactive tabs, and rows scrolled away during load
  // never consume `animationKey`, and once mounted the chart stays mounted
  // across `visible: true -> false -> true` transitions.
  createEffect(() => {
    if (entranceAnimate() !== undefined)
      return
    if (runtime() !== undefined && props.visible !== false)
      setEntranceAnimate(claimChartEntrance(props.animationKey))
  })

  const polarNotice = () => chartPolarMultiSeriesNotice(props.source)

  return (
    <Show
      when={!failed()}
      fallback={(
        <>
          <div class={chartNotice.plain} role="status">
            <span>Could not load the chart renderer. Showing the chart data instead.</span>
            {' '}
            <button type="button" class="outline small" onClick={retry}>
              Retry
            </button>
          </div>
          <ChartDataTables source={props.source} />
        </>
      )}
    >
      <Show when={polarNotice()}>
        {notice => <div class={chartNotice.plain}>{notice()}</div>}
      </Show>
      <div class={chartStage}>
        <Show
          when={entranceAnimate() !== undefined && runtime()}
          fallback={<div class={chartStagePlaceholder} aria-hidden="true" />}
        >
          {(rt) => {
            const Surface = rt().ChartSurface
            const definition = createMemo(() => {
              const mod = rt()
              return mod.buildChartResultDefinition(props.source, {
                interactive: true,
                tooltip: mod.createWarmPrecisionTooltipOptions(),
              })
            })
            return (
              <Surface
                definition={definition()}
                height="100%"
                ariaLabel={props.source.title || 'Chart'}
                animate={true}
                animateInitial={entranceAnimate() ?? false}
              />
            )
          }}
        </Show>
      </div>
      <ChartLegend source={props.source} />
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
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const showTablesOnly = () => Boolean(props.dataOnly) || !chartCanPlotSvg(props.source)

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
          <Show when={!showTablesOnly()} fallback={<ChartDataTables source={props.source} />}>
            <Show
              when={!props.premeasureMode}
              fallback={(
                <>
                  <div class={chartStage}>
                    <div class={chartStagePlaceholder} aria-hidden="true" />
                  </div>
                  <ChartLegend source={props.source} />
                </>
              )}
            >
              <ChartResultStage
                source={props.source}
                animationKey={props.animationKey}
                visible={props.visible}
                readiness={props.readiness}
              />
            </Show>
          </Show>
        </Show>
      </Show>
    </div>
  )
}
