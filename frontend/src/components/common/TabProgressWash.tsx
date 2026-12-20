import type { Component } from 'solid-js'
import type { TabProgressView } from '~/stores/tab.helpers'
import * as styles from './TabProgressWash.css'

/**
 * Full-row translucent progress wash shared by the tab bar (strip, mobile
 * chip, and mobile sheet) and the workspaces sidebar.
 *
 * Draws one unified progress affordance for both explicit tab statuses
 * (`leapmux control tab status set --progress`) and terminal OSC 9;4 progress,
 * keeping horizontal label width untouched and staying clear of the tab bar's
 * bottom selection border.
 */
export const TabProgressWash: Component<{ progress: TabProgressView }> = props => (
  <span
    class={styles.track}
    data-testid="tab-progress"
    data-tone={props.progress.tone}
    data-indeterminate={props.progress.indeterminate
      ? 'true'
      : undefined}
    role="progressbar"
    aria-label={props.progress.label}
    aria-valuemin={0}
    aria-valuemax={100}
    aria-valuenow={props.progress.indeterminate
      ? undefined
      : props.progress.percent}
    aria-valuetext={props.progress.valueText}
  >
    <span
      class={props.progress.indeterminate
        ? styles.indeterminate
        : styles.fill}
      style={props.progress.indeterminate
        ? undefined
        : { '--tab-progress-percent': `${props.progress.percent}%` }}
    />
  </span>
)
