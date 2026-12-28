import { describe, expect, it } from 'vitest'
import { capMapInsertionOrder, createBudgetedLru, lruGet, lruSet } from './mapLru'

describe('capMapInsertionOrder', () => {
  it('returns the same map untouched while within the cap', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
    ])
    const result = capMapInsertionOrder(map, 5)
    expect(result).toBe(map)
    expect(map.size).toBe(2)
    expect([
      ...map.keys(),
    ]).toEqual(['a', 'b'])
  })

  it('drops insertion-order-oldest entries once over the cap', () => {
    const map = new Map<string, number>()
    for (let i = 0; i < 10; i++)
      map.set(`k${i}`, i)
    capMapInsertionOrder(map, 4)
    expect(map.size).toBe(4)
    expect(map.has('k5')).toBe(false) // oldest 6 evicted (10 - 4)
    expect(map.has('k6')).toBe(true) // oldest survivor
    expect(map.has('k9')).toBe(true) // newest kept
  })

  it('never evicts a protected key even when it is the oldest', () => {
    const map = new Map<string, number>()
    for (let i = 0; i < 6; i++)
      map.set(`k${i}`, i)
    // k0 is the oldest but protected; eviction should skip it and drop the next
    // oldest unprotected keys instead.
    capMapInsertionOrder(map, 3, {
      protect: new Set(['k0']),
    })
    expect(map.size).toBe(3)
    expect(map.has('k0')).toBe(true) // protected, kept despite being oldest
    expect(map.has('k1')).toBe(false) // next oldest, evicted
    expect(map.has('k2')).toBe(false)
    expect(map.has('k5')).toBe(true)
  })

  it('raises the cap to the protect-set size when every key is protected', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
      ['c', 3],
    ])
    // All keys protected: the effective cap rises to max(1, 3) = 3, so the map is
    // already within bound and returned untouched -- a protected (on-screen) row is
    // never evicted from the cache that sizes it.
    capMapInsertionOrder(map, 1, {
      protect: new Set(['a', 'b', 'c']),
    })
    expect(map.size).toBe(3)
  })

  it('evicts non-protected keys down to the protect-set floor when protect exceeds max', () => {
    const map = new Map<string, number>()
    for (const k of ['a', 'b', 'c', 'd', 'e'])
      map.set(k, 0)
    // max=2 but 3 keys are protected: effective cap is max(2, 3) = 3. The two
    // non-protected keys are evicted, landing exactly at the protect-set floor (3) --
    // never above the effective bound, and never dropping a protected key.
    capMapInsertionOrder(map, 2, {
      protect: new Set(['a', 'b', 'c']),
    })
    expect(map.size).toBe(3)
    expect([
      ...map.keys(),
    ]).toEqual(['a', 'b', 'c'])
  })
})

describe('lruGet', () => {
  it('returns undefined and leaves the map untouched on a miss', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
    ])
    expect(lruGet(map, 'z')).toBeUndefined()
    expect([
      ...map.keys(),
    ]).toEqual(['a', 'b'])
  })

  it('re-fronts a hit to the most-recently-used end', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
      ['c', 3],
    ])
    expect(lruGet(map, 'a')).toBe(1)
    // 'a' moves to the end; a subsequent over-cap trim now sheds 'b' (oldest) first.
    expect([
      ...map.keys(),
    ]).toEqual(['b', 'c', 'a'])
  })

  it('treats a legitimately-stored undefined value as a hit (re-fronts it)', () => {
    const map = new Map<string, number | undefined>([
      ['a', undefined],
      ['b', 2],
    ])
    expect(lruGet(map, 'a')).toBeUndefined()
    expect([
      ...map.keys(),
    ]).toEqual(['b', 'a']) // moved, not treated as a miss
  })
})

describe('lruSet', () => {
  it('inserts a new key at the MRU end and caps oldest-first', () => {
    const map = new Map<string, number>()
    for (let i = 0; i < 4; i++)
      lruSet(map, `k${i}`, i, 3)
    expect(map.size).toBe(3)
    expect([
      ...map.keys(),
    ]).toEqual(['k1', 'k2', 'k3']) // k0 (oldest) shed
  })

  it('re-fronts an overwritten key instead of dropping an unrelated live entry', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
      ['c', 3],
    ])
    // Overwrite the oldest key at capacity: size never grows, so nothing is evicted,
    // and 'a' moves to the MRU end (a bare set would have kept it at the front).
    lruSet(map, 'a', 10, 3)
    expect(map.size).toBe(3)
    expect([
      ...map.entries(),
    ]).toEqual([
      ['b', 2],
      ['c', 3],
      ['a', 10],
    ])
  })

  it('forwards protect to the cap', () => {
    const map = new Map<string, number>([
      ['a', 1],
      ['b', 2],
    ])
    lruSet(map, 'c', 3, 2, {
      protect: new Set(['a']),
    })
    // After inserting 'c' (size 3) the cap (2) trims one: 'a' is protected and 'b' is
    // the oldest un-protected key, so 'b' is evicted while 'a' and the new 'c' survive.
    expect([
      ...map.keys(),
    ]).toEqual(['a', 'c'])
  })
})

