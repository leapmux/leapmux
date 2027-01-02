import type { Tab } from './tab.types'
import { create } from '@bufbuild/protobuf'
import { unwrap } from 'solid-js/store'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { LayoutCommandCommittedSchema, LayoutCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { GitMode, initialIntentForMode } from '~/hooks/useGitModeState'
import { projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { submitMoveTabsAndClose } from '~/stores/tabOps'
import { buildCloseTileCommand } from '~/stores/tileOps'
import { deferred, settle } from '~/test-support/async'
import { testAttachment } from '~/test-support/attachments'
import { addTestTab, withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createDraftTabStore, draftTabLabel, hasAuthoredFormContent, hasMeaningfulFormContent, isDraftDirty, NO_WORKSPACE_TILE_ID } from './draftTabs.store'
import { emitSplitTile, submitLayout } from './layoutOps'
import { createTilePlacement } from './tilePlacement'

describe('draftTabs', () => {
  it.each([false, true])('keeps a new draft on the confirmed destination of a reviewed move (accepted %s)', async (accepted) => {
    await withTestLayoutBridge(async (h) => {
      const placement = createTilePlacement()
      const drafts = createDraftTabStore({ placement })
      const sourceTileId = 'floating'
      const windowId = 'window'
      h.applyRemoteCommand(create(LayoutCommandSchema, {
        kind: { case: 'addFloatingWindow', value: { workspaceId: h.workspaceId, rootNodeId: sourceTileId, windowId, width: 200, height: 100, opacity: 1 } },
      }))
      addTestTab({ id: 'moving', type: TabType.AGENT, tileId: sourceTileId, workerId: 'worker' })
      const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
      h.onCommit = () => reply.promise
      const targetTileId = h.rootTileId
      expect(submitMoveTabsAndClose(create(LayoutCommandSchema, {
        kind: {
          case: 'moveTabsAndClose',
          value: {
            workspaceId: h.workspaceId,
            source: { case: 'floatingWindowId', value: windowId },
            targetTileId,
            leaves: [{ tileId: sourceTileId, tabs: [{ tabId: 'moving', tabType: TabType.AGENT }] }],
          },
        },
      }), placement, drafts)).toBe(targetTileId)
      const draft = drafts.openDraft({ workspaceId: h.workspaceId, tileId: targetTileId })
      drafts.edit(draft.id, { prompt: 'New destination draft' })
      expect.soft(drafts.selected(targetTileId)).toBe(draft)
      expect.soft(drafts.exportPersisted().selected).toEqual({ [targetTileId]: draft.id })
      expect.soft(drafts.placementDependency(draft)).toBeUndefined()

      reply.resolve(accepted
        ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n, effects: h.bridge.steps()[0]!.effect! }) }
        : { kind: 'rejected', reason: 'changed' })
      await settle()
      expect(drafts.exportPersisted().items).toMatchObject([{ tileId: targetTileId, forms: { agent: { prompt: 'New destination draft' } } }])
      expect(drafts.selected(targetTileId)).toBe(draft)
    })
  })

  it.each([false, true])('binds a new draft on a predicted promotion to its confirmed origin (accepted %s)', async (accepted) => {
    await withTestLayoutBridge(async (h) => {
      const placement = createTilePlacement()
      const drafts = createDraftTabStore({ placement })
      const { childA, childB } = emitSplitTile(h.bridge, h.rootTileId, 'horizontal', placement, drafts)!
      h.ackPending()
      const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
      h.onCommit = () => reply.promise
      const promoted = new Map<string, string>()
      submitLayout(h.bridge, buildCloseTileCommand(h.speculativeState, childA, {
        promoted,
        expectedWorkspaceId: h.workspaceId,
        close: { enforceExpectedPhysicalTabs: true },
      }), placement, promoted, { drafts })
      const draft = drafts.openDraft({ workspaceId: h.workspaceId, tileId: h.rootTileId })
      drafts.edit(draft.id, { prompt: 'New draft on the predicted leaf' })
      expect(drafts.exportPersisted().selected).toEqual({ [childB]: draft.id })
      expect(drafts.placementDependency(draft)).toBeDefined()
      expect(drafts.selected(h.rootTileId)).toBe(draft)

      reply.resolve(accepted
        ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n, effects: h.bridge.steps()[0]!.effect! }) }
        : { kind: 'rejected', reason: 'changed' })
      await settle()
      const destination = accepted ? h.rootTileId : childB
      expect(drafts.exportPersisted().items).toMatchObject([{ tileId: destination, forms: { agent: { prompt: 'New draft on the predicted leaf' } } }])
      expect(drafts.selected(destination)).toBe(draft)
    })
  })

  it.each([false, true])('persists the confirmed tile and reveals a draft on the promoted leaf (accepted %s)', async (accepted) => {
    await withTestLayoutBridge(async (h) => {
      const placement = createTilePlacement()
      const drafts = createDraftTabStore({ placement })
      const { childA, childB } = emitSplitTile(h.bridge, h.rootTileId, 'horizontal', placement, drafts)!
      h.ackPending()
      const draft = drafts.openDraft({ workspaceId: h.workspaceId, tileId: childB })
      drafts.edit(draft.id, { prompt: 'first' })
      const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
      h.onCommit = () => reply.promise
      const promoted = new Map<string, string>()
      submitLayout(h.bridge, buildCloseTileCommand(h.speculativeState, childA, {
        promoted,
        expectedWorkspaceId: h.workspaceId,
        close: { enforceExpectedPhysicalTabs: true },
      }), placement, promoted, { drafts })
      expect(drafts.stripForTile(h.rootTileId, [])).toMatchObject([{ kind: 'draft', draft: { id: draft.id } }])
      expect.soft(drafts.exportPersisted().items[0]?.tileId).toBe(childB)
      drafts.selectDraft(draft.id)
      const firstReveal = drafts.stripReveal(h.rootTileId)
      const firstRevision = firstReveal?.revision
      expect.soft(firstReveal?.key).toBe(`draft:${draft.id}`)
      expect.soft(drafts.stripReveal(childB)).toBeUndefined()
      drafts.selectDraft(draft.id)
      if (firstRevision !== undefined)
        drafts.finishStripReveal(h.rootTileId, firstRevision)
      const nextReveal = drafts.stripReveal(h.rootTileId)
      expect.soft(nextReveal?.revision ?? 0).toBeGreaterThan(firstRevision ?? 0)
      drafts.edit(draft.id, { prompt: 'second' })
      reply.resolve(accepted
        ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n, effects: h.bridge.steps()[0]!.effect! }) }
        : { kind: 'rejected', reason: new Error('changed') })
      await settle()
      const destination = accepted ? h.rootTileId : childB
      expect(drafts.selected(destination)?.id).toBe(draft.id)
      expect.soft(drafts.stripReveal(accepted ? childB : h.rootTileId)).toBeUndefined()
      expect.soft(drafts.stripReveal(destination)).toEqual(nextReveal)
      if (nextReveal)
        drafts.finishStripReveal(destination, nextReveal.revision)
      expect.soft(drafts.stripReveal(destination)).toBeUndefined()
      expect(drafts.exportPersisted().items).toMatchObject([{ tileId: destination, forms: { agent: { prompt: 'second' } } }])
    })
  })

  it.each(['split', 'promoted', 'ambiguous'] as const)('reconciles a covering snapshot where the promoted leaf is %s before its receipt', async (scenario) => {
    await withTestLayoutBridge(async (h) => {
      const placement = createTilePlacement()
      const drafts = createDraftTabStore({ placement })
      const outer = emitSplitTile(h.bridge, h.rootTileId, 'horizontal', placement, drafts)!
      const split = emitSplitTile(h.bridge, outer.childB, 'horizontal', placement, drafts)!
      addTestTab({ id: 'survivor', type: TabType.AGENT, tileId: split.childB, workerId: 'worker' })
      const tab = { id: 'survivor', type: TabType.AGENT as const, workspaceId: h.workspaceId, workerId: 'worker' }
      const draft = drafts.openDraft({ workspaceId: h.workspaceId, tileId: split.childB }, scenario === 'ambiguous' ? [] : [tab], 'survivor')
      const promotions = new Map<string, string>()
      const close = buildCloseTileCommand(h.speculativeState, split.childA, {
        promoted: promotions,
        expectedWorkspaceId: h.workspaceId,
        close: { enforceExpectedPhysicalTabs: true },
      })
      const { effects } = projectLayoutCommand(h.confirmedState, close)
      const value = create(LayoutCommandCommittedSchema, { rev: 4n, effects })
      const reply = deferred<{ kind: 'committed', value: typeof value }>()
      h.onCommit = () => reply.promise
      submitLayout(h.bridge, close, placement, promotions, { drafts })
      expect(drafts.selected(outer.childB)?.id).toBe(draft.id)
      h.ackPending()
      let destination = h.rootTileId
      if (scenario === 'split') {
        destination = emitSplitTile(h.bridge, outer.childB, 'vertical')!.childA
        h.ackPending()
      }
      else {
        h.applyRemoteCommand(buildCloseTileCommand(h.confirmedState, outer.childA, { expectedWorkspaceId: h.workspaceId }))
      }
      expect(h.confirmedState.tabs.survivor?.tileId).toBe(destination)
      const expectedDraft = scenario === 'ambiguous' ? undefined : draft.id
      expect.soft(drafts.selected(destination)?.id).toBe(expectedDraft)
      expect.soft(draft.tileId).toBe(split.childB)
      drafts.edit(draft.id, { prompt: 'Edit after the covering snapshot' })
      reply.resolve({ kind: 'committed', value })
      await settle()
      expect(drafts.selected(destination)?.id).toBe(expectedDraft)
      expect(draft.tileId).toBe(scenario === 'ambiguous' ? split.childB : destination)
      if (scenario === 'ambiguous') {
        expect(draft.review).toContain('Review this destination')
        drafts.reconcileDrafts(h.workspaceId, [destination], () => undefined)
        expect(drafts.selected(destination)?.id).toBe(draft.id)
      }
      expect(draft.forms.agent.prompt).toBe('Edit after the covering snapshot')
    })
  })

  it.each(['source', 'destination', 'real'] as const)('keeps the most recent %s choice when a draft transfer commits', (latest) => {
    setLayoutBridge(null)
    const placement = createTilePlacement()
    const drafts = createDraftTabStore({ placement })
    const destination = drafts.openDraft({ workspaceId: 'ws', tileId: 'destination' })
    const source = drafts.openDraft({ workspaceId: 'ws', tileId: 'source' })
    const transfer = placement.bind(new Map([['source', 'destination']]), () => drafts.remap('source', 'destination'))
    transfer.onAllocated!(1, 'move')
    if (latest === 'destination')
      drafts.selectDraft(destination.id)
    else if (latest === 'real')
      drafts.selectReal('destination')
    const expected = latest === 'source' ? source.id : latest === 'destination' ? destination.id : undefined
    expect(drafts.selected('destination')?.id).toBe(expected)
    transfer.onSettled!({ kind: 'committed', value: create(LayoutCommandCommittedSchema) })
    expect(drafts.selected('destination')?.id).toBe(expected)
    expect(source.tileId).toBe('destination')
  })

  it('keeps a repeated draft reveal after a stale completion and cancels it on logout', () => {
    const drafts = createDraftTabStore()
    const draft = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile' })
    const first = drafts.stripReveal('tile')!.revision
    drafts.selectDraft(draft.id)
    drafts.finishStripReveal('tile', first)
    expect(drafts.stripReveal('tile')?.key).toBe(`draft:${draft.id}`)
    expect(drafts.stripReveal('tile')?.revision).toBeGreaterThan(first)
    drafts.clearAccount()
    expect(drafts.stripReveal('tile')).toBeUndefined()
  })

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

  it('shows a remaining draft when the selected real tab was the last one of the tile', () => {
    const drafts = createDraftTabStore()
    const tab = {
      id: 'x',
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }
    const seed = { workspaceId: 'ws', tileId: 'a' }
    const draft = drafts.openDraft(seed, [tab], 'x')
    drafts.edit(draft.id, { prompt: 'kept' })
    drafts.selectReal('a')
    expect(drafts.displayedItem('a', tab, [tab])).toEqual({ kind: 'crdt', tab })
    // The other tabs of the tile stay, and the tile has no active tab for a moment.
    expect(drafts.displayedItem('a', undefined, [tab])).toBeUndefined()

    const shown = drafts.displayedItem('a', undefined, [])
    expect(shown?.kind === 'draft' && shown.draft.forms.agent.prompt).toBe('kept')
  })

  it('shows nothing in an empty tile whose only draft is implicit', () => {
    const drafts = createDraftTabStore()
    drafts.empty({ workspaceId: 'ws', tileId: 'a' })
    expect(drafts.displayedItem('a', undefined, [])).toBeUndefined()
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

  it('resets dirty and edited flags when edits are cleared back to empty', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1' })
    drafts.edit(d.id, { prompt: 'hi' })
    expect(isDraftDirty(d)).toBe(true)
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'agent')).toBe(true)

    drafts.edit(d.id, { prompt: '' })
    expect(isDraftDirty(d)).toBe(false)
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'agent')).toBe(false)
  })

  it('anchors openDraft after the last real tab when displayedTabId is undefined', () => {
    const drafts = createDraftTabStore()
    const tabs = ['t1', 't2'].map(id => ({
      id,
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }))
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1' }, tabs, undefined)
    expect(d.leftId).toBe('t2')
    expect(d.rightId).toBeUndefined()
  })

  it('does not deduplicate pristine drafts whose origin stickyKey differs', () => {
    const drafts = createDraftTabStore()
    const tabs = [
      {
        id: 't1',
        type: TabType.TERMINAL as const,
        workspaceId: 'ws',
        workerId: 'host',
      },
    ]
    const first = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', stickyKey: 'repo-a' }, tabs, 't1')
    const second = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', stickyKey: 'repo-b' }, tabs, 't1')
    expect(second.id).not.toBe(first.id)
    expect(second.origin.stickyKey).toBe('repo-b')
  })

  it('replaces a sole untouched draft on an empty tile instead of stacking a second empty draft', () => {
    const drafts = createDraftTabStore()
    const first = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' }, [])
    const second = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'terminal' }, [])
    expect(second.id).not.toBe(first.id)
    expect(second.mode).toBe('terminal')
    expect(drafts.all().filter(d => d.tileId === 'tile-1')).toHaveLength(1)
    expect(drafts.selected('tile-1')?.id).toBe(second.id)
  })

  describe('location of a new draft', () => {
    const tab = (id: string) => ({
      id,
      type: TabType.AGENT as const,
      workspaceId: 'ws',
      workerId: 'host',
    })
    const tabs = [
      tab('a'),
      tab('b'),
    ]
    const seed = (workingDir: string, workerId = 'host') => ({
      workspaceId: 'ws',
      tileId: 'tile',
      mode: 'agent' as const,
      exact: false,
      workerId,
      workingDir,
    })

    it('shows the untouched draft again for the same location', () => {
      const drafts = createDraftTabStore()
      const first = drafts.openDraft(seed('/a'), tabs, 'a')
      expect(drafts.openDraft(seed('/a'), tabs, 'a')).toBe(first)
      // The launcher of a tile without a folder fills in the remembered one.
      const blank = drafts.openDraft(seed(''), tabs, 'a')
      drafts.editForm(blank.id, 'agent', { workingDir: '/remembered' }, false)
      expect(drafts.openDraft(seed(''), tabs, 'a').id).toBe(blank.id)
      expect(drafts.openDraft(seed('/remembered'), tabs, 'a').id).toBe(blank.id)
      expect(drafts.all()).toHaveLength(1)
    })

    it('moves an untouched draft to the location of another tab', () => {
      const drafts = createDraftTabStore()
      const first = drafts.openDraft(seed('/a'), tabs, 'a')
      const second = drafts.openDraft(seed('/b'), tabs, 'b')
      expect(second.forms.agent).toMatchObject({ workerId: 'host', workingDir: '/b' })
      expect(drafts.get(first.id)).toBeUndefined()
      expect(drafts.all()).toHaveLength(1)
      expect(drafts.selected('tile')?.id).toBe(second.id)
      expect(drafts.stripForTile('tile', tabs).map(item => item.kind)).toEqual(['crdt', 'draft', 'crdt'])
    })

    it.each([
      [
        'a prompt',
        { prompt: 'Fix the bug' },
      ],
      [
        'a folder',
        { workingDir: '/picked', directoryChoice: 'selected' as const },
      ],
    ])('keeps a draft that has %s', (_name, patch) => {
      const drafts = createDraftTabStore()
      const first = drafts.openDraft(seed('/a'), tabs, 'a')
      drafts.editForm(first.id, 'agent', patch)
      const second = drafts.openDraft(seed('/b'), tabs, 'b')
      expect(second.id).not.toBe(first.id)
      expect(drafts.get(first.id)?.forms.agent).toMatchObject(patch)
    })

    it('keeps a draft whose Worker the user changed', () => {
      const drafts = createDraftTabStore()
      const first = drafts.openDraft(seed('/a'), tabs, 'a')
      drafts.editForm(first.id, 'agent', {
        workerId: 'server',
        workingDir: '/srv',
        stateByWorker: {
          host: {
            workingDir: '/a',
            directoryChoice: 'suggested',
            checkoutPinId: '',
            initialGitMode: GitMode.Current,
            scratch: false,
            additionalDirs: [],
            options: {},
            startupOptions: {},
            resume: '',
          },
        },
      })
      expect(drafts.openDraft(seed('/a'), tabs, 'a').id).not.toBe(first.id)
      expect(drafts.get(first.id)?.forms.agent).toMatchObject({ workerId: 'server', workingDir: '/srv' })
      // The tab bar passes the location that the shown draft has.
      expect(drafts.openDraft(seed('/srv', 'server'), tabs, 'a').id).toBe(first.id)
    })

    it('leaves the draft of a menu alone', () => {
      const drafts = createDraftTabStore()
      const targeted = drafts.openDraft({
        ...seed('/checkout'),
        exact: true,
      }, tabs, 'a')
      const followed = drafts.openDraft(seed('/a'), tabs, 'a')
      expect(followed.id).not.toBe(targeted.id)
      expect(drafts.get(targeted.id)).toBe(targeted)
      expect(drafts.openDraft({
        ...seed('/other'),
        exact: true,
      }, tabs, 'a').id).not.toBe(followed.id)
      expect(drafts.all()).toHaveLength(3)
    })
  })

  it('keeps sticky initialGitMode clean and marks dirty when Git mode diverges', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1' })
    drafts.edit(d.id, {
      git: initialIntentForMode(GitMode.CreateWorktree),
      initialGitMode: GitMode.CreateWorktree,
    }, false)
    expect(isDraftDirty(d)).toBe(false)

    drafts.edit(d.id, {
      git: initialIntentForMode(GitMode.CreateBranch),
    })
    expect(isDraftDirty(d)).toBe(true)

    drafts.edit(d.id, {
      git: initialIntentForMode(GitMode.CreateWorktree),
    })
    expect(isDraftDirty(d)).toBe(false)
  })

  it('derives dynamic draftTabLabel from prompt, browser URL, explicit folder, and pending phase', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1' })
    expect(draftTabLabel(d)).toBe('New Tab')

    drafts.edit(d.id, { workingDir: '/Users/me/leapmux-api', directoryChoice: 'selected' })
    expect(draftTabLabel(d)).toBe('leapmux-api')

    drafts.edit(d.id, { prompt: '\n  Fix auth retry backoff logic across reconnects\nsecond line' })
    expect(draftTabLabel(d)).toBe('Fix auth retry backoff logi…')

    drafts.update(d.id, { mode: 'browser' })
    drafts.edit(d.id, { url: 'http://localhost:5173/docs' })
    expect(draftTabLabel(d)).toBe('localhost:5173/docs')

    drafts.update(d.id, { phase: 'sending' })
    expect(draftTabLabel(d)).toBe('Pending Launch')
  })

  it('restores a closed draft at its prior placement and tracks unsaved attachments', () => {
    const drafts = createDraftTabStore()
    const tabs = ['t1', 't2'].map(id => ({
      id,
      type: TabType.TERMINAL as const,
      workspaceId: 'ws',
      workerId: 'host',
    }))
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1' }, tabs, 't1')
    drafts.edit(d.id, {
      prompt: 'Inspect screenshot',
      attachments: [
        {
          id: 'a1',
          filename: 'shot.png',
          mimeType: 'image/png',
          size: 128,
        },
      ],
    })
    expect(drafts.hasUnsavedAttachments()).toBe(true)

    const snapshot = structuredClone(unwrap(d))
    drafts.closeDraft(d.id, tabs)
    expect(drafts.get(d.id)).toBeUndefined()
    expect(drafts.hasUnsavedAttachments()).toBe(false)

    drafts.restoreDraft(snapshot, true)
    const restored = drafts.get(d.id)
    expect(restored).toBeDefined()
    expect(restored?.leftId).toBe('t1')
    expect(restored?.rightId).toBe('t2')
    expect(restored && isDraftDirty(restored)).toBe(true)
    expect(drafts.selected('tile-1')?.id).toBe(d.id)
    expect(drafts.hasUnsavedAttachments()).toBe(true)
  })

  it('salvages browser URL, terminal command, and terminal start dir alongside agent prompts in deleteWorkspace', () => {
    const drafts = createDraftTabStore()
    const b = drafts.openDraft({ workspaceId: 'ws', tileId: 't1', mode: 'browser' })
    drafts.edit(b.id, { url: 'http://localhost:3000' })
    const term = drafts.openDraft({ workspaceId: 'ws', tileId: 't2', mode: 'terminal' })
    drafts.edit(term.id, { initialCommand: 'task test', shellStartDir: 'apps/web' })

    drafts.deleteWorkspace('ws')
    expect(drafts.recoveredText().map(row => row.text)).toEqual(['http://localhost:3000', 'task test', 'apps/web'])
  })

  it('spawns detached attempts, resets source drafts cleanly, and routes detached fail states', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    drafts.edit(d.id, {
      prompt: 'Fix tests',
      resume: 'sess-1',
      attachments: [
        {
          id: 'a1',
          filename: 'shot.png',
          mimeType: 'image/png',
          size: 64,
        },
      ],
    })
    const detached = drafts.spawnDetachedAttempt(d.id)
    expect(detached).toBeDefined()
    expect(detached!.id).not.toBe(d.id)
    expect(detached!.hidden).toBe(true)
    expect(detached!.detached).toBe(true)
    expect(drafts.selected('tile-1')?.id).toBe(d.id)

    drafts.resetAfterBackgroundLaunch(d.id)
    expect(d.forms.agent.prompt).toBe('')
    expect(d.forms.agent.attachments).toEqual([])
    expect(d.forms.agent.resume).toBe('')
    expect(d.forms.agent.error).toBe('')
    expect(isDraftDirty(d)).toBe(false)

    // Transient failure keeps detached hidden in pending().
    drafts.fail(detached!.id, 'Temporary disconnect', false)
    expect(drafts.get(detached!.id)?.hidden).toBe(true)
    expect(drafts.get(detached!.id)?.phase).toBe('pending')
    expect(drafts.pending().some(item => item.id === detached!.id)).toBe(true)

    // Definitive failure on Agent with prompt/attachments unhides and clears detached: false.
    drafts.fail(detached!.id, 'Provider rejected', true)
    const unhidden = drafts.get(detached!.id)
    expect(unhidden).toBeDefined()
    expect(unhidden?.hidden).toBe(false)
    expect(unhidden?.detached).toBe(false)
    expect(unhidden?.phase).toBe('editing')
    expect(unhidden?.forms.agent.error).toBe('Provider rejected')

    // Definitive failure on Terminal removes detached even if inactive Agent form holds attachments.
    const termDraft = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    drafts.edit(termDraft.id, {
      attachments: [
        {
          id: 'a2',
          filename: 'img.png',
          mimeType: 'image/png',
          size: 32,
        },
      ],
    })
    drafts.update(termDraft.id, { mode: 'terminal' })
    const detachedTerm = drafts.spawnDetachedAttempt(termDraft.id)!
    drafts.fail(detachedTerm.id, 'Shell not found', true)
    expect(drafts.get(detachedTerm.id)).toBeUndefined()

    // Definitive failure on a detached Terminal with an initial command unhides it so the command is not lost.
    const cmdDraft = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'terminal' })
    drafts.edit(cmdDraft.id, { initialCommand: 'make build' })
    const detachedCmd = drafts.spawnDetachedAttempt(cmdDraft.id)!
    drafts.resetAfterBackgroundLaunch(cmdDraft.id)
    expect(cmdDraft.forms.terminal.initialCommand).toBe('')
    expect(isDraftDirty(cmdDraft)).toBe(false)
    drafts.fail(detachedCmd.id, 'Shell rejected command', true)
    const recoveredCmd = drafts.get(detachedCmd.id)
    expect(recoveredCmd?.hidden).toBe(false)
    expect(recoveredCmd?.forms.terminal.initialCommand).toBe('make build')
    expect(recoveredCmd?.forms.terminal.error).toBe('Shell rejected command')
  })

  it('treats retained Scratch selection as meaningful for label and dirty state', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    drafts.edit(d.id, { workingDir: '/data/scratch/prev-run', directoryChoice: 'retained' })
    expect(draftTabLabel(drafts.get(d.id)!)).toBe('prev-run')
    expect(isDraftDirty(drafts.get(d.id)!)).toBe(true)
  })

  it('defaults fork seeds with parentTabId to top-level placement with Options collapsed', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile-1',
      mode: 'agent',
      forkId: 'agent-1',
      parentTabId: 'agent-1',
    })
    expect(d.sharedParent).toBeUndefined()
    expect(d.forms.agent.parent).toEqual({ placement: 'top-level' })
    expect(d.forms.agent.optionsOpen).toBe(false)
  })

  it('clears dirty when switching from Child tab back to Top-level while keeping lastParentTabId', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    expect(isDraftDirty(d)).toBe(false)

    drafts.editForm(d.id, 'agent', {
      parent: { placement: 'child', status: 'selected', tabId: 'tab-a' },
    })
    expect(isDraftDirty(d)).toBe(true)

    drafts.editForm(d.id, 'agent', {
      parent: { placement: 'top-level', lastParentTabId: 'tab-a' },
    })
    expect(isDraftDirty(d)).toBe(false)
    expect(d.forms.agent.parent).toEqual({ placement: 'top-level', lastParentTabId: 'tab-a' })
  })

  it('clears cached attachment bytes on resetAfterBackgroundLaunch', async () => {
    const { draftAttachmentKey, getAttachments, setAttachments } = await import('~/components/chat/attachments')
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    setAttachments(draftAttachmentKey(d.id), [
      testAttachment({ id: 'a1', filename: 'img.png', mimeType: 'image/png' }),
    ])
    drafts.resetAfterBackgroundLaunch(d.id)
    expect(getAttachments(draftAttachmentKey(d.id))).toEqual([])
  })

  // The launcher selects the only online Worker by itself when the Worker of the tab in front is offline.
  it.each([
    ['an automatic choice of the Worker', false, 1],
    ['a choice of the user', true, 2],
  ])('opens the Computer launcher again after %s', (_name, user, launchers) => {
    const drafts = createDraftTabStore()
    const seed = { workspaceId: 'ws', tileId: 'tile-1', mode: 'computer', workerId: 'offline', workingDir: '/repo' } as const
    const inFront = { type: TabType.AGENT, id: 'in-front', workspaceId: 'ws', tileId: 'tile-1', workerId: 'offline' } as Tab
    const first = drafts.openDraft(seed, [inFront], inFront.id)
    drafts.editForm(first.id, 'computer', { workerId: 'online' }, user)
    drafts.openDraft(seed, [inFront], inFront.id)
    expect(drafts.all()).toHaveLength(launchers)
  })

  it('distinguishes authored content from configuration in hasAuthoredFormContent and labels attachment-only drafts', () => {
    const drafts = createDraftTabStore()
    const d = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    drafts.editForm(d.id, 'agent', {
      workingDir: '/repo',
      directoryChoice: 'selected',
      options: { effort: 'high' },
    })
    drafts.update(d.id, { scratch: true })
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'agent')).toBe(true)
    expect(hasAuthoredFormContent(d.forms, d.origin, 'agent')).toBe(false)

    drafts.editForm(d.id, 'agent', {
      attachments: [
        {
          id: 'a1',
          filename: 'diagram.png',
          mimeType: 'image/png',
          size: 42,
        },
      ],
    })
    expect(hasAuthoredFormContent(d.forms, d.origin, 'agent')).toBe(true)
    expect(draftTabLabel(d)).toBe('diagram.png')

    drafts.editForm(d.id, 'agent', {
      attachments: [
        {
          id: 'a1',
          filename: 'diagram.png',
          mimeType: 'image/png',
          size: 42,
        },
        {
          id: 'a2',
          filename: 'notes.txt',
          mimeType: 'text/plain',
          size: 12,
        },
      ],
    })
    expect(draftTabLabel(d)).toBe('2 attachments')

    drafts.editForm(d.id, 'terminal', { shell: '/bin/zsh' })
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'terminal')).toBe(true)
    expect(hasAuthoredFormContent(d.forms, d.origin, 'terminal')).toBe(false)
    drafts.editForm(d.id, 'terminal', { initialCommand: 'ls -la' })
    expect(hasAuthoredFormContent(d.forms, d.origin, 'terminal')).toBe(true)

    drafts.editForm(d.id, 'browser', { workerId: 'w1', networkWorkerId: 'w2' })
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'browser')).toBe(true)
    expect(hasAuthoredFormContent(d.forms, d.origin, 'browser')).toBe(false)
    drafts.editForm(d.id, 'browser', { url: 'localhost:3000' })
    expect(hasAuthoredFormContent(d.forms, d.origin, 'browser')).toBe(true)

    expect(d.forms.computer.mode).toBeUndefined()
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'computer')).toBe(false)
    drafts.editForm(d.id, 'computer', { mode: ComputerSessionMode.PHYSICAL })
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'computer')).toBe(true)
    drafts.editForm(d.id, 'computer', { mode: ComputerSessionMode.VIRTUAL })
    expect(hasMeaningfulFormContent(d.forms, d.origin, 'computer')).toBe(true)
    expect(hasAuthoredFormContent(d.forms, d.origin, 'computer')).toBe(false)

    // Whitespace-only values and untouched seeded initialCommand do not count as authored.
    const seeded = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile-2',
      mode: 'terminal',
      initialCommand: 'make test',
    })
    drafts.editForm(seeded.id, 'agent', { prompt: '   \n\t  ' })
    drafts.editForm(seeded.id, 'browser', { url: '   ' })
    expect(hasAuthoredFormContent(seeded.forms, seeded.origin, 'agent')).toBe(false)
    expect(hasAuthoredFormContent(seeded.forms, seeded.origin, 'terminal')).toBe(false)
    expect(hasAuthoredFormContent(seeded.forms, seeded.origin, 'browser')).toBe(false)
  })

  it('replaces a draft in place while preserving tile placement and cleaning up old attachments', async () => {
    const { draftAttachmentKey, getAttachments, setAttachments } = await import('~/components/chat/attachments')
    const drafts = createDraftTabStore()
    const current = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' })
    drafts.update(current.id, { leftId: 'tab-left', rightId: 'tab-right', implicit: true })
    setAttachments(draftAttachmentKey(current.id), [
      testAttachment({ id: 'old-att', filename: 'old.png', mimeType: 'image/png' }),
    ])

    const replacement = drafts.openDraft({ workspaceId: 'ws', tileId: 'other-tile', mode: 'agent' }, [], undefined, false)
    drafts.editForm(replacement.id, 'agent', { prompt: 'Restored prompt' })
    const snap = structuredClone(unwrap(replacement))
    drafts.remove(replacement.id)
    setAttachments(draftAttachmentKey(snap.id), [
      testAttachment({ id: 'new-att', filename: 'new.png', mimeType: 'image/png' }),
    ])

    const restored = drafts.replaceDraft(current.id, snap, true)
    expect(restored.id).toBe(snap.id)
    expect(restored.tileId).toBe('tile-1')
    expect(restored.leftId).toBe('tab-left')
    expect(restored.rightId).toBe('tab-right')
    expect(restored.implicit).toBe(false)
    expect(drafts.get(current.id)).toBeUndefined()
    expect(drafts.selected('tile-1')?.id).toBe(snap.id)
    expect(getAttachments(draftAttachmentKey(current.id))).toEqual([])
    expect(getAttachments(draftAttachmentKey(snap.id))).toHaveLength(1)

    // Same-id replacement keeps its attachments, and missing id falls back to restoreDraft.
    const sameId = drafts.replaceDraft(snap.id, snap, true)
    expect(sameId.id).toBe(snap.id)
    expect(getAttachments(draftAttachmentKey(snap.id))).toHaveLength(1)

    const missingSnap = {
      ...snap,
      id: 'missing-replacement',
    }
    const added = drafts.replaceDraft('does-not-exist', missingSnap, false)
    expect(added.id).toBe('missing-replacement')
    expect(drafts.get('missing-replacement')).toBeDefined()
  })

  it('invokes onBeforeSelectDraft synchronously before draft selection mutates', () => {
    const observedBefore: Array<string | undefined> = []
    const drafts = createDraftTabStore({
      onBeforeSelectDraft: () => {
        observedBefore.push(drafts.selected('tile-1')?.id)
      },
    })

    // Opening unselected does not invoke the pre-switch callback.
    const background = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'agent' }, [], undefined, false)
    expect(observedBefore).toEqual([])
    expect(drafts.selected('tile-1')).toBeUndefined()

    // Selecting an unknown draft ID does not invoke the callback.
    drafts.selectDraft('no-such-draft')
    expect(observedBefore).toEqual([])

    // Direct selectDraft invokes callback while previous selection (undefined) is still active.
    drafts.selectDraft(background.id)
    expect(observedBefore).toEqual([undefined])
    expect(drafts.selected('tile-1')?.id).toBe(background.id)

    // Opening a second selected draft invokes callback while `background` is still selected.
    drafts.edit(background.id, { prompt: 'keep me dirty' })
    const second = drafts.openDraft({ workspaceId: 'ws', tileId: 'tile-1', mode: 'terminal' }, [], undefined, true)
    expect(observedBefore).toEqual([undefined, background.id])
    expect(drafts.selected('tile-1')?.id).toBe(second.id)
  })

  it('seeds initialPrompt on newDraft and updates an untouched reused draft in openDraft', () => {
    const drafts = createDraftTabStore()
    const fresh = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile-1',
      mode: 'agent',
      workerId: 'w1',
      workingDir: '/repo',
      initialPrompt: '/review ',
    })
    expect(fresh.forms.agent.prompt).toBe('/review ')

    // Opening on a tile with an untouched empty draft updates its prompt without duplicating.
    const untouched = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile-2',
      mode: 'agent',
      workerId: 'w1',
      workingDir: '/repo',
    })
    expect(untouched.forms.agent.prompt).toBe('')
    const reused = drafts.openDraft({
      workspaceId: 'ws',
      tileId: 'tile-2',
      mode: 'agent',
      workerId: 'w1',
      workingDir: '/repo',
      initialPrompt: '/deploy ',
    })
    expect(reused.id).toBe(untouched.id)
    expect(reused.forms.agent.prompt).toBe('/deploy ')
  })
})
