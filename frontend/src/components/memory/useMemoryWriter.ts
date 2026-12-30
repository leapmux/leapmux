import type { LevelKey } from './levelKeys'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { EntriesChange, EntryChange, MemoryStore, NoAnswerError } from '~/stores/memory.store'
import { createSignal, onCleanup, untrack } from 'solid-js'
import { showInfoToast, showWarningNotificationToast, showWarnToast } from '~/components/common/Toast'
import { formatErrorMessage } from '~/lib/errors'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import { keyOfLevel } from './levelKeys'
import { machineName } from './memoryNames'
import { ARCHIVED_TARGET, arrivesInArchive } from './memoryShell'

/** What a missing answer means. `what` is the thing that the user saved, such as "the entry". */
export function noAnswerText({ workerId }: NoAnswerError, what: string): string {
  return `${machineName(workerId)} did not answer, so LeapMux does not know whether ${what} is saved.`
}

/** "2 running agents have read the old text. They get the change with their next input." */
export function readersText(readers: number): string {
  if (readers === 0)
    return ''
  return readers === 1
    ? '1 running agent has read the old text. It gets the change with its next input.'
    : `${readers} running agents have read the old text. They get the change with their next input.`
}

/** What the user reads when a machine saved only a part of a change, or nothing because of a conflict. */
export interface StoppedChange {
  /** What is saved, such as "Deleted 100 of 150 entries." Empty when nothing is. */
  done: string
  reason: string
}

/** Why a change of entries stopped. Undefined when everything is saved. `does` puts a number of entries into a sentence. */
export function stoppedChange(changes: readonly EntryChange[], { saved, conflict, refusal }: EntriesChange, does: (entries: string) => string): StoppedChange | undefined {
  if (!conflict && refusal === undefined)
    return undefined
  if (saved.length === 0)
    return { done: '', reason: 'Somebody changed this meanwhile. Look at it again.' }
  const total = new Set(changes.map(({ entryId }) => entryId)).size
  return {
    done: does(`${new Set(saved.map(({ entry }) => entry?.entryId)).size} of ${countedEntries(total)}`),
    reason: conflict
      ? 'Somebody changed one of the others meanwhile.'
      : formatErrorMessage(refusal),
  }
}

/** Say in a toast that nobody knows whether `what` is saved. It stays until the user tries again or closes it. */
export function warnNoAnswer(err: NoAnswerError, what: string, retry: () => void): void {
  showWarningNotificationToast({ title: noAnswerText(err, what), body: '', sourceTabTitle: undefined, destination: { label: 'Retry', run: retry } }, err)
}

type SavedVersion = Pick<MemoryEntryView, 'entryId' | 'changeId'>

/**
 * Take back the last change of some entries, for the button of a toast. It reports with a toast also, because no view of
 * the memory can be open then.
 */
export async function undoEntries(store: MemoryStore, versions: readonly SavedVersion[], undoId = generateId()): Promise<void> {
  const changes = versions.map(({ entryId, changeId }): EntryChange => ({ entryId, expectedChangeId: changeId, change: { case: 'undo', value: {} } }))
  try {
    const stopped = stoppedChange(changes, await store.changeEntries(changes, undoId), entries => `LeapMux took back the change of ${entries}.`)
    if (stopped)
      showWarnToast([stopped.done, stopped.reason].filter(Boolean).join(' '))
  }
  catch (err) {
    if (isUnconfirmed(err))
      warnNoAnswer(err, 'the change', () => void undoEntries(store, versions, undoId))
    else
      showWarnToast(formatErrorMessage(err), err)
  }
}

export interface OneClickChange {
  /** What the toast says after the change. Without a text, no toast shows. */
  done?: string | ((madeCount: number) => string)
  /** What the toast says when only a part is saved, such as "Deleted 100 of 150 entries." One batch needs none. */
  partly?: (entries: string) => string
  /** Also say in the toast how many running agents have read the old text. */
  countReaders?: boolean
  /** Runs after the machine saved the whole change. */
  after?: () => void
}

