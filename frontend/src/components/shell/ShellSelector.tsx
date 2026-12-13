import type { Accessor, Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import Terminal from 'lucide-solid/icons/terminal'
import { createMemo, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { RefreshButton } from '~/components/common/RefreshButton'
import { ContextChipMenu } from './ContextChipMenu'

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
  const options = createMemo<LoadingMenuOption[]>(() => props.state.shells().map(s => ({
    value: s,
    label: s === props.state.defaultShell()
      ? `${s} (default)`
      : s,
  })))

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
            options={options()}
            data-testid="shell-select-menu"
          />
        </LabeledField>
      )}
    >
      <ContextChipMenu
        label="Shell"
        icon={Terminal}
        chipLabel={chipLabel()}
        value={props.state.shell()}
        options={options()}
        emptyLabel={props.state.loading()
          ? 'Loading shells…'
          : 'No shells available'}
        onChange={props.state.setShell}
        onRefresh={() => void props.state.refresh()}
        refreshing={props.state.loading()}
        refreshTitle="Refresh shells"
        refreshTestId="shell-selector-refresh"
        testId="shell-select-menu"
        {...(props.onClose
          ? { onClose: props.onClose }
          : {})}
      />
    </Show>
  )
}
