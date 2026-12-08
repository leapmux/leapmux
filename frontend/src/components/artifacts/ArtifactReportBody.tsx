import type { JSX } from 'solid-js'
import type { artifactViewState } from './artifactViewState'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { ArtifactReport, ArtifactReportBlock, ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Download from 'lucide-solid/icons/download'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { saveBytesFile } from '~/lib/fileDownload'
import { usePrefersReducedMotion } from '~/lib/prefersReducedMotion'
import { artifactTableDownloadName, exportArtifactTableCsv } from './artifactExport'
import { ArtifactGraph } from './ArtifactGraph'
import { ArtifactRaster } from './ArtifactRaster'
import { inspectArtifactRaster } from './artifactRasterSource'
import { ALL_FILTER_VALUES_LABEL, fencedArtifactMarkdown, filterOptions, filterReportTableRows, fixedReportChart, projectTableChart, reportDataChart } from './artifactReportModel'
import { artifactActionOutline, artifactFilterLabel, artifactStack, artifactSummary, artifactTitle, artifactToolbar } from './artifacts.css'
import { ArtifactTable } from './ArtifactTable'
import { artifactMarkdownViewContext, artifactViewKey } from './artifactViewState'

type State = ReturnType<typeof artifactViewState>

export function ArtifactReportBody(props: {
  report: ArtifactReport
  revisionOrdinal: bigint
  visible: boolean
  view: State
  dataOnly?: boolean
  inline?: boolean | undefined
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const reducedMotion = usePrefersReducedMotion()
  const tables = createMemo(() => new Map(props.report.tables.map(table => [table.id, table])))
  const tableById = (id: string) => tables().get(id)
  const visibleRows = (table: ArtifactReportTable): readonly ArtifactReportRow[] =>
    filterReportTableRows(props.report.filters, table, props.view.state.filters)

  const [status, setStatus] = createSignal('')
  const [exporting, setExporting] = createSignal(false)
  createEffect(() => {
    const selected = props.view.state.selected
    if (!selected)
      return
    const table = tableById(selected.tableId)
    if (!table || !visibleRows(table).some(row => row.id === selected.rowId)) {
      props.view.setState('selected', undefined)
      setStatus('The selected row is outside the filters.')
    }
  })

  const selectRow = (tableId: string, rowId: string) => {
    props.view.setState('selected', { tableId, rowId })
    setStatus('')
  }

  const selectedRowId = (tableId: string) => props.view.state.selected?.tableId === tableId
    ? props.view.state.selected?.rowId
    : undefined

  const tableView = (table: ArtifactReportTable) => (
    <ArtifactTable
      table={table}
      rows={visibleRows(table)}
      selected={selectedRowId(table.id)}
      onSelect={rowId => selectRow(table.id, rowId)}
      sort={props.view.state.sorts[artifactViewKey(table.id)]}
      onSort={next => props.view.setState('sorts', artifactViewKey(table.id), next)}
      inline={props.inline}
    />
  )

  async function downloadTable(table: ArtifactReportTable) {
    if (exporting())
      return
    setExporting(true)
    setStatus('')
    try {
      const bytes = new TextEncoder().encode(exportArtifactTableCsv(table, visibleRows(table)))
      await saveBytesFile(bytes, artifactTableDownloadName(table, props.revisionOrdinal), 'text/csv;charset=utf-8', 'dialog')
    }
    catch {
      setStatus('The CSV download failed. Try again.')
    }
    finally {
      setExporting(false)
    }
  }

  const renderBlock = (block: ArtifactReportBlock): JSX.Element => {
    switch (block.body.case) {
      case 'markdown':
        return <MarkdownText text={block.body.value} context={artifactMarkdownViewContext(props.view, block.id, props.readiness)} />
      case 'mermaid':
        return <MarkdownText text={fencedArtifactMarkdown('mermaid', block.body.value)} context={artifactMarkdownViewContext(props.view, block.id, props.readiness)} />
      case 'metric':
        return (
          <p>
            <strong>
              {block.body.value.label}
              {' '}
              {block.body.value.value}
            </strong>
            {' '}
            {block.body.value.detail}
          </p>
        )
      case 'tableId': {
        const id = block.body.value
        return <Show when={tableById(id)}>{table => tableView(table())}</Show>
      }
      case 'chart': {
        const source = block.body.value.source
        const sectionTitle = props.report.blocks.length > 1
          ? block.title
          : props.report.title
        const chart = fixedReportChart(block)
        if (chart !== undefined)
          return <ChartResultBody source={chart} sectionTitle={sectionTitle} />
        if (source.case !== 'table')
          return null
        return (
          <Show when={tableById(source.value.tableId)}>
            {table => (
              <>
                <ChartResultBody
                  source={projectTableChart(source.value, table(), visibleRows(table()), block.title)}
                  sectionTitle={sectionTitle}
                  selection={{
                    get selectedIndex() {
                      const selected = selectedRowId(table().id)
                      const index = visibleRows(table()).findIndex(row => row.id === selected)
                      return index < 0
                        ? undefined
                        : index
                    },
                    select: (index) => {
                      const row = visibleRows(table())[index]
                      if (row)
                        selectRow(table().id, row.id)
                    },
                  }}
                />
                <details>
                  <summary>Chart data</summary>
                  {tableView(table())}
                </details>
              </>
            )}
          </Show>
        )
      }
      case 'graph': {
        const graph = block.body.value
        return (
          <ArtifactGraph
            graph={graph}
            title={block.title}
            visible={props.visible}
            reducedMotion={reducedMotion()}
            playback={props.view.playback}
            index={props.view.state.steps[artifactViewKey(block.id)] ?? 0}
            onStep={(index) => {
              props.view.setState('steps', artifactViewKey(block.id), index)
              const rowId = graph.steps[index]?.rowId
              if (rowId && graph.selectionTableId)
                selectRow(graph.selectionTableId, rowId)
              else if (selectedRowId(graph.selectionTableId) !== undefined)
                props.view.setState('selected', undefined)
            }}
            selectedRowId={selectedRowId(graph.selectionTableId)}
          />
        )
      }
      case 'image': {
        const image = block.body.value
        const inspected = createMemo(() => props.visible
          ? inspectArtifactRaster(image.data)
          : undefined)
        return (
          <figure class={artifactStack} style={{ margin: 0 }}>
            <ArtifactRaster
              source={inspected()}
              title={image.alt || block.title || props.report.title}
              visible={props.visible}
              inline
              readiness={props.readiness}
            />
            <Show when={image.caption}>
              {caption => <figcaption class={artifactSummary}>{caption()}</figcaption>}
            </Show>
          </figure>
        )
      }
      default:
        return null
    }
  }

  return (
    <div class={artifactStack}>
      <Show when={props.report.filters.length > 0}>
        <div class={artifactToolbar}>
          <For each={props.report.filters}>
            {filter => (
              <Show when={tableById(filter.tableId)}>
                {table => (
                  <ArtifactFilter
                    label={filter.label}
                    options={filterOptions(table(), filter.columnId)}
                    value={props.view.state.filters[artifactViewKey(filter.id)]}
                    select={value => props.view.setState('filters', artifactViewKey(filter.id), value)}
                  />
                )}
              </Show>
            )}
          </For>
        </div>
      </Show>
      <Show when={status()}><p role="status">{status()}</p></Show>
      <Show
        when={!props.dataOnly}
        fallback={(
          <>
            <For each={props.report.tables}>
              {table => (
                <section class={artifactStack} aria-label={table.title}>
                  <div class={artifactToolbar}>
                    <h3 class={artifactTitle}>{table.title}</h3>
                    <button type="button" class={artifactActionOutline} disabled={exporting()} onClick={() => void downloadTable(table)}>
                      <Icon icon={Download} size="xs" aria-hidden="true" />
                      <span>Download CSV</span>
                    </button>
                  </div>
                  {tableView(table)}
                </section>
              )}
            </For>
            <For each={props.report.blocks}>
              {block => (
                <Show when={reportDataChart(block)}>
                  {chart => (
                    <section class={artifactStack} aria-label={block.title}>
                      <h3 class={artifactTitle}>{block.title}</h3>
                      <ChartResultBody source={chart()} sectionTitle={block.title} dataOnly />
                    </section>
                  )}
                </Show>
              )}
            </For>
          </>
        )}
      >
        <For each={props.report.blocks}>
          {block => (
            <section class={artifactStack} aria-label={block.title}>
              <Show when={props.report.blocks.length > 1}><h3 class={artifactTitle}>{block.title}</h3></Show>
              {renderBlock(block)}
            </section>
          )}
        </For>
        <Show when={props.report.sources.length > 0}>
          <details>
            <summary>Sources</summary>
            <ul>
              <For each={props.report.sources}>
                {source => (
                  <li>
                    {source.label}
                    {' '}
                    <span class={artifactSummary}>{source.detail}</span>
                  </li>
                )}
              </For>
            </ul>
          </details>
        </Show>
      </Show>
    </div>
  )
}

function ArtifactFilter(props: {
  label: string
  options: readonly { id: string, label: string }[]
  value: string | undefined
  select: (value: string | undefined) => void
}): JSX.Element {
  const [query, setQuery] = createSignal('')
  let popover: HTMLElement | undefined
  let triggerElement: HTMLButtonElement | undefined
  function choose(value: string | undefined) {
    props.select(value)
    if (popover?.matches(':popover-open')) {
      popover.hidePopover()
      triggerElement?.focus({ preventScroll: true })
    }
  }
  const options = createMemo(() => props.options)
  const current = () => options().find(option => option.id === props.value)?.label ?? ALL_FILTER_VALUES_LABEL
  return (
    <DropdownMenu
      as="div"
      aria-label={`${props.label} choices`}
      popoverRef={(element) => { popover = element }}
      onToggle={(open) => {
        if (!open)
          setQuery('')
      }}
      trigger={trigger => (
        <button
          type="button"
          class={artifactActionOutline}
          {...trigger}
          ref={(element) => {
            trigger.ref(element)
            triggerElement = element
          }}
        >
          <span class={artifactFilterLabel}>{props.label}</span>
          {' '}
          <span>{current()}</span>
          <Icon icon={ChevronDown} size="xs" aria-hidden="true" />
        </button>
      )}
    >
      <input
        type="search"
        aria-label={`Filter ${props.label} choices`}
        value={query()}
        onInput={event => setQuery(event.currentTarget.value)}
      />
      <DropdownMenuCheckableItem kind="radio" label={ALL_FILTER_VALUES_LABEL} checked={props.value === undefined} onSelect={() => choose(undefined)} />
      <For each={options().filter(option => option.label.toLowerCase().includes(query().toLowerCase()))}>
        {option => <DropdownMenuCheckableItem kind="radio" label={option.label} checked={props.value === option.id} onSelect={() => choose(option.id)} />}
      </For>
    </DropdownMenu>
  )
}
