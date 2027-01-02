import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactAddress, ArtifactBrowserCaptureSchema, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { workerArtifact } from '~/api/workerRpc'
import { artifactViewAddress } from '~/components/artifacts/artifactData'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactBrowserCaptureKind, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { randomUUID } from '~/lib/idGenerator'

export type BrowserCapturePayload = NonNullable<MessageInitShape<typeof ArtifactBrowserCaptureSchema>['capture']>

export interface PublishBrowserCaptureArtifactOptions {
  workerId: string
  tabId: string
  pageId?: string | undefined
  workingDir?: string | undefined
  capture: BrowserCapturePayload
  base?: ArtifactAddress | undefined
  title?: string | undefined
  toastMessage?: string | undefined
  errorTitle?: string | undefined
  onOpenArtifact?: ((address: ArtifactAddress, title: string | undefined) => void) | undefined
}

/**
 * Publish a Browser capture (screenshot, pick crop, download, recording frame,
 * viewport matrix, or diagnostic report) to Worker Artifacts, invalidate its
 * history cache, and announce the result with an optional "Open Artifact" action.
 */
export async function publishBrowserCaptureArtifact(
  opts: PublishBrowserCaptureArtifactOptions,
): Promise<ArtifactRevisionView> {
  try {
    const view = await workerArtifact.publishArtifact(opts.workerId, {
      requestId: randomUUID(),
      workingDir: opts.workingDir ?? '',
      ...(opts.base
        ? { base: opts.base }
        : {}),
      ...(opts.title
        ? { title: opts.title }
        : {}),
      browserCapture: {
        target: {
          tabId: opts.tabId,
          pageId: opts.pageId ?? '',
        },
        capture: opts.capture,
      },
    })
    const rev = view.revision
    const artifactId = rev?.ref?.artifactId ?? ''
    if (artifactId)
      invalidateArtifactHistory(opts.workerId, artifactId)
    const address = artifactViewAddress(view)
    const openArtifact = opts.onOpenArtifact
    showInfoToast(
      opts.toastMessage ?? 'Saved to Artifacts',
      address && openArtifact
        ? {
            label: 'Open Artifact',
            run: () => openArtifact(address, rev?.title || undefined),
          }
        : undefined,
    )
    return view
  }
  catch (err) {
    showWarnToast(opts.errorTitle ?? 'Cannot save to Artifacts', err)
    throw err
  }
}

export interface PublishBrowserRecordingFrameImageOptions {
  workerId: string
  tabId: string
  workingDir?: string | undefined
  imageBytes: Uint8Array
  mediaType: string
  offsetMs: number
  /** The time that the picture shows, and not the time of the save. */
  capturedAtUnixMs: bigint
  width: number
  height: number
  onOpenArtifact?: ((address: ArtifactAddress, title: string | undefined) => void) | undefined
}

/**
 * Publish an exact client-captured recording frame (`<video>` PNG or decoded
 * `<canvas>` frame bytes) to Worker Artifacts with `RECORDING_FRAME` provenance.
 */
export async function publishBrowserRecordingFrameImageArtifact(
  opts: PublishBrowserRecordingFrameImageOptions,
): Promise<ArtifactRevisionView> {
  try {
    const ext = opts.mediaType === 'image/png' ? '.png' : '.jpg'
    const view = await workerArtifact.publishArtifact(opts.workerId, {
      requestId: randomUUID(),
      kind: ArtifactKind.IMAGE,
      mediaType: opts.mediaType,
      fileName: `recording-frame-${Math.max(0, Math.round(opts.offsetMs))}ms${ext}`,
      title: `Recording frame (${Math.max(0, Math.round(opts.offsetMs))} ms)`,
      workingDir: opts.workingDir ?? '',
      source: opts.imageBytes,
      browserProvenance: {
        captureKind: ArtifactBrowserCaptureKind.RECORDING_FRAME,
        tabId: opts.tabId,
        capturedAtUnixMs: opts.capturedAtUnixMs,
        imageWidth: opts.width,
        imageHeight: opts.height,
      },
    })
    const rev = view.revision
    const artifactId = rev?.ref?.artifactId ?? ''
    if (artifactId)
      invalidateArtifactHistory(opts.workerId, artifactId)
    const address = artifactViewAddress(view)
    const openArtifact = opts.onOpenArtifact
    showInfoToast(
      'Saved to Artifacts',
      address && openArtifact
        ? {
            label: 'Open Artifact',
            run: () => openArtifact(address, rev?.title || undefined),
          }
        : undefined,
    )
    return view
  }
  catch (err) {
    showWarnToast('Cannot save to Artifacts', err)
    throw err
  }
}
