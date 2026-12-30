import type { WorkspaceSortDirection, WorkspaceSortKey } from './workspaceSort'
import { sortDirectionLabel, sortKeyLabel } from './workspaceSort'

export const LOCATION_SORT_KEYS = ['manual', 'checkouts', 'name', 'worker'] as const
export const TAB_SORT_KEYS = ['manual', 'title', 'type', 'created'] as const
export type LocationSortKey = typeof LOCATION_SORT_KEYS[number]
export type TabSortKey = typeof TAB_SORT_KEYS[number]
export type SidebarSortKey = WorkspaceSortKey | LocationSortKey | TabSortKey

export interface SidebarSortOrder<K extends SidebarSortKey> {
  key: K
  direction: WorkspaceSortDirection
}

export type TabSortOrder = SidebarSortOrder<TabSortKey>
export type LocationSortOrder = SidebarSortOrder<LocationSortKey>
export const MANUAL_ORDER = { key: 'manual', direction: 'asc' } as const

export function parseSidebarSort<K extends SidebarSortKey>(keys: readonly K[], raw: unknown): SidebarSortOrder<K> | typeof MANUAL_ORDER {
  if (!raw || typeof raw !== 'object' || !('key' in raw) || !('direction' in raw))
    return MANUAL_ORDER
  const key = keys.find(k => k === raw.key)
  const { direction } = raw
  return key && key !== 'manual' && (direction === 'asc' || direction === 'desc')
    ? { key, direction }
    : MANUAL_ORDER
}

export function sidebarSortLabel(key: SidebarSortKey): string {
  switch (key) {
    case 'checkouts': return 'Checkouts first'
    case 'worker': return 'Worker'
    case 'type': return 'Type'
    case 'title': return 'Title'
    default: return sortKeyLabel(key)
  }
}

export function sidebarDirectionLabel(key: SidebarSortKey, direction: WorkspaceSortDirection): string {
  return sortDirectionLabel(key === 'recent' || key === 'created' ? key : 'name', direction)
}

const collator = new Intl.Collator('en', { numeric: true, sensitivity: 'accent' })

/** Unknown values follow all known values in either direction. A zero revision is unknown. */
export function compareSidebarValue(a: string | bigint | undefined, b: string | bigint | undefined, direction: WorkspaceSortDirection): number {
  if (!a || !b)
    return Number(!a) - Number(!b)
  const result = typeof a === 'string' && typeof b === 'string'
    ? collator.compare(a, b)
    : a === b ? 0 : a < b ? -1 : 1
  return direction === 'asc' ? result : -result
}
