import type { Component } from 'solid-js'
import MessageSquareText from 'lucide-solid/icons/message-square-text'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import * as styles from './DraftsTriggerPill.css'

export interface DraftsTriggerPillProps {
  count: number
  open: boolean
  compact?: boolean | undefined
  onClick: () => void
  testId?: string | undefined
}

/** Desktop Titlebar and mobile TabBar pill that opens the workspace Draft Comments drawer. */
export const DraftsTriggerPill: Component<DraftsTriggerPillProps> = (props) => {
  const label = () => (props.count > 0
    ? `Draft Comments (${props.count})`
    : 'Draft Comments')
  const tip = () => {
    if (props.open)
      return 'Close Draft Comments Drawer'
    return props.count > 0
      ? `${pluralize(props.count, 'draft comment')} queued in this workspace`
      : 'Open Draft Comments Drawer'
  }

  return (
    <Show when={props.count > 0 || props.open}>
      <Tooltip text={tip()}>
        <button
          type="button"
          class={styles.pillButton}
          classList={{
            [styles.pillButtonActive]: props.open,
            [styles.pillButtonCompact]: props.compact === true,
          }}
          aria-label={label()}
          aria-expanded={props.open}
          data-testid={props.testId ?? 'drafts-trigger-pill'}
          onClick={() => props.onClick()}
        >
          <Icon icon={MessageSquareText} size="xs" />
          <Show when={!props.compact}>
            <span>Drafts</span>
          </Show>
          <Show when={props.count > 0}>
            <span class={styles.countBadge} data-testid="drafts-trigger-count">
              {props.count}
            </span>
          </Show>
        </button>
      </Tooltip>
    </Show>
  )
}
