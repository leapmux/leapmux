import type { ArtifactBody } from './artifactData'
import type { ArtifactAddress, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { peekCachedArtifactBody, readArtifactBody, storeCachedArtifactBody } from './artifactData'

interface ArtifactReadRequest {
  source: ArtifactAddress
  worker: string
  form: ArtifactRepresentation
}

function sameArtifactRead(
  current: ArtifactReadRequest | undefined,
  next: ArtifactReadRequest | undefined,
): boolean {
  return current === next || (
    current !== undefined && next !== undefined
    && current.worker === next.worker && current.form === next.form
    && equals(ArtifactAddressSchema, current.source, next.source)
  )
}

function sameArtifactFamilyRead(
  current: ArtifactReadRequest | undefined,
  next: ArtifactReadRequest | undefined,
): boolean {
  const currentArtifactId = current?.source.ref?.artifactId
  const nextArtifactId = next?.source.ref?.artifactId
  return current !== undefined && next !== undefined
    && current.worker === next.worker && current.form === next.form
    && Boolean(currentArtifactId) && currentArtifactId === nextArtifactId
}

export function useArtifactBody(
  address: () => ArtifactAddress | undefined,
  workerId: () => string,
  representation: () => ArtifactRepresentation,
  onBody?: (body: ArtifactBody) => void,
  opts?: {
    cache?: boolean | undefined
    active?: (() => boolean) | undefined
    keepLoaded?: boolean | undefined
    keepPreviousOnSameArtifact?: boolean | undefined
  },
) {
  const [rawBody, setRawBody] = createSignal<ArtifactBody>()
  const [loadedRead, setLoadedRead] = createSignal<ArtifactReadRequest>()
  const [error, setError] = createSignal<unknown>()
  const [loading, setLoading] = createSignal(false)
  const [retryRequest, setRetryRequest] = createSignal<{ read: ArtifactReadRequest, count: number }>()
  // A viewport measurement can change without changing which artifact is visible.
  const requestedRead = createMemo<ArtifactReadRequest | undefined>(() => {
    const source = address()
    const worker = workerId()
    return source && worker
      ? {
          source,
          worker,
          form: representation(),
        }
      : undefined
  }, undefined, { equals: sameArtifactRead })

  const selectedRead = createMemo<ArtifactReadRequest | undefined>(() => {
    const read = requestedRead()
    if (!read)
      return undefined
    if (!opts?.active || opts.active())
      return read
    if (opts.keepLoaded && sameArtifactRead(untrack(loadedRead), read))
      return read
    return undefined
  }, undefined, { equals: sameArtifactRead })

  const body = createMemo(() => {
    const current = rawBody()
    const loaded = loadedRead()
    const read = selectedRead()
    return current !== undefined && loaded !== undefined && read !== undefined && sameArtifactRead(loaded, read)
      ? current
      : undefined
  })

  const displayedBody = createMemo(() => {
    const exact = body()
    if (exact !== undefined)
      return exact
    if (opts?.keepPreviousOnSameArtifact !== true)
      return undefined
    const current = rawBody()
    const loaded = loadedRead()
    const read = selectedRead()
    return current !== undefined && loaded !== undefined && read !== undefined && sameArtifactFamilyRead(loaded, read)
      ? current
      : undefined
  })

  createEffect(() => {
    const read = selectedRead()
    const retryState = retryRequest()
    const skipCache = retryState !== undefined && retryState.read === read
    setError(undefined)
    if (!read) {
      batch(() => {
        setRawBody(undefined)
        setLoadedRead(undefined)
        setLoading(false)
      })
      return
    }
    const previousLoaded = untrack(loadedRead)
    const previousBody = untrack(rawBody)
    if (!skipCache && previousBody !== undefined && sameArtifactRead(previousLoaded, read)) {
      batch(() => {
        setLoading(false)
        untrack(() => onBody?.(previousBody))
      })
      return
    }
    const useCache = opts?.cache === true
    if (useCache && !skipCache) {
      const cached = peekCachedArtifactBody(read.worker, read.source, read.form)
      if (cached !== undefined) {
        batch(() => {
          setLoadedRead(read)
          setRawBody(cached)
          setLoading(false)
          untrack(() => onBody?.(cached))
        })
        return
      }
    }
    const keepPrevious = opts?.keepPreviousOnSameArtifact === true
      && !skipCache
      && previousBody !== undefined
      && sameArtifactFamilyRead(previousLoaded, read)
    batch(() => {
      if (!keepPrevious) {
        setRawBody(undefined)
        setLoadedRead(undefined)
      }
      setLoading(true)
    })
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
          batch(() => {
            setLoadedRead(read)
            setRawBody(result)
            setLoading(false)
            onBody?.(result)
          })
        }
      },
      (failure: unknown) => {
        if (!controller.signal.aborted) {
          batch(() => {
            setRawBody(undefined)
            setLoadedRead(undefined)
            setError(failure)
            setLoading(false)
          })
        }
      },
    )
  })
  return {
    body,
    displayedBody,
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
