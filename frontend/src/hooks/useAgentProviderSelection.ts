import type { Accessor } from 'solid-js'
import type { AgentProvider, AvailableAgentProvider, AvailableOptionGroup, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal } from 'solid-js'
import { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { useMruProviders } from '~/hooks/useMruProviders'
import { resolveInstalledDefaultProvider } from '~/lib/launchDefaults'

interface ProviderPreLaunchCatalog {
  optionGroups: AvailableOptionGroup[]
  permissionPresets: PermissionPreset[]
}

const emptyProviders: readonly AgentProvider[] = []
const emptyCatalogRecords: readonly AvailableAgentProvider[] = []

/** Select a provider from the worker's latest list. */
export function useAgentProviderSelection(
  availableProviders: Accessor<readonly AgentProvider[] | undefined>,
  defaultProvider?: Accessor<AgentProvider | undefined>,
) {
  const available = createMemo(() => availableProviders() ?? emptyProviders)
  const { mruProviders, recordProviderUse } = useMruProviders(available, 1)
  const [explicitProvider, setExplicitProvider] = createSignal<AgentProvider>()
  const [settledProvider, setSettledProvider] = createSignal<AgentProvider>()
  const setAgentProvider = (provider: AgentProvider | undefined) => {
    setExplicitProvider(provider)
    if (provider === undefined)
      setSettledProvider(undefined)
  }
  const resolvedDefault = createMemo(() => resolveInstalledDefaultProvider(defaultProvider?.(), available()))
  const agentProvider = createMemo(() => {
    const explicit = explicitProvider()
    if (explicit !== undefined && available().includes(explicit))
      return explicit
    const configured = resolvedDefault()
    if (configured !== undefined)
      return configured
    const settled = settledProvider()
    if (settled !== undefined && available().includes(settled))
      return settled
    return mruProviders()[0]
  })

  createEffect(() => {
    const providers = availableProviders()
    if (providers === undefined)
      return
    const explicit = explicitProvider()
    if (explicit !== undefined && !providers.includes(explicit))
      setExplicitProvider(undefined)
    if (explicitProvider() === undefined && resolvedDefault() === undefined)
      setSettledProvider(agentProvider())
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
export function useWorkerAgentProviderSelection(
  workerId: Accessor<string>,
  enabled?: Accessor<boolean>,
  defaultProvider?: Accessor<AgentProvider | undefined>,
) {
  const availability = useAvailableProviders(workerId, enabled)
  const selection = useAgentProviderSelection(availability.providers, defaultProvider)
  const findRecord = (provider: AgentProvider | undefined) => provider === undefined
    ? undefined
    : availability.records()?.find(r => r.provider === provider)
  return {
    ...selection,
    providerRecord: findRecord,
    providerCatalog: (provider: AgentProvider | undefined): ProviderPreLaunchCatalog | undefined => {
      const record = findRecord(provider)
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
      refreshingProvider: availability.refreshingProvider,
      onRefreshProviderCatalog: availability.refreshProviderCatalog,
      onRefreshWithCatalogs: availability.refreshWithCatalogs,
    },
  }
}
