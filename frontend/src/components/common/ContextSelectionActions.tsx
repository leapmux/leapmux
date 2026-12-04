import type { JSX } from 'solid-js'
import type { SelectionDestination, SelectionSource } from './selectionDestination'
import AtSign from 'lucide-solid/icons/at-sign'
import { createMemo, For, Show, useContext } from 'solid-js'
import { copyTextToClipboard } from '~/lib/clipboard'
import { createStableContext } from '~/lib/createStableContext'
import { formatChatQuote } from '~/lib/quoteUtils'
import { DropdownMenuOpen } from './DropdownMenu'
import { Icon } from './Icon'
import { selectionActions } from './SelectionActions'
import { selectionActionTitle } from './selectionDestination'
import { Tooltip } from './Tooltip'

export const ContextSelectionComposer = createStableContext<
  (source?: SelectionSource) => SelectionDestination | undefined
>('common/ContextSelectionActions')

const selectionActionsWithMention = [
  ...selectionActions,
  { action: 'mention', icon: AtSign },
] as const

export function ContextSelectionActions(props: {
  subject: string
  text: (destination?: SelectionDestination) => string
  testIdPrefix: string
  mentionTestId?: string | undefined
  source?: SelectionSource | undefined
}): JSX.Element {
  const composer = useContext(ContextSelectionComposer)
  const menuOpen = useContext(DropdownMenuOpen)
  const destination = createMemo(() => menuOpen?.() === false
    ? undefined
    : composer?.(props.source))
  return (
    <Show when={composer}>
      <For each={props.mentionTestId ? selectionActionsWithMention : selectionActions}>
        {({ action, icon }) => {
          const label = () => {
            if (action === 'mention')
              return 'Mention in chat'
            return action === 'paste'
              ? `Paste ${props.subject}`
              : `${action === 'quote'
                ? 'Quote'
                : 'Copy'} ${props.subject}`
          }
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
                data-testid={action === 'mention'
                  ? props.mentionTestId
                  : `${props.testIdPrefix}-${action}`}
                disabled={action !== 'copy' && !destination()}
                onClick={() => {
                  if (action === 'copy') {
                    void copyTextToClipboard(props.text())
                    return
                  }
                  const target = destination()
                  if (!target)
                    return
                  const text = props.text(target)
                  if (action === 'mention') {
                    target.insert(text, 'inline')
                    return
                  }
                  target.insert(action === 'quote'
                    ? formatChatQuote(text)
                    : text)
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
