import type { ArtifactBody } from './artifactData'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createSignal, onCleanup } from 'solid-js'
import { ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { saveBytesFile } from '~/lib/fileDownload'
import { readArtifactBody } from './artifactData'
import { artifactDownloadName } from './artifactExport'

/** Download the original version from a chat card or its expanded preview. */
export function createArtifactDownload(
  workerId: () => string | undefined,
  address: () => ArtifactAddress,
  body: () => ArtifactBody | undefined,
) {
  const [failedAddress, setFailedAddress] = createSignal<ArtifactAddress>()
  const [downloading, setDownloading] = createSignal(false)
  let controller: AbortController | undefined
  onCleanup(() => controller?.abort())
  const download = async () => {
    const worker = workerId()
    if (!worker || downloading())
      return
    controller = new AbortController()
    const { signal } = controller
    const target = address()
    setFailedAddress(undefined)
    setDownloading(true)
    try {
      const loaded = body()
      const result = loaded?.representation === ArtifactRepresentation.SOURCE
        ? loaded
        : await readArtifactBody(worker, target, ArtifactRepresentation.SOURCE, signal)
      signal.throwIfAborted()
      await saveBytesFile(result.bytes, artifactDownloadName(result.revision), 'application/octet-stream', 'dialog')
    }
    catch {
      if (!signal.aborted)
        setFailedAddress(target)
    }
    finally {
      controller = undefined
      setDownloading(false)
    }
  }
  // Navigation can replace the document while a save dialog is open.
  return { download, downloading, downloadFailed: () => failedAddress() === address() }
}
