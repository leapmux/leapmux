import type { GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { clone, create } from '@bufbuild/protobuf'
import { cleanup, renderHook } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRepresentation, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { clearArtifactBodyCache, peekCachedArtifactBody, storeCachedArtifactBody } from './artifactData'
import { useArtifactBody } from './useArtifactBody'

afterEach(() => {
  cleanup()
  clearArtifactBodyCache()
  vi.restoreAllMocks()
})

describe('useArtifactBody', () => {
  it('keeps the current read when a viewport update leaves its address visible', () => {
    const pending = deferred<GetArtifactResponse>()
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'artifact-1', revisionId: 'revision-1' },
      source: {
        reference: { case: 'messageId', value: 'message-1' },
      },
    })
    const [distanceFromViewport, setDistanceFromViewport] = createSignal(101)
    renderHook(() => useArtifactBody(
      () => distanceFromViewport() <= 100
        ? clone(ArtifactAddressSchema, address)
        : undefined,
      () => 'worker-1',
      () => ArtifactRepresentation.SOURCE,
    ))
    expect(request).not.toHaveBeenCalled()
    setDistanceFromViewport(20)
    expect(request).toHaveBeenCalledOnce()
    const signal = request.mock.calls[0]?.[2]?.signal
    expect(signal?.aborted).toBe(false)
    setDistanceFromViewport(0)
    expect(request).toHaveBeenCalledOnce()
    expect(signal?.aborted).toBe(false)
    setDistanceFromViewport(130)
    expect(request).toHaveBeenCalledOnce()
    expect(signal?.aborted).toBe(true)
  })

  it('cancels a read when the saved tab replaces its source message as the authority', () => {
    const pending = deferred<GetArtifactResponse>()
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)
    const [source, setSource] = createSignal<'messageId' | 'tabId'>('messageId')
    renderHook(() => useArtifactBody(
      () => create(ArtifactAddressSchema, {
        ref: { artifactId: 'artifact-1', revisionId: 'revision-1' },
        source: {
          reference: {
            case: source(),
            value: 'source-1',
          },
        },
      }),
      () => 'worker-1',
      () => ArtifactRepresentation.SOURCE,
    ))
    const initialSignal = request.mock.calls[0]?.[2]?.signal
    expect(initialSignal?.aborted).toBe(false)
    setSource('tabId')
    expect(initialSignal?.aborted).toBe(true)
    expect(request.mock.calls.map(([, input]) => input?.address?.source?.reference?.case)).toEqual(['messageId', 'tabId'])
  })

  it('serves cached immutable bodies synchronously for the same authorization source and bypasses cache on retry or account change', async () => {
    setStorageAccountForTests('acct-body-a')
    const content = new TextEncoder().encode('# Hello\n')
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'a-cache', revisionId: 'r-cache' },
          title: 'Hello',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'msg-1' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'a-cache', revisionId: 'r-cache' },
      source: {
        reference: { case: 'messageId', value: 'msg-1' },
      },
    })

    const first = renderHook(() => useArtifactBody(() => address, () => 'worker-1', () => ArtifactRepresentation.SOURCE, undefined, { cache: true }))
    expect(first.result.loading()).toBe(true)
    await vi.waitFor(() => expect(first.result.body()).toBeDefined())
    expect(first.result.loading()).toBe(false)
    expect(request).toHaveBeenCalledOnce()
    first.cleanup()

    // Remounting with the same source reads synchronously from cache with zero RPCs.
    const second = renderHook(() => useArtifactBody(() => address, () => 'worker-1', () => ArtifactRepresentation.SOURCE, undefined, { cache: true }))
    expect(second.result.loading()).toBe(false)
    expect(second.result.body()?.revision.title).toBe('Hello')
    expect(request).toHaveBeenCalledOnce()

    // Calling retry() bypasses the cache and re-fetches.
    second.result.retry()
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(second.result.loading()).toBe(false))
    second.cleanup()

    // Account change clears the cache so the next mount fetches fresh.
    setStorageAccountForTests('acct-body-b')
    const third = renderHook(() => useArtifactBody(() => address, () => 'worker-1', () => ArtifactRepresentation.SOURCE, undefined, { cache: true }))
    expect(third.result.loading()).toBe(true)
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(3))
    third.cleanup()
  })

  it('scopes retry cache bypass to the retried read, untracks onBody cache hits, and rejects library=false cache keys', async () => {
    setStorageAccountForTests('acct-body-retry')
    clearArtifactBodyCache()
    const bytes = new TextEncoder().encode('# Doc')
    const makeAddr = (id: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: id, revisionId: `${id}-r1` },
      source: {
        reference: { case: 'messageId', value: `m-${id}` },
      },
    })
    const a1 = makeAddr('art-1')
    const a2 = makeAddr('art-2')

    const request = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const addr = req.address!
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: addr.ref,
            title: addr.ref?.artifactId ?? '',
            kind: ArtifactKind.MARKDOWN,
            mediaType: 'text/markdown',
            fileName: 'doc.md',
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: addr.source,
        },
        representation: ArtifactRepresentation.SOURCE,
        totalSize: BigInt(bytes.length),
        chunk: bytes,
      })
    })

    // Pre-populate a2 in cache and verify invalid library=false is not cached.
    const [currentAddr, setCurrentAddr] = createSignal(a1)
    const [trackedSig, setTrackedSig] = createSignal(0)
    const onBody = vi.fn(() => {
      void trackedSig()
    })
    const invalidLibrary = create(ArtifactAddressSchema, {
      ref: { artifactId: 'bad', revisionId: 'bad-r1' },
      source: {
        reference: { case: 'library', value: false },
      },
    })
    storeCachedArtifactBody('worker-1', invalidLibrary, ArtifactRepresentation.SOURCE, {
      revision: create(GetArtifactResponseSchema).view?.revision ?? ({} as never),
      origin: undefined,
      bytes,
      representation: ArtifactRepresentation.SOURCE,
    })
    expect(peekCachedArtifactBody('worker-1', invalidLibrary, ArtifactRepresentation.SOURCE)).toBeUndefined()

    const hook = renderHook(() => useArtifactBody(
      currentAddr,
      () => 'worker-1',
      () => ArtifactRepresentation.SOURCE,
      onBody,
      { cache: true },
    ))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-1'))
    expect(request).toHaveBeenCalledTimes(1)

    // Load a2 so it is cached, then switch back to a1 and retry a1.
    setCurrentAddr(a2)
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-2'))
    expect(request).toHaveBeenCalledTimes(2)

    setCurrentAddr(a1)
    expect(hook.result.body()?.revision.title).toBe('art-1')
    expect(request).toHaveBeenCalledTimes(2)

    // Mutating a signal read inside onBody during cache hit must not re-trigger the effect.
    const callsBeforeSig = onBody.mock.calls.length
    setTrackedSig(1)
    expect(onBody).toHaveBeenCalledTimes(callsBeforeSig)

    // Retry a1 -> forces RPC; then switch to a2 -> must STILL hit cache (no 4th RPC).
    hook.result.retry()
    await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(3))
    await vi.waitFor(() => expect(hook.result.loading()).toBe(false))

    setCurrentAddr(a2)
    expect(hook.result.body()?.revision.title).toBe('art-2')
    expect(request).toHaveBeenCalledTimes(3)
    hook.cleanup()
  })

  it('lazy-loads on active, retains loaded body when hidden, and defers fetches when address changes while hidden', async () => {
    const makeAddr = (revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'a-keep', revisionId },
      source: {
        reference: { case: 'tabId', value: 'tab-keep' },
      },
    })
    const makeReply = (revisionId: string) => {
      const bytes = new TextEncoder().encode(`body-${revisionId}`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: { artifactId: 'a-keep', revisionId },
            title: `title-${revisionId}`,
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: {
            reference: { case: 'tabId', value: 'tab-keep' },
          },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    }

    const firstPending = deferred<GetArtifactResponse>()
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockReturnValueOnce(firstPending.promise)
      .mockImplementation(async (_, req) => makeReply(req?.address?.ref?.revisionId ?? 'r1'))

    const [active, setActive] = createSignal(false)
    const [addr, setAddr] = createSignal(makeAddr('r1'))
    const [rep, setRep] = createSignal(ArtifactRepresentation.PREVIEW)

    const hook = renderHook(() => useArtifactBody(addr, () => 'worker-1', rep, undefined, {
      active,
      keepLoaded: true,
    }))

    // Inactive before first visit: no RPC.
    expect(request).not.toHaveBeenCalled()
    expect(hook.result.body()).toBeUndefined()

    // Activating starts fetch; deactivating before settlement aborts it.
    setActive(true)
    expect(request).toHaveBeenCalledTimes(1)
    const firstSignal = request.mock.calls[0]?.[2]?.signal
    expect(firstSignal?.aborted).toBe(false)
    setActive(false)
    expect(firstSignal?.aborted).toBe(true)

    // Re-activating loads and retains body across active true -> false -> true with zero extra RPCs.
    setActive(true)
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('title-r1'))
    expect(request).toHaveBeenCalledTimes(2)
    setActive(false)
    expect(hook.result.body()?.revision.title).toBe('title-r1')
    setActive(true)
    expect(hook.result.body()?.revision.title).toBe('title-r1')
    expect(request).toHaveBeenCalledTimes(2)

    // Changing representation synchronously clears body() until the new read completes.
    setRep(ArtifactRepresentation.SOURCE)
    expect(hook.result.body()).toBeUndefined()
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('title-r1'))
    expect(request).toHaveBeenCalledTimes(3)

    // Changing address while inactive drops retained body and defers fetching until re-activated.
    setActive(false)
    setAddr(makeAddr('r2'))
    expect(hook.result.body()).toBeUndefined()
    expect(request).toHaveBeenCalledTimes(3)

    setActive(true)
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('title-r2'))
    expect(request).toHaveBeenCalledTimes(4)
    hook.cleanup()
  })

  it('retains displayedBody across same-family revision switches while clearing on representation, family, or error transitions', async () => {
    const makeAddr = (artifactId: string, revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId, revisionId },
      source: {
        reference: { case: 'tabId', value: 'tab-stale' },
      },
    })
    const makeReply = (artifactId: string, revisionId: string, rep = ArtifactRepresentation.SOURCE) => {
      const bytes = new TextEncoder().encode(`# ${artifactId} ${revisionId}`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: { artifactId, revisionId },
            title: `${artifactId}-${revisionId}`,
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: {
            reference: { case: 'tabId', value: 'tab-stale' },
          },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: rep,
      })
    }

    const r2Pending = deferred<GetArtifactResponse>()
    const r3Pending = deferred<GetArtifactResponse>()
    const otherFamilyPending = deferred<GetArtifactResponse>()
    const sourcePending = deferred<GetArtifactResponse>()
    const r4Pending = deferred<GetArtifactResponse>()
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(makeReply('art-a', 'r1'))
      .mockReturnValueOnce(r2Pending.promise)
      .mockReturnValueOnce(r3Pending.promise)
      .mockReturnValueOnce(sourcePending.promise)
      .mockReturnValueOnce(otherFamilyPending.promise)
      .mockReturnValueOnce(r4Pending.promise)

    const [addr, setAddr] = createSignal(makeAddr('art-a', 'r1'))
    const [rep, setRep] = createSignal(ArtifactRepresentation.PREVIEW)
    const hook = renderHook(() => useArtifactBody(addr, () => 'worker-1', rep, undefined, {
      keepPreviousOnSameArtifact: true,
    }))

    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-a-r1'))
    expect(hook.result.displayedBody()?.revision.title).toBe('art-a-r1')

    // Switching to r2 in the same family and representation keeps r1 in displayedBody while loading.
    setAddr(makeAddr('art-a', 'r2'))
    expect(hook.result.loading()).toBe(true)
    expect(hook.result.body()).toBeUndefined()
    expect(hook.result.displayedBody()?.revision.title).toBe('art-a-r1')

    // Switching back to the already-loaded r1 cancels r2 without a new RPC.
    setAddr(makeAddr('art-a', 'r1'))
    expect(hook.result.loading()).toBe(false)
    expect(hook.result.body()?.revision.title).toBe('art-a-r1')
    expect(request).toHaveBeenCalledTimes(2)

    // Switching to r3 keeps r1 visible until r3 resolves.
    setAddr(makeAddr('art-a', 'r3'))
    expect(hook.result.loading()).toBe(true)
    expect(hook.result.body()).toBeUndefined()
    expect(hook.result.displayedBody()?.revision.title).toBe('art-a-r1')
    r3Pending.resolve(makeReply('art-a', 'r3'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-a-r3'))
    expect(hook.result.displayedBody()?.revision.title).toBe('art-a-r3')

    // Changing representation clears displayedBody so Preview bytes are never shown as Source.
    setRep(ArtifactRepresentation.SOURCE)
    expect(hook.result.body()).toBeUndefined()
    expect(hook.result.displayedBody()).toBeUndefined()
    sourcePending.resolve(makeReply('art-a', 'r3'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-a-r3'))

    // Switching to a different artifact family clears displayedBody immediately.
    setAddr(makeAddr('art-b', 'b1'))
    expect(hook.result.body()).toBeUndefined()
    expect(hook.result.displayedBody()).toBeUndefined()
    otherFamilyPending.resolve(makeReply('art-b', 'b1'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('art-b-b1'))

    // A failed same-family switch clears displayedBody and exposes the error.
    setAddr(makeAddr('art-b', 'b2'))
    expect(hook.result.displayedBody()?.revision.title).toBe('art-b-b1')
    r4Pending.reject(new Error('not found'))
    await vi.waitFor(() => expect(hook.result.error()).toBeInstanceOf(Error))
    expect(hook.result.displayedBody()).toBeUndefined()
    hook.cleanup()
  })

  it('bypasses stale-body retention on explicit retry and rejects empty artifactId as a shared family', async () => {
    const makeAddr = (artifactId: string, revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId, revisionId },
      source: {
        reference: { case: 'tabId', value: 'tab-edge' },
      },
    })
    const makeReply = (artifactId: string, revisionId: string, title: string) => {
      const bytes = new TextEncoder().encode(`# ${title}`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: { artifactId, revisionId },
            title,
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: {
            reference: { case: 'tabId', value: 'tab-edge' },
          },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    }

    const retryPending = deferred<GetArtifactResponse>()
    const emptyPending = deferred<GetArtifactResponse>()
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(makeReply('art-retry', 'r1', 'Initial'))
      .mockReturnValueOnce(retryPending.promise)
      .mockResolvedValueOnce(makeReply('', 'empty-1', 'Empty One'))
      .mockReturnValueOnce(emptyPending.promise)

    const [addr, setAddr] = createSignal(makeAddr('art-retry', 'r1'))
    const hook = renderHook(() => useArtifactBody(addr, () => 'worker-1', () => ArtifactRepresentation.PREVIEW, undefined, {
      keepPreviousOnSameArtifact: true,
    }))

    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('Initial'))

    // Explicit retry bypasses both the same-read short-circuit and stale retention.
    hook.result.retry()
    expect(request).toHaveBeenCalledTimes(2)
    expect(hook.result.loading()).toBe(true)
    expect(hook.result.body()).toBeUndefined()
    expect(hook.result.displayedBody()).toBeUndefined()
    retryPending.resolve(makeReply('art-retry', 'r1', 'Refreshed'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('Refreshed'))

    // Empty artifactId must never match another empty artifactId as the same family.
    setAddr(makeAddr('', 'empty-1'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('Empty One'))
    setAddr(makeAddr('', 'empty-2'))
    expect(hook.result.loading()).toBe(true)
    expect(hook.result.displayedBody()).toBeUndefined()
    emptyPending.resolve(makeReply('', 'empty-2', 'Empty Two'))
    await vi.waitFor(() => expect(hook.result.body()?.revision.title).toBe('Empty Two'))
    hook.cleanup()
  })
})
