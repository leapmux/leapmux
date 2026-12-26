import type { Component, JSX } from 'solid-js'
import { Show } from 'solid-js'
import * as styles from './memory.css'

export interface NoticeBoxProps {
  'children': JSX.Element
  /** Something is wrong, or the user must do something. */
  'warning'?: boolean
  /** The buttons at the right end, the main one last. */
  'actions'?: JSX.Element
  'class'?: string
  'data-testid'?: string
}

/** One sentence about the state of the memory, in a box of its own. */
export const NoticeBox: Component<NoticeBoxProps> = props => (
  <div
    role={props.warning ? 'alert' : 'status'}
    class={styles.notice}
    classList={{
      [styles.noticeWarning]: Boolean(props.warning),
      [props.class ?? '']: Boolean(props.class),
    }}
    data-testid={props['data-testid']}
  >
    <div class={styles.noticeText}>{props.children}</div>
    <Show when={props.actions}>
      {actions => <div class={styles.noticeActions}>{actions()}</div>}
    </Show>
  </div>
)
