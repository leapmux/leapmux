import type { JSX } from 'solid-js'
import type { ArtifactReportCell, ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import ListChecks from 'lucide-solid/icons/list-checks'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { base as iconButtonBase } from '~/components/common/IconButton.css'
import { selectElement } from '~/components/common/selectionIntent'
import { artifactActionOutline, artifactScroll, artifactScrollX, artifactSelectedRow, artifactTableCell, artifactTableCellWithAction, artifactTableRowButton, artifactTableSortButton } from './artifacts.css'

const INLINE_TABLE_ROW_LIMIT = 12

export type ArtifactCellValue = string | number | boolean | undefined
export interface ArtifactSort {
  column: number
  direction: 'ascending' | 'descending'
}

function cellTypeOrder(value: ArtifactCellValue): number {
  switch (typeof value) {
    case 'number': return 0
    case 'string': return 1
    case 'boolean': return 2
    default: return 3
  }
}

export function artifactCellValue(cell: ArtifactReportCell | undefined): ArtifactCellValue {
  return cell?.value.value
}

export function compareArtifactCells(a: ArtifactCellValue, b: ArtifactCellValue): number {
  const typeOrder = cellTypeOrder(a) - cellTypeOrder(b)
  if (typeOrder !== 0)
    return typeOrder
  if (typeof a === 'number' && typeof b === 'number')
    return a - b
  if (typeof a === 'string' && typeof b === 'string')
    return a.localeCompare(b, undefined, { sensitivity: 'base' })
  return Number(a === true) - Number(b === true)
}

export function sortReportTableRows(
  rows: readonly ArtifactReportRow[],
  sort: ArtifactSort | undefined,
): readonly ArtifactReportRow[] {
  if (!sort)
    return rows
  const direction = sort.direction === 'descending'
    ? -1
    : 1
  return rows.toSorted((a, b) => direction * compareArtifactCells(
    artifactCellValue(a.cells[sort.column]),
    artifactCellValue(b.cells[sort.column]),
  ))
}

export function ArtifactTable(props: {
  table: ArtifactReportTable
  rows?: readonly ArtifactReportRow[] | undefined
  selected?: string | undefined
  onSelect?: ((id: string) => void) | undefined
  sort?: ArtifactSort | undefined
  onSort?: ((sorting: ArtifactSort) => void) | undefined
  inline?: boolean | undefined
  nonInteractive?: boolean | undefined
}): JSX.Element {
  const [localSelected, setLocalSelected] = createSignal<string>()
  const [expanded, setExpanded] = createSignal(false)
  const selected = () => props.onSelect === undefined
    ? localSelected()
    : props.selected
  const [localSort, setLocalSort] = createSignal<ArtifactSort>()
  const sort = () => props.onSort === undefined
    ? localSort()
    : props.sort
  const rows = createMemo(() => sortReportTableRows(props.rows ?? props.table.rows, sort()))
  const canExpand = () => props.inline === true && rows().length > INLINE_TABLE_ROW_LIMIT
  const visibleRows = createMemo(() => (canExpand() && !expanded()
    ? rows().slice(0, INLINE_TABLE_ROW_LIMIT)
    : rows()))
  const sortBy = (column: number) => {
    const current = sort()
    const next: ArtifactSort = {
      column,
      direction: current?.column === column && current.direction === 'ascending'
        ? 'descending'
        : 'ascending',
    }
    const update = props.onSort ?? setLocalSort
    update(next)
  }
  return (
    <>
      <div class={`${markdownContent} ${props.inline ? artifactScrollX : artifactScroll}`}>
        <table aria-label={props.table.title || 'Data'}>
          <thead>
            <tr>
              <For each={props.table.columns}>
                {(column, index) => (
                  <th
                    scope="col"
                    aria-sort={sort()?.column === index()
                      ? sort()?.direction
                      : undefined}
                  >
                    <Show
                      when={props.nonInteractive}
                      fallback={(
                        <button type="button" class={artifactTableSortButton} onClick={() => sortBy(index())}>
                          {column.label || `Column ${index() + 1}`}
                        </button>
                      )}
                    >
                      <span class={artifactTableSortButton}>
                        {column.label || `Column ${index() + 1}`}
                      </span>
                    </Show>
                  </th>
                )}
              </For>
            </tr>
          </thead>
          <tbody>
            <For each={visibleRows()}>
              {(row) => {
                const label = row.id.replace(/^row-(\d+)$/, 'row $1')
                let element!: HTMLTableRowElement
                const selectRow = (trigger: HTMLButtonElement) => {
                  const update = props.onSelect ?? setLocalSelected
                  update(row.id)
                  const excerpt = row.cells.map(cell => String(artifactCellValue(cell) ?? '')).join(' | ')
                  selectElement(trigger, element, excerpt)
                }
                return (
                  <tr
                    ref={element}
                    classList={{ [artifactSelectedRow]: selected() === row.id }}
                    data-artifact-element={label}
                    data-artifact-element-id={row.id}
                  >
                    <For each={row.cells}>
                      {(cell, index) => {
                        const value = String(artifactCellValue(cell) ?? '')
                        return (
                          <td class={artifactTableCell}>
                            <Show when={index() === 0} fallback={value}>
                              <Show
                                when={!props.nonInteractive}
                                fallback={props.onSelect
                                  ? <span class={artifactTableRowButton}>{value || 'Select row'}</span>
                                  : (
                                      <span class={artifactTableCellWithAction}>
                                        <span>{value}</span>
                                        <span class={iconButtonBase} aria-hidden="true">
                                          <Icon icon={ListChecks} size="sm" />
                                        </span>
                                      </span>
                                    )}
                              >
                                <Show
                                  when={props.onSelect}
                                  fallback={(
                                    <span class={artifactTableCellWithAction}>
                                      <span>{value}</span>
                                      <IconButton
                                        icon={ListChecks}
                                        title={`Select ${label}`}
                                        aria-pressed={selected() === row.id}
                                        data-selection-skip
                                        onClick={event => selectRow(event.currentTarget)}
                                      />
                                    </span>
                                  )}
                                >
                                  <button
                                    type="button"
                                    class={artifactTableRowButton}
                                    aria-pressed={selected() === row.id}
                                    aria-description={`Select ${label} for Quote, Copy, or Paste into chat.`}
                                    onClick={event => selectRow(event.currentTarget)}
                                  >
                                    {value || 'Select row'}
                                  </button>
                                </Show>
                              </Show>
                            </Show>
                          </td>
                        )
                      }}
                    </For>
                  </tr>
                )
              }}
            </For>
          </tbody>
        </table>
      </div>
      <Show when={canExpand() && !props.nonInteractive}>
        <button
          type="button"
          class={artifactActionOutline}
          onClick={() => setExpanded(value => !value)}
        >
          {expanded()
            ? 'Show fewer rows'
            : `Show all ${rows().length} rows`}
        </button>
      </Show>
    </>
  )
}
