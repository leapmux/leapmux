import type { Component } from 'solid-js'
import type { LogOutAnswer, LogOutQuestion } from '~/lib/logOutPrompt'
import { createSignal, onCleanup, Show, untrack } from 'solid-js'
import { setLogOutPrompter } from '~/lib/logOutPrompt'
import { LogOutDialog } from './LogOutDialog'

interface OpenQuestion {
  question: LogOutQuestion
  settle: (answer: LogOutAnswer | null) => void
}

/**
 * Shows the Log Out dialog for every control that signs out. Mounted once beside
 * the routes, because a menu that contains Log Out closes at the click, and the
 * route that shows the control unmounts at the sign-out.
 */
export const LogOutDialogHost: Component = () => {
  const [open, setOpen] = createSignal<OpenQuestion | null>(null)

  setLogOutPrompter((question, signal) => new Promise((resolve) => {
    const current: OpenQuestion = {
      question,
      settle: (answer) => {
        // eslint-disable-next-line ts/no-use-before-define -- the listener and this function need each other
        signal.removeEventListener('abort', cancel)
        if (untrack(open) === current)
          setOpen(null)
        resolve(answer)
      },
    }
    // The session can end while the dialog is open. There is nothing to ask then.
    const cancel = () => current.settle(null)
    signal.addEventListener('abort', cancel, { once: true })
    untrack(open)?.settle(null)
    setOpen(current)
  }))
  onCleanup(() => {
    setLogOutPrompter(null)
    untrack(open)?.settle(null)
  })

  return (
    <Show keyed when={open()}>
      {current => (
        <LogOutDialog
          question={current.question}
          onConfirm={answer => current.settle(answer)}
          onCancel={() => current.settle(null)}
        />
      )}
    </Show>
  )
}
