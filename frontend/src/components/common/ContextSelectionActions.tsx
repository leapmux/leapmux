import type { JSX } from 'solid-js'
import type { SelectionDestination, SelectionSource } from './selectionDestination'
import { createMemo, For, Show, useContext } from 'solid-js'
import { copyTextToClipboard } from '~/lib/clipboard'
import { createStableContext } from '~/lib/createStableContext'
import { formatChatQuote } from '~/lib/quoteUtils'
import { Icon } from './Icon'
import { selectionActions } from './SelectionActions'
import { selectionActionTitle } from './selectionDestination'
import { Tooltip } from './Tooltip'

export const ContextSelectionComposer = createStableContext<
  (source?: SelectionSource) => SelectionDestination | undefined
>('common/ContextSelectionActions')

export function ContextSelectionActions(props: {
  subject: string
  text: () => string
  testIdPrefix: string
  source?: SelectionSource | undefined
}): JSX.Element {
  const composer = useContext(ContextSelectionComposer)
  const destination = createMemo(() => composer?.(props.source))
  return (
    <Show when={composer}>
      <For each={selectionActions}>
        {({ action, icon }) => {
          const label = () => action === 'paste'
            ? `Paste ${props.subject} into chat`
            : `${action === 'quote'
              ? 'Quote'
              : 'Copy'} ${props.subject}`
          const title = () => action === 'copy'
            ? undefined
            : destination()?.title
          return (
            <Tooltip text={title()
              ? selectionActionTitle(label(), title())
              : ''}
            >
              <button
                type="button"
                role="menuitem"
                data-testid={`${props.testIdPrefix}-${action}`}
                disabled={action !== 'copy' && !destination()}
                onClick={() => {
                  const text = props.text()
                  if (action === 'copy') {
                    void copyTextToClipboard(text)
                  }
                  else {
                    destination()?.insert(action === 'quote'
                      ? formatChatQuote(text)
                      : text)
                  }
                }}
              >
                <Icon icon={icon} size="sm" />
                {label()}
              </button>
            </Tooltip>
          )
        }}
      </For>
    </Show>
  )
}
