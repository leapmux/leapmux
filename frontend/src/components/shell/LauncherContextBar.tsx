import type { ParentComponent } from 'solid-js'
import * as styles from './LauncherContextBar.css'

/**
 * Compact horizontal chip strip beneath the Agent composer (and at the top of
 * Terminal mode). Individual context controls render their trigger chips on
 * row 1 and drop expanded panels cleanly full-width beneath via flex order.
 */
export const LauncherContextBar: ParentComponent = props => (
  <div class={styles.bar} data-testid="launcher-context-bar">
    {props.children}
  </div>
)
