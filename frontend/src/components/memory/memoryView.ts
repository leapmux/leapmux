import type { LevelKey } from './levelKeys'
import type { EntryChange, MemoryStore } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createMemo, createSignal, onCleanup, useContext } from 'solid-js'
import { MemoryTextEditSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { useViewportBelow } from '~/hooks/useViewportBelow'
import { createStableContext } from '~/lib/createStableContext'
import { breakpoints } from '~/styles/tokens'
import { createMemoryNames } from './memoryNames'
import { blockOf } from './memoryNotice'
import { useMemoryWriter } from './useMemoryWriter'

/** What the details show: a level, the deleted entries, or what one agent has. */
export type MemoryPage = LevelKey | 'deleted' | 'agent'

/** A change of the whole text of an entry that the user saw as `expectedChangeId`. */
export function editChange(entryId: string, expectedChangeId: string, title: string, text: string): EntryChange {
  return { entryId, expectedChangeId, change: { case: 'edit', value: create(MemoryTextEditSchema, { title, text: { case: 'fullText', value: text } }) } }
}

/** The state that every part of the memory view shares. */
export function createMemoryView(store: MemoryStore) {
  const names = createMemoryNames(store)
  const writer = useMemoryWriter(store)
  const compact = useViewportBelow(breakpoints.sm)
  /** The form that is open: the ID of an entry, "new", or "instructions". */
  const [editing, setEditing] = createSignal<string>()
  const [dirty, setDirty] = createSignal(false)
  /** What waits until the user decides about the text of the open form. */
  const [leaving, setLeaving] = createSignal<() => void>()
  let saving = false
  /** What the user did elsewhere while a save of the open form runs. */
  let afterSave: (() => void) | undefined
  onCleanup(() => {
    afterSave = undefined
  })

  const closeForm = () => {
    setEditing(undefined)
    setDirty(false)
  }

  /**
   * Run `then`, which closes the open form. With a text that is not saved, ask the user first. During a save, wait for its
   * end: a saved text needs no question, and the form must still be there for a refusal.
   */
  const leaveForm = (then: () => void): boolean => {
    if (saving) {
      afterSave = then
      return false
    }
    if (dirty()) {
      setLeaving(() => then)
      return false
    }
    closeForm()
    then()
    return true
  }

  return {
    store,
    names,
    writer,
    compact,
    editing,
    openForm: (form: string) => leaveForm(() => setEditing(form)),
    closeForm,
    setDirty,
    /** A save of the open form starts, or it is over. */
    setSaving: (now: boolean): void => {
      saving = now
      const then = afterSave
      if (now || !then)
        return
      afterSave = undefined
      leaveForm(then)
    },
    leaveForm,
    leaving,
    /** The user keeps the text, or drops it and leaves. */
    answerLeaving: (drop: boolean) => {
      const then = leaving()
      setLeaving(undefined)
      if (!drop)
        return
      closeForm()
      then?.()
    },
    /** Why nobody can change something now. */
    block: createMemo(() => blockOf(store.status())),
    addBlock: createMemo(() => blockOf(store.status(), true)),
  }
}

export type MemoryView = ReturnType<typeof createMemoryView>

export const MemoryViewContext = createStableContext<MemoryView>('components/memory/memoryView')

/** The state of the memory view that holds the caller. */
export function useMemoryView(): MemoryView {
  const view = useContext(MemoryViewContext)
  if (!view)
    throw new Error('This component stands outside of the memory view.')
  return view
}

/** The age of a version, for `RelativeTime`. Empty for an entry that waits for the Hub without a time. */
export function isoTime(time: Parameters<typeof timestampDate>[0] | undefined): string {
  return time
    ? timestampDate(time).toISOString()
    : ''
}
