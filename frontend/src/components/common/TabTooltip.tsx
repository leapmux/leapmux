import type { Component, JSX } from 'solid-js'
import type { TabDetails } from '~/stores/tab.helpers'
import { Show } from 'solid-js'
import { detailLine } from './ClippedText.css'
import { Tooltip } from './Tooltip'

/** A title that fits still needs a tooltip when the tab has more to say. */
export const TabTooltip: Component<{ details: TabDetails, disabled?: boolean | undefined, children: JSX.Element }> = (props) => {
  const hasDetails = () => props.details.terminalTitle || props.details.description
  return (
    <Show when={!props.disabled} fallback={props.children}>
      <Tooltip
        text={props.details.title}
        showWhen={hasDetails() ? 'always' : 'clipped'}
        contentFactory={() => (
          <Show when={hasDetails()} fallback={props.details.title}>
            <div><strong>{props.details.title}</strong></div>
            <Show when={props.details.terminalTitle}>
              {title => <div class={detailLine}>{title()}</div>}
            </Show>
            <Show when={props.details.badge}>
              {badge => <div>{badge().description}</div>}
            </Show>
            <Show when={props.details.metadata}>
              {metadata => <div class={detailLine}>{metadata()}</div>}
            </Show>
          </Show>
        )}
      >
        {props.children}
      </Tooltip>
    </Show>
  )
}
