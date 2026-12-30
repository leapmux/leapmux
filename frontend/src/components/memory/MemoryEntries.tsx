import type { Component } from 'solid-js'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { EntryChange } from '~/stores/memory.store'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, untrack } from 'solid-js'
import { RowSelectionBar } from '~/components/common/RowSelectionBar'
import { Tooltip } from '~/components/common/Tooltip'
import { useRowSelection } from '~/components/common/useRowSelection'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { keyOfLevel, levelOfKey } from './levelKeys'
import * as styles from './memory.css'
import { MemoryEntryRow } from './MemoryEntryRow'
import { MemoryHistory } from './MemoryHistory'
import { useMemoryView } from './memoryView'
import { MoveMenu } from './MoveMenu'
import { countedEntries } from './useMemoryWriter'

export interface MemoryEntriesProps {
  entries: readonly MemoryEntryView[]
  showLevel?: boolean
  /** Another mark of an entry. */
  markOf?: ((entry: MemoryEntryView) => { text: string, warning: boolean } | undefined) | undefined
  /** The entry that gets the focus once it is here. */
  focusOn?: string | undefined
}

/** The entries of one page, with their selection. */
export const MemoryEntries: Component<MemoryEntriesProps> = (props) => {
  const view = useMemoryView()
  const { writer } = view
  const cards = createKeyedElementRefs<string, HTMLElement>()
  const [history, setHistory] = createSignal<string>()

  const byId = createMemo(() => new Map(props.entries.map(view => [view.entryId, view])))
  /**
   * The order of the rows. While a form is open, no row moves: the form holds a text of the user, and a row that moves
   * loses the focus. New entries come first then, and the entry with the form stays also when another device deletes or
   * moves it.
   */
  const ids = createMemo<readonly string[]>((prev) => {
    const present = byId()
    const open = view.editing()
    if (open === undefined || !prev.includes(open))
      return [...present.keys()]
    const added = [...present.keys()].filter(id => !prev.includes(id))
    return [...added, ...prev.filter(id => id === open || present.has(id))]
  }, [])

  const selection = useRowSelection(ids)
  createEffect(on(ids, () => selection.prune(), { defer: true }))
  const selected = () => ids().flatMap(id => (selection.isSelected(id) ? [byId().get(id)!] : [])).filter(Boolean)

  const focusCard = (id: string | undefined) => {
    const card = id === undefined
      ? undefined
      : cards.get(id)
    card?.focus()
    card?.scrollIntoView?.({ block: 'nearest' })
  }
  let asked: string | undefined
  createEffect(() => {
    const id = props.focusOn
    if (id === undefined || id === asked || !byId().has(id))
      return
    asked = id
    untrack(() => queueMicrotask(() => focusCard(id)))
  })
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  /** Delete entries. The focus goes to the next entry, or to the last one after the end of the list. */
  const deleteEntries = async (entries: readonly MemoryEntryView[]) => {
    const gone = new Set(entries.map(({ entryId }) => entryId))
    const last = Math.max(...[...gone].map(id => ids().indexOf(id)))
    const next = ids().slice(last + 1).find(id => !gone.has(id)) ?? ids().slice(0, last).findLast(id => !gone.has(id))
    const done = entries.length === 1
      ? 'Deleted. LeapMux keeps it for 30 days.'
      : `Deleted ${countedEntries(entries.length)}. LeapMux keeps them for 30 days.`
    await writer.write(
      entries.map(({ entryId, changeId }): EntryChange => ({ entryId, expectedChangeId: changeId, change: { case: 'delete', value: {} } })),
      {
        done,
        partly: count => `Deleted ${count}.`,
        countReaders: true,
        after: () => {
          selection.clear()
          if (!disposed)
            queueMicrotask(() => focusCard(next))
        },
      },
    )
  }

  const move = () => {
    const chosen = selected()
    const levels = new Set(chosen.map(({ entry }) => keyOfLevel(entry?.level)))
    return {
      count: chosen.length,
      // Entries of several levels can move to each of these levels.
      except: levels.size === 1
        ? [...levels][0]
        : undefined,
    }
  }

  return (
    <>
      <ul
        class={styles.entries}
        data-selecting={selection.selected().size > 0
          ? ''
          : undefined}
      >
        <For each={ids()}>
          {(id) => {
            // The last version stays while an open form keeps the row of an entry that left the list.
            const entry = createMemo<MemoryEntryView>(last => byId().get(id) ?? last!)
            return (
              <li
                ref={el => cards.register(id, el)}
                tabIndex={-1}
                class={styles.card}
                classList={{ [styles.cardSelected]: selection.isSelected(id) }}
                aria-label={entry().entry?.title}
                data-memory-entry={id}
              >
                <MemoryEntryRow
                  entry={entry()}
                  showLevel={props.showLevel ?? false}
                  mark={props.markOf?.(entry())}
                  selected={selection.isSelected(id)}
                  onSelect={(checked, range) => selection.check(id, checked, range)}
                  onDelete={() => void deleteEntries([entry()])}
                  onHistory={() => setHistory(id)}
                />
              </li>
            )
          }}
        </For>
      </ul>
      <RowSelectionBar class={styles.selectionBar} count={selected().length} busy={writer.busy()} onClear={selection.clear}>
        <Tooltip text={view.block()}>
          <button
            type="button"
            class="outline small"
            data-variant="danger"
            disabled={writer.busy() || Boolean(view.block())}
            onClick={() => void deleteEntries(selected())}
          >
            Delete
          </button>
        </Tooltip>
        <MoveMenu
          except={move().except}
          title={move().count === 1
            ? 'Move 1 Entry To'
            : `Move ${move().count} Entries To`}
          buttonClass="small"
          disabled={writer.busy()}
          onMove={(to) => {
            const chosen = selected()
            const moved = (entries: string) => `Moved ${entries} to ${view.names.nameOf(to)}.`
            void writer.write(
              chosen.map(({ entryId, changeId }): EntryChange => ({ entryId, expectedChangeId: changeId, change: { case: 'moveTo', value: levelOfKey(to) } })),
              { done: count => (count > 0 ? moved(countedEntries(count)) : ''), partly: moved, after: selection.clear },
            )
          }}
        />
      </RowSelectionBar>
      <Show when={history()} keyed>
        {id => <MemoryHistory entryId={id} onClose={() => setHistory(undefined)} />}
      </Show>
    </>
  )
}
