import type { Component } from 'solid-js'
import type { TabDetails } from '~/stores/tab.helpers'
import CircleCheck from 'lucide-solid/icons/circle-check'
import CircleExclamationPoint from 'lucide-solid/icons/circle-exclamation-point'
import CirclePause from 'lucide-solid/icons/circle-pause'
import Info from 'lucide-solid/icons/info'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import * as styles from './TabStatusBadge.css'
import { TabTooltip } from './TabTooltip'

const tones = {
  neutral: { variant: 'secondary', icon: Info },
  success: { variant: 'success', icon: CircleCheck },
  warning: { variant: 'warning', icon: TriangleExclamationPoint },
  error: { variant: 'danger', icon: CircleExclamationPoint },
} as const

/**
 * Keep the fill inside the badge so a busy tab never looks selected.
 * The strip prioritizes the percentage. The sheet and sidebar also show
 * the status text, and the phone chip and icon-only tabs show a ring.
 */
export const TabStatusBadge: Component<{
  details: TabDetails
  disableTooltip?: boolean
  layout: 'strip' | 'sheet' | 'sidebar' | 'chip' | 'info'
}> = props => (
  <Show when={props.details.badge}>
    {badge => (
      <TabTooltip details={props.details} disabled={props.disableTooltip}>
        <span
          class={`badge compact ${styles.status}`}
          data-variant={tones[badge().tone].variant}
          data-testid="tab-status"
          data-tone={badge().tone}
          data-layout={props.layout}
          data-percent={badge().progress?.percent}
          data-indeterminate={badge().progress?.indeterminate || undefined}
        >
          <Show when={badge().progress}>
            {progress => (
              <span
                class={styles.track}
                data-testid="tab-progress"
                data-tone={progress().tone}
                data-indeterminate={progress().indeterminate || undefined}
                role="progressbar"
                aria-label={progress().label}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={progress().percent}
                aria-valuetext={progress().valueText}
                style={progress().indeterminate ? undefined : { '--tab-progress-percent': progress().valueText }}
              />
            )}
          </Show>
          <Show when={badge().tone !== 'neutral' || (badge().text && badge().progress?.percent === undefined)}>
            <Icon
              icon={badge().paused && badge().tone === 'warning' ? CirclePause : tones[badge().tone].icon}
              size="xs"
              aria-hidden="true"
            />
          </Show>
          <Show when={badge().text}>
            {text => <span class={styles.text} data-testid="tab-status-text">{text()}</span>}
          </Show>
          <Show when={badge().progress}>
            {progress => <span class={styles.value} data-testid="tab-status-value" aria-hidden="true">{progress().valueText}</span>}
          </Show>
        </span>
      </TabTooltip>
    )}
  </Show>
)
