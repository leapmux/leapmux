import type { ParentComponent } from 'solid-js'
import * as styles from './Kbd.css'

/**
 * One key or one shortcut, with the look that a shortcut has in a menu item. Get
 * its text from `~/lib/shortcuts/display`, which writes it as the platform does.
 */
export const Kbd: ParentComponent = props => <kbd class={styles.kbd}>{props.children}</kbd>
