import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { setLayoutBridge } from '~/lib/layout'
import { createDraftPlacement, projectDraftPlacement } from './draftPlacement'
import { createDraftTabStore } from './draftTabs.store'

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

  it('retains the last confirmed placement on refusal', () => {
    setLayoutBridge(null)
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
    expect(runtime.effective(tile, { workspaceId: 'ws' }).tileId).toBe('b')
  })

  it('ignores a committed callback from before an account reset even when the same tile has a new draft', () => {
    const drafts = createDraftTabStore()
    const seed = { workspaceId: 'ws', tileId: 'source' }
    drafts.openDraft(seed)
    const settle = vi.fn(() => drafts.remap('source', 'destination'))
    const transfer = drafts.bindPlacement(new Map([['source', 'destination']]), settle)
    transfer.onAllocated!(1, 'move')
    drafts.clearAccount()
    const current = drafts.openDraft(seed)
    drafts.edit(current.id, { prompt: 'Current account text' })

    transfer.onSettled!({ kind: 'committed', value: create(LayoutCommandCommittedSchema) })

    expect(settle).not.toHaveBeenCalled()
    expect(drafts.selected('source')).toBe(current)
    expect(drafts.exportPersisted().items).toMatchObject([{ tileId: 'source', forms: { agent: { prompt: 'Current account text' } } }])
  })
})
