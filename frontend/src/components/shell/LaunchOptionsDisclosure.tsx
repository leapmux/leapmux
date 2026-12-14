import type { Component, ParentComponent } from 'solid-js'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import SlidersHorizontal from 'lucide-solid/icons/sliders-horizontal'
import { createEffect, on, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import * as contextCss from './LauncherContextBar.css'

export interface LaunchOptionsToggleProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  hasError: boolean
  overrides: readonly string[]
  defaultHint: string
  controlsId?: string | undefined
}

export interface LaunchOptionsPanelProps {
  open: boolean
  id?: string | undefined
}

/** Format a lowercase list of optional sections into a concise collapsed hint. */
export function formatOptionsHint(parts: readonly (string | false | null | undefined)[]): string {
  const present = parts.filter((part): part is string => Boolean(part))
  if (present.length === 0)
    return ''
  const [first, ...rest] = present
  return [
    `${first!.charAt(0).toUpperCase()}${first!.slice(1)}`,
    ...rest,
  ].join(', ')
}

/**
 * Context-bar toggle chip for secondary launch options (placement, title,
 * startup options, resume). Paired with `LaunchOptionsPanel` placed below the
 * primary prompt or command input so opening Options never pushes the input down.
 */
export const LaunchOptionsToggle: Component<LaunchOptionsToggleProps> = (props) => {
  // Auto-open whenever an internal field enters an error state so the user
  // never faces a disabled submit button with a hidden validation message.
  createEffect(on(() => props.hasError, (hasError, previous) => {
    if (hasError && !previous && !props.open)
      props.onOpenChange(true)
  }))

  return (
    <div class={contextCss.chipItem}>
      <button
        type="button"
        class={contextCss.chip}
        data-testid="launcher-options"
        aria-expanded={props.open ? 'true' : 'false'}
        aria-controls={props.controlsId}
        data-active={props.open || props.overrides.length > 0
          ? 'true'
          : 'false'}
        data-error={props.hasError ? 'true' : 'false'}
        onClick={() => props.onOpenChange(!props.open)}
      >
        <Icon icon={SlidersHorizontal} size="xs" class={contextCss.chipIcon} />
        <span class={contextCss.chipLabel}>Options</span>
        <Show when={!props.open}>
          <Show
            when={!props.hasError}
            fallback={(
              <span class={contextCss.chipMeta} data-testid="launcher-options-summary">
                Needs attention
              </span>
            )}
          >
            <Show
              when={props.overrides.length > 0}
              fallback={(
                <Show when={props.defaultHint}>
                  <span class={contextCss.chipMeta} data-testid="launcher-options-summary">
                    {props.defaultHint}
                  </span>
                </Show>
              )}
            >
              <span class={contextCss.chipMeta} data-testid="launcher-options-summary">
                {props.overrides.join(' · ')}
              </span>
            </Show>
          </Show>
        </Show>
        <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
      </button>
    </div>
  )
}

/** Collapsible card holding secondary launch fields below the primary input. */
export const LaunchOptionsPanel: ParentComponent<LaunchOptionsPanelProps> = props => (
  <div
    id={props.id}
    class={contextCss.optionsPanel}
    hidden={!props.open}
    data-testid="launcher-options-panel"
  >
    {props.children}
  </div>
)
