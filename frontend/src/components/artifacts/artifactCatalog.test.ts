import type { ArtifactTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { batch, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactListScope,
  ArtifactSummarySchema,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { tabKey } from '~/stores/tab.helpers'
import { deferred, inRoot, settle } from '~/test-support/async'
import {
  artifactEntryKey,
  compareIsoTimestamps,
  createArtifactCatalogController,
  createOpenArtifactTabsIndex,
  createWorkspaceArtifactsPresence,
  createWorkspaceArtifactWorkers,
  fetchArtifactCatalogPage,
  hideCatalogArtifacts,
  openArtifactBadgeLabel,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'

function makeSummary(id: string, title: string, createdAt = '2026-01-01T00:00:00Z') {
  return create(ArtifactSummarySchema, {
    latest: {
      revision: {
        ref: { artifactId: id, revisionId: `${id}-r1` },
        title,
        kind: ArtifactKind.MARKDOWN,
        ordinal: 1n,
        createdAt,
      },
      source: {
        reference: { case: 'library', value: true },
      },
    },
    revisionCount: 1n,
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('artifactCatalog', () => {
  const members = [
    { workerId: 'A' },
    { workerId: 'B' },
  ]
  const page = (ids: string[], nextCursor = '') => create(ListArtifactsResponseSchema, {
    artifacts: ids.map(id => makeSummary(id, id)),
    nextCursor,
  })
  it('reconciles only the invalidated prefix through the old boundary with fresh cursors', () => inRoot(async () => {
    let rows = ['h', 'g', 'f', 'e', 'd', 'c', 'b', 'a']
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (worker, req) => {
      if (worker === 'B')
        return page(['h'])
      const start = Number(req.cursor || '0')
      const end = start + Math.min(req.limit!, 2)
      return page(rows.slice(start, end), end < rows.length
        ? String(end)
        : '')
    })
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => members,
      loadErrorMessage: 'failed',
    })
    await settle()
    await ctrl.loadMore()
    expect(ctrl.entries()).toHaveLength(5)
    const old = ctrl.entries().find(item => item.workerId === 'B')
    list.mockClear()
    rows = [
      'z',
      'y',
      'b',
      'h',
      'g',
      'f',
      'e',
      'd',
      'c',
      'a',
    ]
    invalidateArtifactHistory('A')
    await settle()
    expect(ctrl.entries()).toHaveLength(8)
    expect(ctrl.entries()).toContain(old)
    expect(list.mock.calls.every(([id]) => id === 'A')).toBe(true)
    expect(list.mock.calls.at(-1)?.[1].limit).toBe(1)
    await ctrl.loadMore()
    expect(list.mock.calls.at(-1)?.[1].cursor).toBe('7')
    expect(ctrl.entries()).toHaveLength(10)
    list.mockResolvedValueOnce(page(['z'], '1')).mockResolvedValueOnce(page(['y'], '1'))
    invalidateArtifactHistory('A')
    await settle()
    expect(ctrl.partialError()).toContain('A')
    expect(ctrl.entries()).toHaveLength(10)
    expect(ctrl.hasMore()).toBe(true)
  }))

  it('rejects a new cursor with no new families and keeps the last usable continuation', () => inRoot(async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(page(['d'], 'initial'))
      .mockResolvedValueOnce(page(['c'], 'older'))
      .mockResolvedValueOnce(page(['e'], 'fresh'))
      .mockResolvedValueOnce(page(['e'], 'another'))
      .mockResolvedValueOnce(page(['b']))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [members[0]!],
      loadErrorMessage: 'failed',
    })
    const titles = () => ctrl.entries().map(entry => entry.summary.latest?.revision?.title)
    await settle()
    await ctrl.loadMore()
    expect(titles()).toEqual(['d', 'c'])

    ctrl.triggerRefresh()
    await settle()
    expect(list).toHaveBeenCalledTimes(4)
    expect(ctrl.partialError()).toContain('A')
    expect(titles()).toEqual(['d', 'c'])
    await ctrl.loadMore()
    expect(list.mock.calls.at(-1)?.[1].cursor).toBe('older')
    expect(titles()).toEqual(['d', 'c', 'b'])
    expect(ctrl.hasMore()).toBe(false)
  }))

  it('keeps a selected offline member until removal and recovers its depth without a stale cursor', () => inRoot(async () => {
    const [offline, setOffline] = createSignal(false)
    const [removed, remove] = createSignal(false)
    const workers = () => removed()
      ? [members[1]!]
      : [
          {
            workerId: 'A',
            offline: offline(),
          },
          members[1]!,
        ]
    let cursor = 'initial'
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id, req) => {
      if (id === 'B')
        return page(['B'])
      if (!req.cursor)
        return page(['d'], cursor)
      if (req.cursor !== cursor)
        throw new Error('The cursor belongs to an earlier query.')
      return page(['c'])
    })
    const ctrl = createArtifactCatalogController({
      workers,
      workspaceId: () => 'ws',
      loadErrorMessage: 'failed',
    })
    await settle()
    ctrl.setWorkerFilter('A')
    await settle()
    await ctrl.loadMore()
    list.mockClear()
    setOffline(true)
    await settle()
    expect(ctrl.entries()).toEqual([])
    expect(ctrl.workerFilter()).toBe('A')
    expect(list).not.toHaveBeenCalled()
    cursor = 'reconnected'
    setOffline(false)
    await settle()
    expect(ctrl.entries()).toHaveLength(2)
    expect(list.mock.calls.map(([id, q]) => [id, q.cursor])).toEqual([
      ['A', ''],
      ['A', 'reconnected'],
    ])
    remove(true)
    await settle()
    expect(ctrl.workerFilter()).toBe('')
    remove(false)
    await settle()
    expect(ctrl.workerFilter()).toBe('')
  }))

  it('retains successful pages on transport loss but clears denied access before siblings settle', () => inRoot(async () => {
    const held = deferred<ReturnType<typeof page>>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => page([id], 'more'))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => members,
      loadErrorMessage: 'failed',
    })
    await settle()
    list.mockRejectedValueOnce(new Error('offline'))
    invalidateArtifactHistory('A')
    await settle()
    expect(ctrl.entries()).toHaveLength(2)
    expect(ctrl.partialError()).toContain('A')
    list.mockImplementation(async (id) => {
      if (id === 'A')
        throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
      return held.promise
    })
    ctrl.triggerRefresh()
    await settle()
    expect(ctrl.entries().map(entry => entry.workerId)).toEqual(['B'])
    expect(ctrl.loading()).toBe(true)
    held.resolve(page(['B']))
    await settle()
    expect(ctrl.hasMore()).toBe(false)
  }))

  it('retains scoped presence across an outage and unverified expansion only while the positive scope survives', () => inRoot(async () => {
    const [dirs, change] = createSignal(['/repo'])
    const [offline, disconnect] = createSignal(false)
    const [other, keep] = createSignal(true)
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => page(id === 'A'
      ? ['item']
      : []))
    const present = createWorkspaceArtifactsPresence({
      workspaceId: () => 'ws',
      openArtifacts: () => new Map(),
      workers: () => [
        {
          workerId: 'A',
          workingDirs: dirs(),
          offline: offline(),
        },
        ...(other()
          ? [
              {
                workerId: 'B',
                workingDirs: ['/B'],
              },
            ]
          : []),
      ],
    })
    await settle()
    expect(present()).toBe(true)
    list.mockClear()
    disconnect(true)
    await settle()
    expect(present()).toBe(true)
    keep(false)
    change(['/repo', '/other'])
    expect(present()).toBe(true)
    change(['/repo'])
    expect(present()).toBe(true)
    expect(list.mock.calls.some(([id]) => id === 'A')).toBe(false)
    change(['/other'])
    expect(present()).toBe(false)
  }))

  it('coalesces invalidations during append and retains the depth on return', () => inRoot(async () => {
    const [visible, show] = createSignal(true)
    const second = deferred<ReturnType<typeof page>>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(page(['z'], 'older')).mockReturnValueOnce(second.promise).mockResolvedValue(page(['z', 'y']))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [members[0]!],
      visible,
      loadErrorMessage: 'failed',
    })
    await settle()
    const loading = ctrl.loadMore()
    invalidateArtifactHistory('A')
    await settle()
    invalidateArtifactHistory('A')
    await settle()
    expect(list).toHaveBeenCalledTimes(2)
    second.resolve(page(['y']))
    await loading
    await settle()
    expect(list).toHaveBeenCalledTimes(3)
    expect(ctrl.entries()).toHaveLength(2)
    const late = deferred<ReturnType<typeof page>>()
    list.mockReturnValueOnce(late.promise)
    ctrl.triggerRefresh()
    show(false)
    late.resolve(page(['stale']))
    await settle()
    expect(ctrl.entries()).toHaveLength(2)
    expect(ctrl.loading()).toBe(false)
    show(true)
    await settle()
    expect(list).toHaveBeenCalledTimes(5)
  }))

  it('fetches cursor pages and clears controller state on storage account change', async () => {
    setStorageAccountForTests('account-a')
    const page1Summary = makeSummary('a1', 'Account A Spec')
    const page2Summary = makeSummary('a2', 'Account A Page 2')
    vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [page1Summary],
        nextCursor: 'cursor-a',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [page2Summary],
        nextCursor: '',
      }))

    const p1 = await fetchArtifactCatalogPage('worker-1', { limit: 50 })
    expect(p1.items).toHaveLength(1)
    expect(p1.nextCursor).toBe('cursor-a')

    const p2 = await fetchArtifactCatalogPage('worker-1', { limit: 50 }, {
      cursor: 'cursor-a',
    })
    expect(p2.items.map(s => s.latest?.revision?.ref?.artifactId)).toEqual(['a2'])

    // Controller drops cached items and cursors immediately on storage account change,
    // and an in-flight RPC started before account change is aborted and ignored.
    let resolveInFlight!: (v: ReturnType<typeof create<typeof ListArtifactsResponseSchema>>) => void
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementationOnce(() => new Promise((resolve) => {
      resolveInFlight = resolve
    }))

    let dispose!: () => void
    let ctrl!: ReturnType<typeof createArtifactCatalogController>
    createRoot((d) => {
      dispose = d
      ctrl = createArtifactCatalogController({
        workspaceId: () => 'ws',
        workers: () => [
          {
            workerId: 'worker-1',
            agentIds: ['ag-1'],
            workingDirs: [],
          },
        ],
        loadErrorMessage: 'failed',
      })
    })
    try {
      setStorageAccountForTests('account-b')
      resolveInFlight(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary('a-stale', 'Stale Spec'),
        ],
        nextCursor: 'cursor-stale',
      }))
      await Promise.resolve()
      expect(ctrl.entries()).toEqual([])
      expect(ctrl.hasMore()).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('hides artifacts concurrently, invalidates and shows Undo even on partial failure, and restores', async () => {
    const hideSpy = vi.spyOn(workerArtifact, 'hideArtifact')
      .mockResolvedValueOnce(create(HideArtifactResponseSchema, {}))
      .mockRejectedValueOnce(new Error('network error'))
    const unhideSpy = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema, {}))
    const notifSpy = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => () => {})

    const wildcardRefresh = vi.fn()
    const unsubscribe = onArtifactHistoryChange('worker-1', undefined, wildcardRefresh)

    await expect(hideCatalogArtifacts('worker-1', [
      { artifactId: 'a1', title: 'Architecture' },
      { artifactId: 'a2', title: 'Broken' },
    ])).rejects.toThrow('network error')

    // Both RPCs were dispatched concurrently; the succeeded item still invalidated history & offered Undo.
    expect(hideSpy).toHaveBeenCalledTimes(2)
    await Promise.resolve()
    expect(wildcardRefresh).toHaveBeenCalledTimes(1)
    expect(notifSpy).toHaveBeenCalledOnce()

    const toastArg = notifSpy.mock.calls[0]![0]
    expect(toastArg.destination?.label).toBe('Undo')
    toastArg.destination!.run()

    await vi.waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }, undefined))
    await vi.waitFor(() => expect(wildcardRefresh).toHaveBeenCalledTimes(2))
    expect(infoSpy).toHaveBeenCalledWith('Restored artifact to the Artifacts Library.')

    await unhideCatalogArtifacts('worker-1', ['a1', 'a2'], { announce: true })
    expect(infoSpy).toHaveBeenCalledWith('Restored 2 artifacts to the Artifacts Library.')

    unsubscribe()
  })

  it('forwards explicit ArtifactListScope values and defaults omitted scope to UNSPECIFIED', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [],
      nextCursor: '',
    }))

    await fetchArtifactCatalogPage('worker-1', { limit: 10 })
    expect(listSpy).toHaveBeenLastCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.UNSPECIFIED,
    }), undefined)

    await fetchArtifactCatalogPage('worker-1', {
      scope: ArtifactListScope.SCOPED,
      agentIds: [],
      workingDirs: [],
    })
    expect(listSpy).toHaveBeenLastCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.SCOPED,
      agentIds: [],
      workingDirs: [],
    }), undefined)

    await fetchArtifactCatalogPage('worker-1', { scope: ArtifactListScope.ALL })
    expect(listSpy).toHaveBeenLastCalledWith('worker-1', expect.objectContaining({
      scope: ArtifactListScope.ALL,
    }), undefined)
  })

  it('fans out across online workspace workers, merges chronologically, and survives partial failure', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (workerId) => {
      if (workerId === 'w-a') {
        return create(ListArtifactsResponseSchema, {
          artifacts: [
            makeSummary('art-old', 'Older on A', '2026-01-01T00:00:00Z'),
          ],
          nextCursor: 'cur-a',
        })
      }
      if (workerId === 'w-b') {
        return create(ListArtifactsResponseSchema, {
          artifacts: [
            makeSummary('art-new', 'Newer on B', '2026-01-02T00:00:00Z'),
          ],
          nextCursor: '',
        })
      }
      throw new Error('offline worker')
    })

    let dispose!: () => void
    let ctrl!: ReturnType<typeof createArtifactCatalogController>
    createRoot((d) => {
      dispose = d
      ctrl = createArtifactCatalogController({
        workspaceId: () => 'ws',
        workers: () => [
          {
            workerId: 'w-a',
            workerName: 'Alpha',
            agentIds: ['ag-a'],
            openArtifactIds: ['art-open'],
          },
          {
            workerId: 'w-b',
            workerName: 'Beta',
            workingDirs: ['/repo-b'],
          },
          { workerId: 'w-down', workerName: 'Down' },
        ],
        loadErrorMessage: 'failed',
      })
    })
    try {
      await vi.waitFor(() => expect(ctrl.entries()).toHaveLength(2))
      expect(ctrl.error()).toBe('')
      expect(ctrl.entries().map(e => `${e.workerId}:${e.summary.latest?.revision?.title}`)).toEqual([
        'w-b:Newer on B',
        'w-a:Older on A',
      ])
      expect(ctrl.hasMore()).toBe(true)
      expect(listSpy).toHaveBeenCalledWith('w-a', expect.objectContaining({
        scope: ArtifactListScope.SCOPED,
        agentIds: ['ag-a'],
        artifactIds: ['art-open'],
      }), expect.anything())

      // Filtering to w-a narrows the query to only w-a.
      ctrl.setWorkerFilter('w-a')
      await vi.waitFor(() => expect(ctrl.entries()).toHaveLength(1))
      expect(ctrl.entries()[0]?.workerId).toBe('w-a')
    }
    finally {
      dispose()
    }
  })

  it('derives workspace artifact workers and open-tab badge labels accurately', () => {
    const addr = (artifactId: string, revisionId: string) =>
      create(ArtifactAddressSchema, {
        ref: { artifactId, revisionId },
      })
    const tabs: Tab[] = [
      {
        id: 'ag-1',
        type: TabType.AGENT,
        workspaceId: 'ws',
        workerId: 'w-1',
        workingDir: '/repo',
      },
      {
        id: 'ag-off',
        type: TabType.AGENT,
        workspaceId: 'ws',
        workerId: 'w-off',
        workingDir: '/off',
      },
      {
        id: 'art-tab-1',
        type: TabType.ARTIFACT,
        workspaceId: 'ws',
        workerId: 'w-1',
        artifactAddress: addr('a1', 'r2'),
        artifactRevisionOrdinal: 2n,
      } as ArtifactTab,
      {
        id: 'art-tab-2',
        type: TabType.ARTIFACT,
        workspaceId: 'ws',
        workerId: 'w-2',
        artifactAddress: addr('a2', 'r1'),
        artifactRevisionOrdinal: 1n,
      } as ArtifactTab,
      {
        id: 'art-tab-3',
        type: TabType.ARTIFACT,
        workspaceId: 'ws',
        workerId: 'w-2',
        artifactAddress: addr('a2', 'r2'),
        artifactRevisionOrdinal: 2n,
      } as ArtifactTab,
    ]

    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      const workers = createWorkspaceArtifactWorkers({
        tabs: () => tabs,
        isWorkerOnline: id => id !== 'w-off',
        workerNameFn: id => id === 'w-1'
          ? 'Local'
          : 'Remote',
      })
      expect(workers()).toEqual([
        {
          workerId: 'w-1',
          workerName: 'Local',
          agentIds: ['ag-1'],
          workingDirs: ['/repo'],
          openArtifactIds: ['a1'],
        },
        {
          workerId: 'w-2',
          workerName: 'Remote',
          agentIds: [],
          workingDirs: [],
          openArtifactIds: ['a2'],
        },
        {
          workerId: 'w-off',
          workerName: 'Remote',
          offline: true,
          agentIds: ['ag-off'],
          workingDirs: ['/off'],
          openArtifactIds: [],
        },
      ])

      const index = createOpenArtifactTabsIndex(() => tabs, () => tabKey(tabs[2]!))
      const a1Info = index().get(artifactEntryKey('w-1', 'a1'))
      const a2Info = index().get(artifactEntryKey('w-2', 'a2'))
      expect(a1Info?.activeTab?.id).toBe('art-tab-1')
      expect(openArtifactBadgeLabel(a1Info, 'r2')).toBe('Open')
      expect(openArtifactBadgeLabel(a1Info, 'r3')).toBe('v2 open')
      expect(openArtifactBadgeLabel(a2Info, 'r2')).toBe('2 open')
      expect(openArtifactBadgeLabel(undefined, 'r1')).toBeUndefined()
    })
    dispose()
  })

  it('compares timestamps chronologically, preserves loaded rows on loadMore error, surfaces partial worker errors, and avoids redundant refetches in worker scope', async () => {
    expect(compareIsoTimestamps('2026-01-01T12:00:00+02:00', '2026-01-01T11:00:00Z')).toBeLessThan(0)
    expect(compareIsoTimestamps('2026-01-01T12:00:00Z', '2026-01-01T11:00:00Z')).toBeGreaterThan(0)

    const a1 = makeSummary('a1', 'One', '2026-01-02T00:00:00Z')
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      // Page 1: w-1 succeeds with cursor, w-2 fails -> partialError set and a1 rendered.
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
        nextCursor: 'c2',
      }))
      .mockRejectedValueOnce(new Error('w2 down'))
      // Load more: w-1 fails -> preserves page-1 entry & sets loadMoreError without clobbering error.
      .mockRejectedValueOnce(new Error('page 2 failed'))
      // Initial page refresh (scope -> worker): both fail -> clears stale entries & cursors.
      .mockRejectedValueOnce(new Error('w1 down'))
      .mockRejectedValueOnce(new Error('w2 down'))

    const [workers, setWorkers] = createSignal([
      {
        workerId: 'w-1',
        workerName: 'Laptop',
        agentIds: ['ag-1'],
        workingDirs: ['/repo'],
      },
      {
        workerId: 'w-2',
        workerName: 'Server',
        agentIds: ['ag-2'],
        workingDirs: ['/srv'],
      },
    ])

    let dispose!: () => void
    let ctrl!: ReturnType<typeof createArtifactCatalogController>
    createRoot((d) => {
      dispose = d
      ctrl = createArtifactCatalogController({
        workspaceId: () => 'ws',
        workers,
        loadErrorMessage: 'load failed',
      })
    })
    try {
      await vi.waitFor(() => expect(ctrl.entries()).toHaveLength(1))
      expect(ctrl.partialError()).toContain('Server')
      expect(ctrl.error()).toBe('')
      expect(ctrl.hasMore()).toBe(true)

      await ctrl.loadMore()
      expect(ctrl.entries()).toHaveLength(1)
      expect(ctrl.error()).toBe('')
      expect(ctrl.loadMoreError()).toBe('load failed')

      ctrl.setScope('worker')
      await vi.waitFor(() => expect(ctrl.error()).toBe('load failed'))
      expect(ctrl.entries()).toEqual([])
      expect(ctrl.hasMore()).toBe(false)

      // Mutating agentIds/workingDirs in worker scope must NOT trigger a new listArtifacts fan-out.
      const callsBefore = listSpy.mock.calls.length
      setWorkers([
        {
          workerId: 'w-1',
          workerName: 'Laptop',
          agentIds: ['ag-1', 'ag-new'],
          workingDirs: ['/repo', '/other'],
        },
        {
          workerId: 'w-2',
          workerName: 'Server',
          agentIds: ['ag-2'],
          workingDirs: ['/srv'],
        },
      ])
      await Promise.resolve()
      expect(listSpy).toHaveBeenCalledTimes(callsBefore)
    }
    finally {
      dispose()
    }
  })

  it('keeps open-artifacts Map reference stable on non-artifact tab switches and skips fallback when online tabs exist', () => {
    const fallbackFn = vi.fn(() => 'w-fallback')
    const tabs: Tab[] = [
      {
        id: 'ag-1',
        type: TabType.AGENT,
        workspaceId: 'ws',
        workerId: 'w-1',
        workingDir: '/repo',
      },
      {
        id: 'ag-2',
        type: TabType.AGENT,
        workspaceId: 'ws',
        workerId: 'w-1',
        workingDir: '/repo',
      },
      {
        id: 'art-1',
        type: TabType.ARTIFACT,
        workspaceId: 'ws',
        workerId: 'w-1',
        artifactAddress: create(ArtifactAddressSchema, {
          ref: { artifactId: 'a1', revisionId: 'r1' },
        }),
      } as ArtifactTab,
    ]
    const [active, setActive] = createSignal<string | null>(tabKey(tabs[0]!))

    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      const workers = createWorkspaceArtifactWorkers({
        tabs: () => tabs,
        fallbackWorkerId: fallbackFn,
      })
      expect(workers().map(w => w.workerId)).toEqual(['w-1'])
      expect(fallbackFn).not.toHaveBeenCalled()

      const index = createOpenArtifactTabsIndex(() => tabs, active)
      const firstMap = index()
      setActive(tabKey(tabs[1]!))
      expect(index()).toBe(firstMap)
    })
    dispose()
  })
})

