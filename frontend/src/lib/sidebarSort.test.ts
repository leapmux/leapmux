import { describe, expect, it } from 'vitest'
import { compareSidebarValue, LOCATION_SORT_KEYS, MANUAL_ORDER, parseSidebarSort, sidebarDirectionLabel, sidebarSortLabel, TAB_SORT_KEYS } from './sidebarSort'

describe('parseSidebarSort', () => {
  it('accepts only the keys of the selected level and ignores direction in Manual', () => {
    for (const raw of [null, {}, [], 0, { key: 'worker', direction: 'desc' }, { key: 'manual', direction: 'desc' }, { key: 'title', direction: 'reverse' }])
      expect(parseSidebarSort(TAB_SORT_KEYS, raw)).toEqual(MANUAL_ORDER)
    for (const key of LOCATION_SORT_KEYS)
      expect(parseSidebarSort(LOCATION_SORT_KEYS, { key, direction: 'asc' })).toEqual({ key, direction: 'asc' })
    expect(TAB_SORT_KEYS.map(sidebarSortLabel)).toEqual(['Manual', 'Title', 'Type', 'Created'])
    expect(LOCATION_SORT_KEYS.map(sidebarSortLabel)).toEqual(['Manual', 'Checkouts first', 'Name', 'Worker'])
    expect(sidebarDirectionLabel('created', 'desc')).toBe('Newest first')
  })
})

describe('compareSidebarValue', () => {
  it.each(['asc', 'desc'] as const)('sorts numeric labels and exact revisions with unknowns last in %s order', (direction) => {
    const older = 1n << 60n
    const compare = (a: bigint | string, b: bigint | string) => compareSidebarValue(a, b, direction)
    expect([older, 0n, older + 1n].sort(compare)).toEqual(direction === 'asc' ? [older, older + 1n, 0n] : [older + 1n, older, 0n])
    expect(['a10', '', 'a2'].sort(compare)).toEqual(direction === 'asc' ? ['a2', 'a10', ''] : ['a10', 'a2', ''])
    expect(Math.abs(compare('a', 'A'))).toBe(0)
    expect(compareSidebarValue(undefined, 'name', direction)).toBeGreaterThan(0)
  })
})
