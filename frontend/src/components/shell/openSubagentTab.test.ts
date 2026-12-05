import type { OpenSubagentTabDeps } from './openSubagentTab'
import type { PublishedTab } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerTab } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { PublishedTabSchema, TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { openSubagentTab } from './openSubagentTab'

vi.mock('~/api/workerRpc', () => ({
  workerTab: {
    openNativeAgentTab: vi.fn(),
  },
}))

vi.mock('~/lib/crdt/bridge', () => ({
  getCRDTBridge: () => ({
    workspaceId: () => 'workspace',
  }),
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

function agent(id: string): AgentTab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId: 'workspace',
    tileId: 'tile',
    workerId: 'worker',
  }
}

function harness(tombstoned = false) {
  const [child, setChild] = createSignal<AgentTab>()
  const deps: OpenSubagentTabDeps = {
    view: {
      getAgentTab: (id: string) => id === 'parent'
        ? agent('parent')
        : child(),
    } as OpenSubagentTabDeps['view'],
    layoutStore: {
      focusedTileId: () => 'tile',
      hasProjectedTile: () => true,
    } as OpenSubagentTabDeps['layoutStore'],
    selection: {
      setActiveById: vi.fn(),
      activeKeyForTile: () => '1:parent',
    } as unknown as OpenSubagentTabDeps['selection'],
    metadata: {
      patch: vi.fn(),
    } as unknown as OpenSubagentTabDeps['metadata'],
    speculativeTabs: () => tombstoned
      ? {
          child: { tombstoneAt: {} },
        }
      : {},
    focusTileId: vi.fn(),
  }
  return { deps, setChild }
}

function publication(id = 'child'): PublishedTab {
  return create(PublishedTabSchema, {
    tab: { tabType: TabType.AGENT, tabId: id },
    workspaceId: 'workspace',
    tileId: 'tile',
    position: 'n',
  })
}

const row = { childAgentId: 'child', parentAgentId: 'parent', title: 'Review' }

describe('openSubagentTab', () => {
  beforeEach(() => {
    vi.mocked(workerTab.openNativeAgentTab).mockReset()
  })

  it('activates a hosted transcript without making a Worker call', async () => {
    const { deps, setChild } = harness()
    setChild(agent('child'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('activated')
    expect(deps.selection.setActiveById).toHaveBeenCalledWith(TabType.AGENT, 'child')
    expect(deps.focusTileId).toHaveBeenCalledWith('tile')
    expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
  })

  it('waits for authenticated placement and the canonical tab before selecting it', async () => {
    const { deps, setChild } = harness()
    let confirm!: (tab: PublishedTab) => void
    const held = new Promise<PublishedTab>(resolve => confirm = resolve)
    vi.mocked(workerTab.openNativeAgentTab).mockReturnValue(held)
    const completion = openSubagentTab(deps, row)
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledWith('worker', {
      creation: {
        tabId: 'child',
        placement: {
          workspaceId: 'workspace',
          destination: { case: 'tileId', value: 'tile' },
          insertion: TabInsertion.AFTER,
          relativeTabId: 'parent',
        },
      },
    })
    expect(deps.selection.setActiveById).not.toHaveBeenCalled()
    confirm(publication())
    await expect(completion).resolves.toBe('opened')
    expect(deps.selection.setActiveById).not.toHaveBeenCalled()
    setChild(agent('child'))
    expect(deps.selection.setActiveById).toHaveBeenCalledWith(TabType.AGENT, 'child')
    expect(deps.focusTileId).toHaveBeenCalledWith('tile')
  })

  it('uses the same authenticated route when reopening a closed transcript', async () => {
    const { deps, setChild } = harness(true)
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    await expect(openSubagentTab(deps, row)).resolves.toBe('revived')
    setChild(agent('child'))
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledTimes(1)
    expect(deps.focusTileId).toHaveBeenCalledWith('tile')
  })

  it.each([false, true])('uses the hosted root for an unplaced native parent (revive %s)', async (revive) => {
    const { deps, setChild } = harness(revive)
    const originalLookup = deps.view.getAgentTab
    const liveChild = () => originalLookup('child')
    deps.view.getAgentTab = id => id === 'root'
      ? {
          ...agent('root'),
          workerId: 'root-worker',
        }
      : id === 'child'
        ? liveChild()
        : id === 'unplaced'
          ? {
              ...agent(id),
              tileId: '',
            }
          : undefined
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    const nested = { ...row, rootAgentId: 'root', parentAgentId: 'unplaced' }
    await expect(openSubagentTab(deps, nested)).resolves.toBe(revive ? 'revived' : 'opened')
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledWith('root-worker', {
      creation: {
        tabId: 'child',
        placement: {
          workspaceId: 'workspace',
          destination: { case: 'tileId', value: 'tile' },
          insertion: TabInsertion.AFTER,
          relativeTabId: 'root',
        },
      },
    })
    setChild(agent('child'))
  })

  it('keeps selection and metadata unchanged when the Worker refuses placement', async () => {
    const { deps } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockRejectedValue(new Error('The root has retired'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('no-tile')
    expect(deps.selection.setActiveById).not.toHaveBeenCalled()
    expect(deps.metadata.patch).not.toHaveBeenCalled()
    expect(deps.focusTileId).not.toHaveBeenCalled()
  })

  it('refuses a publication for another transcript', async () => {
    const { deps } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication('different-child'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('no-tile')
    expect(deps.metadata.patch).not.toHaveBeenCalled()
  })
})
