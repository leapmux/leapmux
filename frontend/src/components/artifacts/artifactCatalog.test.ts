import type { ArtifactCatalogEntry } from './artifactCatalog'
import type { ArtifactGroupTab, ArtifactTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { batch, createRenderEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactGroupAddressSchema,
  ArtifactGroupSummarySchema,
  ArtifactKind,
  ArtifactListMode,
  ArtifactListScope,
  ArtifactSummarySchema,
  HideArtifactGroupResponseSchema,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactGroupResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import * as clipboard from '~/lib/clipboard'
import { tabKey } from '~/stores/tab.helpers'
import { artifactListPage } from '~/test-support/artifactListPage'
import { deferred, inRoot, settle } from '~/test-support/async'
import {
  artifactEntryKey,
  catalogItemDetails,
  catalogPageArtifacts,
  compareIsoTimestamps,
  copyCatalogEntryLink,
  createArtifactCatalogController,
  createOpenArtifactTabsIndex,
  createWorkspaceArtifactsPresence,
  createWorkspaceArtifactWorkers,
  fetchArtifactCatalogPage,
  hideCatalogEntries,
  openArtifactBadgeLabel,
  unhideCatalogEntries,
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
  const page = (ids: string[], nextCursor = '') => artifactListPage({
    artifacts: ids.map(id => makeSummary(id, id)),
    nextCursor,
  })
  it('reconciles only the invalidated prefix through the old boundary with fresh cursors', () => inRoot(async () => {
    const [h, g, f, e, d, c, b, a] = ['h', 'g', 'f', 'e', 'd', 'c', 'b', 'a']
      .map((id, index) => makeSummary(id, id, `2026-01-01T00:00:0${8 - index}Z`))
    let rows = [h!, g!, f!, e!, d!, c!, b!, a!]
    let cursorGeneration = 'old'
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (worker, req) => {
      if (worker === 'B')
        return page(['h'])
      if (req.cursor && !req.cursor.startsWith(`${cursorGeneration}:`))
        throw new Error('Cursor belongs to an earlier revision of the catalog.')
      const start = Number(req.cursor?.split(':')[1] ?? '0')
      const end = start + Math.min(req.limit!, 2)
      return artifactListPage({
        artifacts: rows.slice(start, end),
        nextCursor: end < rows.length
          ? `${cursorGeneration}:${end}`
          : '',
      })
    })
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => members,
      loadErrorMessage: 'failed',
    })
    const titles = () => ctrl.entries().map(item => catalogItemDetails(item).title)
    await settle()
    await ctrl.loadMore()
    expect(titles()).toEqual(['h', 'g', 'f', 'e', 'h'])
    const oldB = ctrl.entries().find(item => item.workerId === 'B')
    const oldA = ctrl.entries().find(item => item.workerId === 'A' && catalogItemDetails(item).title === 'g')
    const moved = makeSummary('b', 'b revision 2', '2026-01-01T00:00:11Z')
    moved.latest!.revision!.ref!.revisionId = 'b-r2'
    list.mockClear()
    cursorGeneration = 'fresh'
    rows = [
      makeSummary('z', 'z', '2026-01-01T00:00:12Z'),
      makeSummary('y', 'y', '2026-01-01T00:00:12Z'),
      moved,
      h!,
      g!,
      f!,
      d!,
      c!,
      a!,
    ]
    invalidateArtifactHistory('A')
    await settle()
    expect(titles()).toEqual([
      'z',
      'y',
      'b revision 2',
      'h',
      'g',
      'f',
      'd',
      'h',
    ])
    expect(ctrl.entries()).toContain(oldB)
    expect(ctrl.entries()).toContain(oldA)
    expect(list.mock.calls.every(([id]) => id === 'A')).toBe(true)
    expect(list.mock.calls.at(-1)?.[1].limit).toBe(1)
    await ctrl.loadMore()
    expect(list.mock.calls.at(-1)?.[1].cursor).toBe('fresh:7')
    expect(titles()).toEqual([
      'z',
      'y',
      'b revision 2',
      'h',
      'g',
      'f',
      'd',
      'c',
      'a',
      'h',
    ])
    expect(ctrl.hasMore()).toBe(false)
    list.mockResolvedValueOnce(page(['z'], '1')).mockResolvedValueOnce(page(['y'], '1'))
    invalidateArtifactHistory('A')
    await settle()
    expect(ctrl.partialError()).toContain('A')
    expect(ctrl.entries()).toHaveLength(10)
    expect(ctrl.hasMore()).toBe(false)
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
    const titles = () => ctrl.entries().map(entry => catalogItemDetails(entry).title)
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

  it('rebuilds an offline prefix in full pages after a burst of arrivals', () => inRoot(async () => {
    const [offline, disconnect] = createSignal(false)
    let count = 51
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, request) => {
      const first = Number(request.cursor || 0)
      const end = Math.min(first + request.limit!, count)
      return page(Array.from({ length: end - first }, (_, i) => String(count - first - i).padStart(3, '0')), end < count
        ? String(end)
        : '')
    })
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [
        {
          workerId: 'A',
          offline: offline(),
        },
      ],
      loadErrorMessage: 'failed',
    })
    await settle()
    expect(ctrl.entries()).toHaveLength(50)
    disconnect(true)
    count += 500
    list.mockClear()
    list.mockRejectedValueOnce(new Error('offline'))
    disconnect(false)
    await settle()
    expect(ctrl.error()).toBe('failed')
    list.mockClear()
    ctrl.triggerRefresh()
    await settle()
    expect(ctrl.entries()).toHaveLength(550)
    expect(list).toHaveBeenCalledTimes(11)
    await ctrl.loadMore()
    expect(list.mock.calls.at(-1)?.[1].cursor).toBe('550')
    expect(ctrl.entries()).toHaveLength(551)
  }))

  it('discards depth and continuation for an effective query changed while the Worker is offline', () => inRoot(async () => {
    const [offline, disconnect] = createSignal(false)
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (_, req) => {
      if (req.scope === ArtifactListScope.ALL)
        return page(['new-query'], 'new-continuation')
      return req.cursor
        ? page(['older'])
        : page(['latest'], 'old-continuation')
    })
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [
        {
          workerId: 'A',
          offline: offline(),
        },
      ],
      loadErrorMessage: 'failed',
    })
    await settle()
    ctrl.setWorkerFilter('A')
    await settle()
    await ctrl.loadMore()
    expect(ctrl.entries()).toHaveLength(2)
    list.mockClear()
    disconnect(true)
    batch(() => {
      ctrl.setScope('worker')
      ctrl.setKindFilter(ArtifactKind.MARKDOWN)
      ctrl.setShowHidden(true)
    })
    expect(ctrl.workerFilter()).toBe('A')
    expect(ctrl.entries()).toEqual([])
    expect(list).not.toHaveBeenCalled()
    disconnect(false)
    await settle()
    expect(ctrl.entries().map(entry => catalogItemDetails(entry).title)).toEqual(['new-query'])
    expect(ctrl.hasMore()).toBe(true)
    expect(list).toHaveBeenCalledExactlyOnceWith('A', expect.objectContaining({
      cursor: '',
      scope: ArtifactListScope.ALL,
      kinds: [ArtifactKind.MARKDOWN],
      includeHidden: true,
    }), expect.anything())
  }))

  it('drops populated pages and aborts an append on account change', () => inRoot(async () => {
    setStorageAccountForTests('populated-catalog-a')
    const otherAccount = deferred<ReturnType<typeof page>>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(page(['old'], 'old-cursor'))
      .mockReturnValueOnce(otherAccount.promise)
      .mockResolvedValueOnce(page(['new']))
    const reset = vi.fn()
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [members[0]!],
      loadErrorMessage: 'failed',
      onResetPage: reset,
    })
    await settle()
    expect(ctrl.entries()).toHaveLength(1)
    expect(ctrl.hasMore()).toBe(true)
    reset.mockClear()
    const append = ctrl.loadMore()
    setStorageAccountForTests('populated-catalog-b')
    expect(reset).toHaveBeenCalledOnce()
    expect(list.mock.calls[1]?.[2]?.signal?.aborted).toBe(true)
    expect(ctrl.entries()).toEqual([])
    expect(ctrl.hasMore()).toBe(false)
    expect(ctrl.loadingMore()).toBe(false)
    await settle()
    expect(ctrl.entries().map(entry => catalogItemDetails(entry).title)).toEqual(['new'])
    expect(list.mock.calls[2]?.[1].cursor).toBe('')
    otherAccount.resolve(page(['stale'], 'ignore'))
    await append
    expect(ctrl.entries().map(entry => catalogItemDetails(entry).title)).toEqual(['new'])
    expect(ctrl.hasMore()).toBe(false)
  }))

  it('rejects a malformed continuation without installing any of the refreshed prefix', () => inRoot(async () => {
    vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(page(['c'], 'append'))
      .mockResolvedValueOnce(page(['b'], 'older'))
      .mockResolvedValueOnce(page(['d'], 'next'))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [
          {
            latest: {
              revision: { title: 'Missing ref' },
            },
          },
        ],
        nextCursor: 'malformed',
      }))
      .mockResolvedValueOnce(page(['a']))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [members[0]!],
      loadErrorMessage: 'failed',
    })
    await settle()
    await ctrl.loadMore()
    const before = ctrl.entries()
    ctrl.triggerRefresh()
    await settle()
    expect(ctrl.entries()).toEqual(before)
    expect(ctrl.partialError()).toContain('A')
    await ctrl.loadMore()
    expect(ctrl.entries().map(entry => catalogItemDetails(entry).title)).toEqual(['c', 'b', 'a'])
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

  it('reports a failed revalidation after a filter reset without restoring denied access', () => inRoot(async () => {
    let revalidateB = async (): Promise<ReturnType<typeof page>> => {
      throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
    }
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => id === 'B'
      ? revalidateB()
      : page(['A']))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => members,
      loadErrorMessage: 'failed',
    })
    await settle()
    expect(ctrl.partialError()).toContain('B')
    expect(ctrl.canLocateWorker('B')).toBe(false)

    ctrl.setWorkerFilter('A')
    await settle()
    expect(ctrl.partialError()).toBe('')
    const retry = deferred<ReturnType<typeof page>>()
    revalidateB = () => retry.promise
    ctrl.setWorkerFilter('B')
    await settle()
    expect(ctrl.loading()).toBe(true)
    expect(ctrl.canLocateWorker('B')).toBe(false)
    retry.reject(new Error('network'))
    await settle()

    expect(ctrl.error()).toBe('failed')
    expect(ctrl.canLocateWorker('B')).toBe(false)
    expect(ctrl.entries()).toEqual([])
    expect(ctrl.hasMore()).toBe(false)
    expect(ctrl.loading()).toBe(false)

    const recovered = deferred<ReturnType<typeof page>>()
    revalidateB = () => recovered.promise
    list.mockClear()
    ctrl.triggerRefresh()
    await settle()
    expect(list.mock.calls.map(([id, request]) => [id, request.cursor])).toEqual([
      ['B', ''],
    ])
    expect(ctrl.error()).toBe('failed')
    expect(ctrl.canLocateWorker('B')).toBe(false)

    recovered.resolve(page(['B'], 'fresh'))
    await settle()
    expect(ctrl.error()).toBe('')
    expect(ctrl.canLocateWorker('B')).toBe(true)
    expect(ctrl.entries().map(entry => entry.workerId)).toEqual(['B'])
    expect(ctrl.hasMore()).toBe(true)
  }))

  it('keeps the online sidebar mounted while revalidating a narrower scope', () => inRoot(async () => {
    const [workingDirs, change] = createSignal(['/a', '/b'])
    const narrowed = deferred<ReturnType<typeof page>>()
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(page(['report'])).mockReturnValueOnce(narrowed.promise).mockResolvedValueOnce(page([]))
    const present = createWorkspaceArtifactsPresence({
      workspaceId: () => 'ws',
      openArtifacts: () => new Map(),
      workers: () => [
        {
          workerId: 'A',
          workingDirs: workingDirs(),
        },
      ],
    })
    await settle()
    expect(present()).toBe(true)
    change(['/a'])
    expect(present()).toBe(true)
    narrowed.resolve(page(['report']))
    await settle()
    expect(present()).toBe(true)
    change(['/c'])
    await settle()
    expect(present()).toBe(false)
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

  it.each(['presence', 'denial'])('applies %s before a sibling disconnects', outcome => inRoot(async () => {
    const [offline, disconnect] = createSignal(false)
    const held = deferred<ReturnType<typeof page>>()
    let refresh = false
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id) => {
      if (id === 'B') {
        return offline() || !refresh
          ? page([])
          : held.promise
      }
      if (!refresh) {
        return page(outcome === 'presence'
          ? []
          : ['family'])
      }
      if (outcome === 'denial')
        throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
      return page(['family'])
    })
    const present = createWorkspaceArtifactsPresence({
      workspaceId: () => 'ws',
      openArtifacts: () => new Map(),
      workers: () => [
        {
          workerId: 'A',
          workingDirs: ['/a'],
          offline: offline(),
        },
        {
          workerId: 'B',
          workingDirs: ['/b'],
          offline: offline(),
        },
      ],
    })
    await settle()
    expect(present()).toBe(outcome === 'denial')
    refresh = true
    invalidateArtifactHistory('A')
    await settle()
    expect(present()).toBe(outcome === 'presence')
    disconnect(true)
    held.resolve(page(['stale']))
    await settle()
    expect(present()).toBe(outcome === 'presence')
  }))

  it.each(['added', 'removed'])('keeps an append for an unaffected Worker when a member is %s', operation => inRoot(async () => {
    const [withB, includeB] = createSignal(operation === 'removed')
    const appendA = deferred<ReturnType<typeof page>>()
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id, req, options) => {
      if (id === 'A') {
        return req.cursor
          ? appendA.promise
          : page(['z'], 'older-A')
      }
      if (req.cursor) {
        await new Promise<void>(resolve => options?.signal?.addEventListener('abort', () => resolve(), { once: true }))
        return page(['stale'])
      }
      return page(['b'], 'older-B')
    })
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => withB()
        ? members
        : [members[0]!],
      loadErrorMessage: 'failed',
    })
    await settle()
    const loading = ctrl.loadMore()
    const appendSignal = (worker: string) => list.mock.calls.find(([id, req]) => id === worker && req.cursor)?.[2]?.signal
    expect(appendSignal('A')?.aborted).toBe(false)
    if (operation === 'removed')
      expect(appendSignal('B')?.aborted).toBe(false)
    includeB(operation === 'added')
    expect(appendSignal('A')?.aborted).toBe(false)
    expect(ctrl.loadingMore()).toBe(true)
    if (operation === 'removed')
      expect(appendSignal('B')?.aborted).toBe(true)
    appendA.resolve(page(['a']))
    await loading
    await settle()
    expect(list.mock.calls.filter(([id]) => id === 'B').map(([, req]) => req.cursor)).toEqual(operation === 'added'
      ? ['']
      : ['', 'older-B'])
    expect(ctrl.entries().map(entry => catalogItemDetails(entry).title)).toEqual(operation === 'added'
      ? ['z', 'b', 'a']
      : ['z', 'a'])
    expect(list.mock.calls.filter(([id]) => id === 'A').map(([, req]) => req.cursor)).toEqual(['', 'older-A'])
  }))

  it('captures the rendered labels before committing a label-only change', () => inRoot(async () => {
    const [name, rename] = createSignal('Alpha')
    let rendered: (string | undefined)[] = []
    const captured: (string | undefined)[][] = []
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async id => page([id]))
    const ctrl = createArtifactCatalogController({
      workspaceId: () => 'ws',
      workers: () => [
        {
          workerId: 'A',
          workerName: name(),
        },
        { workerId: 'B', workerName: 'Beta' },
      ],
      loadErrorMessage: 'failed',
      beforeEntriesChange() {
        captured.push(rendered)
        return () => {}
      },
    })
    createRenderEffect(() => {
      rendered = ctrl.entries().map(entry => entry.workerName).toSorted()
    })
    await settle()
    expect(rendered).toEqual(['Alpha', 'Beta'])
    captured.length = 0
    rename('Zulu')
    expect(captured).toEqual([
      ['Alpha', 'Beta'],
    ])
    expect(rendered).toEqual(['Beta', 'Zulu'])
    expect(list).toHaveBeenCalledTimes(2)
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
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [page1Summary],
        nextCursor: 'cursor-a',
      }))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [page2Summary],
        nextCursor: '',
      }))

    const p1 = await fetchArtifactCatalogPage('worker-1', { limit: 50 })
    expect(catalogPageArtifacts(p1)).toHaveLength(1)
    expect(p1.nextCursor).toBe('cursor-a')

    const p2 = await fetchArtifactCatalogPage('worker-1', { limit: 50 }, {
      cursor: 'cursor-a',
    })
    expect(catalogPageArtifacts(p2).map(s => s.latest?.revision?.ref?.artifactId)).toEqual(['a2'])

    // Controller drops cached items and cursors immediately on storage account change,
    // and an in-flight RPC started before account change is aborted and ignored.
    let resolveInFlight!: (v: ReturnType<typeof artifactListPage>) => void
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
      resolveInFlight(artifactListPage({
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

    const rows = [
      { kind: 'artifact', summary: makeSummary('a1', 'Architecture') },
      { kind: 'artifact', summary: makeSummary('a2', 'Broken') },
    ] as const
    await expect(hideCatalogEntries('worker-1', rows)).rejects.toThrow('network error')

    // Both RPCs were dispatched concurrently; the succeeded item still invalidated history & offered Undo.
    expect(hideSpy).toHaveBeenCalledTimes(2)
    await Promise.resolve()
    expect(wildcardRefresh).toHaveBeenCalledTimes(1)
    expect(notifSpy).toHaveBeenCalledOnce()

    const toastArg = notifSpy.mock.calls[0]![0]
    expect(toastArg.destination?.label).toBe('Undo')
    toastArg.destination!.run()

    await vi.waitFor(() => expect(unhideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }))
    await vi.waitFor(() => expect(wildcardRefresh).toHaveBeenCalledTimes(2))
    expect(infoSpy).toHaveBeenCalledWith('Restored artifact to the Artifacts Library.')

    await unhideCatalogEntries('worker-1', rows)
    expect(infoSpy).toHaveBeenCalledWith('Restored 2 artifacts to the Artifacts Library.')

    unsubscribe()
  })

  it('forwards explicit ArtifactListScope values and defaults omitted scope to UNSPECIFIED', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(artifactListPage({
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
        return artifactListPage({
          artifacts: [
            makeSummary('art-old', 'Older on A', '2026-01-01T00:00:00Z'),
          ],
          nextCursor: 'cur-a',
        })
      }
      if (workerId === 'w-b') {
        return artifactListPage({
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
      expect(ctrl.entries().map(e => `${e.workerId}:${catalogItemDetails(e).title}`)).toEqual([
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
          openGroupIds: [],
          openArtifactIds: ['a1'],
        },
        {
          workerId: 'w-2',
          workerName: 'Remote',
          agentIds: [],
          workingDirs: [],
          openGroupIds: [],
          openArtifactIds: ['a2'],
        },
        {
          workerId: 'w-off',
          workerName: 'Remote',
          offline: true,
          agentIds: ['ag-off'],
          workingDirs: ['/off'],
          openGroupIds: [],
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
      .mockResolvedValueOnce(artifactListPage({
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

describe('artifact groups in the catalog', () => {
  const group = (id: string, updatedAt = '2026-01-03T00:00:00Z', title = id) => ({
    item: {
      case: 'group' as const,
      value: create(ArtifactGroupSummarySchema, { groupId: id, rootGroupId: id, title, itemCount: 3, totalSize: 900n, updatedAt }),
    },
  })
  const artifact = (id: string, createdAt = '2026-01-03T00:00:00Z') => ({
    item: { case: 'artifact' as const, value: makeSummary(id, id, createdAt) },
  })
  const groupTab = (id: string, groupId: string, workerId = 'w-1') => ({
    id,
    type: TabType.ARTIFACT_GROUP,
    workspaceId: 'ws',
    workerId,
    artifactGroupAddress: create(ArtifactGroupAddressSchema, { ref: { groupId }, source: { reference: { case: 'tabId', value: id } } }),
  } as ArtifactGroupTab)
  const titles = (entries: readonly ArtifactCatalogEntry[]) => entries.map(entry => catalogItemDetails(entry).title)

  it('keeps the flat listing and the listing with groups apart', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      entries: [group('g1'), artifact('a1'), {}],
    }))
    const page = await fetchArtifactCatalogPage('w-1', { mode: ArtifactListMode.ALL, groupIds: ['g1'] })
    expect(page.entries.map(entry => entry.kind)).toEqual(['group', 'artifact'])
    expect(list.mock.calls[0]![1]).toMatchObject({ mode: ArtifactListMode.ALL, groupIds: ['g1'] })
    await fetchArtifactCatalogPage('w-1', {})
    expect(list.mock.lastCall![1]).toMatchObject({ mode: ArtifactListMode.UNSPECIFIED, groupIds: [] })
  })

  it('merges the rows of several Workers in the order of the Worker', async () => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async worker => create(ListArtifactsResponseSchema, {
      entries: worker === 'w-1'
        ? [artifact('b'), artifact('a'), group('z'), group('old', '2026-01-01T00:00:00Z')]
        : [group('new', '2026-01-04T00:00:00Z'), artifact('c')],
    }))
    const { ctrl, dispose } = createRoot(dispose => ({
      dispose,
      ctrl: createArtifactCatalogController({
        workspaceId: () => 'ws',
        workers: () => [{ workerId: 'w-1', openGroupIds: ['g-open'] }, { workerId: 'w-2' }],
        loadErrorMessage: 'failed',
      }),
    }))
    try {
      await vi.waitFor(() => expect(ctrl.entries()).toHaveLength(6))
      // The newest first. At one instant, artifacts come before groups, and a high ID before a low one.
      expect(titles(ctrl.entries())).toEqual(['new', 'c', 'b', 'a', 'z', 'old'])
      expect(vi.mocked(workerArtifact.listArtifacts).mock.calls[0]![1]).toMatchObject({ mode: ArtifactListMode.ALL, groupIds: ['g-open'] })
    }
    finally {
      dispose()
    }
  })

  it('collects the open group tabs, and compares them between two scopes', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([groupTab('t1', 'g1')])
    createRoot((dispose) => {
      const workers = createWorkspaceArtifactWorkers({ tabs })
      const before = workers()
      expect(before[0]?.openGroupIds).toEqual(['g1'])
      setTabs([groupTab('t1', 'g1'), groupTab('t1b', 'g1')])
      expect(workers()).toBe(before)
      setTabs([groupTab('t1', 'g1'), groupTab('t2', 'g2')])
      expect(workers()[0]?.openGroupIds).toEqual(['g1', 'g2'])

      const index = createOpenArtifactTabsIndex(tabs, () => tabKey(groupTab('t2', 'g2')))
      expect(index().get(artifactEntryKey('w-1', 'g2'))?.activeTab?.id).toBe('t2')
      expect(openArtifactBadgeLabel(index().get(artifactEntryKey('w-1', 'g1')), '')).toBe('Open')
      setTabs([groupTab('t1', 'g1'), groupTab('t2', 'g1')])
      expect(openArtifactBadgeLabel(index().get(artifactEntryKey('w-1', 'g1')), '')).toBe('2 open')
      dispose()
    })
  })

  it('drops the rows that only a closed group tab kept in the scope', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(create(ListArtifactsResponseSchema, { entries: [group('g1')] }))
    const [openGroupIds, setOpenGroupIds] = createSignal(['g1'])
    const { ctrl, dispose } = createRoot(dispose => ({
      dispose,
      ctrl: createArtifactCatalogController({
        workspaceId: () => 'ws',
        workers: () => [{ workerId: 'w-1', workingDirs: ['/repo'], openGroupIds: openGroupIds() }],
        loadErrorMessage: 'failed',
      }),
    }))
    try {
      await vi.waitFor(() => expect(titles(ctrl.entries())).toEqual(['g1']))
      list.mockReturnValue(new Promise(() => {}))
      setOpenGroupIds(['g1', 'g2'])
      expect(titles(ctrl.entries())).toEqual(['g1'])
      setOpenGroupIds([])
      expect(ctrl.entries()).toEqual([])
    }
    finally {
      dispose()
    }
  })

  it('keeps the section of a workspace that holds only a group', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, { entries: [group('g1')] }))
    const { visible, dispose } = createRoot(dispose => ({
      dispose,
      visible: createWorkspaceArtifactsPresence({
        workspaceId: () => 'ws',
        workers: () => [{ workerId: 'w-1', openGroupIds: ['g1'] }],
        openArtifacts: () => new Map(),
      }),
    }))
    try {
      await vi.waitFor(() => expect(visible()).toBe(true))
      expect(list.mock.calls[0]![1]).toMatchObject({ mode: ArtifactListMode.ALL, groupIds: ['g1'], scope: ArtifactListScope.SCOPED })
    }
    finally {
      dispose()
    }
  })

  it('hides and restores a mixture of artifacts and groups with one notice', async () => {
    const hideArtifact = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema))
    const hideGroup = vi.spyOn(workerArtifact, 'hideArtifactGroup').mockResolvedValue(create(HideArtifactGroupResponseSchema))
    const unhideArtifact = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema))
    const unhideGroup = vi.spyOn(workerArtifact, 'unhideArtifactGroup').mockResolvedValue(create(UnhideArtifactGroupResponseSchema))
    const notice = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const info = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => () => {})
    const groupChanged = vi.fn()
    const stop = onArtifactHistoryChange('w-1', { groupId: 'g1' }, groupChanged)
    const rows = [
      { kind: 'artifact' as const, summary: makeSummary('a1', 'Plan') },
      { kind: 'group' as const, group: group('g1').item.value, matchingNodes: [], matchingNodesTruncated: false },
    ]
    await hideCatalogEntries('w-1', rows)
    expect(hideArtifact).toHaveBeenCalledExactlyOnceWith('w-1', { artifactId: 'a1' })
    expect(hideGroup).toHaveBeenCalledExactlyOnceWith('w-1', { groupId: 'g1' })
    expect(notice.mock.calls[0]![0].title).toBe('Hidden 2 Items')
    await vi.waitFor(() => expect(groupChanged).toHaveBeenCalledOnce())

    notice.mock.calls[0]![0].destination!.run()
    await vi.waitFor(() => expect(info).toHaveBeenCalledWith('Restored 2 items to the Artifacts Library.'))
    expect(unhideArtifact).toHaveBeenCalledOnce()
    expect(unhideGroup).toHaveBeenCalledExactlyOnceWith('w-1', { groupId: 'g1' })
    await hideCatalogEntries('w-1', [rows[1]!])
    expect(notice.mock.lastCall![0].title).toBe('Hidden "g1"')
    stop()
  })

  it('invalidates rootGroupId when hiding a grouped artifact and skips empty IDs', async () => {
    const hideArtifact = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema))
    const hideGroup = vi.spyOn(workerArtifact, 'hideArtifactGroup').mockResolvedValue(create(HideArtifactGroupResponseSchema))
    vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const rootChanged = vi.fn()
    const stop = onArtifactHistoryChange('w-1', { groupId: 'g-root' }, rootChanged)
    const grouped = create(ArtifactSummarySchema, {
      ...makeSummary('a-grouped', 'Grouped Leaf'),
      rootGroupId: 'g-root',
    })
    await hideCatalogEntries('w-1', [
      { kind: 'artifact', summary: grouped },
      { kind: 'artifact', summary: makeSummary('', 'Missing ID') },
      { kind: 'group', group: group('').item.value, matchingNodes: [], matchingNodesTruncated: false },
    ])
    expect(hideArtifact).toHaveBeenCalledExactlyOnceWith('w-1', { artifactId: 'a-grouped' })
    expect(hideGroup).not.toHaveBeenCalled()
    await vi.waitFor(() => expect(rootChanged).toHaveBeenCalledOnce())
    stop()
  })

  it('does not copy a link for a group with an empty groupId', async () => {
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    await copyCatalogEntryLink(
      {
        kind: 'group',
        workerId: 'w-1',
        workerName: 'Laptop',
        group: group('').item.value,
        matchingNodes: [],
        matchingNodesTruncated: false,
      },
      'ws-1',
      'https://hub.example',
    )
    expect(copySpy).not.toHaveBeenCalled()
  })
})

