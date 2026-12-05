import type { JSX } from 'solid-js'
import type { artifactViewState } from './artifactViewState'
import type { ArtifactReport, ArtifactReportBlock, ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { saveBytesFile } from '~/lib/fileDownload'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { artifactTableDownloadName, exportArtifactTableCsv } from './artifactExport'
import { ArtifactGraph } from './ArtifactGraph'
import { fencedArtifactMarkdown, filterCellKey, filterOptions, projectTableChart } from './artifactReportModel'
import { artifactStack, artifactSummary, artifactTitle, artifactToolbar } from './artifacts.css'
import { artifactCellValue, ArtifactTable } from './ArtifactTable'

type State = ReturnType<typeof artifactViewState>

export function ArtifactReportBody(props: {
  report: ArtifactReport
  revisionOrdinal: bigint
  visible: boolean
  view: State
  dataOnly?: boolean
}): JSX.Element {
  const tables = createMemo(() => new Map(props.report.tables.map(table => [table.id, table])))
  const tableById = (id: string) => tables().get(id)
  const visibleRows = (table: ArtifactReportTable): readonly ArtifactReportRow[] => {
    const filters = props.report.filters
      .filter(filter => filter.tableId === table.id)
      .flatMap((filter) => {
        const value = props.view.state.filters[filter.id]
        if (value === undefined)
          return []
        const index = table.columns.findIndex(column => column.id === filter.columnId)
        return [
          { value, index },
        ]
      })
    return filters.length === 0
      ? table.rows
      : table.rows.filter(row => filters.every(filter => filter.value === filterCellKey(artifactCellValue(row.cells[filter.index]))))
  }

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
      sort={props.view.state.sorts[table.id]}
      onSort={next => props.view.setState('sorts', table.id, next)}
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
        return <MarkdownText text={block.body.value} />
      case 'mermaid':
        return <MarkdownText text={fencedArtifactMarkdown('mermaid', block.body.value)} />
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
        if (source.case === 'snapshot')
          return <ChartResultBody source={readArtifactChart(source.value)} />
        if (source.case !== 'table')
          return null
        return (
          <Show when={tableById(source.value.tableId)}>
            {table => (
              <>
                <ChartResultBody
                  source={projectTableChart(source.value, table(), visibleRows(table()), block.title)}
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
            reducedMotion={prefersReducedMotion()}
            playback={props.view.playback}
            index={props.view.state.steps[block.id] ?? 0}
            onStep={(index) => {
              props.view.setState('steps', block.id, index)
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
                    value={props.view.state.filters[filter.id]}
                    select={value => props.view.setState('filters', filter.id, value)}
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
          <For each={props.report.tables}>
            {table => (
              <section class={artifactStack} aria-label={table.title}>
                <div class={artifactToolbar}>
                  <h3 class={artifactTitle}>{table.title}</h3>
                  <button type="button" class="outline" disabled={exporting()} onClick={() => void downloadTable(table)}>Download CSV</button>
                </div>
                {tableView(table)}
              </section>
            )}
          </For>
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
  const current = () => props.options.find(option => option.id === props.value)?.label ?? 'All'
  return (
    <DropdownMenu
      trigger={trigger => (
        <button type="button" {...trigger}>
          {props.label}
          {' '}
          {current()}
        </button>
      )}
    >
      <input
        type="search"
        aria-label={`Filter ${props.label} choices`}
        value={query()}
        onInput={event => setQuery(event.currentTarget.value)}
      />
      <DropdownMenuCheckableItem kind="radio" label="All" checked={props.value === undefined} onSelect={() => props.select(undefined)} />
      <For each={props.options.filter(option => option.label.toLowerCase().includes(query().toLowerCase()))}>
        {option => <DropdownMenuCheckableItem kind="radio" label={option.label} checked={props.value === option.id} onSelect={() => props.select(option.id)} />}
      </For>
    </DropdownMenu>
  )
}
