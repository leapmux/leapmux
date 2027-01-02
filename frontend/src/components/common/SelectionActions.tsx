import type { JSX } from 'solid-js'
import type { SelectionSideChat } from './selectionSideChat'
import ClipboardPaste from 'lucide-solid/icons/clipboard-paste'
import Copy from 'lucide-solid/icons/copy'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import MessageSquarePlus from 'lucide-solid/icons/message-square-plus'
import Quote from 'lucide-solid/icons/quote'
import { For, Show } from 'solid-js'
import { IconButton, IconButtonState } from './IconButton'
import { selectionActionTitle } from './selectionDestination'
import * as styles from './SelectionQuotePopover.css'

export type SelectionAction = 'quote' | 'copy' | 'paste'

export const selectionActions = [
  { action: 'quote', icon: Quote, label: 'Quote' },
  { action: 'copy', icon: Copy, label: 'Copy' },
  { action: 'paste', icon: ClipboardPaste, label: 'Paste into Chat' },
] as const

export function SelectionActions(props: {
  subject: string
  destinationTitle?: string | undefined
  testId: (action: SelectionAction) => string
  onAction: (action: SelectionAction, event: MouseEvent) => void
  /** Adds the **Comment** action for a file, artifact, or chat message that the user can comment on. */
  comment?: {
    disabledReason: string | undefined
    onStart: (event: MouseEvent) => void
  } | undefined
  /** Adds the **Ask in Side Chat…** action. */
  sideChat?: SelectionSideChat | undefined
  onSideChat?: ((event: MouseEvent) => void) | undefined
}): JSX.Element {
  return (
    <div class={styles.actions} role="group" aria-label={props.subject}>
      <For each={selectionActions}>
        {({ action, icon, label }) => {
          const destinationTitle = () => action === 'copy'
            ? undefined
            : props.destinationTitle
          const enabled = () => action === 'copy' || destinationTitle() !== undefined
          return (
            <IconButton
              class={styles.actionButton}
              icon={icon}
              title={selectionActionTitle(label, destinationTitle())}
              aria-description={enabled()
                ? undefined
                : 'No agent in this workspace accepts messages.'}
              state={enabled()
                ? IconButtonState.Enabled
                : IconButtonState.Disabled}
              data-testid={props.testId(action)}
              onClick={event => props.onAction(action, event)}
            />
          )
        }}
      </For>
      <Show when={props.comment}>
        {comment => (
          <IconButton
            class={styles.actionButton}
            icon={MessageSquarePlus}
            title={comment().disabledReason ?? 'Comment'}
            aria-label="Comment"
            state={comment().disabledReason === undefined
              ? IconButtonState.Enabled
              : IconButtonState.Disabled}
            data-testid="comment-selection-button"
            onClick={event => comment().onStart(event)}
          />
        )}
      </Show>
      <Show when={props.sideChat}>
        {sideChat => (
          <IconButton
            class={styles.actionButton}
            icon={MessageCircleQuestionMark}
            title={sideChat().disabledReason() ?? selectionActionTitle('Ask in Side Chat', sideChat().agentTitle())}
            aria-label="Ask in Side Chat…"
            state={sideChat().disabledReason() === undefined
              ? IconButtonState.Enabled
              : IconButtonState.Disabled}
            data-testid="side-chat-selection-button"
            onClick={event => props.onSideChat?.(event)}
          />
        )}
      </Show>
    </div>
  )
}
