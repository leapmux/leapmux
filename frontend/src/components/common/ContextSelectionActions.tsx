import type { JSX } from 'solid-js'
import type { SelectionDestination, SelectionSource } from './selectionDestination'
import type { SelectionSideChat } from './selectionSideChat'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import { createMemo, For, Show, useContext } from 'solid-js'
import { copyTextToClipboard } from '~/lib/clipboard'
import { createStableContext } from '~/lib/createStableContext'
import { formatChatQuote } from '~/lib/quoteUtils'
import { DisabledReasonMenuItem } from './DisabledReasonMenuItem'
import { DropdownMenuOpen } from './DropdownMenu'
import { Icon } from './Icon'
import { selectionActions } from './SelectionActions'
import { selectionActionTitle } from './selectionDestination'
import { Tooltip } from './Tooltip'

export const ContextSelectionComposer = createStableContext<
  (source?: SelectionSource) => SelectionDestination | undefined
>('common/ContextSelectionActions')

export function useMenuSelectionDestination(source: () => SelectionSource | undefined) {
  const composer = useContext(ContextSelectionComposer)
  const menuOpen = useContext(DropdownMenuOpen)
  const destination = createMemo(() => menuOpen?.() === false
    ? undefined
    : composer?.(source()))
  return { hasComposer: composer !== undefined, destination }
}

const ACTION_LABELS = { quote: 'Quote', copy: 'Copy', paste: 'Paste' } as const

export function ContextSelectionActions(props: {
  subject: string
  text: () => string
  testIdPrefix: string
  source?: SelectionSource | undefined
  /** Adds **Ask in Side Chat…** about the same text. */
  sideChat?: SelectionSideChat | undefined
}): JSX.Element {
  let firstItem: HTMLButtonElement | undefined
  const { hasComposer, destination } = useMenuSelectionDestination(() => props.source)
  return (
    <Show when={hasComposer}>
      <For each={selectionActions}>
        {({ action, icon }) => {
          const label = () => `${ACTION_LABELS[action]} ${props.subject}`
          const title = () => action === 'copy'
            ? undefined
            : destination()?.title
          return (
            <Tooltip text={title()
              ? selectionActionTitle(label(), title())
              : ''}
            >
              <button
                ref={(element) => { firstItem ??= element }}
                type="button"
                role="menuitem"
                data-testid={`${props.testIdPrefix}-${action}`}
                disabled={action !== 'copy' && !destination()}
                onClick={() => {
                  if (action === 'copy') {
                    void copyTextToClipboard(props.text())
                    return
                  }
                  const target = destination()
                  if (!target)
                    return
                  const text = props.text()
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
      <Show when={props.sideChat}>
        {sideChat => (
          <DisabledReasonMenuItem
            reason={sideChat().disabledReason()}
            data-testid={`${props.testIdPrefix}-side-chat`}
            onClick={() => {
              if (!firstItem)
                return
              // The menu closes, so the card must leave the thing that the menu belongs to visible.
              const subject = firstItem.closest('[data-side-chat-subject]') ?? firstItem
              sideChat().start({ excerpt: props.text(), rect: subject.getBoundingClientRect(), element: firstItem })
            }}
          >
            <Icon icon={MessageCircleQuestionMark} size="sm" />
            Ask in Side Chat…
          </DisabledReasonMenuItem>
        )}
      </Show>
    </Show>
  )
}
