import type { Component } from 'solid-js'
import type { TabStatusView } from '~/lib/tabStatus'
import { Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { tabStatusDescription } from '~/lib/tabStatus'
import * as styles from './TabStatusBadge.css'

const statusVariants = {
  neutral: 'secondary',
  success: 'success',
  warning: 'warning',
  error: 'danger',
} as const

/**
 * The status text that a process reported for a tab (`leapmux control tab
 * status set`), drawn beside the tab's title in its tone's color.
 *
 * When a status carries no progress percentage, a small dot precedes the text
 * so compact icon-only tiles still signal its presence. When it carries a
 * percentage, the enclosing tab/row renders `TabProgressWash` across the row
 * instead of a cramped ring inside this badge.
 *
 * The text is cut to fit, and the tooltip holds the whole of it along with any
 * progress percentage. The tooltip shows ALWAYS rather than only when clipped
 * so a reader can always inspect the exact percentage.
 */
export const TabStatusBadge: Component<{ status: TabStatusView }> = props => (
  <Tooltip text={tabStatusDescription(props.status)}>
    <span class={`badge compact ${styles.status}`} data-variant={statusVariants[props.status.tone]} data-testid="tab-status" data-tone={props.status.tone}>
      <Show when={props.status.progressPercent === undefined}>
        <span class={styles.dot} aria-hidden="true" />
      </Show>
      <span class={styles.text} data-testid="tab-status-text">{props.status.text}</span>
    </span>
  </Tooltip>
)
