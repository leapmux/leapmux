import type { Component, JSX } from 'solid-js'
import { Show } from 'solid-js'
import * as styles from './RowSelectionBar.css'

export interface RowSelectionBarProps {
  /** How many rows are selected. Without any, the bar does not show. */
  count: number
  onClear: () => void
  /** Turns "Clear Selection" off, while an action works on the rows. */
  busy?: boolean | undefined
  /** Where the bar stands. The look belongs to the bar. */
  class?: string | undefined
  /** The actions, the main one last. */
  children: JSX.Element
}

/** What a list can do with its selected rows. */
export const RowSelectionBar: Component<RowSelectionBarProps> = props => (
  <Show when={props.count > 0}>
    <div class={`${styles.bar} ${props.class ?? ''}`} role="region" aria-label="Selection Actions">
      <span class={styles.count} role="status">{`${props.count} selected`}</span>
      <button type="button" class="outline small" disabled={props.busy} onClick={() => props.onClear()}>Clear Selection</button>
      {props.children}
    </div>
  </Show>
)