describe('createWorkspaceArtifactsPresence', () => {
  it('skips probing when no workspace or scope exists, and flips reactively on artifact history changes', async () => {
    const a1 = makeSummary('a1', 'Plan', '2026-01-02T00:00:00Z')
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(artifactListPage({ artifacts: [] }))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [a1],
      }))
      .mockResolvedValueOnce(artifactListPage({ artifacts: [] }))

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
    let resolveSecond!: (v: ReturnType<typeof artifactListPage>) => void
    let resolveWs2!: (v: ReturnType<typeof artifactListPage>) => void
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [a1],
      }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSecond = resolve }))
      .mockRejectedValueOnce(new Error('transient worker glitch'))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveWs2 = resolve }))
      .mockResolvedValueOnce(artifactListPage({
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

      resolveSecond(artifactListPage({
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

      resolveWs2(artifactListPage({ artifacts: [] }))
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
    let resolveStale!: (v: ReturnType<typeof artifactListPage>) => void
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      // Multi-worker fan-out in ws-1: w-1 fails, w-2 returns an artifact -> visible.
      .mockRejectedValueOnce(new Error('w1 offline'))
      .mockResolvedValueOnce(artifactListPage({
        artifacts: [a1],
      }))
      // Switch to ws-2: slow probe that will be superseded before it resolves.
      .mockImplementationOnce(() => new Promise((resolve) => {
        resolveStale = resolve
      }))
      // Switch to ws-3: empty workspace.
      .mockResolvedValueOnce(artifactListPage({ artifacts: [] }))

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
      resolveStale(artifactListPage({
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
