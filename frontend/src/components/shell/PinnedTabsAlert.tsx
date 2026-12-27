import type { Component } from 'solid-js'
import Pin from 'lucide-solid/icons/pin'
import { For, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { pluralize } from '~/lib/plural'
import { dialogAlertList } from '~/styles/shared.css'
import * as styles from './PinnedTabsAlert.css'

/** Says that pinned tabs block a close, and how to continue. */
export const PinnedTabsAlert: Component<{
  /** How many pinned tabs block the close. Zero shows nothing. */
  'count': number
  /** The titles of these tabs, for a dialog that does not list them. */
  'titles'?: readonly string[]
  /** The dialog also offers to move the tabs. */
  'canMove'?: boolean
  'data-testid': string
}> = (props) => {
  const text = () => {
    const remedy = `Unpin ${props.count === 1 ? 'it' : 'them'} first`
    return `${pluralize(props.count, 'pinned tab')} cannot be closed. ${remedy}${props.canMove
      ? ', or move all tabs to another tile.'
      : '.'}`
  }
  return (
    <Show when={props.count > 0}>
      <Alert variant="warning" class={styles.alert} data-testid={props['data-testid']}>
        <div class={styles.body}>
          <Pin size={14} class={styles.icon} aria-hidden="true" />
          <div class={styles.text}>
            {text()}
            <Show when={props.titles}>
              {titles => (
                <ul class={dialogAlertList}>
                  <For each={titles()}>{title => <li>{title}</li>}</For>
                </ul>
              )}
            </Show>
          </div>
        </div>
      </Alert>
    </Show>
  )
}
