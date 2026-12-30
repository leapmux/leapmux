import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { setLayoutBridge } from '~/lib/layout'
import { createClosedTabStore } from '~/stores/closedTabs.store'
import { createDraftTabStore, NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { createSectionStore } from '~/stores/section.store'
import { installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createTestTabStores, projectionMemo } from '~/test-support/tabStores'
import { useWorkspaceDraftSweep } from './useWorkspaceDraftSweep'

function setup() {
  return createRoot((dispose) => {
    const harness = installTestLayoutBridge({ workspaceId: 'ws-1', rootTileId: 'tile-1' })
    seedWorkspace(harness, 'ws-2', 'tile-2')
    const stores = createTestTabStores('ws-1')
    const drafts = createDraftTabStore()
    const closedTabs = createClosedTabStore()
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
      titles: {
        sweep: exists => void setTitled(prev => prev.every(exists)
          ? prev
          : prev.filter(exists)),
      },
      sectionStore,
      layoutState: () => harness.speculativeState,
      projection: projectionMemo().projection,
      layoutStore: stores.layoutStore,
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
    return { harness, layout: stores.layoutStore, dispose, drafts, closedTabs, sectionStore, place, dropLayout, addDraft, addClosedTab, setBootstrapped, titled }
  })
}

describe('useWorkspaceDraftSweep', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    setLayoutBridge(null)
  })

  it('does not relocate a draft to a speculative leaf before its split commits', () => {
    const h = setup()
    const id = h.addDraft('ws-1')
    h.layout.splitTile('tile-1', 'horizontal')
    expect(h.drafts.get(id)?.tileId).toBe('tile-1')
    h.harness.ackPending()
    expect(h.drafts.get(id)?.tileId).toBe(h.layout.firstLeafIdFor('ws-1'))
    h.dispose()
  })

  it('keeps the drafts, the closed tabs, and the title of a workspace that another device archives', () => {
    const h = setup()
    const draft = h.addDraft('ws-2')
    h.addClosedTab('ws-2')
    h.place({ 'ws-1': 'live', 'ws-2': 'archive' })
    h.dropLayout('ws-2')
    expect(h.drafts.get(draft)?.forms.agent.prompt).toBe('Draft')
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-2'])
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
    const steps = [() => h.place({ 'ws-1': 'live' }), () => h.dropLayout('ws-2')]
    if (!itemFirst)
      steps.reverse()
    steps[0]!()
    expect(h.drafts.get(draft)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toContain('ws-2')
    expect(h.titled()).toContain('ws-2')
    steps[1]!()
    expect(h.drafts.get(draft)).toBeUndefined()
    expect(h.drafts.get(kept)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-1'])
    expect(h.titled()).toEqual(['ws-1'])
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
    prepare(h)
    h.dropLayout('ws-2')
    expect(h.drafts.get(draft)).toBeDefined()
    expect(h.closedTabs.workspaceIds()).toEqual(['ws-2'])
    expect(h.titled()).toEqual(['ws-1', 'ws-2'])
    h.dispose()
  })
})
