import type { Component } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { createSignal, Show } from 'solid-js'
import * as composerStyles from '~/components/chat/composer/composer.css'
import { OptionGroupPopover } from '~/components/chat/composer/OptionGroupPopover'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { SELECT_MENU_FILTER_THRESHOLD, SelectMenuPanel } from '~/components/common/SelectMenu'
import { NOT_SET } from '~/components/shell/agentChoices'
import { menuItemDetail, menuSubTrigger, menuSubTriggerLabel } from '~/styles/shared.css'
import * as styles from './LauncherComposerFooter.css'

export interface ProviderOptionSubmenuProps {
  groupId: string
  optionGroups: AvailableOptionGroup[]
  optionValues: Record<string, string>
  onChange: (change: { sets: Record<string, string> }) => void
  testIdPrefix: string
}

/** One option group rendered as a submenu row inside an overflow or agent-options menu. */
export const ProviderOptionSubmenu: Component<ProviderOptionSubmenuProps> = props => (
  <OptionGroupPopover
    groupId={props.groupId}
    optionGroups={props.optionGroups}
    optionValues={props.optionValues}
    onChange={props.onChange}
    popoverClass={composerStyles.subPopover}
    popoverTestId={`${props.testIdPrefix}-popover`}
    itemTestIdPrefix={props.testIdPrefix}
    trigger={(triggerProps, view) => (
      <button
        type="button"
        role="menuitem"
        class={menuSubTrigger}
        data-testid={`${props.testIdPrefix}-trigger`}
        {...triggerProps}
      >
        <span class={menuSubTriggerLabel}>{view.label}</span>
        <span class={styles.moreSubmenuRight}>
          <Show when={view.currentLabel}>
            {val => <span class={`${menuItemDetail} ${styles.moreSubmenuValue}`}>{val()}</span>}
          </Show>
          <Icon icon={ChevronRight} size="xs" />
        </span>
      </button>
    )}
  />
)

export interface OptionalProviderOptionSubmenuProps {
  label: string
  options: readonly SelectMenuOption[]
  value: string
  onSelect: (value: string) => void
  testIdPrefix: string
}

/**
 * One optional provider option group as a submenu row (with "Not set" as its empty choice),
 * sharing the launcher overflow submenu trigger and popover styling.
 */
export const OptionalProviderOptionSubmenu: Component<OptionalProviderOptionSubmenuProps> = (props) => {
  const [open, setOpen] = createSignal(false)
  let popoverEl: HTMLElement | undefined

  const currentLabel = () => {
    if (!props.value)
      return NOT_SET
    const selected = props.options.find(option => option.value === props.value)
    return selected?.tag
      ? `${selected.label} (${selected.tag})`
      : selected?.label ?? props.value
  }

  const useFilterable = () => props.options.length > SELECT_MENU_FILTER_THRESHOLD

  return (
    <DropdownMenu
      as="div"
      structured
      popoverRef={(el) => { popoverEl = el }}
      class={composerStyles.subPopover}
      data-testid={`${props.testIdPrefix}-popover`}
      aria-label={props.label}
      onToggle={setOpen}
      trigger={triggerProps => (
        <button
          type="button"
          role="menuitem"
          class={menuSubTrigger}
          data-testid={`${props.testIdPrefix}-trigger`}
          {...triggerProps}
        >
          <span class={menuSubTriggerLabel}>{props.label}</span>
          <span class={styles.moreSubmenuRight}>
            <span class={`${menuItemDetail} ${styles.moreSubmenuValue}`}>{currentLabel()}</span>
            <Icon icon={ChevronRight} size="xs" />
          </span>
        </button>
      )}
    >
      <SelectMenuPanel
        options={props.options}
        value={props.value}
        onSelect={(value) => {
          props.onSelect(value)
          if (popoverEl?.matches(':popover-open'))
            popoverEl.hidePopover()
        }}
        ariaLabel={props.label}
        filter={useFilterable()}
        filterTestId={`${props.testIdPrefix}-filter`}
        optionTestIdPrefix={props.testIdPrefix}
        revealClippedLabel={false}
        open={open}
      />
    </DropdownMenu>
  )
}
