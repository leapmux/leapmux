import type { Accessor } from 'solid-js'
import type { ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createSignal, onCleanup } from 'solid-js'
import { ArtifactGroupChangedError, downloadArtifactGroupArchive } from './artifactGroupData'

/** The "Download Archive" action of a group. A second click while it runs does nothing. */
export function createGroupArchiveDownload(options: {
  workerId: Accessor<string | undefined>
  address: Accessor<ArtifactGroupAddress | undefined>
}): { downloading: Accessor<boolean>, error: Accessor<string>, download: () => Promise<void> } {
  const [downloading, setDownloading] = createSignal(false)
  const [error, setError] = createSignal('')
  const controller = new AbortController()
  onCleanup(() => controller.abort())

  const download = async () => {
    const workerId = options.workerId()
    const address = options.address()
    if (!workerId || !address || downloading())
      return
    setDownloading(true)
    setError('')
    try {
      await downloadArtifactGroupArchive(workerId, address, controller.signal)
    }
    catch (failure) {
      if (!controller.signal.aborted) {
        setError(failure instanceof ArtifactGroupChangedError
          ? failure.message
          : 'The archive download failed. Try again.')
      }
    }
    finally {
      if (!controller.signal.aborted)
        setDownloading(false)
    }
  }
  return { downloading, error, download }
}
