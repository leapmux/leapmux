import { describe, expect, it } from 'vitest'
import { createTilePanePool, DEFAULT_MAX_WARM_PANES_PER_TILE } from './tilePanePool'

describe('createTilePanePool', () => {
  it('mounts only the active tab lazily until other tabs are visited', () => {
    const pool = createTilePanePool()
    const tabs = new Set(['agent:1', 'agent:2', 'agent:3', 'agent:4'])

    expect(pool.mountedIdsForTile('tile-1', tabs, 'agent:1')).toEqual(['agent:1'])
    expect(pool.mountedIdsForTile('tile-1', tabs, 'agent:3')).toEqual(['agent:1', 'agent:3'])
    // Returning to an already-mounted tab keeps mount order stable.
    expect(pool.mountedIdsForTile('tile-1', tabs, 'agent:1')).toEqual(['agent:1', 'agent:3'])
  })

  it('evicts the least-recently-used inactive pane past the per-tile cap', () => {
    const pool = createTilePanePool({ maxWarmPerTile: 3 })
    const tabs = new Set(['a', 'b', 'c', 'd', 'e'])

    expect(pool.mountedIdsForTile('t1', tabs, 'a')).toEqual(['a'])
    expect(pool.mountedIdsForTile('t1', tabs, 'b')).toEqual(['a', 'b'])
    expect(pool.mountedIdsForTile('t1', tabs, 'c')).toEqual(['a', 'b', 'c'])
    // Touch 'a' so 'b' becomes the coldest pane.
    expect(pool.mountedIdsForTile('t1', tabs, 'a')).toEqual(['a', 'b', 'c'])
    // Visiting 'd' evicts 'b' while keeping 'a' and 'c' in their mount order.
    expect(pool.mountedIdsForTile('t1', tabs, 'd')).toEqual(['a', 'c', 'd'])
    // Visiting 'e' evicts 'c'.
    expect(pool.mountedIdsForTile('t1', tabs, 'e')).toEqual(['a', 'd', 'e'])
  })

  it('never evicts pinned visible panes even when the pool overflows', () => {
    const pinned = ['a', 'b']
    const pool = createTilePanePool({
      maxWarmPerTile: 2,
    })
    const tabs = new Set(['a', 'b', 'c', 'd'])

    // Active 'c' plus two pinned tabs exceeds cap 2: none of them may be evicted.
    expect(pool.mountedIdsForTile('t1', tabs, 'c', pinned)).toEqual(['c', 'a', 'b'])
    // Switching active to 'd' evicts unpinned 'c', keeping pinned 'a' and 'b'.
    expect(pool.mountedIdsForTile('t1', tabs, 'd', pinned)).toEqual(['a', 'b', 'd'])
  })

  it('removes closed or moved tabs immediately and preserves independent per-tile pools', () => {
    const pool = createTilePanePool({ maxWarmPerTile: DEFAULT_MAX_WARM_PANES_PER_TILE })

    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b', 'c']), 'a')).toEqual(['a'])
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b', 'c']), 'b')).toEqual(['a', 'b'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y']), 'x')).toEqual(['x'])

    // Close 'a' in t1: removed immediately without touching t2.
    expect(pool.mountedIdsForTile('t1', new Set(['b', 'c']), 'b')).toEqual(['b'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y']), 'x')).toEqual(['x'])

    // Moving 'b' leaves 'c' in t1. Selecting 'b' mounts it in t2.
    expect(pool.mountedIdsForTile('t1', new Set(['c']), 'c')).toEqual(['c'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y', 'b']), 'b')).toEqual(['x', 'b'])
  })

  it('clears all per-tile pools on reset (account switch)', () => {
    const pool = createTilePanePool()
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'a')).toEqual(['a'])
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'b')).toEqual(['a', 'b'])

    pool.reset()
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'b')).toEqual(['b'])
  })

  it('handles empty tab lists, null active tabs, and non-positive maxWarmPerTile caps cleanly', () => {
    const pool = createTilePanePool({ maxWarmPerTile: 0 })
    expect(pool.mountedIdsForTile('t1', new Set<string>(), null)).toEqual([])
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), null)).toEqual([])
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'a')).toEqual(['a'])
    // Cap clamped to 1 evicts 'a' when 'b' becomes active.
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'b')).toEqual(['b'])
    // An empty live set removes every pane in the tile.
    expect(pool.mountedIdsForTile('t1', new Set<string>(), null)).toEqual([])
  })

  it('removes a single tile entry on deleteTile without affecting sibling tiles', () => {
    const pool = createTilePanePool()
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'a')).toEqual(['a'])
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'b')).toEqual(['a', 'b'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y']), 'x')).toEqual(['x'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y']), 'y')).toEqual(['x', 'y'])

    pool.deleteTile('t1')

    // Re-entering t1 lazy-mounts only the active tab while t2 retains its warm panes.
    expect(pool.mountedIdsForTile('t1', new Set(['a', 'b']), 'a')).toEqual(['a'])
    expect(pool.mountedIdsForTile('t2', new Set(['x', 'y']), 'y')).toEqual(['x', 'y'])
  })
})
