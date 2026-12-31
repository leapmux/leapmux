import type { SyncLocalKey } from '~/lib/browserStorage'
import { localStorageGet, localStorageSet } from '~/lib/browserStorage'

interface FrecencyEntry {
  count: number
  lastUsed: number
}

type FrecencyMap = Record<string, FrecencyEntry>

const HALF_LIFE_MS = 14 * 24 * 60 * 60 * 1000
const MAX_FRECENCY_ENTRIES = 128

export function readFrecency(storageKey: SyncLocalKey): FrecencyMap {
  return localStorageGet<FrecencyMap>(storageKey) ?? {}
}

export function recordUsage(storageKey: SyncLocalKey, key: string, now = Date.now()): void {
  const map = { ...readFrecency(storageKey) }
  const prev = map[key]
  const decayed = prev ? prev.count * 0.5 ** (Math.max(0, now - prev.lastUsed) / HALF_LIFE_MS) : 0
  map[key] = { count: decayed + 1, lastUsed: now }

  const entries = Object.entries(map)
  if (entries.length > MAX_FRECENCY_ENTRIES) {
    entries.sort((a, b) => b[1].lastUsed - a[1].lastUsed)
    localStorageSet(storageKey, Object.fromEntries(entries.slice(0, MAX_FRECENCY_ENTRIES)))
  }
  else {
    localStorageSet(storageKey, map)
  }
}

export function frecencyBoost(entry: FrecencyEntry | undefined, now: number): number {
  if (!entry)
    return 0
  const decayed = entry.count * 0.5 ** (Math.max(0, now - entry.lastUsed) / HALF_LIFE_MS)
  return Math.min(2500, Math.round(decayed * 300))
}

/** Group aliases before ordering the Recent tab by decayed usage. */
export function recentByUsage<T>(key: SyncLocalKey, resolve: (code: string) => T | undefined): T[] {
  const now = Date.now()
  const recent = new Map<T, { score: number, lastUsed: number }>()
  for (const [code, entry] of Object.entries(readFrecency(key))) {
    const record = resolve(code)
    if (!record)
      continue
    const prev = recent.get(record)
    recent.set(record, {
      score: (prev?.score ?? 0) + frecencyBoost(entry, now),
      lastUsed: Math.max(prev?.lastUsed ?? 0, entry.lastUsed),
    })
  }
  return [...recent].sort(([, a], [, b]) => b.score - a.score || b.lastUsed - a.lastUsed).map(([record]) => record)
}
