import type { JSX } from 'solid-js'
import type { ProviderSettingChangeHandler } from '~/components/chat/providerSettings'
import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { AxisChipTrigger } from './AxisChipTrigger'
import * as styles from './composer.css'
import { OptionGroupPopover } from './OptionGroupPopover'

/**
 * Props for a single-axis settings chip (Model / Effort / Mode / any group).
 */
export interface OptionAxisChipProps {
  /** Group id to render (e.g. `model`, `effort`, `permissionMode`). */
  groupId: string
  /** The full option-group catalog (used to resolve the group + its options). */
  optionGroups: AvailableOptionGroup[] | undefined
  /** Optimistic option-value map keyed by group id. */
  optionValues: Record<string, string>
  /** Dispatch a change for this axis. */
  onChange?: ProviderSettingChangeHandler
  /** Whether the composer accepts setting changes at all. */
  /** Why the composer accepts no changes; its presence disables the options. */
  disabledReason?: string
  /**
   * Marks a chip that the status bar drops first when the composer is narrow.
   * The responsive stylesheet hooks the resulting attribute.
   */
  optional?: boolean
  /**
   * Visual size of the trigger chip:
   * - `'compact'` (default): slim muted chip for the agent tab's `ComposerStatusBar`.
   * - `'bar'`: 28px composer-bar chip matching `LauncherModelPicker` inside `LauncherComposerFooter`.
   */
  size?: 'compact' | 'bar'
  /** data-testid prefix for the popover + trigger. */
  testIdPrefix?: string
  /** Called when the axis popover closes, so launchers can restore focus. */
  onClose?: () => void
}

/**
 * One settings axis as a self-contained chip: a small button showing the
 * resolved current value, opening a popover with the group's options.
 */
export function OptionAxisChip(props: OptionAxisChipProps): JSX.Element {
  return (
    <OptionGroupPopover
      groupId={props.groupId}
      optionGroups={props.optionGroups}
      optionValues={props.optionValues}
      {...(props.onChange === undefined
        ? {}
        : { onChange: props.onChange })}
      {...(props.disabledReason === undefined
        ? {}
        : { disabledReason: props.disabledReason })}
      popoverClass={styles.axisPopover}
      {...(props.testIdPrefix === undefined
        ? {}
        : { popoverTestId: `${props.testIdPrefix}-popover` })}
      // The `[+]` menu renders the same group and keeps the plain
      // `<groupId>-<value>` ids, so the chip's own items are namespaced.
      {...(props.testIdPrefix === undefined
        ? {}
        : { itemTestIdPrefix: props.testIdPrefix })}
      {...(props.onClose === undefined
        ? {}
        : { onClose: props.onClose })}
      trigger={(triggerProps, view) => (
        <AxisChipTrigger
          triggerProps={triggerProps}
          // Fall back to the group label when no option resolves yet: an
          // unlabelled chip is a bare chevron the user cannot identify.
          text={view.currentLabel || view.label}
          tooltip={view.label}
          mutable={view.mutable}
          size={props.size}
          optional={props.optional}
          testId={props.testIdPrefix
            ? `${props.testIdPrefix}-trigger`
            : undefined}
        />
      )}
    />
  )
}
