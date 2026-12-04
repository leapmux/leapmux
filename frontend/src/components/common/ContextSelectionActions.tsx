import type { JSX } from 'solid-js'
import type { SelectionDestination, SelectionSource } from './selectionDestination'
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
}): JSX.Element {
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
    </Show>
  )
}
