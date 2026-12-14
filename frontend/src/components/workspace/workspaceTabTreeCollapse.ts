import type { SyncLocalKey } from '~/lib/browserStorage'
import { createSignal, untrack } from 'solid-js'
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
  if (!hasStorageAccount() || signals.size === 0)
    return
  if (storedKeys === null) {
    for (const [workspaceId, [, setMap]] of signals) {
      const next = readCollapseMap(workspaceId)
      setMap(() => next)
    }
    return
  }
  const prefix = storedKeyFor(PREFIX_TAB_TREE)
  if (prefix === null)
    return
  for (const storedKey of storedKeys) {
    if (!storedKey.startsWith(prefix))
      continue
    const workspaceId = storedKey.slice(prefix.length)
    const pair = signals.get(workspaceId)
    if (!pair)
      continue
    const next = readCollapseMap(workspaceId)
    pair[1](() => next)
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
  const [getMap, setMap] = getOrCreateSignal(workspaceId)
  const prev = untrack(getMap)
  const next = { ...prev, [key]: !prev[key] }
  writeCollapseMap(workspaceId, next)
  setMap(() => next)
}

export function setWorkspaceTreeRowsCollapsed(
  workspaceId: string,
  keys: readonly string[],
  value: boolean,
): void {
  if (keys.length === 0)
    return
  const [getMap, setMap] = getOrCreateSignal(workspaceId)
  const prev = untrack(getMap)
  if (keys.every(key => (prev[key] ?? false) === value))
    return
  const next = { ...prev }
  for (const key of keys)
    next[key] = value
  writeCollapseMap(workspaceId, next)
  setMap(() => next)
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

registerTestResetHook(resetWorkspaceTreeCollapseForTests, 'afterStorageAccount')
