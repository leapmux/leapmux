import { createSignal } from 'solid-js'
import { PREFIX_TAB_TREE, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'

type CollapseMap = Record<string, boolean>

const signals = new Map<string, [() => CollapseMap, (fn: (prev: CollapseMap) => CollapseMap) => CollapseMap]>()

function storageKeyFor(workspaceId: string): string {
  return `${PREFIX_TAB_TREE}${workspaceId}`
}

function getOrCreateSignal(workspaceId: string) {
  let pair = signals.get(workspaceId)
  if (!pair) {
    const initial = sessionStorageGet<CollapseMap>(storageKeyFor(workspaceId)) ?? {}
    pair = createSignal<CollapseMap>(initial)
    signals.set(workspaceId, pair)
  }
  return pair
}

/** Reactive collapse map for one workspace's sidebar Place & child rows. */
export function workspaceTreeCollapsed(workspaceId: string): CollapseMap {
  return getOrCreateSignal(workspaceId)[0]()
}

export function isWorkspaceTreeRowCollapsed(workspaceId: string, key: string): boolean {
  return workspaceTreeCollapsed(workspaceId)[key] ?? false
}

export function toggleWorkspaceTreeRowCollapsed(workspaceId: string, key: string): void {
  const [, setMap] = getOrCreateSignal(workspaceId)
  setMap((prev) => {
    const next = { ...prev, [key]: !prev[key] }
    sessionStorageSet(storageKeyFor(workspaceId), next)
    return next
  })
}

export function setWorkspaceTreeRowsCollapsed(
  workspaceId: string,
  keys: readonly string[],
  value: boolean,
): void {
  if (keys.length === 0)
    return
  const [getMap, setMap] = getOrCreateSignal(workspaceId)
  const current = getMap()
  if (keys.every(key => (current[key] ?? false) === value))
    return
  setMap((prev) => {
    const next = { ...prev }
    for (const key of keys)
      next[key] = value
    sessionStorageSet(storageKeyFor(workspaceId), next)
    return next
  })
}

/** Evict cached collapse signals when a workspace is deleted. */
export function evictWorkspaceTreeCollapse(workspaceId: string): void {
  signals.delete(workspaceId)
}

/** Test-only reset for isolated unit tests. */
export function resetWorkspaceTreeCollapseForTests(): void {
  signals.clear()
}
