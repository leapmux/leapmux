import { describe, expect, it } from 'vitest'
import { createWarmWorkspacePool, DEFAULT_WARM_WORKSPACE_CAPACITY } from './warmWorkspacePool'

describe('createWarmWorkspacePool', () => {
  it('retains up to 3 workspaces in stable mount order and evicts the least recently used on overflow', () => {
    const pool = createWarmWorkspacePool()
    expect(DEFAULT_WARM_WORKSPACE_CAPACITY).toBe(3)
    expect(pool.ids()).toEqual([])

    expect(pool.visit('ws-1')).toEqual(['ws-1'])
    expect(pool.visit('ws-2')).toEqual(['ws-1', 'ws-2'])
    expect(pool.visit('ws-3')).toEqual(['ws-1', 'ws-2', 'ws-3'])

    // Revisiting ws-1 refreshes its recency without changing mount order or array identity.
    const beforeRevisit = pool.ids()
    expect(pool.visit('ws-1')).toBe(beforeRevisit)
    expect(pool.ids()).toEqual(['ws-1', 'ws-2', 'ws-3'])

    // Visiting ws-4 evicts ws-2 (the coldest workspace), keeping ws-1 and ws-3 in place.
    expect(pool.visit('ws-4')).toEqual(['ws-1', 'ws-3', 'ws-4'])
  })

  it('removes archived or deleted workspaces via prune while preserving reference on no-op', () => {
    const pool = createWarmWorkspacePool({ capacity: 3 })
    pool.visit('ws-1')
    pool.visit('ws-2')
    pool.visit('ws-3')

    const unchanged = pool.ids()
    expect(pool.prune(new Set(['ws-1', 'ws-2', 'ws-3']))).toBe(unchanged)

    expect(pool.prune(new Set(['ws-1', 'ws-3']))).toEqual(['ws-1', 'ws-3'])
    expect(pool.prune(new Set(['ws-3']))).toEqual(['ws-3'])
  })

  it('clears all mounted workspaces on reset and ignores empty ids', () => {
    const pool = createWarmWorkspacePool({ capacity: 3 })
    pool.visit(null)
    pool.visit(undefined)
    pool.visit('')
    expect(pool.ids()).toEqual([])

    pool.visit('ws-1')
    pool.visit('ws-2')
    expect(pool.reset()).toEqual([])
    expect(pool.ids()).toEqual([])
  })

  it('clamps capacity below 1 to keep the active workspace mounted', () => {
    const pool = createWarmWorkspacePool({ capacity: 0 })
    expect(pool.visit('ws-1')).toEqual(['ws-1'])
    expect(pool.visit('ws-2')).toEqual(['ws-2'])
  })
})
