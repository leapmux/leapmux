import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactKind,
  ArtifactListScope,
  ArtifactSummarySchema,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import {
  createArtifactCatalogController,
  fetchArtifactCatalogPage,
  hideCatalogArtifacts,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { onArtifactHistoryChange } from './artifactHistory'

function makeSummary(id: string, title: string) {
  return create(ArtifactSummarySchema, {
    latest: {
      revision: {
        ref: { artifactId: id, revisionId: `${id}-r1` },
        title,
        kind: ArtifactKind.MARKDOWN,
        ordinal: 1n,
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
  it('merges cursor pages with priorItems and clears controller state on storage account change', async () => {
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

    // Cursor append merges priorItems cleanly without relying on a cross-worker global cache.
    const p2 = await fetchArtifactCatalogPage('worker-1', { limit: 50 }, {
      cursor: 'cursor-a',
      priorItems: p1.items,
    })
    expect(p2.items.map(s => s.latest?.revision?.ref?.artifactId)).toEqual(['a1', 'a2'])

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
        workerId: () => 'worker-1',
        workspaceAgentIds: () => ['ag-1'],
        workspaceWorkingDirs: () => [],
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
      expect(ctrl.items()).toEqual([])
      expect(ctrl.nextCursor()).toBe('')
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
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => {})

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
    toastArg.destination!.open()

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
})
