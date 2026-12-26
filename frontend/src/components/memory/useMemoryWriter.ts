import type { MemoryChangeResult, MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { EntryChange, MemoryStore } from '~/stores/memory.store'
import { createSignal } from 'solid-js'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { MemoryChangeOutcome } from '~/generated/proto/leapmux/v1/memory_pb'
import { formatErrorMessage } from '~/lib/errors'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import { machineName } from './memoryNames'

/** What a missing answer means. `what` is the thing that the user saved, such as "the entry". */
export function noAnswerText(store: MemoryStore, what: string): string {
  return `${machineName(store.workerId()) || 'The machine'} did not answer, so LeapMux does not know whether ${what} is saved.`
}

/** "2 running agents have read the old text. They get the change with their next input." */
export function readersText(readers: number): string {
  if (readers === 0)
    return ''
  return readers === 1
    ? '1 running agent has read the old text. It gets the change with its next input.'
    : `${readers} running agents have read the old text. They get the change with their next input.`
}

export function hasConflict(results: readonly MemoryChangeResult[]): boolean {
  return results.some(({ outcome }) => outcome === MemoryChangeOutcome.CONFLICT)
}

export interface OneClickChange {
  /** What the toast says after the change. Without a text, no toast shows. */
  done?: string
  /** Also say in the toast how many running agents have read the old text. */
  countReaders?: boolean
  /** Runs after the machine saved the change. */
  after?: () => void
}

/** Undo the last change of an entry, for a message that no view of the memory shows. */
export async function undoEntry(store: MemoryStore, { entryId, changeId }: Pick<MemoryEntryView, 'entryId' | 'changeId'>): Promise<void> {
  try {
    if (hasConflict(await store.changeEntries([{ entryId, expectedChangeId: changeId, change: { case: 'undo', value: {} } }], generateId())))
      showWarnToast('Somebody changed this meanwhile. Look at it again.')
  }
  catch (err) {
    showWarnToast(isUnconfirmed(err)
      ? noAnswerText(store, 'the change')
      : formatErrorMessage(err), err)
  }
}

/** A change that the user makes with one click. Every one of them has an undo in its toast. */
export function useMemoryWriter(store: MemoryStore) {
  const [busy, setBusy] = createSignal(false)
  const [unconfirmed, setUnconfirmed] = createSignal<{ text: string, retry: () => void }>()

  const undo = (results: readonly MemoryChangeResult[]) => {
    // Several changes of one entry are one version, so they need one undo.
    const saved = new Map(results.map(({ entry }) => [entry?.entryId, entry?.changeId]))
    void write([...saved].map(([entryId, expectedChangeId]): EntryChange => ({ entryId: entryId!, expectedChangeId: expectedChangeId!, change: { case: 'undo', value: {} } })), {})
  }

  /** Save changes. It resolves false when the machine did not save them. */
  async function write(changes: readonly EntryChange[], options: OneClickChange, changeId = generateId()): Promise<boolean> {
    if (busy())
      return false
    setBusy(true)
    setUnconfirmed(undefined)
    // At the same time, so a machine that answers late delays the toast only once.
    const readers = options.countReaders
      ? store.runningReaders(new Set(changes.map(({ entryId }) => entryId!)))
      : Promise.resolve(0)
    try {
      const results = await store.changeEntries(changes, changeId)
      if (hasConflict(results)) {
        showWarnToast('Somebody changed this meanwhile. Look at it again.')
        return false
      }
      options.after?.()
      setBusy(false)
      if (options.done !== undefined) {
        showInfoToast([options.done, readersText(await readers)].filter(Boolean).join(' '), {
          label: 'Undo',
          run: () => undo(results),
        })
      }
      return true
    }
    catch (err) {
      if (isUnconfirmed(err))
        setUnconfirmed({ text: noAnswerText(store, 'the change'), retry: () => void write(changes, options, changeId) })
      else
        showWarnToast(formatErrorMessage(err), err)
      return false
    }
    finally {
      setBusy(false)
    }
  }

  return {
    busy,
    /** A change without an answer. **Retry** sends the same change ID, so nothing changes twice. */
    unconfirmed,
    write,
  }
}

export type MemoryWriter = ReturnType<typeof useMemoryWriter>

export function countedEntries(count: number): string {
  return pluralize(count, 'entry', 'entries')
}
