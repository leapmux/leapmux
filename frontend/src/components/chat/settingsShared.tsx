import type { Accessor, JSX } from 'solid-js'
import type { SettingsItem } from './settingsGroups'
import { Show } from 'solid-js'
import { DropdownMenuEmpty } from '~/components/common/DropdownMenu'
import { SELECT_MENU_FILTER_THRESHOLD, SelectMenuPanel } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'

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
  disabled?: boolean | undefined
  /** Tooltip explaining why the group is read-only. */
  disabledReason?: string | undefined
  /** Defer mounting option rows until the popover opens. */
  rowsMounted?: boolean | undefined
  /**
   * The host popover's open accessor. A popover keeps its children mounted
   * across a close, so the searchable panel resets its filter and takes focus
   * on each open.
   */
  openKey?: Accessor<boolean> | undefined
  /** Optional Escape handler to dismiss the enclosing popover from the filter input. */
  onEscape?: (() => void) | undefined
}

/**
 * Menu items for a single option group rendered inside `DropdownMenu`
 * (submenu or composer axis chip). Uses the unified `SelectMenuPanel` for both
 * short (≤ 7) and searchable (> 7) lists, keeping the read-only summary when a
 * large (> 7) group is disabled.
 */
export function OptionGroupMenuItems(props: OptionGroupMenuItemsProps): JSX.Element {
  const useFilterable = () => props.items.length > SELECT_MENU_FILTER_THRESHOLD

  return (
    <Show
      when={!(useFilterable() && props.disabled)}
      fallback={(
        <Tooltip text={props.disabledReason ?? ''}>
          <DropdownMenuEmpty>
            {props.items.find(i => i.value === props.current)?.label || props.label}
          </DropdownMenuEmpty>
        </Tooltip>
      )}
    >
      <SelectMenuPanel
        options={props.items}
        value={props.current}
        onSelect={props.onChange}
        ariaLabel={props.label}
        filter={useFilterable()}
        filterTestId={`${props.testIdPrefix}-filter`}
        optionTestIdPrefix={props.testIdPrefix}
        revealClippedLabel={false}
        disabled={props.disabled}
        disabledReason={props.disabledReason}
        rowsMounted={props.rowsMounted}
        autoFocus={useFilterable()}
        open={props.openKey}
        onEscape={props.onEscape}
      />
    </Show>
  )
}
