import type { JSX } from 'solid-js'
import { For, Show, useContext } from 'solid-js'
import { copyTextToClipboard } from '~/lib/clipboard'
import { createStableContext } from '~/lib/createStableContext'
import { formatChatQuote } from '~/lib/quoteUtils'
import { Icon } from './Icon'
import { selectionActions } from './SelectionActions'

export const ContextSelectionComposer = createStableContext<{
  available: () => boolean
  insert: (text: string) => void
}>('common/ContextSelectionActions')

export function ContextSelectionActions(props: {
  subject: string
  text: () => string
  testIdPrefix: string
}): JSX.Element {
  const composer = useContext(ContextSelectionComposer)
  return (
    <Show when={composer}>
      {destination => (
        <For each={selectionActions}>
          {({ action, icon }) => (
            <button
              type="button"
              role="menuitem"
              data-testid={`${props.testIdPrefix}-${action}`}
              disabled={action !== 'copy' && !destination().available()}
              onClick={() => {
                const text = props.text()
                if (action === 'copy') {
                  void copyTextToClipboard(text)
                }
                else if (destination().available()) {
                  destination().insert(action === 'quote'
                    ? formatChatQuote(text)
                    : text)
                }
              }}
            >
              <Icon icon={icon} size="sm" />
              {action === 'paste'
                ? `Paste ${props.subject} into chat`
                : `${action === 'quote'
                  ? 'Quote'
                  : 'Copy'} ${props.subject}`}
            </button>
          )}
        </For>
      )}
    </Show>
  )
}
