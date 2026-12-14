import type { SyncLocalKey } from '~/lib/browserStorage'
import { createSignal } from 'solid-js'
import {
  hasStorageAccount,
  localStorageGet,
  localStorageRemove,
  localStorageSet,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_TAB_TREE,
  storedKeyFor,
} from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

type CollapseMap = Record<string, boolean>

const signals = new Map<string, [() => CollapseMap, (fn: (prev: CollapseMap) => CollapseMap) => CollapseMap]>()

function storageKeyFor(workspaceId: string): SyncLocalKey {
  return `${PREFIX_TAB_TREE}${workspaceId}`
}

function readCollapseMap(workspaceId: string): CollapseMap {
  if (!hasStorageAccount())
    return {}
  const stored = localStorageGet<unknown>(storageKeyFor(workspaceId))
  if (!stored || typeof stored !== 'object' || Array.isArray(stored))
    return {}
  const out: CollapseMap = {}
  for (const [key, value] of Object.entries(stored as Record<string, unknown>)) {
    if (typeof value === 'boolean')
      out[key] = value
  }
  return out
}

function writeCollapseMap(workspaceId: string, map: CollapseMap): void {
  if (!hasStorageAccount())
    return
  localStorageSet(storageKeyFor(workspaceId), map)
}

function onAccountMoved() {
  for (const [workspaceId, [, setMap]] of signals) {
    const next = readCollapseMap(workspaceId)
    setMap(() => next)
  }
}

function onPeerStorageChanged(storedKeys: ReadonlySet<string> | null) {
  if (!hasStorageAccount())
    return
  for (const [workspaceId, [, setMap]] of signals) {
    const expected = storedKeyFor(storageKeyFor(workspaceId))
    if (expected === null)
      continue
    if (storedKeys === null || storedKeys.has(expected)) {
      const next = readCollapseMap(workspaceId)
      setMap(() => next)
    }
  }
}

onStorageAccountChange(onAccountMoved)
onStorageChanged(onPeerStorageChanged)

function getOrCreateSignal(workspaceId: string) {
  let pair = signals.get(workspaceId)
  if (!pair) {
    const initial = readCollapseMap(workspaceId)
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
    writeCollapseMap(workspaceId, next)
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
    writeCollapseMap(workspaceId, next)
    return next
  })
}

/** Evict cached collapse signals and persisted entry when a workspace is deleted. */
export function evictWorkspaceTreeCollapse(workspaceId: string): void {
  signals.delete(workspaceId)
  if (hasStorageAccount())
    localStorageRemove(storageKeyFor(workspaceId))
}

/** Test-only reset for isolated unit tests. */
export function resetWorkspaceTreeCollapseForTests(): void {
  signals.clear()
  onStorageAccountChange(onAccountMoved)
  onStorageChanged(onPeerStorageChanged)
}

registerTestResetHook(resetWorkspaceTreeCollapseForTests)
