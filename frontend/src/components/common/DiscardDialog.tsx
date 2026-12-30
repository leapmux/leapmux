import type { Component } from 'solid-js'
import type { DiscardGuard } from './discardGuard'
import { Show } from 'solid-js'
import { ConfirmDialog } from './ConfirmDialog'

/** The question of a `DiscardGuard`. `what` is the thing that the user would lose. */
export const DiscardDialog: Component<{ guard: DiscardGuard, what: 'Text' | 'Changes' }> = props => (
  <Show when={props.guard.asks()}>
    <ConfirmDialog
      title={`Discard Your ${props.what}`}
      confirmLabel="Discard"
      cancelLabel="Keep Editing"
      onConfirm={() => props.guard.answer(true)}
      onCancel={() => props.guard.answer(false)}
    >
      <p>{`You did not save your ${props.what.toLowerCase()} yet.`}</p>
    </ConfirmDialog>
  </Show>
)
