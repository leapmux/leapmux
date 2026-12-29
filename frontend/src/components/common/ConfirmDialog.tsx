import type { Component, JSX } from 'solid-js'
import type { DialogCloseHandler } from './Dialog'
import { createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from './ConfirmButton'
import { Dialog } from './Dialog'
import { Spinner } from './Spinner'

/**
 * An action of the dialog that can start a request of the caller. Cancel is
 * one too: a caller's onCancel can send a decline and set `busy`.
 */
type DialogAction = 'primary' | 'cancel'

interface ConfirmDialogProps {
  'title': string
  'children': JSX.Element
  'confirmLabel'?: string
  'cancelLabel'?: string
  /** Apply danger styling + ConfirmButton arming to the PRIMARY action. */
  'danger'?: boolean
  /**
   * True while the request of an action runs. Every button is disabled then,
   * and the action that the user pressed shows a spinner.
   */
  'busy'?: boolean
  /** Turns the primary action off, such as while the user must confirm something first. */
  'confirmDisabled'?: boolean
  'onConfirm': () => void
  'onCancel': DialogCloseHandler
  'data-testid'?: string
  'confirmTestId'?: string
  'cancelTestId'?: string
}

export const ConfirmDialog: Component<ConfirmDialogProps> = (props) => {
  // The action that the user pressed last. While the dialog is busy, that
  // action shows the spinner, so the user sees which request runs. A dialog
  // that is busy before any press shows it in the primary action.
  // Each handler records its action before it calls the caller, so the caller
  // can set `busy` in the same call.
  const [pressed, setPressed] = createSignal<DialogAction>('primary')
  const busySpinner = (action: DialogAction) => (
    <Show when={props.busy && pressed() === action}>
      <Spinner data-testid="confirm-dialog-spinner" />
    </Show>
  )

  // Form-level submit so non-danger primaries fire on Enter. The danger
  // branch keeps the ConfirmButton's two-click arming and renders a
  // type="button" instead, so Enter doesn't bypass it.
  const handleSubmit = (e: SubmitEvent) => {
    e.preventDefault()
    if (!props.busy && !props.confirmDisabled && !props.danger) {
      setPressed('primary')
      props.onConfirm()
    }
  }

  return (
    <Dialog
      title={props.title}
      // Escape, the close button and a backdrop click are a press of Cancel.
      // The handler returns the result of onCancel, which the dialog reads to
      // stay open after a refused close.
      onClose={() => {
        setPressed('cancel')
        return props.onCancel()
      }}
      {...(props.busy !== undefined
        ? { busy: props.busy }
        : {})}
      {...(props['data-testid'] !== undefined
        ? { 'data-testid': props['data-testid'] }
        : {})}
    >
      <form onSubmit={handleSubmit}>
        <section>{props.children}</section>
        <footer class={actionsFooter}>
          <button
            type="button"
            class="outline"
            disabled={props.busy}
            data-testid={props.cancelTestId}
            onClick={() => {
              setPressed('cancel')
              void props.onCancel()
            }}
          >
            {busySpinner('cancel')}
            {props.cancelLabel ?? 'Cancel'}
          </button>
          <Show
            when={props.danger}
            fallback={(
              <button type="submit" disabled={props.busy || props.confirmDisabled} data-testid={props.confirmTestId}>
                {busySpinner('primary')}
                {props.confirmLabel ?? 'OK'}
              </button>
            )}
          >
            <ConfirmButton
              data-variant="danger"
              disabled={props.busy || props.confirmDisabled}
              data-testid={props.confirmTestId}
              onClick={() => {
                setPressed('primary')
                props.onConfirm()
              }}
            >
              {busySpinner('primary')}
              {props.confirmLabel ?? 'OK'}
            </ConfirmButton>
          </Show>
        </footer>
      </form>
    </Dialog>
  )
}
