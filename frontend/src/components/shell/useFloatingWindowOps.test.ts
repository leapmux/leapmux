import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema, LayoutCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { setLayoutBridge } from '~/lib/layout'
import { applyLayoutCommand } from '~/lib/layout/reducer'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import { createLayoutStore } from '~/stores/layout.store'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { useFloatingWindowOps } from './useFloatingWindowOps'
import { useFocusInvariant } from './useFocusInvariant'

afterEach(() => setLayoutBridge(null))

describe('useFloatingWindowOps with draft tabs', () => {
  it.each([
    { result: 'rejected', newerChoice: false, lateCommit: false },
    { result: 'rejected', newerChoice: true, lateCommit: false },
    { result: 'unknown', newerChoice: false, lateCommit: false },
    { result: 'unknown', newerChoice: true, lateCommit: false },
    { result: 'unknown', newerChoice: false, lateCommit: true },
    { result: 'unknown', newerChoice: true, lateCommit: true },
  ] as const)('restores focus after Pop Out is $result with later user focus $newerChoice and a late commit $lateCommit', ({ result, newerChoice, lateCommit }) => createRoot(async (dispose) => {
    try {
      const harness = installTestLayoutBridge({ rootTileId: 'main' })
      const stores = createTestTabStores(harness.workspaceId)
      const source = stores.layoutStore.splitTile('main', 'horizontal')!
      const [first, , newer] = (() => {
        const originalFirst = stores.layoutStore.getAllTileIds()[0]!
        stores.layoutStore.splitTile(originalFirst, 'vertical')
        const [first, newer] = stores.layoutStore.getAllTileIds()
        return [first!, source, newer!]
      })()
      harness.ackPending()
      addTestTab({ type: TabType.AGENT, id: 'a', tileId: source, workerId: 'worker' })
      stores.selection.setActiveById(TabType.AGENT, 'a')
      stores.layoutStore.setFocusedTile(source)
      useFocusInvariant(stores)
      const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
      harness.onCommit = () => reply.promise
      useFloatingWindowOps(stores).handleDetachTab(stores.view.getAgentTab('a')!)
      const window = stores.floatingWindowStore.state.windows[0]!
      expect(stores.layoutStore.state.focusedTileId).toBe(window.layoutRoot.id)
      if (newerChoice && !lateCommit)
        stores.layoutStore.setFocusedTile(newer)
      reply.resolve(result === 'rejected'
        ? { kind: 'rejected', reason: 'The source changed' }
        : { kind: 'unknown', idempotencyKey: 'pop-out' })
      await settle()
      expect(stores.floatingWindowStore.state.windows).toEqual([])
      expect(stores.view.getAgentTab('a')?.tileId).toBe(source)
      expect(first).not.toBe(source)
      expect.soft(stores.layoutStore.state.focusedTileId).toBe(newerChoice && !lateCommit ? newer : source)
      if (lateCommit) {
        if (newerChoice)
          stores.layoutStore.setFocusedTile(newer)
        harness.applyRemoteCommand(harness.submittedCommands.at(-1)!)
        await settle()
        expect(stores.view.getAgentTab('a')?.tileId).toBe(window.layoutRoot.id)
        expect(stores.layoutStore.state.focusedTileId).toBe(newerChoice ? newer : window.layoutRoot.id)
      }
    }
    finally {
      dispose()
    }
  }))

  it('leaves no empty window if the source changed tiles before Pop Out', () => createRoot((dispose) => {
    const harness = installTestLayoutBridge({ rootTileId: 'main' })
    const stores = createTestTabStores(harness.workspaceId)
    addTestTab({ type: TabType.AGENT, id: 'a', tileId: 'main', position: 'n', workerId: 'worker' })
    const before = harness.confirmedState
    useFloatingWindowOps(stores).handleDetachTab(stores.view.getAgentTab('a')!)
    expect(harness.submittedCommands).toHaveLength(1)
    expect(harness.submittedCommands[0]?.kind).toMatchObject({ case: 'addFloatingWindow', value: { popOut: { initialTab: { tabId: 'a' }, sourceTileId: 'main' } } })
    const changed = applyLayoutCommand(before, create(LayoutCommandSchema, { kind: {
      case: 'splitTile',
      value: { tileId: 'main', direction: SplitDirection.HORIZONTAL, childAId: 'left', childBId: 'right', ratios: [0.5, 0.5] },
    } }))!
    expect(changed.tabs.a?.tileId).toBe('left')
    const result = harness.submittedCommands.reduce((state, command) => applyLayoutCommand(state, command)!, changed)
    expect(result.floatingWindows).toEqual({})
    expect(result).toBe(changed)
    dispose()
  }))

  it.each([true, false])('protects the promoted sibling draft during Pop Out (accepted %s)', accepted => createRoot(async (dispose) => {
    const harness = installTestLayoutBridge({ rootTileId: 'main' })
    const stores = createTestTabStores(harness.workspaceId)
    const drafts = createDraftTabStore({ placement: stores.layoutStore.placement })
    const floatingWindowStore = createFloatingWindowStore({ placement: stores.layoutStore.placement, drafts, getWorkspaceId: () => harness.workspaceId, projection: stores.projection })
    const right = stores.layoutStore.splitTile('main', 'horizontal')!
    const left = stores.layoutStore.getAllTileIds().find(id => id !== right)!
    harness.ackPending()
    addTestTab({ id: 'a', tileId: left, type: TabType.AGENT, workerId: 'worker' })
    const draft = drafts.openDraft({ workspaceId: harness.workspaceId, tileId: right })
    drafts.edit(draft.id, { prompt: 'keep' })
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    harness.onCommit = () => reply.promise
    useFloatingWindowOps({ ...stores, drafts, floatingWindowStore }).handleDetachTab(stores.view.getAgentTab('a')!)
    expect(drafts.selected('main')).toBe(draft)
    expect(draft.tileId).toBe(right)
    expect(harness.pendingCommands).toHaveLength(1)
    const predicted = harness.bridge.steps()[0]!.effect!
    drafts.edit(draft.id, { prompt: 'edited' })
    if (accepted)
      harness.ackPending()
    reply.resolve(accepted
      ? { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 3n, effects: predicted }) }
      : { kind: 'rejected', reason: 'changed' })
    await Promise.resolve()
    expect(draft.tileId).toBe(accepted ? 'main' : right)
    expect(draft.forms.agent.prompt).toBe('edited')
    expect(floatingWindowStore.state.windows).toHaveLength(Number(accepted))
    dispose()
  }))

  it('keeps a sibling draft on its leaf when a peer arrival cancels the predicted promotion', () => createRoot(async (dispose) => {
    const harness = installTestLayoutBridge({ rootTileId: 'main' })
    const stores = createTestTabStores(harness.workspaceId)
    const drafts = createDraftTabStore({ placement: stores.layoutStore.placement })
    const floatingWindowStore = createFloatingWindowStore({ placement: stores.layoutStore.placement, drafts, getWorkspaceId: () => harness.workspaceId, projection: stores.projection })
    const right = stores.layoutStore.splitTile('main', 'horizontal')!
    const left = stores.layoutStore.getAllTileIds().find(id => id !== right)!
    harness.ackPending()
    addTestTab({ id: 'a', tileId: left, type: TabType.AGENT, workerId: 'worker' })
    const draft = drafts.openDraft({ workspaceId: harness.workspaceId, tileId: right })
    const reply = deferred<import('~/lib/layout').LayoutCommandOutcome>()
    harness.onCommit = () => reply.promise
    useFloatingWindowOps({ ...stores, drafts, floatingWindowStore }).handleDetachTab(stores.view.getAgentTab('a')!)
    expect(drafts.selected('main')).toBe(draft)
    addTestTab({ id: 'arrival', tileId: left, type: TabType.TERMINAL, workerId: 'worker' })
    const revised = harness.bridge.steps()[0]!.effect!
    expect(revised.promotions).toEqual([])
    expect(drafts.selected(right)).toBe(draft)
    drafts.edit(draft.id, { prompt: 'still here' })
    harness.ackPending()
    expect(drafts.selected(right)).toBe(draft)
    reply.resolve({ kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 4n, effects: revised }) })
    await Promise.resolve()
    expect(draft.tileId).toBe(right)
    expect(draft.forms.agent.prompt).toBe('still here')
    dispose()
  }))

  it('does not detach a hidden real tab when a draft tab covers the focused tile', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore({ placement: layoutStore.placement })
      const floatingWindowStore = createFloatingWindowStore({
        placement: layoutStore.placement,
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      addTestTab({
        type: TabType.AGENT,
        id: 'bg-agent',
        tileId: 'root-leaf',
        position: 'a',
        workerId: 'w-1',
      })
      selection.setActiveById(TabType.AGENT, 'bg-agent')
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: 'root-leaf' }, view.forTile('root-leaf'))
      drafts.selectDraft(draft.id)
      layoutStore.setFocusedTile('root-leaf')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleToggleFloatingTab()

      expect(floatingWindowStore.state.windows).toHaveLength(0)
      expect(view.getAgentTab('bg-agent')?.tileId).toBe('root-leaf')
      dispose()
    })
  })

  it('keeps the source tile open when detaching its last real tab leaves a live draft behind', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore({ placement: layoutStore.placement })
      const floatingWindowStore = createFloatingWindowStore({
        placement: layoutStore.placement,
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      const rightTile = layoutStore.splitTile('root-leaf', 'horizontal')!
      const leftTile = layoutStore.getAllTileIds().find(id => id !== rightTile)!
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: leftTile,
        position: 'a',
        workerId: 'w-1',
      })
      drafts.openDraft({ workspaceId: 'ws-test', tileId: leftTile }, view.forTile(leftTile))
      selection.setActiveById(TabType.AGENT, 'a1')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleDetachTab(view.getAgentTab('a1')!)

      expect(layoutStore.getAllTileIds()).toContain(leftTile)
      dispose()
    })
  })

  it('keeps a single-tile floating window open when removing its last real tab leaves a live draft behind', async () => {
    await createRoot(async (dispose) => {
      installTestLayoutBridge({ rootTileId: 'root-leaf' })
      const { view, selection, layoutStore, projection } = createTestTabStores('ws-test')
      const drafts = createDraftTabStore({ placement: layoutStore.placement })
      const floatingWindowStore = createFloatingWindowStore({
        placement: layoutStore.placement,
        drafts,
        getWorkspaceId: () => 'ws-test',
        projection,
      })

      const win = floatingWindowStore.addWindow()!
      addTestTab({
        type: TabType.AGENT,
        id: 'fw-tab',
        tileId: win.tileId,
        position: 'a',
        workerId: 'w-1',
      })
      const draft = drafts.openDraft({ workspaceId: 'ws-test', tileId: win.tileId }, view.forTile(win.tileId))
      selection.setActiveById(TabType.AGENT, 'fw-tab')

      const ops = useFloatingWindowOps({
        layoutStore,
        floatingWindowStore,
        view,
        selection,
        drafts,
      })
      ops.handleAttachTab(view.getAgentTab('fw-tab')!)

      // Direct check on removeIfEmpty: returns false while the live draft remains, true after it closes.
      const removedTiles: string[] = []
      expect(await floatingWindowStore.removeIfEmpty(win.windowId, 'ws-test', win.tileId, view.forTile, id => removedTiles.push(id))).toBe(false)
      expect(removedTiles).toEqual([])
      expect(floatingWindowStore.getWindow(win.windowId)).toBeDefined()

      drafts.closeDraft(draft.id, view.forTile(win.tileId), () => {})
      expect(await floatingWindowStore.removeIfEmpty(win.windowId, 'ws-test', win.tileId, view.forTile, id => removedTiles.push(id))).toBe(true)
      expect(removedTiles).toEqual([win.tileId])
      dispose()
    })
  })

  it('triggers layoutStore onBeforeFocusChange before switching focus when activating a floating window', () => {
    createRoot((dispose) => {
      try {
        const harness = installTestLayoutBridge({ rootTileId: 'main' })
        const stores = createTestTabStores(harness.workspaceId)
        const observedFocusedTileDuringHook: Array<string | null> = []
        let layoutStore!: ReturnType<typeof createLayoutStore>
        const onBeforeFocusChange = vi.fn(() => {
          observedFocusedTileDuringHook.push(layoutStore.focusedTileId())
        })
        layoutStore = createLayoutStore({
          getWorkspaceId: () => harness.workspaceId,
          projection: stores.projection,
          onBeforeFocusChange,
        })
        const mainTileId = layoutStore.focusedTileId()!
        const win = stores.floatingWindowStore.addWindow()!
        layoutStore.setFocusedTile(mainTileId)
        onBeforeFocusChange.mockClear()
        observedFocusedTileDuringHook.length = 0

        const ops = useFloatingWindowOps({
          ...stores,
          layoutStore,
        })

        ops.handleActivateFloatingWindow(win.windowId)
        expect(onBeforeFocusChange).toHaveBeenCalledTimes(1)
        expect(observedFocusedTileDuringHook).toEqual([mainTileId])
        expect(layoutStore.focusedTileId()).toBe(win.tileId)

        // Activating an already-focused floating window does not re-capture departing state.
        ops.handleActivateFloatingWindow(win.windowId)
        expect(onBeforeFocusChange).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })
})
