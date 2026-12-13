import type { Accessor, Component } from 'solid-js'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Terminal from 'lucide-solid/icons/terminal'
import { For, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import * as contextCss from './LauncherContextBar.css'

/**
 * Narrow slice of {@link useAvailableShells}' result that this component
 * reads. Defined here for the reason WorkerSelectorState states: adding a
 * field to the hook does not silently reach into this component, and a unit
 * test can pass a stub matching just this shape.
 */
export interface ShellSelectorState {
  shells: Accessor<string[]>
  defaultShell: Accessor<string>
  shell: Accessor<string>
  setShell: (v: string | null) => void
  loading: Accessor<boolean>
  refresh: () => Promise<void> | void
}

interface ShellSelectorProps {
  state: ShellSelectorState
  variant?: 'field' | 'chip'
  onClose?: () => void
}

/**
 * The Shell field: LabeledField's frame around the shell menu (or compact
 * chip trigger in `LauncherContextBar`).
 */
export const ShellSelector: Component<ShellSelectorProps> = (props) => {
  let chipMenuEl: HTMLElement | undefined

  const chipLabel = () => {
    if (props.state.loading())
      return 'Loading shells…'
    const current = props.state.shell()
    if (!current) {
      return props.state.shells().length === 0
        ? 'No shells available'
        : 'Select shell'
    }
    return current
  }

  return (
    <Show
      when={props.variant === 'chip'}
      fallback={(
        <LabeledField
          label="Shell"
          actions={(
            <RefreshButton
              onClick={() => void props.state.refresh()}
              disabled={props.state.loading()}
              title="Refresh shells"
              data-testid="shell-selector-refresh"
            />
          )}
        >
          <LoadingMenu
            ariaLabel="Shell"
            value={props.state.shell()}
            onChange={props.state.setShell}
            {...(props.state.loading()
              ? { loadingLabel: 'Loading shells...' }
              : {})}
            emptyLabel="No shells available"
            options={props.state.shells().map(s => ({
              value: s,
              label: s === props.state.defaultShell()
                ? `${s} (default)`
                : s,
            }))}
            data-testid="shell-select-menu"
          />
        </LabeledField>
      )}
    >
      <div class={contextCss.chipItem}>
        <DropdownMenu
          as="div"
          class={contextCss.chipMenu}
          data-testid="shell-select-menu"
          popoverRef={(el) => { chipMenuEl = el }}
          onToggle={(open) => {
            if (!open)
              props.onClose?.()
          }}
          trigger={triggerProps => (
            <Tooltip text={`Shell: ${chipLabel()}`}>
              <button
                type="button"
                class={contextCss.chip}
                aria-label="Shell"
                aria-expanded={triggerProps['aria-expanded']}
                data-testid="shell-select-menu-trigger"
                data-value={props.state.shell()}
                ref={triggerProps.ref}
                onPointerDown={triggerProps.onPointerDown}
                onClick={triggerProps.onClick}
              >
                <Icon icon={Terminal} size="xs" class={contextCss.chipIcon} />
                <span class={contextCss.chipLabel}>{chipLabel()}</span>
                <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
              </button>
            </Tooltip>
          )}
        >
          <div class={contextCss.chipMenuHeader}>
            <span>Shell</span>
            <RefreshButton
              onClick={() => void props.state.refresh()}
              disabled={props.state.loading()}
              title="Refresh shells"
              data-testid="shell-selector-refresh"
            />
          </div>
          <div role="menu" aria-label="Shell" class={contextCss.chipMenuList}>
            <Show
              when={props.state.shells().length > 0}
              fallback={(
                <div class={contextCss.chipMenuEmpty}>
                  {props.state.loading()
                    ? 'Loading shells…'
                    : 'No shells available'}
                </div>
              )}
            >
              <For each={props.state.shells()}>
                {shell => (
                  <DropdownMenuCheckableItem
                    kind="radio"
                    label={shell === props.state.defaultShell()
                      ? `${shell} (default)`
                      : shell}
                    checked={shell === props.state.shell()}
                    data-testid={`loading-menu-option-${shell}`}
                    onSelect={() => {
                      props.state.setShell(shell)
                      chipMenuEl?.hidePopover()
                    }}
                  />
                )}
              </For>
            </Show>
          </div>
        </DropdownMenu>
      </div>
    </Show>
  )
}
