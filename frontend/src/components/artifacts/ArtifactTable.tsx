import type { JSX } from 'solid-js'
import type { ArtifactTableData, ArtifactTableRow } from '~/generated/proto/leapmux/v1/artifact_pb'
import ListChecks from 'lucide-solid/icons/list-checks'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { base as iconButtonBase } from '~/components/common/IconButton.css'
import { selectElement } from '~/components/common/selectionIntent'
import { artifactActionOutline, artifactScroll, artifactScrollX, artifactSelectedRow, artifactTableCell, artifactTableCellWithAction, artifactTableSortButton } from './artifacts.css'

const INLINE_TABLE_ROW_LIMIT = 12

export interface ArtifactSort {
  column: number
  direction: 'ascending' | 'descending'
}

function compareTableCells(a: string | undefined, b: string | undefined): number {
  if (a === undefined && b === undefined)
    return 0
  if (a === undefined)
    return 1
  if (b === undefined)
    return -1
  return a.localeCompare(b, undefined, { sensitivity: 'base' })
}

export function sortTableRows(
  rows: readonly ArtifactTableRow[],
  sort: ArtifactSort | undefined,
): readonly ArtifactTableRow[] {
  if (!sort)
    return rows
  const direction = sort.direction === 'descending'
    ? -1
    : 1
  return rows.toSorted((a, b) => direction * compareTableCells(
    a.cells[sort.column],
    b.cells[sort.column],
  ))
}

export function ArtifactTable(props: {
  table: ArtifactTableData
  sort?: ArtifactSort | undefined
  onSort?: ((sorting: ArtifactSort) => void) | undefined
  inline?: boolean | undefined
  nonInteractive?: boolean | undefined
}): JSX.Element {
  const [selected, setSelected] = createSignal<string>()
  const [expanded, setExpanded] = createSignal(false)
  const [localSort, setLocalSort] = createSignal<ArtifactSort>()
  const sort = () => props.onSort === undefined
    ? localSort()
    : props.sort
  const rows = createMemo(() => sortTableRows(props.table.rows, sort()))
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
                          {column || `Column ${index() + 1}`}
                        </button>
                      )}
                    >
                      <span class={artifactTableSortButton}>
                        {column || `Column ${index() + 1}`}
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
                  setSelected(row.id)
                  const excerpt = row.cells.join(' | ')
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
                      {(cell, index) => (
                        <td class={artifactTableCell}>
                          <Show when={index() === 0} fallback={cell}>
                            <Show
                              when={!props.nonInteractive}
                              fallback={(
                                <span class={artifactTableCellWithAction}>
                                  <span>{cell}</span>
                                  <span class={iconButtonBase} aria-hidden="true">
                                    <Icon icon={ListChecks} size="sm" />
                                  </span>
                                </span>
                              )}
                            >
                              <span class={artifactTableCellWithAction}>
                                <span>{cell}</span>
                                <IconButton
                                  icon={ListChecks}
                                  title={`Select ${label}`}
                                  aria-pressed={selected() === row.id}
                                  data-selection-skip
                                  onClick={event => selectRow(event.currentTarget)}
                                />
                              </span>
                            </Show>
                          </Show>
                        </td>
                      )}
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
            ? 'Show Fewer Rows'
            : `Show All ${rows().length} Rows`}
        </button>
      </Show>
    </>
  )
}
