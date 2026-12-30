import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { AttentionRow } from './attentionRow'
import { Show } from 'solid-js'
import { BusyLabel } from '~/components/common/BusyLabel'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import * as css from './needsAttentionSection.css'

export interface AttentionButtonProps {
  /** What the button does, in `AttentionRow.pressed`. */
  id: string
  row: AttentionRow
  label: string
  /** The accessible name, when the label alone does not say enough. */
  name?: string | undefined
  /** Shows in place of the label, which is then only the name. */
  icon?: LucideIcon
  /** Why the button is off, or `undefined` when it is on. */
  refusal?: string | undefined
  /** What the tooltip says while the button is on. */
  hint?: string | undefined
  /** The button only opens a dialog. A screen reader then says so, and reads the hint also, as it does for a danger. */
  opensDialog?: boolean
  /** Without a look, it is the main button. */
  look?: 'outline' | 'danger'
  class?: string | undefined
  onPress: (button: HTMLButtonElement) => void
}

/** One button of an entry. While its action runs, it shows a circle and keeps its width. */
export const AttentionButton: Component<AttentionButtonProps> = (props) => {
  const isBusy = () => props.row.pressed() === props.id
  return (
    <Tooltip text={props.refusal ?? props.hint}>
      <button
        type="button"
        class={`${props.look ? 'outline' : ''} ${css.action} ${props.class ?? ''}`}
        data-variant={props.look === 'danger'
          ? 'danger'
          : undefined}
        aria-label={props.name ?? (isBusy() || props.icon
          ? props.label
          : undefined)}
        aria-busy={isBusy() || undefined}
        aria-haspopup={props.opensDialog
          ? 'dialog'
          : undefined}
        aria-description={props.opensDialog || props.look === 'danger'
          ? props.hint
          : undefined}
        disabled={props.row.pressed() !== undefined || props.refusal !== undefined}
        aria-disabled={props.row.settling() || undefined}
        data-testid={`needs-attention-${props.id}`}
        onClick={event => props.onPress(event.currentTarget)}
      >
        <BusyLabel busy={isBusy()}>
          <Show when={props.icon} fallback={props.label}>
            {icon => <Icon icon={icon()} size="xs" />}
          </Show>
        </BusyLabel>
      </button>
    </Tooltip>
  )
}
