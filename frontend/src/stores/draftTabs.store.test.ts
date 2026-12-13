import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createDraftTabStore, NO_WORKSPACE_TILE_ID } from './draftTabs.store'

describe('draftTabs', () => {
  it('resumes remote relocation after the last local close releases the same draft', () => {
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({ workspaceId: 'ws', tileId: 'floating' })
    drafts.edit(draft.id, { prompt: 'retained' })
    const first = drafts.deferRelocation([draft])
    const second = drafts.deferRelocation([draft])
    const reconcile = () => drafts.reconcileDrafts('ws', ['main'], () => undefined)
    second()
    reconcile()
    expect(draft.tileId).toBe('floating')
    first()
    reconcile()
    expect(draft.tileId).toBe('main')
    expect(draft.review).toContain('Review this destination')
    expect(draft.forms.agent.prompt).toBe('retained')
  })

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

  it('opens after an early canonical publication and preserves the in-flight gap', () => {
    const drafts = createDraftTabStore()
    const [left, published, right] = ['x', 'y', 'z'].map(id => ({
      id,
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }))
    const seed = { workspaceId: 'ws', tileId: 'a' }
    const first = drafts.openDraft(seed, [left!, right!], 'x')
    const origin = drafts.originFor(first)
    origin.onPrepared('y', TabType.TERMINAL, 'host', vi.fn())
    const tabs = [left!, published!, right!]
    const second = drafts.openDraft(seed, tabs, 'x')
    expect(origin).toMatchObject({ leftId: 'x', rightId: 'z' })
    expect(second).toMatchObject({ leftId: 'y', rightId: 'z' })
  })

  it('restores the source selection when a rejected move leaves the destination selection in place', () => {
    const drafts = createDraftTabStore()
    const source = drafts.openDraft({ workspaceId: 'ws', tileId: 'source' })
    const destination = drafts.openDraft({ workspaceId: 'ws', tileId: 'destination' })
    drafts.remap('source', 'destination')()
    expect(drafts.selected('source')?.id).toBe(source.id)
    expect(drafts.selected('destination')?.id).toBe(destination.id)
  })

  it('does not restore a selection after the user selects a different source item', () => {
    const drafts = createDraftTabStore()
    drafts.openDraft({ workspaceId: 'ws', tileId: 'source' })
    const undo = drafts.remap('source', 'destination')
    drafts.selectReal('source')
    undo()
    expect(drafts.selected('source')).toBeUndefined()
    expect(drafts.selected('destination')).toBeUndefined()
  })

  it('relocates each draft from a lost leaf beside its own surviving neighbor', () => {
    const drafts = createDraftTabStore()
    const seed = { workspaceId: 'ws', tileId: 'lost' }
    const tabs = ['one', 'two'].map(id => ({
      id,
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }))
    const first = drafts.openDraft(seed, tabs, 'one')
    drafts.edit(first.id, { prompt: 'first' })
    drafts.selectReal('lost')
    const second = drafts.openDraft(seed, tabs, 'two')
    drafts.reconcileDrafts('ws', ['first', 'second'], id => id === 'one'
      ? 'first'
      : 'second')
    expect(first.tileId).toBe('first')
    expect(second.tileId).toBe('second')
    expect(drafts.selected('first')).toBeUndefined()
    expect(drafts.selected('second')?.id).toBe(second.id)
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

  it('adopts a workspace-less draft into a real workspace tile and drops untouched implicit drafts there', () => {
    const drafts = createDraftTabStore()
    const welcome = drafts.empty({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID })
    drafts.edit(welcome.id, { prompt: 'Start here' })
    const placeholder = drafts.empty({ workspaceId: 'ws-new', tileId: 'tile-1' })

    drafts.adoptWorkspace(welcome.id, 'ws-new', 'tile-1')

    expect(drafts.selected(NO_WORKSPACE_TILE_ID)).toBeUndefined()
    expect(drafts.selected('tile-1')?.id).toBe(welcome.id)
    expect(drafts.get(welcome.id)).toMatchObject({
      workspaceId: 'ws-new',
      tileId: 'tile-1',
      implicit: false,
    })
    expect(drafts.get(placeholder.id)).toBeUndefined()
  })

  it('ignores unknown or already-owned drafts in adoptWorkspace and preserves explicit target drafts', () => {
    const drafts = createDraftTabStore()
    const explicit = drafts.openDraft({ workspaceId: 'ws-1', tileId: 'tile-1', mode: 'agent' })
    const welcome = drafts.empty({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID })

    // Unknown ID and already-owned draft are no-ops.
    drafts.adoptWorkspace('missing-id', 'ws-1', 'tile-1')
    drafts.adoptWorkspace(explicit.id, 'ws-2', 'tile-2')
    expect(drafts.get(explicit.id)?.workspaceId).toBe('ws-1')
    expect(drafts.get(explicit.id)?.tileId).toBe('tile-1')

    // Adopting into tile-1 keeps the explicit draft intact while selecting the adopted draft.
    drafts.adoptWorkspace(welcome.id, 'ws-1', 'tile-1')
    expect(drafts.get(explicit.id)).toBeDefined()
    expect(drafts.selected('tile-1')?.id).toBe(welcome.id)
  })
})
