import type { Component } from 'solid-js'
import type { NewTabActions } from './workspaceStartActions'
import { NewTabMenuItems } from '~/components/common/NewTabMenuItems'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useAvailableShells } from '~/hooks/useAvailableShells'

export interface WorkerNewTabMenuItemsProps {
  workerId: string
  enabled: boolean
  disabledReason?: string | undefined
  actions: NewTabActions
}

/**
 * Worker-scoped `NewTabMenuItems` block shared by `BranchContextMenu` and
 * `FolderContextMenu`. Defers provider and shell scans until `enabled` is
 * true so closed row menus never trigger scans.
 */
export const WorkerNewTabMenuItems: Component<WorkerNewTabMenuItemsProps> = (props) => {
  const { providers } = useAvailableProviders(() => props.workerId, () => props.enabled)
  const { shells, defaultShell } = useAvailableShells(() => props.workerId, () => props.enabled)

  // Spread-ready provider list, read ONCE: the accessor answers undefined
  // until the worker's list lands, and the spread keeps the prop absent then.
  const providerProps = () => {
    const list = props.enabled
      ? providers()
      : undefined
    return list !== undefined
      ? { availableProviders: list }
      : {}
  }

  return (
    <NewTabMenuItems
      {...providerProps()}
      availableShells={shells()}
      defaultShell={defaultShell()}
      {...(props.disabledReason !== undefined
        ? { disabledReason: props.disabledReason }
        : {})}
      onNewAgent={provider => props.actions.onNewAgent(provider)}
      onNewAgentAdvanced={() => props.actions.onNewAgentAdvanced()}
      onNewTerminalWithShell={shell => props.actions.onNewTerminalWithShell(shell)}
      onNewTerminalAdvanced={() => props.actions.onNewTerminalAdvanced()}
    />
  )
}
