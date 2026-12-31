import type { Component } from 'solid-js'
import type { DialogPrompt } from '../model/controlPrompt'
import type { ActionsProps, ContentProps } from './types'
import { createMemo, createSignal, Show, untrack } from 'solid-js'
import { SecretInput } from '~/components/common/SecretInput'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import * as styles from '../ControlRequestBanner.css'
import { formatShortWait } from '../rendererUtils'
import { dialogDecision } from './controlDecision'
import { ControlDecisionFooter } from './ControlDecisionFooter'
import { invokeControlAction } from './controlResponseError'
import { createControlChoice, createControlSecret } from './types'

/**
 * The answer state key the editor and the input share, so an edit survives a remount.
 * A secret dialog keeps its value under the same key, in the secrets of the answer
 * state, which no storage holds.
 */
export const DIALOG_TEXT_CHOICE_ID = 'dialog-text'

/**
 * The editor state of one dialog, held in the shared answer state.
 *
 * The content half and the actions half mount in two different slots for the SAME
 * request, and both read the text: the editor draws it and the send button submits
 * it. Holding it in the answer state is what lets each half remount without losing
 * what the reader typed -- including an empty value, which is a real answer.
 */
export function createDialogText(props: Pick<ContentProps, 'answerState'>, prefill: () => string | undefined) {
  // UNTRACKED, because the draft is the editor's STARTING value and not its current
  // one: re-reading it in a tracked scope would throw away what the reader typed
  // whenever the payload signal fired.
  return createControlChoice(() => props.answerState, DIALOG_TEXT_CHOICE_ID, untrack(prefill))
}

/**
 * The sentence a dialog with a deadline states, or null when it states none.
 *
 * {@link formatShortWait} states a sub-second deadline in milliseconds. Rounding to
 * whole seconds read "Auto-resolves in 0s if no response." for every deadline under
 * 500 ms, which tells the reader the dialog already expired.
 */
export function dialogTimeoutHint(dialog: DialogPrompt): string | null {
  return dialog.timeoutMs === undefined
    ? null
    : `Auto-resolves in ${formatShortWait(dialog.timeoutMs)} if no response.`
}

/**
 * One extension dialog: its heading, what it asks, and the editor an `editor`
 * variant answers with.
 *
 * The `input` and the `secret` variants draw their field in the ACTIONS half
 * instead, beside the buttons -- a one-line answer reads as part of the decision
 * row, and putting it here would separate the field from the button that sends it.
 */
