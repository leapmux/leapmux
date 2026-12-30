import { describe, expect, it } from 'vitest'
import { createDraftPlacement, projectDraftPlacement } from './draftPlacement'

describe('projectDraftPlacement', () => {
  it('projects promotions in order and keeps unrelated drafts in place', () => {
    const transfers = [
      { key: 'one', moves: new Map([['b', 'p']]) },
      { key: 'two', moves: new Map([['p', 'q']]) },
    ]
    expect(projectDraftPlacement('b', transfers)).toEqual({ tileId: 'q', producer: 'two' })
    expect(projectDraftPlacement('b', transfers.slice(1))).toEqual({ tileId: 'b', producer: undefined })
    expect(projectDraftPlacement('c', transfers).tileId).toBe('c')
  })

  it('ignores a completion after account reset and retains the last confirmed placement on refusal', () => {
    const runtime = createDraftPlacement()
    let tile = 'b'
    const bind = (from: string, to: string) => runtime.bind(new Map([[from, to]]), (outcome) => {
      if (outcome.kind === 'committed')
        tile = to
    })
    const first = bind('b', 'p')
    const second = bind('p', 'q')
    first.onAllocated!(1, 'one')
    second.onAllocated!(2, 'two')
    expect(runtime.origin('q')).toBe('b')
    first.onSettled!({ kind: 'rejected', reason: 'changed' })
    expect(runtime.effective(tile).tileId).toBe('b')
    runtime.clear()
    second.onSettled!({ kind: 'unknown', idempotencyKey: 'two' })
    expect(runtime.pending()).toEqual([])
  })
})
