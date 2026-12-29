import { Code } from '@connectrpc/connect'
import { createSignal, onCleanup } from 'solid-js'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { refusalCode } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import { useMemoryView } from './memoryView'
import { noAnswerText, warnNoAnswer } from './useMemoryWriter'

/** How a machine answered a save. After a conflict, nothing is saved, because somebody changed the same thing meanwhile. */
export type SaveOutcome = 'saved' | 'conflict'

/** The outcome of a call that a machine refuses with `Aborted` after a conflict. */
export async function savedOrConflict(call: Promise<void>): Promise<SaveOutcome> {
  try {
    await call
    return 'saved'
  }
  catch (err) {
    if (refusalCode(err) === Code.Aborted)
      return 'conflict'
    throw err
  }
}

export interface SaveSteps {
  /**
   * Send the change. It rejects when the machine refuses the change, and when the machine does not answer. A repeated
   * call with the same change ID saves nothing twice.
   */
  send: (changeId: string) => Promise<SaveOutcome>
  /** Close the form, because its change is saved. */
  saved: () => void
  conflict?: (() => void) | undefined
}

/**
 * The save of one open form. `what` is the thing that the form saves, such as "the entry".
 *
 * The user leaves the form only after the answer. The view can still close before it, such as at the end of the session.
 * The answer then closes no other form, and a toast says what the form cannot say any more.
 */
export function useMemorySave(what: () => string) {
  const view = useMemoryView()
  const [busy, setBusy] = createSignal(false)
  const [refusal, setRefusal] = createSignal<string>()
  const [pending, setPending] = createSignal<{ changeId: string, text: string }>()
  let closed = false
  onCleanup(() => {
    closed = true
  })

  function fail(err: unknown, changeId: string, steps: SaveSteps): void {
    const isMissing = isUnconfirmed(err)
    setPending(isMissing
      ? { changeId, text: noAnswerText(err, what()) }
      : undefined)
    if (!closed)
      setRefusal(isMissing ? undefined : formatErrorMessage(err))
    else if (isMissing)
      warnNoAnswer(err, what(), () => void run(steps))
    else
      showWarnToastWithLoggedCause(`LeapMux did not save ${what()}. ${formatErrorMessage(err)}`, err)
  }

  function succeed(outcome: SaveOutcome, { saved, conflict }: SaveSteps): void {
    setPending(undefined)
    if (outcome === 'saved') {
      if (closed)
        showInfoToast(`LeapMux saved ${what()}.`)
      else
        saved()
    }
    else if (closed) {
      showWarnToast(`LeapMux did not save ${what()}, because somebody changed it meanwhile.`)
    }
    else {
      conflict?.()
    }
  }

  /** Save. After a missing answer, it sends the same change again. */
  async function run(steps: SaveSteps): Promise<void> {
    const changeId = pending()?.changeId ?? generateId()
    setBusy(true)
    setRefusal(undefined)
    view.guard.setSaving(true)
    const answer = await steps.send(changeId).then(
      outcome => () => succeed(outcome, steps),
      (err: unknown) => () => fail(err, changeId, steps),
    )
    setBusy(false)
    answer()
    view.guard.setSaving(false)
  }

  return {
    busy,
    /** Why the machine refused the last try. */
    refusal,
    /** The change that nobody confirmed, and why. The fields are read-only then, because the next try sends the same change. */
    pending,
    run,
    /** The user changed the form, so the next try is a new change. */
    forget: () => {
      setRefusal(undefined)
      setPending(undefined)
    },
  }
}