describe('createBudgetedLru', () => {
  it('enforces both entry count and running cost caps while re-fronting hits', () => {
    const cache = createBudgetedLru<string, string>({
      maxEntries: 3,
      maxCost: 10,
      cost: (k, v) => k.length + v.length,
    })

    cache.set('a', '12') // cost 3, total 3
    cache.set('b', '34') // cost 3, total 6
    cache.set('c', '56') // cost 3, total 9
    expect(cache.size).toBe(3)
    expect(cache.totalCost).toBe(9)

    // Re-front 'a' via get so 'b' becomes the oldest entry.
    expect(cache.get('a')).toBe('12')
    // Non-touching has keeps order unchanged.
    expect(cache.has('b')).toBe(true)
    expect(cache.has('missing')).toBe(false)

    // Inserting 'd' (cost 3 -> total 12, size 4) evicts 'b' (oldest), leaving 'c', 'a', 'd'.
    cache.set('d', '78')
    expect(cache.size).toBe(3)
    expect(cache.totalCost).toBe(9)
    expect(cache.has('b')).toBe(false)
    expect(cache.has('a')).toBe(true)
    expect(cache.has('c')).toBe(true)
    expect(cache.has('d')).toBe(true)

    // Inserting a large entry (cost 8) evicts 'c' and 'a' to satisfy maxCost = 10.
    cache.set('e', '1234567')
    expect(cache.has('c')).toBe(false)
    expect(cache.has('a')).toBe(false)
    expect(cache.has('d')).toBe(false)
    expect(cache.has('e')).toBe(true)
    expect(cache.totalCost).toBe(8)
  })

  it('never evicts the just-written key even when its own cost exceeds maxCost', () => {
    const cache = createBudgetedLru<string, string>({
      maxEntries: 4,
      maxCost: 5,
      cost: (k, v) => k.length + v.length,
    })

    cache.set('a', '1') // cost 2
    cache.set('huge', '1234567890') // cost 14 > maxCost 5
    expect(cache.size).toBe(1)
    expect(cache.has('a')).toBe(false)
    expect(cache.get('huge')).toBe('1234567890')
    expect(cache.totalCost).toBe(14)
  })

  it('updates running cost on overwrite, handles stored undefined values, clamps bad costs, and resets on clear', () => {
    const cache = createBudgetedLru<string, number | undefined>({
      maxEntries: 2,
      maxCost: 100,
      cost: (_k, v) => v ?? -5,
    })

    cache.set('u', undefined)
    expect(cache.has('u')).toBe(true)
    expect(cache.get('u')).toBeUndefined()
    expect(cache.totalCost).toBe(0)

    cache.set('x', 20)
    expect(cache.totalCost).toBe(20)
    cache.set('x', 5)
    expect(cache.size).toBe(2)
    expect(cache.totalCost).toBe(5)

    cache.clear()
    expect(cache.size).toBe(0)
    expect(cache.totalCost).toBe(0)
    expect(cache.has('x')).toBe(false)

    // Non-finite costs clamp to 0 and maxEntries = 1 retains only the newest entry.
    const single = createBudgetedLru<string, number>({
      maxEntries: 1,
      maxCost: 10,
      cost: (_k, v) => v,
    })
    single.set('nan', Number.NaN)
    expect(single.totalCost).toBe(0)
    single.set('inf', Number.POSITIVE_INFINITY)
    expect(single.size).toBe(1)
    expect(single.has('nan')).toBe(false)
    expect(single.has('inf')).toBe(true)
    expect(single.totalCost).toBe(0)
  })

  it('deletes individual keys, decrements totalCost accurately, and returns false for missing keys', () => {
    const cache = createBudgetedLru<string, string>({
      maxEntries: 3,
      maxCost: 10,
      cost: (k, v) => k.length + v.length,
    })

    cache.set('a', '1234') // cost 5
    cache.set('b', '5678') // cost 5 -> total 10
    expect(cache.delete('missing')).toBe(false)
    expect(cache.size).toBe(2)
    expect(cache.totalCost).toBe(10)

    expect(cache.delete('a')).toBe(true)
    expect(cache.size).toBe(1)
    expect(cache.totalCost).toBe(5)
    expect(cache.has('a')).toBe(false)

    // Freed budget allows inserting 'c' (cost 5) without evicting 'b'.
    cache.set('c', '9012')
    expect(cache.size).toBe(2)
    expect(cache.totalCost).toBe(10)
    expect(cache.has('b')).toBe(true)
    expect(cache.has('c')).toBe(true)
  })
})
