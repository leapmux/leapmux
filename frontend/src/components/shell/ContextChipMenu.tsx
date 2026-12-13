import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, For, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import * as contextCss from './LauncherContextBar.css'

export interface ContextChipMenuProps {
  label: string
  icon: LucideIcon
  chipLabel: string
  value: string
  options: readonly LoadingMenuOption[]
  emptyLabel: string
  onChange: (value: string) => void
  onRefresh: () => void
  refreshing: boolean
  refreshTitle: string
  refreshTestId?: string
  testId: string
  onOpen?: () => void
  onClose?: () => void
  invalid?: boolean
  describedBy?: string
}

/**
 * Shared compact chip trigger + `DropdownMenu` list used by `WorkerSelector`
 * and `ShellSelector` inside `LauncherContextBar`.
 */
export const ContextChipMenu: Component<ContextChipMenuProps> = (props) => {
  let chipMenuEl: HTMLElement | undefined

  const groupedOptions = createMemo(() => {
    const groups: { name: string | undefined, items: LoadingMenuOption[] }[] = []
    for (const opt of props.options) {
      const last = groups[groups.length - 1]
      if (last && last.name === opt.group) {
        last.items.push(opt)
      }
      else {
        groups.push({
          name: opt.group,
          items: [opt],
        })
      }
    }
    return groups
  })

  return (
    <div class={contextCss.chipItem}>
      <DropdownMenu
        as="div"
        class={contextCss.chipMenu}
        data-testid={props.testId}
        popoverRef={(el) => { chipMenuEl = el }}
        onToggle={(open) => {
          if (open)
            props.onOpen?.()
          else
            props.onClose?.()
        }}
        trigger={triggerProps => (
          <Tooltip text={`${props.label}: ${props.chipLabel}`}>
            <button
              type="button"
              class={contextCss.chip}
              aria-label={props.label}
              aria-expanded={triggerProps['aria-expanded']}
              aria-invalid={props.invalid
                ? 'true'
                : undefined}
              aria-describedby={props.invalid && props.describedBy
                ? props.describedBy
                : undefined}
              data-testid={`${props.testId}-trigger`}
              data-value={props.value}
              data-error={props.invalid
                ? 'true'
                : undefined}
              ref={triggerProps.ref}
              onPointerDown={triggerProps.onPointerDown}
              onClick={triggerProps.onClick}
            >
              <Icon icon={props.icon} size="xs" class={contextCss.chipIcon} />
              <span class={contextCss.chipLabel}>{props.chipLabel}</span>
              <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
            </button>
          </Tooltip>
        )}
      >
        <div class={contextCss.chipMenuHeader}>
          <span>{props.label}</span>
          <RefreshButton
            onClick={props.onRefresh}
            disabled={props.refreshing}
            title={props.refreshTitle}
            {...(props.refreshTestId
              ? { 'data-testid': props.refreshTestId }
              : {})}
          />
        </div>
        <div role="menu" aria-label={props.label} class={contextCss.chipMenuList}>
          <Show
            when={props.options.length > 0}
            fallback={<div class={contextCss.chipMenuEmpty}>{props.emptyLabel}</div>}
          >
            <For each={groupedOptions()}>
              {group => (
                <>
                  <Show when={group.name}>
                    {name => <div class={contextCss.chipMenuGroup}>{name()}</div>}
                  </Show>
                  <For each={group.items}>
                    {opt => (
                      <DropdownMenuCheckableItem
                        kind="radio"
                        label={opt.label}
                        checked={opt.value === props.value}
                        data-testid={`loading-menu-option-${opt.value}`}
                        {...(opt.detail
                          ? {
                              detail: () => opt.detail!.render
                                ? opt.detail!.render()
                                : opt.detail!.text(),
                            }
                          : {})}
                        onSelect={() => {
                          props.onChange(opt.value)
                          chipMenuEl?.hidePopover()
                        }}
                      />
                    )}
                  </For>
                </>
              )}
            </For>
          </Show>
        </div>
      </DropdownMenu>
    </div>
  )
}
