import type { ArtifactBody } from './artifactData'
import type { ArtifactAddress, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { peekCachedArtifactBody, readArtifactBody, storeCachedArtifactBody } from './artifactData'

export function useArtifactBody(
  address: () => ArtifactAddress | undefined,
  workerId: () => string,
  representation: () => ArtifactRepresentation,
  onBody?: (body: ArtifactBody) => void,
  opts?: { cache?: boolean | undefined },
) {
  const [body, setBody] = createSignal<ArtifactBody>()
  const [error, setError] = createSignal<unknown>()
  const [loading, setLoading] = createSignal(false)
  const [retryRequest, setRetryRequest] = createSignal<{ read: { source: ArtifactAddress, worker: string, form: ArtifactRepresentation }, count: number }>()
  // A viewport measurement can change without changing which artifact is visible.
  const selectedRead = createMemo(() => {
    const source = address()
    const worker = workerId()
    return source && worker
      ? {
          source,
          worker,
          form: representation(),
        }
      : undefined
  }, undefined, {
    equals: (current, next) => current === next || (
      current !== undefined && next !== undefined
      && current.worker === next.worker && current.form === next.form
      && equals(ArtifactAddressSchema, current.source, next.source)
    ),
  })

  createEffect(() => {
    const read = selectedRead()
    const retryState = retryRequest()
    const skipCache = retryState !== undefined && retryState.read === read
    setError(undefined)
    if (!read) {
      setBody(undefined)
      setLoading(false)
      return
    }
    const useCache = opts?.cache === true
    if (useCache && !skipCache) {
      const cached = peekCachedArtifactBody(read.worker, read.source, read.form)
      if (cached !== undefined) {
        setBody(cached)
        setLoading(false)
        untrack(() => onBody?.(cached))
        return
      }
    }
    setBody(undefined)
    setLoading(true)
    const controller = new AbortController()
    onCleanup(() => {
      controller.abort()
      setLoading(false)
    })
    void readArtifactBody(read.worker, read.source, read.form, controller.signal).then(
      (result) => {
        if (!controller.signal.aborted) {
          if (useCache)
            storeCachedArtifactBody(read.worker, read.source, read.form, result)
          setBody(result)
          setLoading(false)
          onBody?.(result)
        }
      },
      (failure: unknown) => {
        if (!controller.signal.aborted) {
          setError(failure)
          setLoading(false)
        }
      },
    )
  })
  return {
    body,
    error,
    loading,
    retry: () => {
      const read = selectedRead()
      if (read) {
        setRetryRequest(current => ({ read, count: (current?.read === read
          ? current.count
          : 0) + 1 }))
      }
    },
  }
}