export const DialogRequestContent: Component<ContentProps & { dialog: DialogPrompt }> = (props) => {
  const text = createDialogText(props, () => props.dialog.prefill)
  const [editorEl, setEditorEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
  const editorCompletion = useTextareaCompletion({
    element: editorEl,
    value: () => text.choice() ?? '',
    setValue: text.setChoice,
    config: () => ({
      triggers: ['mention', 'emoji', 'character'],
      getTarget: () => ({
        ...props.completionTarget,
        agentId: props.request.agentId || undefined,
      }),
      placement: 'above',
    }),
  })
  return (
    <>
      <div class={styles.controlBannerTitle}>{props.dialog.title}</div>
      <Show when={(props.dialog.variant === 'confirm' || props.dialog.variant === 'secret') && props.dialog.message}>
        <div class={styles.bannerReason}>{props.dialog.message}</div>
      </Show>
      <Show when={props.dialog.variant === 'input' && props.dialog.placeholder}>
        <div class={styles.bannerHint}>{`hint: ${props.dialog.placeholder}`}</div>
      </Show>
      <Show when={props.dialog.variant === 'editor'}>
        <textarea
          ref={setEditorEl}
          aria-label={props.dialog.title}
          value={text.choice() ?? ''}
          disabled={props.optionsDisabled}
          onInput={event => text.setChoice(event.currentTarget.value)}
          data-testid="dialog-editor"
          rows={6}
          wrap="off"
          style={{
            'width': '100%',
            'min-width': '0',
            'max-width': '100%',
            'max-height': '24rem',
            'resize': 'vertical',
            'font-family': 'var(--font-mono)',
          }}
        />
        <editorCompletion.Popover />
      </Show>
      <Show when={dialogTimeoutHint(props.dialog)}>
        {hint => <div class={styles.bannerHint}>{hint()}</div>}
      </Show>
    </>
  )
}

/** The two buttons of one dialog variant, and the decision that each one sends. */
interface DialogButtons {
  negativeLabel: string
  negative: () => Promise<unknown>
  positiveLabel: string
  positive: () => Promise<unknown>
}

/**
 * The decision row of one extension dialog.
 *
 * A `confirm` offers Deny and Approve. An `input`, an `editor` and a `secret` offer
 * Cancel and Send, and Send submits the text as it stands, the empty text included:
 * a runtime tells an empty answer apart from a cancellation. The `input` and the
 * masked `secret` field sit in this row beside the buttons; the `editor` draws in
 * the content half (`DialogRequestContent`). Both halves read the text through the
 * SAME answer-state key, so what the reader typed reaches the send.
 */
export const DialogRequestActions: Component<ActionsProps & { dialog: DialogPrompt }> = (props) => {
  const text = createDialogText(props, () => props.dialog.prefill)
  const secret = createControlSecret(() => props.answerState, DIALOG_TEXT_CHOICE_ID)
  const [inputEl, setInputEl] = createSignal<HTMLInputElement | undefined>(undefined)
  const value = () => props.dialog.variant === 'secret'
    ? secret.secret()
    : text.choice() ?? ''
  const inputCompletion = useTextareaCompletion({
    element: inputEl,
    value,
    setValue: text.setChoice,
    config: () => (props.dialog.variant === 'input'
      ? {
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => ({
            ...props.completionTarget,
            agentId: props.request.agentId || undefined,
          }),
          placement: 'above',
        }
      : undefined),
  })
  const sendValue = () => props.onDecide(dialogDecision('submit', value()))

  const buttons = createMemo<DialogButtons>(() => props.dialog.variant === 'confirm'
    ? {
        negativeLabel: 'Deny',
        negative: () => props.onDecide(dialogDecision('refuse')),
        positiveLabel: 'Approve',
        positive: () => props.onDecide(dialogDecision('confirm')),
      }
    : {
        negativeLabel: 'Cancel',
        negative: () => props.onDecide(dialogDecision('cancel')),
        positiveLabel: 'Send',
        positive: sendValue,
      })

  return (
    <ControlDecisionFooter
      hasEditorContent={false}
      answerPending={props.answerState.responsePending()}
      onSendFeedback={props.onTriggerSend}
      negativeAction={{
        label: buttons().negativeLabel,
        testId: 'control-deny-btn',
        onSelect: () => buttons().negative(),
      }}
      positiveAction={{
        label: buttons().positiveLabel,
        testId: 'control-allow-btn',
        onSelect: () => buttons().positive(),
      }}
      leading={(
        <>
          <Show when={props.dialog.variant === 'secret'}>
            <SecretInput
              ariaLabel={props.dialog.title}
              placeholder={props.dialog.placeholder}
              value={secret.secret()}
              onInput={secret.setSecret}
              onEnter={() => invokeControlAction(sendValue)}
              testId="dialog-secret"
              style={{ 'flex': '1 1 200px', 'max-width': '100%' }}
            />
          </Show>
          <Show when={props.dialog.variant === 'input'}>
            <input
              ref={setInputEl}
              type="text"
              aria-label={props.dialog.title}
              placeholder={props.dialog.placeholder}
              value={value()}
              onInput={event => text.setChoice(event.currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === 'Enter' && !event.defaultPrevented) {
                  event.preventDefault()
                  invokeControlAction(sendValue)
                }
              }}
              data-testid="dialog-input"
              style={{ 'flex': '1 1 200px', 'min-width': '0', 'max-width': '100%' }}
            />
            <inputCompletion.Popover />
          </Show>
        </>
      )}
    />
  )
}