/** A change that the user makes with one click. Each one that changed something has an undo in its toast. */
export function useMemoryWriter(store: MemoryStore) {
  const [busy, setBusy] = createSignal(false)
  const [unconfirmed, setUnconfirmed] = createSignal<{ text: string, retry: () => void }>()
  /** Ends with the change that runs. It never rejects. */
  let running: Promise<unknown> = Promise.resolve()
  let closed = false
  onCleanup(() => {
    closed = true
  })

  /** Run a change while the buttons of the view are off. */
  function exclusively<T>(run: () => Promise<T>): Promise<T> {
    setBusy(true)
    const change = run().finally(() => setBusy(false))
    running = change.catch(() => {})
    return change
  }

  /** The toast is gone after the click, so an undo waits for the change that runs. `before` has the levels from before the change. */
  async function undo(versions: readonly MemoryEntryView[], before: ReadonlyMap<string, LevelKey | undefined>): Promise<void> {
    if (versions.some(version => arrivesInArchive(version, before.get(version.entryId)))) {
      showWarnToast(ARCHIVED_TARGET)
      return
    }
    while (busy())
      await running
    await exclusively(() => undoEntries(store, versions))
  }

  /** Save changes. It says itself when the machine did not save all of them. */
  async function write(changes: readonly EntryChange[], options: OneClickChange, changeId = generateId()): Promise<void> {
    if (busy())
      return
    setUnconfirmed(undefined)
    // At the same time, so a machine that answers late delays the toast only once.
    const readers = options.countReaders
      ? store.runningReaders(new Set(changes.map(({ entryId }) => entryId!)))
      : Promise.resolve(0)
    // Without the deleted entries, because their undo only deletes them again.
    const before = new Map(untrack(store.entries).map(({ entryId, entry }) => [entryId, keyOfLevel(entry?.level)]))
    let result: EntriesChange
    try {
      result = await exclusively(() => store.changeEntries(changes, changeId))
    }
    catch (err) {
      const retry = () => void write(changes, options, changeId)
      if (!isUnconfirmed(err))
        showWarnToast(formatErrorMessage(err), err)
      else if (closed)
        warnNoAnswer(err, 'the change', retry)
      else
        setUnconfirmed({ text: noAnswerText(err, 'the change'), retry })
      return
    }
    const { made } = result
    const undoButton = made.length > 0
      ? { label: 'Undo', run: () => void undo(made, before) }
      : undefined
    const stopped = stoppedChange(changes, result, options.partly ?? (entries => `Changed ${entries}.`))
    if (!stopped) {
      options.after?.()
      if (options.done !== undefined) {
        const text = typeof options.done === 'function'
          ? options.done(made.length)
          : options.done
        if (text)
          showInfoToast([text, made.length > 0 && readersText(await readers)].filter(Boolean).join(' '), undoButton)
      }
    }
    else if (stopped.done) {
      showWarningNotificationToast({ title: stopped.done, body: stopped.reason, sourceTabTitle: undefined, destination: undoButton }, result.refusal)
    }
    else {
      showWarnToast(stopped.reason)
    }
  }

  /** Undo the last change of an entry. Only its history knows where it stood before, and a failure of this question stops nobody. */
  async function undoLatest(entry: MemoryEntryView, options: OneClickChange): Promise<void> {
    if (busy())
      return
    const { entryId, changeId, replacesChangeId } = entry
    const before = await exclusively(() => store.history(entryId).then(
      versions => versions.find(version => version.changeId === replacesChangeId && !version.deleted),
      () => undefined,
    ))
    if (arrivesInArchive(entry, keyOfLevel(before?.entry?.level)))
      showWarnToast(ARCHIVED_TARGET)
    else
      await write([{ entryId, expectedChangeId: changeId, change: { case: 'undo', value: {} } }], options)
  }

  return {
    busy,
    /** A change without an answer. **Retry** sends the same change ID, so nothing changes twice. */
    unconfirmed,
    write,
    undoLatest,
  }
}

export type MemoryWriter = ReturnType<typeof useMemoryWriter>

export function countedEntries(count: number): string {
  return pluralize(count, 'entry', 'entries')
}
