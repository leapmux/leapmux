import type { JSX } from 'solid-js'
import type { ArtifactReportCell, ArtifactReportRow, ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { artifactScroll, artifactSelectedRow, artifactTableCell } from './artifacts.css'

export type ArtifactCellValue = string | number | boolean | undefined
export interface ArtifactSort {
  column: number
  direction: 'ascending' | 'descending'
}

export function artifactCellValue(cell: ArtifactReportCell | undefined): ArtifactCellValue {
  return cell?.value.value
}

export function compareArtifactCells(a: ArtifactCellValue, b: ArtifactCellValue): number {
  if (typeof a === 'number' && typeof b === 'number')
    return a - b
  return String(a ?? '').localeCompare(String(b ?? ''), undefined, { sensitivity: 'base' })
}

export function ArtifactTable(props: {
  table: ArtifactReportTable
  rows?: readonly ArtifactReportRow[] | undefined
  selected?: string | undefined
  onSelect?: ((id: string) => void) | undefined
  sort?: ArtifactSort | undefined
  onSort?: ((sorting: ArtifactSort) => void) | undefined
}): JSX.Element {
  const [localSort, setLocalSort] = createSignal<ArtifactSort>()
  const sort = () => props.onSort === undefined
    ? localSort()
    : props.sort
  const rows = createMemo(() => {
    const input = props.rows ?? props.table.rows
    const sorting = sort()
    if (!sorting)
      return input
    const direction = sorting.direction === 'descending'
      ? -1
      : 1
    return input.toSorted((a, b) => direction * compareArtifactCells(
      artifactCellValue(a.cells[sorting.column]),
      artifactCellValue(b.cells[sorting.column]),
    ))
  })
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
    <div class={`${markdownContent} ${artifactScroll}`}>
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
                  <button type="button" onClick={() => sortBy(index())}>
                    {column.label || `Column ${index() + 1}`}
                  </button>
                </th>
              )}
            </For>
          </tr>
        </thead>
        <tbody>
          <For each={rows()}>
            {row => (
              <tr
                classList={{ [artifactSelectedRow]: props.selected === row.id }}
                data-artifact-element={row.id.replace(/^row-(\d+)$/, 'row $1')}
              >
                <For each={row.cells}>
                  {(cell, index) => (
                    <td class={artifactTableCell}>
                      <Show when={index() === 0 && props.onSelect !== undefined} fallback={String(artifactCellValue(cell) ?? '')}>
                        <button type="button" aria-pressed={props.selected === row.id} onClick={() => props.onSelect?.(row.id)}>
                          {String(artifactCellValue(cell) ?? '') || 'Select row'}
                        </button>
                      </Show>
                    </td>
                  )}
                </For>
              </tr>
            )}
          </For>
        </tbody>
      </table>
    </div>
  )
}
