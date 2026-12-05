import type { ArtifactBody } from './artifactData'
import type { ArtifactAddress, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { equals } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { readArtifactBody } from './artifactData'

export function useArtifactBody(
  address: () => ArtifactAddress | undefined,
  workerId: () => string,
  representation: () => ArtifactRepresentation,
  onBody?: (body: ArtifactBody) => void,
) {
  const [body, setBody] = createSignal<ArtifactBody>()
  const [error, setError] = createSignal<unknown>()
  const [attempt, setAttempt] = createSignal(0)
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
    attempt()
    setError(undefined)
    setBody(undefined)
    if (!read)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    void readArtifactBody(read.worker, read.source, read.form, controller.signal).then(
      (result) => {
        if (!controller.signal.aborted) {
          setBody(result)
          onBody?.(result)
        }
      },
      (failure: unknown) => {
        if (!controller.signal.aborted)
          setError(failure)
      },
    )
  })
  return {
    body,
    error,
    retry: () => setAttempt(value => value + 1),
  }
}
