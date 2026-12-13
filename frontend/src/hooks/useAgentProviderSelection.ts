import type { Accessor } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOptionGroup, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal } from 'solid-js'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useMruProviders } from '~/hooks/useMruProviders'

export interface ProviderPreLaunchCatalog {
  optionGroups: AvailableOptionGroup[]
  permissionPresets: PermissionPreset[]
}

const emptyProviders: readonly AgentProvider[] = []
const emptyCatalogRecords: readonly AvailableAgentProvider[] = []

/** Select a provider from the worker's latest list. */
export function useAgentProviderSelection(
  availableProviders: Accessor<readonly AgentProvider[] | undefined>,
) {
  const available = createMemo(() => availableProviders() ?? emptyProviders)
  const { mruProviders, recordProviderUse } = useMruProviders(available, 1)
  const [preferredProvider, setAgentProvider] = createSignal<AgentProvider>()
  const agentProvider = createMemo(() => {
    const preferred = preferredProvider()
    return preferred !== undefined && available().includes(preferred)
      ? preferred
      : mruProviders()[0]
  })

  createEffect(() => {
    if (availableProviders() !== undefined)
      setAgentProvider(agentProvider())
  })

  return {
    agentProvider,
    setAgentProvider,
    recordProviderUse,
    available,
    noProviders: () => agentProvider() === undefined,
  }
}

/** Use one worker's discovery result for both the picker and form submission. */
export function useWorkerAgentProviderSelection(workerId: Accessor<string>, enabled?: Accessor<boolean>) {
  const availability = useAvailableProviders(workerId, enabled)
  const selection = useAgentProviderSelection(availability.providers)
  return {
    ...selection,
    directorySupport: (provider: AgentProvider | undefined) => availability.records()?.find(r => r.provider === provider),
    providerCatalog: (provider: AgentProvider | undefined): ProviderPreLaunchCatalog | undefined => {
      if (provider === undefined)
        return undefined
      const record = availability.records()?.find(r => r.provider === provider)
      if (!record)
        return undefined
      return {
        optionGroups: record.optionGroups,
        permissionPresets: record.permissionPresets,
      }
    },
    allProviderCatalogs: (): readonly AvailableAgentProvider[] => availability.records() ?? emptyCatalogRecords,
    picker: {
      value: selection.agentProvider,
      onChange: selection.setAgentProvider,
      get availableProviders() { return availability.providers() },
      get loading() { return availability.loading() },
      onRefresh: availability.refresh,
    },
  }
}
