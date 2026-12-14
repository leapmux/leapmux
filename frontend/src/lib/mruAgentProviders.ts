import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  KEY_MRU_AGENT_PROVIDERS,
  KEY_MRU_LAUNCHER_MODELS,
  localStorageGet,
  localStorageSet,
} from '~/lib/browserStorage'

export interface RecentLauncherModel {
  provider: AgentProvider
  modelId: string
}

/** Max recent provider+model entries kept in storage so filtering stays populated. */
const MAX_STORED_RECENT_MODELS = 12

/** Max recent provider+model rows displayed at the top of the launcher picker. */
export const MAX_RECENT_LAUNCHER_MODELS = 3

/** Read the ordered MRU provider list from browser storage. */
export function getMruProviders(): AgentProvider[] {
  return localStorageGet<AgentProvider[]>(KEY_MRU_AGENT_PROVIDERS) ?? []
}

/** Move/add a provider to the front of the MRU list. */
export function touchMruProvider(provider: AgentProvider): void {
  const list = getMruProviders().filter(p => p !== provider)
  list.unshift(provider)
  localStorageSet(KEY_MRU_AGENT_PROVIDERS, list)
}

/** Read the ordered MRU (provider, modelId) pairs from browser storage. */
export function getRecentLauncherModels(): RecentLauncherModel[] {
  const raw = localStorageGet<unknown>(KEY_MRU_LAUNCHER_MODELS)
  if (!Array.isArray(raw))
    return []
  const result: RecentLauncherModel[] = []
  for (const item of raw) {
    if (
      item
      && typeof item === 'object'
      && typeof (item as RecentLauncherModel).provider === 'number'
      && typeof (item as RecentLauncherModel).modelId === 'string'
      && (item as RecentLauncherModel).modelId.length > 0
    ) {
      result.push({
        provider: (item as RecentLauncherModel).provider,
        modelId: (item as RecentLauncherModel).modelId,
      })
    }
  }
  return result
}

/** Record a recently chosen (provider, modelId) pair at the front of the MRU list. */
export function touchRecentLauncherModel(provider: AgentProvider, modelId: string): void {
  if (!modelId)
    return
  const list = getRecentLauncherModels().filter(
    item => !(item.provider === provider && item.modelId === modelId),
  )
  list.unshift({ provider, modelId })
  if (list.length > MAX_STORED_RECENT_MODELS)
    list.length = MAX_STORED_RECENT_MODELS
  localStorageSet(KEY_MRU_LAUNCHER_MODELS, list)
}
