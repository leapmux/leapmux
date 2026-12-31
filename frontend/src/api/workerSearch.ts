/**
 * E2EE streaming and unary wrappers for WorkerSearchService.
 *
 * Every stream wraps `channelManager.stream` with `bufferStreamHandle` so frames
 * arriving before handlers attach are never lost, and sends `StreamCancel` on
 * cancel or AbortSignal trigger.
 */

import type { DescMessage, DescMethodServerStreaming, MessageInitShape } from '@bufbuild/protobuf'
import type {
  SearchArtifactsRequestSchema,
  SearchAutomationsRequestSchema,
  SearchCodeRequestSchema,
  SearchHit,
  SearchMatchLocation,
  SearchMemoryRequestSchema,
  SearchReviewsRequestSchema,
  SearchStreamEnd,
  SearchStreamEvent,
  SearchTranscriptsRequestSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { channelManager, workerSearch } from '~/api/workerRpc'
import { WorkerSearchService } from '~/generated/proto/leapmux/v1/search_pb'

export { workerSearch }

export interface SearchStreamHandle {
  readonly onEvent: (cb: (event: SearchStreamEvent) => void) => void
  readonly onEnd: (cb: () => void) => void
  readonly onError: (cb: (err: Error) => void) => void
  readonly cancel: () => void
}

async function openSearchStream<I extends DescMessage>(
  workerId: string,
  method: DescMethodServerStreaming<I, typeof WorkerSearchService.method.searchTranscripts.output>,
  request: MessageInitShape<I>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  if (signal?.aborted) {
    throw new DOMException('Search aborted', 'AbortError')
  }
  const channelId = await channelManager.getOrOpenChannel(workerId)
  if (signal?.aborted) {
    throw new DOMException('Search aborted', 'AbortError')
  }
  const rawHandle = channelManager.stream(channelId, method, request)
  const buffered = bufferStreamHandle(rawHandle)

  let cancelled = false
  const cancel = (): void => {
    if (cancelled)
      return
    cancelled = true
    rawHandle.cancel()
  }

  if (signal) {
    const onAbort = (): void => {
      cancel()
    }
    if (signal.aborted) {
      cancel()
    }
    else {
      signal.addEventListener('abort', onAbort, { once: true })
      const cleanup = (): void => {
        signal.removeEventListener('abort', onAbort)
      }
      const origEnd = buffered.onEnd
      const origError = buffered.onError
      return {
        onEvent: buffered.onEvent,
        onEnd: cb => origEnd(() => {
          cleanup()
          cb()
        }),
        onError: cb => origError((err) => {
          cleanup()
          cb(err)
        }),
        cancel: () => {
          cleanup()
          cancel()
        },
      }
    }
  }

  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel,
  }
}

export function streamSearchTranscripts(
  workerId: string,
  request: MessageInitShape<typeof SearchTranscriptsRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchTranscripts, request, signal)
}

export function streamSearchCode(
  workerId: string,
  request: MessageInitShape<typeof SearchCodeRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchCode, request, signal)
}

export function streamSearchArtifacts(
  workerId: string,
  request: MessageInitShape<typeof SearchArtifactsRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchArtifacts, request, signal)
}

export function streamSearchMemory(
  workerId: string,
  request: MessageInitShape<typeof SearchMemoryRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchMemory, request, signal)
}

export function streamSearchReviews(
  workerId: string,
  request: MessageInitShape<typeof SearchReviewsRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchReviews, request, signal)
}

export function streamSearchAutomations(
  workerId: string,
  request: MessageInitShape<typeof SearchAutomationsRequestSchema>,
  signal?: AbortSignal,
): Promise<SearchStreamHandle> {
  return openSearchStream(workerId, WorkerSearchService.method.searchAutomations, request, signal)
}

export interface CollectedSearchStream {
  readonly hits: SearchHit[]
  readonly locations: SearchMatchLocation[]
  readonly end?: SearchStreamEnd | undefined
}

export interface CollectStreamCallbacks {
  readonly onHits?: ((hits: readonly SearchHit[]) => void) | undefined
  readonly onLocations?: ((locations: readonly SearchMatchLocation[]) => void) | undefined
  readonly onIndexWarming?: ((warming: boolean) => void) | undefined
}

/**
 * Consume a SearchStreamHandle to completion, firing incremental callbacks as
 * batches arrive and resolving with all collected hits, locations, and final end frame.
 */
export function collectSearchStream(
  handlePromise: Promise<SearchStreamHandle>,
  callbacks?: CollectStreamCallbacks,
  signal?: AbortSignal,
): Promise<CollectedSearchStream> {
  return new Promise<CollectedSearchStream>((resolve, reject) => {
    const hits: SearchHit[] = []
    const locations: SearchMatchLocation[] = []
    let endFrame: SearchStreamEnd | undefined
    let settled = false
    let activeHandle: SearchStreamHandle | null = null

    let onAbort = (): void => {}

    const finish = (fn: () => void): void => {
      if (settled)
        return
      settled = true
      if (signal)
        signal.removeEventListener('abort', onAbort)
      fn()
    }

    onAbort = (): void => {
      activeHandle?.cancel()
      finish(() => reject(new DOMException('Search aborted', 'AbortError')))
    }

    if (signal) {
      if (signal.aborted) {
        finish(() => reject(new DOMException('Search aborted', 'AbortError')))
        return
      }
      signal.addEventListener('abort', onAbort, { once: true })
    }

    handlePromise.then((handle) => {
      if (settled) {
        handle.cancel()
        return
      }
      activeHandle = handle
      handle.onEvent((ev) => {
        if (settled)
          return
        switch (ev.event.case) {
          case 'hits':
            if (ev.event.value.hits.length > 0) {
              hits.push(...ev.event.value.hits)
              callbacks?.onHits?.(ev.event.value.hits)
            }
            break
          case 'locations':
            if (ev.event.value.locations.length > 0) {
              locations.push(...ev.event.value.locations)
              callbacks?.onLocations?.(ev.event.value.locations)
            }
            break
          case 'progress':
            if (ev.event.value.indexWarming) {
              callbacks?.onIndexWarming?.(true)
            }
            break
          case 'end':
            endFrame = ev.event.value
            if (ev.event.value.indexWarming) {
              callbacks?.onIndexWarming?.(true)
            }
            break
          case undefined:
            break
        }
      })
      handle.onEnd(() => {
        finish(() => resolve({ hits, locations, end: endFrame }))
      })
      handle.onError((err) => {
        finish(() => reject(err))
      })
    }).catch((err: unknown) => {
      finish(() => reject(err instanceof Error ? err : new Error(String(err))))
    })
  })
}
