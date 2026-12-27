import type { JSX } from 'solid-js'
import type { SelectionDestination, SelectionSource } from './selectionDestination'
import AtSign from 'lucide-solid/icons/at-sign'
import { Show } from 'solid-js'
import { useMenuSelectionDestination } from './ContextSelectionActions'
import { Icon } from './Icon'
import { selectionActionTitle } from './selectionDestination'
import { Tooltip } from './Tooltip'

const LABEL = 'Mention in Chat'

export function MentionInChatMenuItem(props: {
  text: (destination: SelectionDestination) => string
  source?: SelectionSource | undefined
  separatorBefore?: boolean
  testId: string
}): JSX.Element {
  const { hasComposer, destination } = useMenuSelectionDestination(() => props.source)
  const tooltip = () => {
    const target = destination()
    return target
      ? selectionActionTitle(LABEL, target.title)
      : 'No agent in this workspace accepts messages.'
  }
  return (
    <Show when={hasComposer}>
      <Show when={props.separatorBefore}><hr /></Show>
      <Tooltip text={tooltip()} placement="right">
        <button
          type="button"
          role="menuitem"
          data-testid={props.testId}
          disabled={!destination()}
          onClick={() => {
            const target = destination()
            if (target)
              target.insert(props.text(target), 'inline')
          }}
        >
          <Icon icon={AtSign} size="sm" />
          {LABEL}
        </button>
      </Tooltip>
    </Show>
  )
}
