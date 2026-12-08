import type { Component } from 'solid-js'
import type { BrowserDialog as BrowserDialogState } from '~/generated/proto/leapmux/v1/browser_pb'
import { createSignal, Match, Show, Switch, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { BrowserDialogKind } from '~/generated/proto/leapmux/v1/browser_pb'
import * as styles from './BrowserPane.css'

export interface BrowserDialogProps {
  /** The page's open JavaScript dialog. */
  dialog: BrowserDialogState
  /**
   * Who answers it. The user answers through a modal dialog; while an agent
   * controls, or while an archived workspace holds a user-controlled dialog,
   * the pane only states the dialog in one line.
   */
  answeredBy: 'user' | 'agent' | 'archived'
  /** The host of the page that opened it, for the title: "localhost:5173 says". */
  origin: string
  /**
   * Answer the dialog: accept or dismiss it, with the text of a prompt. The
   * promise rejects when the answer did not reach the page, which still waits
   * for one; the dialog then offers itself again.
   */
  onAnswer: (accept: boolean, promptText: string) => Promise<unknown>
}

/** The dialog's title, as a browser states it. */
function dialogTitle(dialog: BrowserDialogState, origin: string): string {
  if (dialog.kind === BrowserDialogKind.BEFORE_UNLOAD)
    return 'Leave this page?'
  return origin
    ? `${origin} says`
    : 'The page says'
}

/** The message: a beforeunload dialog's own text is not shown by any browser. */
function dialogMessage(dialog: BrowserDialogState): string {
  return dialog.kind === BrowserDialogKind.BEFORE_UNLOAD
    ? 'Changes that you made may not be saved.'
    : dialog.message
}

/**
 * A JavaScript dialog of the page (`alert`, `confirm`, `prompt`,
 * `beforeunload`), drawn by the pane, because the page's own dialog is
 * Chromium's and the Worker runs it headless.
 *
 * Escape and the close button dismiss it, as a browser does: an alert is then
 * acknowledged, a confirm or a prompt is cancelled, and a beforeunload keeps
 * the page.
 */
export const BrowserDialog: Component<BrowserDialogProps> = (props) => {
  // Seeded once: the pane mounts one BrowserDialog per dialog of the page, and
  // the text is the user's from then on.
  const [promptText, setPromptText] = createSignal(untrack(() => props.dialog.defaultPrompt))
  // One answer at a time. The modal closes at the answer instead of waiting
  // for the Worker's next state, and a second click sends nothing. A failed
  // answer opens the modal again: the pane keeps this component while the
  // state still lists the same dialog, so nothing else would.
  const [answered, setAnswered] = createSignal(false)
  const kind = () => props.dialog.kind
  const cancelLabel = () => kind() === BrowserDialogKind.BEFORE_UNLOAD
    ? 'Stay'
    : 'Cancel'
  const confirmLabel = () => kind() === BrowserDialogKind.BEFORE_UNLOAD
    ? 'Leave'
    : 'OK'
  const answer = (accept: boolean) => {
    if (answered())
      return
    setAnswered(true)
    props.onAnswer(accept, accept && kind() === BrowserDialogKind.PROMPT
      ? promptText()
      : '').catch(() => setAnswered(false))
  }
  const accept = () => answer(true)
  const dismiss = () => answer(false)

  return (
    <Show
      when={props.answeredBy === 'user'}
      fallback={(
        <div class={styles.dialogLine} data-testid="browser-dialog-line">
          {props.answeredBy === 'archived'
            ? `A dialog is open (workspace archived): "${dialogMessage(props.dialog)}"`
            : `A dialog waits for the agent: "${dialogMessage(props.dialog)}"`}
        </div>
      )}
    >
      <Show when={!answered()}>
        <Dialog title={dialogTitle(props.dialog, props.origin)} data-testid="browser-dialog" onClose={dismiss}>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              accept()
            }}
          >
            <section>
              <p class={styles.dialogMessage} data-testid="browser-dialog-message">{dialogMessage(props.dialog)}</p>
              <Show when={kind() === BrowserDialogKind.PROMPT}>
                <input
                  class={styles.promptInput}
                  type="text"
                  aria-label="Answer"
                  data-testid="browser-dialog-prompt"
                  value={promptText()}
                  onInput={e => setPromptText(e.currentTarget.value)}
                />
              </Show>
            </section>
            <footer class={actionsFooter}>
              <Switch>
                <Match when={kind() === BrowserDialogKind.ALERT}>
                  <button type="submit" data-testid="browser-dialog-ok">OK</button>
                </Match>
                <Match when={kind() !== BrowserDialogKind.ALERT}>
                  <button type="button" class="outline" data-testid="browser-dialog-cancel" onClick={() => dismiss()}>
                    {cancelLabel()}
                  </button>
                  <button type="submit" data-testid="browser-dialog-ok">{confirmLabel()}</button>
                </Match>
              </Switch>
            </footer>
          </form>
        </Dialog>
      </Show>
    </Show>
  )
}
