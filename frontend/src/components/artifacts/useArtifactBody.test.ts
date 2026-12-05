import type { GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { clone, create } from '@bufbuild/protobuf'
import { cleanup, renderHook } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactAddressSchema, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { deferred } from '~/test-support/async'
import { useArtifactBody } from './useArtifactBody'

afterEach(() => {
  cleanup()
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
})
