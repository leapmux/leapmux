import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChannelError } from '~/lib/channelError'
import { deferred, flush, inRoot, settle } from '~/test-support/async'
import { invalidateArtifactHistory } from './artifactHistory'
import { artifactLinkAddress } from './artifactLinks'
import { useArtifactRevisions } from './useArtifactRevisions'

const { listArtifactRevisions } = vi.hoisted(() => ({
  listArtifactRevisions: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({
  workerArtifact: { listArtifactRevisions },
}))

const address = artifactLinkAddress({
  workspaceId: 'workspace',
  workerId: 'worker',
  artifactId: 'family',
  revisionId: 'revision',
  sourceKind: 'tab',
  sourceId: 'viewer',
})
const empty = { revisions: [], nextBeforeOrdinal: 0n }

function makeRevision(artifactId: string, revisionId: string, ordinal: bigint, title: string, source = address.source): ArtifactRevisionView {
  return {
    revision: {
      ref: { artifactId, revisionId },
      ordinal,
      title,
    },
    source,
  } as ArtifactRevisionView
}

beforeEach(() => {
  listArtifactRevisions.mockReset()
})

describe('useArtifactRevisions', () => {
  const history = () => useArtifactRevisions({
    workerId: () => 'worker',
    address: () => address,
    active: () => true,
  })

  it('retains the oldest loaded ordinal through short pages and a failed refresh', () => inRoot(async () => {
    let latest = 40
    let reject = false
    listArtifactRevisions.mockImplementation(async (_, { beforeOrdinal, limit }) => {
      if (reject && beforeOrdinal)
        throw new Error('offline')
      const start = beforeOrdinal
        ? Number(beforeOrdinal) - 1
        : latest
      const count = Math.min(10, limit || 25, start)
      const revisions = Array.from({ length: count }, (_, i) => makeRevision('family', String(start - i), BigInt(start - i), 'item'))
      return {
        revisions,
        nextBeforeOrdinal: start === count
          ? 0n
          : BigInt(start - count + 1),
      }
    })
    const state = history()
    await settle()
    for (let page = 0; page < 2; page++) {
      state.loadMore()
      await settle()
    }
    expect(state.versions()).toHaveLength(30)
    for (const extra of [2, 28]) {
      latest += extra
      invalidateArtifactHistory('worker', 'family')
      await settle()
      expect(state.versions().map(v => v.revision?.ordinal)).toEqual(Array.from({ length: latest - 10 }, (_, i) => BigInt(latest - i)))
      expect(state.earlier()).toBe(11n)
    }
    reject = true
    latest++
    state.retry()
    await settle()
    expect(state.failed()).toBe(true)
    expect(state.versions()[0]?.revision?.ordinal).toBe(70n)
    expect(state.earlier()).toBe(11n)
    reject = false
    state.retry()
    await settle()
    expect(state.versions()).toHaveLength(61)
  }))

  for (const code of [Code.PermissionDenied, Code.NotFound]) {
    it.each(['refresh', 'append', 'later'])(`clears denied history on %s with code ${code}`, action => inRoot(async () => {
      const revision = makeRevision('family', 'revision', 3n, 'Third')
      const page = {
        revisions: [revision],
        nextBeforeOrdinal: 3n,
      }
      listArtifactRevisions.mockResolvedValue(page)
      const state = history()
      await settle()
      if (action === 'later') {
        listArtifactRevisions.mockResolvedValueOnce({
          revisions: [
            makeRevision('family', 'four', 4n, 'Fourth'),
          ],
          nextBeforeOrdinal: 4n,
        })
      }
      listArtifactRevisions.mockRejectedValueOnce(new ChannelError('rpc', 'access lost', { code }))
      if (action === 'append')
        state.loadMore()
      else
        state.retry()
      await settle()
      expect(state.versions()).toEqual([])
      expect(state.earlier()).toBe(0n)
      expect(state.failed()).toBe(true)
      state.retry()
      await settle()
      expect(state.versions()).toEqual([revision])
    }))
  }

  it('requests history through the family even after the selected revision disappears', () => inRoot(async () => {
    let removed = false
    const third = makeRevision('family', 'revision', 3n, 'Third')
    const second = makeRevision('family', 'second', 2n, 'Second')
    listArtifactRevisions.mockImplementation(async (_, request) => {
      if (removed && request.address.ref.revisionId)
        throw new ChannelError('rpc', 'missing', { code: Code.NotFound })
      return {
        revisions: removed
          ? [second]
          : [third, second],
        nextBeforeOrdinal: 0n,
      }
    })
    const state = history()
    await settle()
    removed = true
    state.retry()
    await settle()
    expect(state.versions()).toEqual([second])
    expect(address.ref?.revisionId).toBe('revision')
    for (const [, request] of listArtifactRevisions.mock.calls) {
      expect(request.address.ref.revisionId).toBeFalsy()
      expect(request.address.source).toEqual(address.source)
    }
  }))

  it('queues one refresh during append and rejects a nonadvancing cursor without a partial commit', () => inRoot(async () => {
    const version = (n: number) => makeRevision('family', String(n), BigInt(n), 'draft')
    const first = {
      revisions: [
        version(3),
      ],
      nextBeforeOrdinal: 3n,
    }
    const held = deferred<typeof first>()
    listArtifactRevisions.mockResolvedValueOnce(first).mockReturnValueOnce(held.promise).mockResolvedValueOnce({
      revisions: [
        version(4),
      ],
      nextBeforeOrdinal: 4n,
    }).mockResolvedValueOnce({
      revisions: [
        version(3),
      ],
      nextBeforeOrdinal: 4n,
    })
    const state = history()
    await settle()
    state.loadMore()
    invalidateArtifactHistory('worker')
    await settle()
    invalidateArtifactHistory('worker')
    await settle()
    held.resolve({
      revisions: [
        version(2),
      ],
      nextBeforeOrdinal: 2n,
    })
    await settle()
    expect(state.failed()).toBe(true)
    expect(state.versions().map(item => item.revision?.ordinal)).toEqual([3n, 2n])
    expect(state.earlier()).toBe(2n)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(4)
  }))

  it('coalesces a readiness signal and same-family changes during a request', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      useArtifactRevisions({
        workerId: () => 'worker',
        address: () => address,
        active: () => true,
      })
    })
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal

    invalidateArtifactHistory('worker')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('worker', 'family')
    invalidateArtifactHistory('other-worker', 'family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)
    expect(signal.aborted).toBe(false)

    first.resolve(empty)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)

    invalidateArtifactHistory('worker', 'unrelated-family')
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    dispose()
  })

  it('aborts in-flight requests and drops queued refreshes when hidden', async () => {
    const first = deferred<typeof empty>()
    listArtifactRevisions.mockResolvedValue(empty).mockReturnValueOnce(first.promise)
    const [active, setActive] = createSignal(true)
    let state!: ReturnType<typeof useArtifactRevisions>
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      state = useArtifactRevisions({
        workerId: () => 'worker',
        address: () => address,
        active,
      })
    })
    const signal = listArtifactRevisions.mock.calls[0]![2].signal as AbortSignal
    expect(state.loading()).toBe(true)

    invalidateArtifactHistory('worker', 'family')
    setActive(false)
    first.resolve(empty)
    await flush()
    expect(signal.aborted).toBe(true)
    expect(state.loading()).toBe(false)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(1)

    setActive(true)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    dispose()
  })

  it('preserves cached versions across visibility toggles and resets when the artifact changes', async () => {
    const rev2 = makeRevision('family', 'rev-2', 2n, 'V2')
    const rev1 = makeRevision('family', 'rev-1', 1n, 'V1')
    const otherAddress = artifactLinkAddress({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'other-family',
      revisionId: 'other-rev-1',
      sourceKind: 'tab',
      sourceId: 'viewer',
    })
    const otherRev1 = makeRevision('other-family', 'other-rev-1', 1n, 'Other', otherAddress.source)
    const pendingOther = deferred<{ revisions: ArtifactRevisionView[], nextBeforeOrdinal: bigint }>()

    listArtifactRevisions
      .mockResolvedValueOnce({
        revisions: [rev2, rev1],
        nextBeforeOrdinal: 1n,
      })
      .mockResolvedValueOnce({
        revisions: [rev2, rev1],
        nextBeforeOrdinal: 1n,
      })
      .mockReturnValueOnce(pendingOther.promise)

    const [active, setActive] = createSignal(true)
    const [currentAddress, setCurrentAddress] = createSignal<ArtifactAddress>(address)
    let state!: ReturnType<typeof useArtifactRevisions>
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      state = useArtifactRevisions({
        workerId: () => 'worker',
        address: currentAddress,
        active,
      })
    })

    await flush()
    expect(state.versions()).toEqual([rev2, rev1])
    expect(state.earlier()).toBe(1n)

    // Hiding keeps cached versions so Compare mode survives tab switches.
    setActive(false)
    await flush()
    expect(state.versions()).toEqual([rev2, rev1])

    // Showing again refreshes silently without dropping versions.
    setActive(true)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    expect(state.versions()).toEqual([rev2, rev1])

    // Switching artifacts resets versions and pagination cursor immediately.
    setCurrentAddress(otherAddress)
    await flush()
    expect(state.versions()).toEqual([])
    expect(state.earlier()).toBe(0n)
    expect(state.loading()).toBe(true)

    pendingOther.resolve({
      revisions: [otherRev1],
      nextBeforeOrdinal: 0n,
    })
    await flush()
    expect(state.versions()).toEqual([otherRev1])
    expect(state.loading()).toBe(false)
    dispose()
  })

  it('appends paginated revisions on loadMore and keeps same-artifact revision switches cache-warm', async () => {
    const rev2Address = artifactLinkAddress({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'family',
      revisionId: 'rev-2',
      sourceKind: 'tab',
      sourceId: 'viewer',
    })
    const rev1Address = artifactLinkAddress({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'family',
      revisionId: 'rev-1',
      sourceKind: 'tab',
      sourceId: 'viewer',
    })
    const rev2 = makeRevision('family', 'rev-2', 2n, 'Spec', rev2Address.source)
    const rev1 = makeRevision('family', 'rev-1', 1n, 'Spec', rev1Address.source)

    listArtifactRevisions
      .mockResolvedValueOnce({
        revisions: [rev2],
        nextBeforeOrdinal: 2n,
      })
      .mockResolvedValueOnce({
        revisions: [rev1],
        nextBeforeOrdinal: 0n,
      })

    const [currentAddress, setCurrentAddress] = createSignal<ArtifactAddress>(rev2Address)
    let state!: ReturnType<typeof useArtifactRevisions>
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      state = useArtifactRevisions({
        workerId: () => 'worker',
        address: currentAddress,
        active: () => true,
      })
    })

    await flush()
    expect(state.versions()).toEqual([rev2])
    expect(state.earlier()).toBe(2n)

    state.loadMore()
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    expect(listArtifactRevisions).toHaveBeenLastCalledWith(
      'worker',
      expect.objectContaining({ beforeOrdinal: 2n }),
      expect.anything(),
    )
    expect(state.versions()).toEqual([rev2, rev1])
    expect(state.earlier()).toBe(0n)

    // Switching to rev-1 already present in versions does not re-fetch.
    setCurrentAddress(rev1Address)
    await flush()
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)
    dispose()
  })

  it('reloads when address source changes, recovers on retry, and reloads on revisionId change after failure', async () => {
    const libraryAddress = artifactLinkAddress({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'family',
      revisionId: 'revision',
      sourceKind: 'library',
      sourceId: '',
    })
    const rev2Address = artifactLinkAddress({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'family',
      revisionId: 'rev-2',
      sourceKind: 'library',
      sourceId: '',
    })
    const rev1 = makeRevision('family', 'revision', 1n, 'Tab')
    const rev2 = makeRevision('family', 'rev-2', 2n, 'Library', rev2Address.source)

    listArtifactRevisions
      .mockResolvedValueOnce({
        revisions: [rev1],
        nextBeforeOrdinal: 0n,
      })
      .mockRejectedValueOnce(new Error('forbidden'))
      .mockRejectedValueOnce(new Error('still forbidden'))
      .mockResolvedValueOnce({
        revisions: [rev2],
        nextBeforeOrdinal: 0n,
      })

    const [currentAddress, setCurrentAddress] = createSignal<ArtifactAddress>(address)
    let state!: ReturnType<typeof useArtifactRevisions>
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      state = useArtifactRevisions({
        workerId: () => 'worker',
        address: currentAddress,
        active: () => true,
      })
    })

    await flush()
    expect(state.versions()).toEqual([rev1])
    expect(state.failed()).toBe(false)

    // Changing source triggers a reload (which fails here).
    setCurrentAddress(libraryAddress)
    await flush()
    expect(state.failed()).toBe(true)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(2)

    // Explicit retry attempts another fetch.
    state.retry()
    await flush()
    expect(state.failed()).toBe(true)
    expect(listArtifactRevisions).toHaveBeenCalledTimes(3)

    // Changing revisionId after failure triggers a recovery reload.
    setCurrentAddress(rev2Address)
    await flush()
    expect(state.failed()).toBe(false)
    expect(state.versions()).toEqual([rev2])
    expect(listArtifactRevisions).toHaveBeenCalledTimes(4)
    dispose()
  })
})
