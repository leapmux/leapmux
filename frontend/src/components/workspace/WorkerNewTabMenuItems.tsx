import type { Component } from 'solid-js'
import type { NewTabActions } from './workspaceStartActions'
import { NewTabMenuItems, resolveBrowserMenuInfo } from '~/components/common/NewTabMenuItems'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { workerBrowserInfoStore } from '~/stores/workerBrowserInfo.store'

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
  const registry = useWorkerRegistry()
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

  const browserInfo = () => {
    if (!props.enabled)
      return undefined
    const onlineIds = registry
      ? registry.workers().filter(w => w.online).map(w => w.id)
      : []
    return resolveBrowserMenuInfo(props.workerId, onlineIds, id => workerBrowserInfoStore.browserInfo(id))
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
      onNewBrowser={() => props.actions.onNewBrowser()}
      onNewComputer={() => props.actions.onNewComputer()}
      browserInfo={browserInfo()}
    />
  )
}
