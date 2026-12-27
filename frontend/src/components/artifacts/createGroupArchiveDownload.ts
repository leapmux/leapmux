import type { Accessor } from 'solid-js'
import type { ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { ArtifactGroupChangedError, downloadArtifactGroupArchive } from './artifactGroupData'

function targetKey(workerId: string | undefined, address: ArtifactGroupAddress | undefined): string {
  const groupId = address?.ref?.groupId ?? ''
  const source = address?.source?.reference
  const sourcePart = source?.case
    ? `${source.case}:${String(source.value)}`
    : ''
  return `${workerId ?? ''}\0${groupId}\0${sourcePart}`
}

/** The "Download Archive" action of a group. A second click while it runs does nothing. */
export function createGroupArchiveDownload(options: {
  workerId: Accessor<string | undefined>
  address: Accessor<ArtifactGroupAddress | undefined>
}): { downloading: Accessor<boolean>, error: Accessor<string>, download: () => Promise<void> } {
  const [downloading, setDownloading] = createSignal(false)
  const [error, setError] = createSignal('')
  let controller = new AbortController()

  const reset = () => {
    controller.abort()
    controller = new AbortController()
    setDownloading(false)
    setError('')
  }

  createEffect(on(
    () => targetKey(options.workerId(), options.address()),
    reset,
    { defer: true },
  ))
  onCleanup(() => controller.abort())

  const download = async () => {
    const workerId = options.workerId()
    const address = options.address()
    if (!workerId || !address || downloading())
      return
    const active = controller
    setDownloading(true)
    setError('')
    try {
      await downloadArtifactGroupArchive(workerId, address, active.signal)
    }
    catch (failure) {
      if (!active.signal.aborted) {
        setError(failure instanceof ArtifactGroupChangedError
          ? failure.message
          : 'The archive download failed. Try again.')
      }
    }
    finally {
      if (!active.signal.aborted)
        setDownloading(false)
    }
  }
  return { downloading, error, download }
}
