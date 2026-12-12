import type { Component, JSX } from 'solid-js'
import { Show } from 'solid-js'
import * as styles from './AppShell.css'

export const EmptyTilePlaceholder: Component<{ archived: boolean, showActions: boolean, children?: JSX.Element }> = props => (
  <Show when={!props.archived} fallback={<div class={styles.placeholder} data-testid="tile-empty-state">This workspace is archived. Unarchive it to create tabs.</div>}>
    <Show when={props.showActions} fallback={<div class={styles.emptyTileHint} data-testid="empty-tile-hint">No tabs in this tile.</div>}>
      {props.children}
    </Show>
  </Show>
)
