import type { ParentComponent } from 'solid-js'
import { Show } from 'solid-js'
import * as styles from './BusyLabel.css'
import { Spinner } from './Spinner'

/**
 * The label of a button that shows only a circle while its action runs. The hidden label keeps its place, so the
 * button keeps its width and no button of its row moves. A screen reader does not hear the hidden label, so the
 * button needs an `aria-label` while it is busy.
 */
export const BusyLabel: ParentComponent<{ busy: boolean }> = props => (
  <span class={styles.box}>
    <span class={styles.label} style={{ visibility: props.busy ? 'hidden' : undefined }}>{props.children}</span>
    <Show when={props.busy}>
      <span class={styles.circle}><Spinner /></span>
    </Show>
  </span>
)
