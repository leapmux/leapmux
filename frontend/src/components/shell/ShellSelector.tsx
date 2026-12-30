import type { Accessor, Component } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import Terminal from 'lucide-solid/icons/terminal'
import { createMemo, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'
import { SelectMenu } from '~/components/common/SelectMenu'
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
  /** For the field, when somebody refused the shell. */
  ariaInvalid?: boolean | undefined
  ariaDescribedBy?: string | undefined
}

/**
 * The Shell field: LabeledField's frame around the shell menu (or compact
 * chip trigger in `LauncherContextBar`).
 */
export const ShellSelector: Component<ShellSelectorProps> = (props) => {
  const options = createMemo<SelectMenuOption[]>(() => props.state.shells().map(s => ({
    value: s,
    label: s === props.state.defaultShell()
      ? `${s} (default)`
      : s,
  })))

  const chipLabel = () => {
    if (props.state.loading() && options().length === 0)
      return 'Loading shells…'
    const current = props.state.shell()
    if (!current) {
      return props.state.shells().length === 0
        ? 'No shells available'
        : 'Select shell'
    }
    return current
  }

  // Keep already-loaded shells visible while a manual chip Refresh runs; only
  // show the loading placeholder inside the menu when no options exist yet.
  const chipLoadingLabel = () => (props.state.loading() && options().length === 0
    ? 'Loading shells…'
    : undefined)
  const fieldLoadingLabel = () => (props.state.loading()
    ? 'Loading shells…'
    : undefined)

  return (
    <Show
      when={props.variant === 'chip'}
      fallback={(
        <LabeledField
          label="Shell"
          actions={(
            <RefreshButton
              onClick={() => void props.state.refresh()}
              loading={props.state.loading()}
              title="Refresh Shells"
              data-testid="shell-selector-refresh"
            />
          )}
        >
          <SelectMenu
            ariaLabel="Shell"
            value={props.state.shell()}
            onChange={props.state.setShell}
            loadingLabel={fieldLoadingLabel()}
            emptyLabel="No shells available"
            options={options()}
            ariaInvalid={props.ariaInvalid}
            ariaDescribedBy={props.ariaDescribedBy}
            data-testid="shell-select-menu"
          />
        </LabeledField>
      )}
    >
      <div class={contextCss.chipItem}>
        <SelectMenu
          variant="chip"
          ariaLabel="Shell"
          headerTitle="Shell"
          icon={Terminal}
          triggerLabel={chipLabel()}
          value={props.state.shell()}
          options={options()}
          loadingLabel={chipLoadingLabel()}
          emptyLabel="No shells available"
          onChange={props.state.setShell}
          onRefresh={() => void props.state.refresh()}
          refreshing={props.state.loading()}
          refreshTitle="Refresh Shells"
          refreshTestId="shell-selector-refresh"
          data-testid="shell-select-menu"
          onClose={props.onClose}
        />
      </div>
    </Show>
  )
}
