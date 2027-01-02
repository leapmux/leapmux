import type { LevelKey } from './levelKeys'
import type { EntryChange, MemoryStore } from '~/stores/memory.store'
import { create } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createMemo, createSignal, onCleanup, useContext } from 'solid-js'
import { createDiscardGuard } from '~/components/common/discardGuard'
import { MemoryTextEditSchema } from '~/generated/proto/leapmux/v1/memory_pb'
import { useViewportBelow } from '~/hooks/useViewportBelow'
import { createStableContext } from '~/lib/createStableContext'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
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
export function createMemoryView(store: MemoryStore, tab?: { width: () => number, closePanel: () => void }) {
  const cards = createKeyedElementRefs<string, HTMLElement>()
  const focusCard = (id: string) => {
    const card = cards.get(id)
    card?.focus()
    card?.scrollIntoView?.({ block: 'nearest' })
  }
  const names = createMemoryNames(store)
  const writer = useMemoryWriter(store)
  const phone = useViewportBelow(breakpoints.sm)
  const compact = createMemo(() => phone() || (tab !== undefined && tab.width() < breakpoints.sm))
  /** The form that is open: the ID of an entry, "new", or "instructions". */
  const [editing, setEditing] = createSignal<string>()
  const [dirty, setDirty] = createSignal(false)
  const closeForm = () => {
    setEditing(undefined)
    setDirty(false)
  }
  const discard = createDiscardGuard({ isChanged: dirty })

  // The shell waits for a verdict even if the user keeps editing or another navigation
  // replaces a close request while a save runs.
  let pendingClose: ((allowed: boolean) => void) | undefined
  const finishClose = (allowed: boolean) => {
    pendingClose?.(allowed)
    pendingClose = undefined
  }
  onCleanup(() => finishClose(false))
  const replaceDraft = (then: () => void) => {
    finishClose(false)
    return discard.leave(then)
  }
  const leaveForm = (then: () => void) => discard.leave(() => {
    closeForm()
    tab?.closePanel()
    then()
  })
  const guard = {
    ...discard,
    leave: (then: () => void) => {
      finishClose(false)
      return leaveForm(then)
    },
    answer: (drop: boolean) => {
      if (!drop)
        finishClose(false)
      discard.answer(drop)
    },
  }
  const requestClose = () => new Promise<boolean>((resolve) => {
    if (pendingClose || discard.asks()) {
      resolve(false)
      return
    }
    pendingClose = resolve
    leaveForm(() => finishClose(true))
  })

  return {
    store,
    registerCard: cards.register,
    focusCard,
    names,
    writer,
    compact,
    editing,
    openForm: (form: string) => guard.leave(() => setEditing(form)),
    /** Close the open form after its save, or because the user decided for the text of somebody else. */
    closeForm,
    /** Close the open form without a save. It asks before it drops a text. */
    cancelForm: () => guard.leave(() => {}),
    setDirty,
    guard,
    requestClose,
    replaceDraft,
    inline: tab !== undefined,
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