describe('createWorkspaceArtifactsPresence', () => {
  it('skips probing when no workspace or scope exists, and flips reactively on artifact history changes', async () => {
    const a1 = makeSummary('a1', 'Plan', '2026-01-02T00:00:00Z')
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [] }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [] }))

    const [workspaceId, setWorkspaceId] = createSignal<string | null>('ws-1')
    const [workers, setWorkers] = createSignal<readonly {
      workerId: string
      agentIds?: readonly string[]
      workingDirs?: readonly string[]
      openArtifactIds?: readonly string[]
    }[]>([
      // Empty scope (e.g. fallback worker before any tab opens) must not probe.
      {
        workerId: 'w-1',
        agentIds: [],
        workingDirs: [],
        openArtifactIds: [],
      },
    ])
    const [openArtifacts] = createSignal(new Map())

    let dispose!: () => void
    let visible!: () => boolean
    createRoot((d) => {
      dispose = d
      visible = createWorkspaceArtifactsPresence({ workspaceId, workers, openArtifacts })
    })

    try {
      await Promise.resolve()
      expect(visible()).toBe(false)
      expect(listSpy).not.toHaveBeenCalled()

      // Adding a scoped target probes with limit: 1 and SCOPED.
      setWorkers([
        {
          workerId: 'w-1',
          agentIds: ['ag-1'],
          workingDirs: ['/repo'],
        },
      ])
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(1))
      expect(listSpy).toHaveBeenLastCalledWith(
        'w-1',
        expect.objectContaining({
          scope: ArtifactListScope.SCOPED,
          agentIds: ['ag-1'],
          workingDirs: ['/repo'],
          includeHidden: false,
          limit: 1,
        }),
        expect.any(Object),
      )
      expect(visible()).toBe(false)

      // Live artifact publish invalidates history -> re-probes -> flips visible.
      invalidateArtifactHistory('w-1', 'a1')
      await vi.waitFor(() => expect(visible()).toBe(true))
      expect(listSpy).toHaveBeenCalledTimes(2)

      // Hiding the last artifact invalidates history -> re-probes -> hides again.
      invalidateArtifactHistory('w-1', 'a1')
      await vi.waitFor(() => expect(visible()).toBe(false))
      expect(listSpy).toHaveBeenCalledTimes(3)

      // Clearing workspaceId aborts/resets without probing.
      setWorkspaceId(null)
      await Promise.resolve()
      expect(visible()).toBe(false)
      expect(listSpy).toHaveBeenCalledTimes(3)
    }
    finally {
      dispose()
    }
  })

  it('stays visible on intra-workspace target updates, resets immediately on workspace switch, and honors open artifact tabs', async () => {
    setStorageAccountForTests('acct-a')
    const a1 = makeSummary('a1', 'Report', '2026-01-02T00:00:00Z')
    let resolveSecond!: (v: ReturnType<typeof create<typeof ListArtifactsResponseSchema>>) => void
    let resolveWs2!: (v: ReturnType<typeof create<typeof ListArtifactsResponseSchema>>) => void
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSecond = resolve }))
      .mockRejectedValueOnce(new Error('transient worker glitch'))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveWs2 = resolve }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))

    const [workspaceId, setWorkspaceId] = createSignal<string | null>('ws-1')
    const [workers, setWorkers] = createSignal<readonly {
      workerId: string
      agentIds?: readonly string[]
      workingDirs?: readonly string[]
    }[]>([
      {
        workerId: 'w-1',
        agentIds: ['ag-1'],
        workingDirs: ['/repo'],
      },
    ])
    const [openArtifacts, setOpenArtifacts] = createSignal<ReadonlyMap<string, any>>(new Map())

    let dispose!: () => void
    let visible!: () => boolean
    createRoot((d) => {
      dispose = d
      visible = createWorkspaceArtifactsPresence({ workspaceId, workers, openArtifacts })
    })

    try {
      await vi.waitFor(() => expect(visible()).toBe(true))

      // Opening another tab in the SAME workspace updates targets without flickering false.
      setWorkers([
        {
          workerId: 'w-1',
          agentIds: ['ag-1', 'ag-2'],
          workingDirs: ['/repo'],
        },
      ])
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2))
      expect(visible()).toBe(true)

      resolveSecond(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))
      await Promise.resolve()
      expect(visible()).toBe(true)

      // Transient refresh error on the same workspace does not yank the section away.
      invalidateArtifactHistory('w-1')
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(3))
      await Promise.resolve()
      expect(visible()).toBe(true)

      // Switching to a DIFFERENT workspace resets visibility immediately before probe resolves.
      batch(() => {
        setWorkspaceId('ws-2')
        setWorkers([
          {
            workerId: 'w-1',
            agentIds: ['ag-9'],
            workingDirs: ['/other'],
          },
        ])
      })
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(4))
      expect(visible()).toBe(false)

      resolveWs2(create(ListArtifactsResponseSchema, { artifacts: [] }))
      await Promise.resolve()
      expect(visible()).toBe(false)

      // An open artifact viewer tab forces visibility immediately even with 0 catalog hits.
      setOpenArtifacts(new Map([
        [
          artifactEntryKey('w-1', 'a-hidden'),
          {
            tabs: [],
            tabForRevision: () => undefined,
          },
        ],
      ]))
      expect(visible()).toBe(true)

      // Closing the open tab returns to false.
      setOpenArtifacts(new Map())
      expect(visible()).toBe(false)

      // Account switch clears previously confirmed scoped presence immediately.
      invalidateArtifactHistory('w-1')
      await vi.waitFor(() => expect(visible()).toBe(true))
      setStorageAccountForTests('acct-b')
      expect(visible()).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('fans out across multiple workers with partial failures and ignores stale probe responses after workspace switch', async () => {
    const a1 = makeSummary('a1', 'Remote Plan', '2026-01-02T00:00:00Z')
    let resolveStale!: (v: ReturnType<typeof create<typeof ListArtifactsResponseSchema>>) => void
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      // Multi-worker fan-out in ws-1: w-1 fails, w-2 returns an artifact -> visible.
      .mockRejectedValueOnce(new Error('w1 offline'))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))
      // Switch to ws-2: slow probe that will be superseded before it resolves.
      .mockImplementationOnce(() => new Promise((resolve) => {
        resolveStale = resolve
      }))
      // Switch to ws-3: empty workspace.
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, { artifacts: [] }))

    const [workspaceId, setWorkspaceId] = createSignal<string | null>('ws-1')
    const [workers, setWorkers] = createSignal<readonly {
      workerId: string
      agentIds?: readonly string[]
      workingDirs?: readonly string[]
    }[]>([
      {
        workerId: 'w-1',
        agentIds: ['ag-1'],
      },
      {
        workerId: 'w-2',
        workingDirs: ['/srv/repo'],
      },
    ])
    const [openArtifacts] = createSignal(new Map())

    let dispose!: () => void
    let visible!: () => boolean
    createRoot((d) => {
      dispose = d
      visible = createWorkspaceArtifactsPresence({ workspaceId, workers, openArtifacts })
    })

    try {
      await vi.waitFor(() => expect(visible()).toBe(true))
      expect(listSpy).toHaveBeenCalledTimes(2)

      // Switch to ws-2 (probe hangs), then immediately switch to ws-3 (empty).
      batch(() => {
        setWorkspaceId('ws-2')
        setWorkers([
          {
            workerId: 'w-1',
            agentIds: ['ag-2'],
          },
        ])
      })
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(3))
      expect(visible()).toBe(false)

      batch(() => {
        setWorkspaceId('ws-3')
        setWorkers([
          {
            workerId: 'w-1',
            agentIds: ['ag-3'],
          },
        ])
      })
      await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(4))

      // Late resolution from the aborted ws-2 probe must NOT flip ws-3 visible.
      resolveStale(create(ListArtifactsResponseSchema, {
        artifacts: [a1],
      }))
      await Promise.resolve()
      await Promise.resolve()
      expect(visible()).toBe(false)
    }
    finally {
      dispose()
    }
  })
})
