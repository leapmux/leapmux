import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createDraftTabStore } from './draftTabs.store'

describe('draftTabs', () => {
  it('inserts directly after a reselected real tab before an older edited draft', () => {
    const drafts = createDraftTabStore()
    const tabs = ['x', 'y'].map(id => ({
      id,
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }))
    const seed = { workspaceId: 'ws', tileId: 'a' }
    const first = drafts.openDraft(seed, tabs, 'x')
    drafts.edit(first.id, { prompt: 'older' })
    drafts.selectReal('a')
    const second = drafts.openDraft(seed, tabs, 'x')
    expect(drafts.stripForTile('a', tabs).map(item => item.kind === 'draft'
      ? item.draft.id
      : item.tab.id)).toEqual(['x', second.id, first.id, 'y'])
    drafts.closeDraft(second.id, tabs)
    expect(drafts.selected('a')?.forms.agent.prompt).toBe('older')
  })

  it('keeps edits in their leaf, restores rejected moves and isolates a deleted workspace', () => {
    const drafts = createDraftTabStore()
    const open = (tileId: string) => drafts.openDraft({ workspaceId: 'ws', tileId })
    const a = open('a')
    expect(open('a').id).toBe(a.id)
    drafts.edit(a.id, { prompt: 'keep' })
    const b = open('b')
    drafts.edit(b.id, { prompt: 'other' })
    const undo = drafts.remap('a', 'split')
    expect(drafts.selected('split')?.id).toBe(a.id)
    undo()
    expect(drafts.selected('a')?.forms.agent.prompt).toBe('keep')
    drafts.remap('a', 'cell')
    drafts.reconcileDrafts('ws', ['cell'], () => undefined)
    expect(drafts.stripForTile('cell', [])).toHaveLength(2)
    expect(b.review).toBeTruthy()
    drafts.deleteWorkspace('ws')
    expect(drafts.stripForTile('cell', [])).toHaveLength(0)
    expect(drafts.recoveredText().map(row => row.text)).toEqual(['keep', 'other'])
    drafts.clearAccount()
    expect(drafts.recoveredText()).toEqual([])
    expect(drafts.all()).toEqual([])
  })

  it('hides a pending item without discarding the immutable retry or claiming focus', async () => {
    const drafts = createDraftTabStore()
    const a = drafts.openDraft({ workspaceId: 'ws', tileId: 'a' })
    const origin = drafts.originFor(a)
    const send = vi.fn(async () => false)
    origin.onPrepared('tab', TabType.AGENT, 'worker', send)
    drafts.closeDraft(a.id)
    expect(origin.isCurrent()).toBe(false)
    expect(drafts.selected('a')).toBeUndefined()
    drafts.fail(a.id, 'unknown', false)
    expect(drafts.pending()).toHaveLength(1)
    await drafts.recoverAttempt(a.id)
    expect(send).toHaveBeenCalledOnce()
    drafts.clearAccount()
    await drafts.recoverAttempt(a.id)
    expect(send).toHaveBeenCalledOnce()
  })
})
