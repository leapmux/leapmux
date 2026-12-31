import type { Component } from 'solid-js'
import BellOff from 'lucide-solid/icons/bell-off'
import CornerLeftUp from 'lucide-solid/icons/corner-left-up'
import { Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import * as styles from './TabAttentionModeIndicator.css'

export type TabAttentionModeAttr = 'normal' | 'delegated' | 'muted'

/** Maps a tab's attention mode to its stable `data-attention-mode` attribute value. */
export function tabAttentionModeAttr(mode: TabAttentionMode | undefined): TabAttentionModeAttr {
  if (mode === TabAttentionMode.DELEGATED)
    return 'delegated'
  if (mode === TabAttentionMode.MUTED)
    return 'muted'
  return 'normal'
}

export interface TabAttentionModeIndicatorProps {
  mode: TabAttentionMode | undefined
  class?: string | undefined
}

/**
 * Compact icon-only indicator shown before a tab's label when notifications are
 * muted or delegated to its parent tab. Renders nothing for normal tabs and
 * carries zero text content so tab-label text extraction stays unchanged.
 */
export const TabAttentionModeIndicator: Component<TabAttentionModeIndicatorProps> = (props) => {
  const details = () => {
    const attr = tabAttentionModeAttr(props.mode)
    if (attr === 'muted') {
      return {
        attr,
        label: 'Notifications muted',
      }
    }
    if (attr === 'delegated') {
      return {
        attr,
        label: 'Notifications delegated to parent',
      }
    }
    return undefined
  }

  return (
    <Show when={details()}>
      {info => (
        <Tooltip text={info().label}>
          <span
            class={props.class ? `${styles.indicator} ${props.class}` : styles.indicator}
            data-tab-hover-detail=""
            data-testid="tab-attention-mode"
            data-attention-mode={info().attr}
            aria-label={info().label}
          >
            <Show when={info().attr === 'muted'} fallback={<CornerLeftUp size={12} aria-hidden="true" />}>
              <BellOff size={12} aria-hidden="true" />
            </Show>
          </span>
        </Tooltip>
      )}
    </Show>
  )
}
