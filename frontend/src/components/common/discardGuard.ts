import type { Accessor } from 'solid-js'
import { createSignal, onCleanup } from 'solid-js'

export interface DiscardGuard {
  /**
   * Run `then`, which closes the form. With a change that is not saved, ask the user first. During a save, wait for its
   * end: a saved change needs no question, and the form must still be there for a refusal. It returns false while `then`
   * waits, so a `Dialog` can return it from `onClose` to stay open.
   */
  leave: (then: () => void) => boolean
  /** Whether the user has to decide about the change. `DiscardDialog` shows the question. */
  asks: Accessor<boolean>
  /** The user drops the change and leaves, or continues to edit. */
  answer: (discard: boolean) => void
  /** A save of the form starts, or it is over. */
  setSaving: (now: boolean) => void
}

/** Keeps what the user typed into a form until the user saves it or drops it. `onLeave` runs before each `then`. */
export function createDiscardGuard({ isChanged, onLeave }: { isChanged: () => boolean, onLeave?: () => void }): DiscardGuard {
  const [waiting, setWaiting] = createSignal<() => void>()
  let saving = false
  /** What the user did elsewhere while a save runs. */
  let afterSave: (() => void) | undefined
  onCleanup(() => {
    afterSave = undefined
  })

  const leave = (then: () => void): boolean => {
    if (saving) {
      afterSave = then
      return false
    }
    if (isChanged()) {
      setWaiting(() => then)
      return false
    }
    onLeave?.()
    then()
    return true
  }

  return {
    leave,
    asks: () => waiting() !== undefined,
    answer: (discard) => {
      const then = waiting()
      setWaiting(undefined)
      if (!discard || !then)
        return
      onLeave?.()
      then()
    },
    setSaving: (now) => {
      saving = now
      const then = afterSave
      if (now || !then)
        return
      afterSave = undefined
      leave(then)
    },
  }
}
