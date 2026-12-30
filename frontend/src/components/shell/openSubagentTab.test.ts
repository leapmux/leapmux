import type { OpenSubagentTabDeps } from './openSubagentTab'
import type { PublishedTab } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerTab } from '~/api/workerRpc'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { PublishedTabSchema, TabInsertion } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { deferred } from '~/test-support/async'
import { openSubagentTab } from './openSubagentTab'

vi.mock('~/api/workerRpc', () => ({
  workerTab: {
    openNativeAgentTab: vi.fn(),
  },
}))

const bridge = vi.hoisted(() => ({
  workspaceId: () => 'workspace',
  steps: () => [],
  awaitPlacement: vi.fn<() => Promise<bigint> | undefined>(),
  latestSeqForTile: () => 0,
  flushThrough: vi.fn(),
}))
vi.mock('~/lib/layout', () => ({ getLayoutBridge: () => bridge }))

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

function harness() {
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
      activeKeyForTile: () => '1:parent',
    },
    metadata: {
      get: vi.fn(),
      patch: vi.fn(),
    },
    revealTab: vi.fn(),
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

  it.each([true, false])('checks the captured native leaf before opening (valid %s)', async (valid) => {
    const { deps, setChild } = harness()
    const proof = deferred<bigint>()
    bridge.awaitPlacement.mockReturnValueOnce(proof.promise)
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    const result = openSubagentTab(deps, row)
    expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
    if (valid) {
      proof.resolve(19n)
      expect(await result).toBe('opened')
      expect(vi.mocked(workerTab.openNativeAgentTab).mock.calls[0]![1].creation?.placement?.expectedLeafRev).toBe(19n)
      setChild(agent('child'))
    }
    else {
      proof.reject(new Error('refused'))
      expect(await result).toBe('error')
      expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
    }
  })

  it('activates a hosted transcript without making a Worker call', async () => {
    const { deps, setChild } = harness()
    setChild(agent('child'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('activated')
    expect(deps.revealTab).toHaveBeenCalledWith(agent('child'))
    expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
  })

  it('reveals an existing transcript in its current workspace', async () => {
    const { deps, setChild } = harness()
    const existing = {
      ...agent('child'),
      workspaceId: 'other',
      tileId: 'other-tile',
    }
    const revealTab = vi.fn()
    setChild(existing)
    await expect(openSubagentTab({ ...deps, revealTab }, row)).resolves.toBe('activated')
    expect(revealTab).toHaveBeenCalledExactlyOnceWith(existing)
    expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
  })

  it('places a nested transcript beside its moved parent using the root Worker', async () => {
    const { deps, setChild } = harness()
    const originalLookup = deps.view.getAgentTab
    deps.view.getAgentTab = id => id === 'root'
      ? {
          ...agent(id),
          workerId: 'root-worker',
          workspaceId: 'original',
          tileId: 'original-tile',
        }
      : originalLookup(id)
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())

    await expect(openSubagentTab(deps, { ...row, rootAgentId: 'root' })).resolves.toBe('opened')
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledWith('root-worker', {
      creation: {
        tabId: 'child',
        placement: {
          workspaceId: 'workspace',
          destination: { case: 'tileId', value: 'tile' },
          insertion: TabInsertion.LAST,
          relativeTabId: '',
          preferRelativeTab: false,
        },
      },
    })
    setChild(agent('child'))
  })

  it('prefers an unpinned native sibling with the same immediate parent', async () => {
    const { deps, setChild } = harness()
    const lookup = deps.view.getAgentTab
    deps.view.getAgentTab = id => id === 'peer' ? { ...agent(id), nativeRootAgentId: 'parent', parentAgentId: 'parent' } : lookup(id)
    deps.selection.activeKeyForTile = () => '1:peer'
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    expect(await openSubagentTab(deps, row)).toBe('opened')
    expect(vi.mocked(workerTab.openNativeAgentTab).mock.calls[0]![1].creation?.placement).toMatchObject({
      insertion: TabInsertion.AFTER,
      relativeTabId: 'peer',
      preferRelativeTab: true,
    })
    setChild(agent('child'))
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
          insertion: TabInsertion.LAST,
          relativeTabId: '',
          preferRelativeTab: false,
        },
      },
    })
    expect(deps.revealTab).not.toHaveBeenCalled()
    confirm(publication())
    await expect(completion).resolves.toBe('opened')
    expect(deps.revealTab).not.toHaveBeenCalled()
    setChild(agent('child'))
    expect(deps.revealTab).toHaveBeenCalledWith(agent('child'))
  })

  it('uses the same authenticated route when reopening a closed transcript', async () => {
    const { deps, setChild } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    await expect(openSubagentTab(deps, row)).resolves.toBe('opened')
    setChild(agent('child'))
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledTimes(1)
    expect(deps.revealTab).toHaveBeenCalledWith(agent('child'))
  })

  it('seeds the title of a subagent that its Worker has not described yet', async () => {
    const { deps, setChild } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    await openSubagentTab(deps, row)
    setChild(agent('child'))
    expect(deps.metadata.patch).toHaveBeenCalledExactlyOnceWith('child', expect.objectContaining({
      title: 'Review',
      parentAgentId: 'parent',
    }))
  })

  it('keeps the state that the Worker sent, such as the title of a renamed subagent', async () => {
    const { deps, setChild } = harness()
    vi.mocked(deps.metadata.get).mockReturnValue({ hydrated: true, title: 'Renamed by the user' })
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())
    await expect(openSubagentTab(deps, row)).resolves.toBe('opened')
    setChild(agent('child'))
    expect(deps.metadata.get).toHaveBeenCalledWith('child')
    expect(deps.metadata.patch).not.toHaveBeenCalled()
  })

  it('uses the hosted root for an unplaced native parent', async () => {
    const { deps, setChild } = harness()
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
    await expect(openSubagentTab(deps, nested)).resolves.toBe('opened')
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledWith('root-worker', {
      creation: {
        tabId: 'child',
        placement: {
          workspaceId: 'workspace',
          destination: { case: 'tileId', value: 'tile' },
          insertion: TabInsertion.LAST,
          relativeTabId: '',
          preferRelativeTab: false,
        },
      },
    })
    setChild(agent('child'))
  })

  it('keeps selection and metadata unchanged and returns error when the Worker refuses placement', async () => {
    const { deps } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockRejectedValue(new Error('The root has retired'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('error')
    expect(deps.revealTab).not.toHaveBeenCalled()
    expect(deps.metadata.patch).not.toHaveBeenCalled()
  })

  it('refuses a publication for another transcript and returns error', async () => {
    const { deps } = harness()
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication('different-child'))
    await expect(openSubagentTab(deps, row)).resolves.toBe('error')
    expect(deps.metadata.patch).not.toHaveBeenCalled()
  })

  it('returns no-tile when neither anchor nor focused tile is projected', async () => {
    const { deps } = harness()
    deps.layoutStore.hasProjectedTile = () => false
    await expect(openSubagentTab(deps, row)).resolves.toBe('no-tile')
    expect(workerTab.openNativeAgentTab).not.toHaveBeenCalled()
  })

  it('opens a subagent tab when its parent lives in a floating window tile', async () => {
    const { deps } = harness()
    deps.layoutStore.hasProjectedTile = () => false
    deps.hasFloatingTile = tileId => tileId === 'tile'
    vi.mocked(workerTab.openNativeAgentTab).mockResolvedValue(publication())

    await expect(openSubagentTab(deps, row)).resolves.toBe('opened')
    expect(workerTab.openNativeAgentTab).toHaveBeenCalledTimes(1)
  })
})
