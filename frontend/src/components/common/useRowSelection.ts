import type { Accessor } from 'solid-js'
import { batch, createSelector, createSignal } from 'solid-js'

export interface RowSelection {
  /** The keys of the selected rows. Reactive. */
  selected: Accessor<ReadonlySet<string>>
  isSelected: (key: string) => boolean
  /**
   * A click on a row. A plain one selects only this row, and the modifier key toggles it. Shift adds each row since
   * the last click, and without a last click, it counts as a plain one.
   */
  click: (key: string, event: Pick<MouseEvent, 'shiftKey' | 'metaKey' | 'ctrlKey'>) => void
  /** A change of the checkbox of a row. With Shift, every row since the last one changes also. */
  check: (key: string, checked: boolean, range?: boolean) => void
  /** Drop each selected row that the list no longer has. */
  prune: () => void
  clear: () => void
}

/** The selection of rows in a list. `order` gives the keys of the present rows, from top to bottom. */
export function useRowSelection(order: Accessor<readonly string[]>): RowSelection {
  const [selected, setSelected] = createSignal<ReadonlySet<string>>(new Set())
  /** The row of the last click, from which Shift selects a range. */
  const [anchor, setAnchor] = createSignal<string>()
  const isSelected = createSelector(selected, (key: string, keys) => keys.has(key))

  const commit = (keys: ReadonlySet<string>, key: string) => batch(() => {
    setSelected(keys)
    setAnchor(key)
  })

  /** The rows between the last click and `key`, both included. Only `key` without such a click. */
  const rangeTo = (key: string): readonly string[] => {
    const keys = order()
    const from = keys.indexOf(anchor() ?? '')
    const to = keys.indexOf(key)
    return from < 0 || to < 0
      ? [key]
      : keys.slice(Math.min(from, to), Math.max(from, to) + 1)
  }

  const check = (key: string, checked: boolean, range = false) => {
    const next = new Set(selected())
    for (const row of range ? rangeTo(key) : [key]) {
      if (checked)
        next.add(row)
      else
        next.delete(row)
    }
    commit(next, key)
  }

  return {
    selected,
    isSelected,
    check,
    click: (key, event) => {
      if (event.shiftKey && anchor() !== undefined)
        check(key, true, true)
      else if (event.metaKey || event.ctrlKey)
        check(key, !selected().has(key))
      else if (selected().size === 1 && selected().has(key))
        commit(new Set(), key)
      else
        commit(new Set([key]), key)
    },
    prune: () => {
      const present = new Set(order())
      batch(() => {
        setSelected(prev => [...prev].every(key => present.has(key))
          ? prev
          : new Set([...prev].filter(key => present.has(key))))
        setAnchor(key => key !== undefined && present.has(key)
          ? key
          : undefined)
      })
    },
    clear: () => batch(() => {
      setSelected(new Set<string>())
      setAnchor(undefined)
    }),
  }
}
