import type { Accessor, JSX } from 'solid-js'
import type { SettingsItem } from './settingsGroups'
import { Show } from 'solid-js'
import { SelectMenuPanel } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { OPTION_GROUP_SEARCHABLE_THRESHOLD } from './settingsGroups'

/**
 * Props for {@link OptionGroupMenuItems}.
 */
export interface OptionGroupMenuItemsProps {
  /** Display label for the group (used for tooltips, filter aria-label, and fallbacks). */
  label: string
  /** The group's options as {@link SettingsItem}s. */
  items: SettingsItem[]
  /** Test-id prefix for each option item. */
  testIdPrefix: string
  /** Currently selected value. */
  current: string
  /** Called when the user selects a value. */
  onChange: (value: string) => void
  /** When true, items are disabled and clicks don't fire onChange. */
  disabled?: boolean
  /** Tooltip explaining why the group is read-only. */
  disabledReason?: string
  /**
   * The host popover's open accessor. A popover keeps its children mounted
   * across a close, so the searchable panel resets its filter and takes focus
   * on each open.
   */
  openKey?: Accessor<unknown>
  /** Optional Escape handler to dismiss the enclosing popover from the filter input. */
  onEscape?: () => void
}

/**
 * Menu items for a single option group rendered inside `DropdownMenu`
 * (submenu or composer axis chip). Uses the unified `SelectMenuPanel` for both
 * short (≤ 7) and searchable (> 7) lists, keeping the read-only summary span
 * when a large (> 7) group is disabled.
 */
export function OptionGroupMenuItems(props: OptionGroupMenuItemsProps): JSX.Element {
  const useFilterable = () => props.items.length > OPTION_GROUP_SEARCHABLE_THRESHOLD

  return (
    <Show
      when={!(useFilterable() && props.disabled)}
      fallback={(
        <Tooltip text={props.disabledReason ?? ''}>
          <span>
            {props.items.find(i => i.value === props.current)?.label || props.label}
          </span>
        </Tooltip>
      )}
    >
      <SelectMenuPanel
        options={props.items}
        value={props.current}
        onSelect={props.onChange}
        ariaLabel={props.label}
        filter={useFilterable()}
        wrapList={useFilterable()}
        filterTestId={`${props.testIdPrefix}-filter`}
        optionTestIdPrefix={props.testIdPrefix}
        revealClippedLabel={false}
        {...(props.disabled !== undefined
          ? { disabled: props.disabled }
          : {})}
        {...(props.disabledReason !== undefined
          ? { disabledReason: props.disabledReason }
          : {})}
        autoFocus={useFilterable()}
        {...(props.openKey !== undefined
          ? { resetKey: props.openKey }
          : {})}
        {...(props.onEscape !== undefined
          ? { onEscape: props.onEscape }
          : {})}
      />
    </Show>
  )
}
