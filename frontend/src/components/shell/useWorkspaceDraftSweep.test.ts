import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema, LayoutCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { projectLayoutCommand, setLayoutBridge } from '~/lib/layout'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { createDraftTabStore, NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { createLayoutStore } from '~/stores/layout.store'
import { submitLayout } from '~/stores/layoutOps'
import { createSectionStore } from '~/stores/section.store'
import { buildCloseTileCommand } from '~/stores/tileOps'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { selectionSource, sideChatsFixture } from '~/test-support/sideChats'
import { createTestTabStores, projectionMemo } from '~/test-support/tabStores'
import { useWorkspaceDraftSweep } from './useWorkspaceDraftSweep'

function setup() {
  return createRoot((dispose) => {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-1', rootTileId: 'tile-1' })
    seedWorkspace(harness, 'ws-2', 'tile-2')
    const stores = createTestTabStores('ws-1')
    const drafts = createDraftTabStore({ placement: stores.layoutStore.placement })
    const layout = createLayoutStore({ placement: stores.layoutStore.placement, getWorkspaceId: () => 'ws-1', projection: stores.projection, drafts })
    const closedTabs = createClosedTabStore()
    const sideChats = sideChatsFixture()
    const sectionStore = createSectionStore()
    sectionStore.setSections([
      create(SectionSchema, { id: 'live', sectionType: SectionType.WORKSPACES_IN_PROGRESS }),
      create(SectionSchema, { id: 'archive', sectionType: SectionType.WORKSPACES_ARCHIVED }),
    ])
    const place = (placed: Record<string, 'live' | 'archive'>) => sectionStore.setItems(
      Object.entries(placed).map(([workspaceId, sectionId]) => create(SectionItemSchema, { workspaceId, sectionId, position: 'n' })),
    )
    place({ 'ws-1': 'live', 'ws-2': 'live' })
    sectionStore.markLoaded()
    const [isBootstrapped, setBootstrapped] = createSignal(true)
    /** The workspaces whose title the browser has. */
    const [titled, setTitled] = createSignal(['ws-1', 'ws-2'])
    useWorkspaceDraftSweep({
      drafts,
      closedTabs,
      sideChats: sideChats.store,
      titles: {
        sweep: exists => void setTitled(prev => prev.every(exists)
          ? prev
          : prev.filter(exists)),
      },
      sectionStore,
      layoutState: () => harness.speculativeState,
      projection: projectionMemo().projection,
      layoutStore: layout,
      floatingWindowStore: stores.floatingWindowStore,
      isBootstrapped,
    })
    /** The Hub pushes no layout for the workspace any more. */
    const dropLayout = (workspaceId: string) => harness.mutateConfirmed((state) => {
      const { [workspaceId]: _dropped, ...workspaces } = state.workspaces
      return { ...state, workspaces }
    })
    const addDraft = (workspaceId: string) => {
      const draft = drafts.openDraft({ workspaceId, tileId: workspaceId === 'ws-1' ? 'tile-1' : 'tile-2', mode: 'agent' })
      drafts.editForm(draft.id, 'agent', { prompt: 'Draft' })
      return draft.id
    }
    const addClosedTab = (workspaceId: string) => closedTabs.pushBack({ id: workspaceId, workspaceId, closedAt: 1, label: 'Closed', items: [{
      kind: 'agent',
      originalTabId: `closed-${workspaceId}`,
      label: 'Closed',
      workerId: 'w1',
      workingDir: '/repo',
      agentProvider: AgentProvider.CLAUDE_CODE,
      title: 'Closed',
    }] })
    const addSideChat = (workspaceId: string) => {
      sideChats.setWorkspaceId(workspaceId)
      return sideChats.store.open({ source: selectionSource, placement: { kind: 'code' } })
    }
    const end = () => {
      dispose()
      sideChats.dispose()
    }
    return { harness, layout, dispose: end, drafts, closedTabs, sideChats: sideChats.store, sectionStore, place, dropLayout, addDraft, addClosedTab, addSideChat, setBootstrapped, titled }
  })
}

describe('useWorkspaceDraftSweep', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    setLayoutBridge(null)
  })

  it.each(['committed', 'rejected'] as const)('keeps focus and draft placement through early promotion delivery and a %s receipt', async (kind) => {
    const h = setup()
    try {
      const parent = h.layout.splitTile('tile-1', 'horizontal')!
      const surviving = h.layout.splitTile(parent, 'horizontal')!
      const [first, closing] = h.layout.getAllTileIds()
      const draft = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: surviving })
      h.layout.setFocusedTile(surviving)
      const promoted = new Map<string, string>()
      const command = buildCloseTileCommand(h.harness.speculativeState, closing!, {
        promoted,
        expectedWorkspaceId: 'ws-1',
        close: { enforceExpectedPhysicalTabs: true },
      })
      const { effects } = projectLayoutCommand(h.harness.confirmedState, command)
      const value = create(LayoutCommandCommittedSchema, { rev: 4n, effects })
      const reply = deferred<{ kind: 'committed', value: typeof value } | { kind: 'rejected', reason: Error }>()
      h.harness.onCommit = () => reply.promise
      submitLayout(h.harness.bridge, command, h.layout.placement, promoted, { drafts: h.drafts })
      expect.soft(h.layout.focusedTileId()).toBe(parent)
      expect(h.layout.state.focusedTileId).toBe(surviving)
      h.harness.ackPending()
      h.drafts.edit(draft.id, { prompt: 'Edited while the receipt is held' })
      expect(draft.tileId).toBe(surviving)
      expect(h.drafts.selected(parent)?.id).toBe(draft.id)
      reply.resolve(kind === 'committed'
        ? { kind, value }
        : { kind, reason: new Error('A peer completed the promotion instead') })
      await settle()
      expect(draft.tileId).toBe(kind === 'committed' ? parent : first)
      expect(draft.forms.agent.prompt).toBe('Edited while the receipt is held')
      expect(Boolean(draft.review)).toBe(kind === 'rejected')
      h.harness.applyRemoteCommand(buildCloseTileCommand(h.harness.speculativeState, draft.tileId, { expectedWorkspaceId: 'ws-1' }))
      expect(draft.tileId).toBe('tile-1')
      expect(draft.review).toContain('Review this destination')
    }
    finally {
      h.dispose()
    }
  })

  it('keeps the draft binding while a peer splits its source before a pending promotion settles', async () => {
    const h = setup()
    try {
      const parent = h.layout.splitTile('tile-1', 'horizontal')!
      const surviving = h.layout.splitTile(parent, 'horizontal')!
      const [, closing] = h.layout.getAllTileIds()
      addTestTab({ id: 'neighbor', type: TabType.AGENT, tileId: surviving, workerId: 'worker' })
      const neighbor = { id: 'neighbor', type: TabType.AGENT as const, workspaceId: 'ws-1', workerId: 'worker' }
      const draft = h.drafts.openDraft({ workspaceId: 'ws-1', tileId: surviving }, [neighbor], neighbor.id)
      h.drafts.edit(draft.id, { prompt: 'Keep the original tile until settlement' })
      h.layout.setFocusedTile(surviving)
      const reply = deferred<{ kind: 'rejected', reason: Error }>()
      h.harness.onCommit = () => reply.promise
      const promoted = new Map<string, string>()
      submitLayout(h.harness.bridge, buildCloseTileCommand(h.harness.speculativeState, closing!, {
        promoted,
        expectedWorkspaceId: 'ws-1',
        close: { enforceExpectedPhysicalTabs: true },
      }), h.layout.placement, promoted, { drafts: h.drafts })
      expect(h.drafts.selected(parent)?.id).toBe(draft.id)
      h.harness.applyRemoteCommand(create(LayoutCommandSchema, {
        kind: {
          case: 'splitTile',
          value: {
            tileId: surviving,
            childAId: 'surviving-first',
            childBId: 'surviving-second',
            direction: SplitDirection.VERTICAL,
            ratios: [0.5, 0.5],
          },
        },
      }))
      expect(h.harness.bridge.steps()[0]?.effect?.promotions ?? []).toEqual([])
      expect.soft(draft.tileId).toBe(surviving)
      expect.soft(h.drafts.selected('surviving-first')?.id).toBe(draft.id)
      expect(h.layout.focusedTileId()).toBe('surviving-first')
      h.drafts.edit(draft.id, { prompt: 'New text after the peer split' })
      reply.resolve({ kind: 'rejected', reason: new Error('The peer changed the source') })
      await settle()
      expect(draft.tileId).toBe('surviving-first')
      expect(draft.forms.agent.prompt).toBe('New text after the peer split')
      expect(draft.review).toContain('Review this destination')
    }
    finally {
      h.dispose()
    }
  })

  it('keeps the drafts, the closed tabs, the side chats, and the title of a workspace that another device archives', () => {
    const h = setup()
    const draft = h.addDraft('ws-2')
    h.addSideChat('ws-2')
    h.addClosedTab('ws-2')
    h.place({ 'ws-1': 'live', 'ws-2': 'archive' })
    h.dropLayout('ws-2')
    expect(h.drafts.get(draft)?.forms.agent.prompt).toBe('Draft')
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-2'])
    expect(h.sideChats.cardWorkspaceIds()).toEqual(['ws-2'])
    expect(h.titled()).toEqual(['ws-1', 'ws-2'])
    h.dispose()
  })

  it.each([
    ['the section item ends first', true],
    ['the layout ends first', false],
  ])('deletes them when another device deletes the workspace, and %s', (_label, itemFirst) => {
    const h = setup()
    const draft = h.addDraft('ws-2')
    const kept = h.addDraft('ws-1')
    h.addClosedTab('ws-2')
    h.addClosedTab('ws-1')
    h.addSideChat('ws-2')
    h.addSideChat('ws-1')
    const steps = [() => h.place({ 'ws-1': 'live' }), () => h.dropLayout('ws-2')]
    if (!itemFirst)
      steps.reverse()
    steps[0]!()
    expect(h.drafts.get(draft)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toContain('ws-2')
    expect(h.sideChats.cardWorkspaceIds()).toContain('ws-2')
    expect(h.titled()).toContain('ws-2')
    steps[1]!()
    expect(h.drafts.get(draft)).toBeUndefined()
    expect(h.drafts.get(kept)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-1'])
    expect(h.sideChats.cardWorkspaceIds()).toEqual(['ws-1'])
    expect(h.titled()).toEqual(['ws-1'])
    h.dispose()
  })

  it('closes the side chats of a deleted workspace without a closed tab', () => {
    const h = setup()
    const chat = h.addSideChat('ws-2')
    h.place({ 'ws-1': 'live' })
    h.dropLayout('ws-2')
    expect(h.sideChats.get(chat)).toBeUndefined()
    h.dispose()
  })

  it('keeps the draft of a launch whose new workspace has no layout yet', () => {
    const h = setup()
    const draft = h.drafts.openDraft({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID, mode: 'agent' })
    h.drafts.update(draft.id, { pendingWorkspaceId: 'ws-new', phase: 'sending' })
    h.place({ 'ws-1': 'live', 'ws-2': 'live', 'ws-new': 'live' })
    expect(h.drafts.get(draft.id)).toBeDefined()
    h.dispose()
  })

  it.each([
    ['before the sections loaded', (h: ReturnType<typeof setup>) => h.sectionStore.reset()],
    ['after a failed load of the sections', (h: ReturnType<typeof setup>) => {
      h.sectionStore.setError('unavailable')
      h.place({})
    }],
    ['before the bootstrap', (h: ReturnType<typeof setup>) => {
      h.setBootstrapped(false)
      h.place({ 'ws-1': 'live' })
    }],
  ])('deletes nothing %s', (_label, prepare) => {
    const h = setup()
    const draft = h.addDraft('ws-2')
    h.addClosedTab('ws-2')
    h.addSideChat('ws-2')
    prepare(h)
    h.dropLayout('ws-2')
    expect(h.drafts.get(draft)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-2'])
    expect(h.sideChats.cardWorkspaceIds()).toEqual(['ws-2'])
    expect(h.titled()).toEqual(['ws-1', 'ws-2'])
    h.dispose()
  })
})
