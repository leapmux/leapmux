import type { SyncLocalKey } from './browserStorage'
import {
  localStorageGet,
  localStorageHas,
  localStorageRemove,
  localStorageSetIfChanged,
  STORAGE_DEDUP_REFRESH_INTERVAL_MS,
  storageAccountId,
} from './browserStorage'
import { shallowEqual } from './shallowEqual'

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

/**
 * Returns true for keys safe to index on a SolidJS `createStore` proxy without
 * touching `Object.prototype` mutators or constructors.
 */
export function isSafeRecordKey(key: string): boolean {
  return key !== '' && !FORBIDDEN_KEYS.has(key)
}

/**
 * Own-property string lookup on a plain (non-proxy) record safe against
 * `Object.prototype` keys such as `toString` or `constructor`.
 */
export function ownString(record: Record<string, string>, key: string): string | undefined {
  if (!isSafeRecordKey(key) || !Object.hasOwn(record, key))
    return undefined
  const value = record[key]
  return typeof value === 'string'
    ? value
    : undefined
}

/**
 * Reactive string lookup on a SolidJS `createStore` proxy: reads `record[key]`
 * directly so Solid tracks the key even when initially absent, while rejecting
 * `Object.prototype` properties (which are functions/objects, not strings).
 */
export function reactiveString(record: Record<string, string>, key: string): string | undefined {
  if (!isSafeRecordKey(key))
    return undefined
  const value = record[key]
  return typeof value === 'string'
    ? value
    : undefined
}

/**
 * Load a sync-tier account-scoped `Record<string, string>` from IndexedDB,
 * filtering out empty values and prototype-polluting keys.
 */
export function loadStringRecord(storageKey: SyncLocalKey): Record<string, string> {
  if (storageAccountId() === null)
    return {}
  const raw = localStorageGet<unknown>(storageKey)
  if (!raw || typeof raw !== 'object' || Array.isArray(raw))
    return {}
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (key && !FORBIDDEN_KEYS.has(key) && typeof value === 'string' && value.trim() !== '')
      out[key] = value
  }
  return out
}

/**
 * Persist a sync-tier account-scoped `Record<string, string>` to IndexedDB,
 * removing the key when empty and deduplicating unchanged writes via
 * {@link shallowEqual}.
 */
export function persistStringRecord(storageKey: SyncLocalKey, record: Record<string, string>): void {
  if (storageAccountId() === null)
    return
  if (Object.keys(record).length === 0) {
    if (localStorageHas(storageKey))
      localStorageRemove(storageKey)
    return
  }
  localStorageSetIfChanged(storageKey, record, STORAGE_DEDUP_REFRESH_INTERVAL_MS, shallowEqual)
}
