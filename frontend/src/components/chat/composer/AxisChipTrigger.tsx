import type { JSX } from 'solid-js'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './composer.css'

export interface AxisChipTriggerProps {
  triggerProps: DropdownTriggerProps
  /** What the chip shows. */
  text: string
  tooltip: string
  /** Set it when `text` alone does not say which setting the chip holds. */
  ariaLabel?: string | undefined
  /** Whether the menu can change the setting. Without it, the chip has no chevron. */
  mutable: boolean
  disabled?: boolean | undefined
  /** See `OptionAxisChipProps`. */
  size?: 'compact' | 'bar' | undefined
  optional?: boolean | undefined
  testId?: string | undefined
}

/** The small button that shows one setting and opens its menu. */
export function AxisChipTrigger(props: AxisChipTriggerProps): JSX.Element {
  return (
    <Tooltip text={props.tooltip}>
      <button
        type="button"
        class={props.size === 'bar'
          ? styles.axisChipBar
          : styles.axisChip}
        data-testid={props.testId}
        data-chip-optional={props.optional ? '' : undefined}
        aria-label={props.ariaLabel}
        disabled={props.disabled}
        {...props.triggerProps}
      >
        <span class={styles.axisChipLabel}>{props.text}</span>
        <Show when={props.mutable}>
          <Icon icon={ChevronDown} size="xs" />
        </Show>
      </button>
    </Tooltip>
  )
}
