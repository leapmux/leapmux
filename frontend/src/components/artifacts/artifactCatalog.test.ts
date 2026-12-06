import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import * as toast from '~/components/common/Toast'
import {
  ArtifactKind,
  HideArtifactResponseSchema,
  ListArtifactsResponseSchema,
  UnhideArtifactResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import {
  _resetArtifactCatalogCacheForTest,
  clearArtifactCatalogCache,
  fetchArtifactCatalogPage,
  hideCatalogArtifacts,
  peekArtifactCatalogCache,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { onArtifactHistoryChange } from './artifactHistory'

afterEach(() => {
  clearArtifactCatalogCache()
  vi.restoreAllMocks()
})

describe('artifactCatalog', () => {
  it('clears cached entries and pagination cursors on storage account change', async () => {
    _resetArtifactCatalogCacheForTest()
    setStorageAccountForTests('account-a')
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [
        {
          latest: {
            revision: {
              ref: { artifactId: 'a1', revisionId: 'r1' },
              title: 'Account A Spec',
              kind: ArtifactKind.MARKDOWN,
              ordinal: 1n,
            },
            source: {
              reference: { case: 'library', value: true },
            },
          },
          revisionCount: 1n,
        },
      ],
      nextCursor: 'cursor-a',
    }))

    const page = await fetchArtifactCatalogPage('worker-1', { limit: 50 })
    expect(page.items).toHaveLength(1)
    expect(page.nextCursor).toBe('cursor-a')
    expect(peekArtifactCatalogCache('worker-1', { limit: 50 })?.nextCursor).toBe('cursor-a')

    // Switching accounts must drop cached artifacts and cursors immediately.
    setStorageAccountForTests('account-b')
    expect(peekArtifactCatalogCache('worker-1', { limit: 50 })).toBeUndefined()

    // An in-flight fetch started before an account switch must NOT repopulate the cache after switching.
    let resolveInFlight!: (value: ReturnType<typeof create<typeof ListArtifactsResponseSchema>>) => void
    vi.spyOn(workerArtifact, 'listArtifacts').mockImplementationOnce(() => new Promise((resolve) => {
      resolveInFlight = resolve
    }))
    const pending = fetchArtifactCatalogPage('worker-1', { limit: 50 })
    setStorageAccountForTests('account-c')
    resolveInFlight(create(ListArtifactsResponseSchema, {
      artifacts: [
        {
          latest: {
            revision: {
              ref: { artifactId: 'a-stale', revisionId: 'r-stale' },
              title: 'Stale Account B Spec',
              kind: ArtifactKind.MARKDOWN,
              ordinal: 1n,
            },
            source: {
              reference: { case: 'library', value: true },
            },
          },
          revisionCount: 1n,
        },
      ],
      nextCursor: 'cursor-stale',
    }))
    await pending
    expect(peekArtifactCatalogCache('worker-1', { limit: 50 })).toBeUndefined()
  })

  it('hides artifacts, notifies wildcard history listeners, and supports Undo restore', async () => {
    const hideSpy = vi.spyOn(workerArtifact, 'hideArtifact').mockResolvedValue(create(HideArtifactResponseSchema, {}))
    const unhideSpy = vi.spyOn(workerArtifact, 'unhideArtifact').mockResolvedValue(create(UnhideArtifactResponseSchema, {}))
    const notifSpy = vi.spyOn(toast, 'showNotificationToast').mockImplementation(() => {})
    const infoSpy = vi.spyOn(toast, 'showInfoToast').mockImplementation(() => {})

    const wildcardRefresh = vi.fn()
    const unsubscribe = onArtifactHistoryChange('worker-1', undefined, wildcardRefresh)

    await hideCatalogArtifacts('worker-1', [
      { artifactId: 'a1', title: 'Architecture' },
    ])
    expect(hideSpy).toHaveBeenCalledWith('worker-1', { artifactId: 'a1' }, undefined)
    await Promise.resolve()
    expect(wildcardRefresh).toHaveBeenCalledTimes(1)
    expect(notifSpy).toHaveBeenCalledOnce()

    // Trigger the Undo button from the notification toast.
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
})
