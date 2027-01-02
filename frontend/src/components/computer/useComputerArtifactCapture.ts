import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { PickWithPicture } from './useComputerPicker'
import type { SaveRecordingFramePayload } from '~/components/media/MediaRecordingPlayer'
import type { ArtifactAddress, ArtifactComputerCaptureSchema, ArtifactComputerProvenanceSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import { createSignal } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { artifactViewAddress } from '~/components/artifacts/artifactData'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactComputerCaptureKind, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { randomUUID } from '~/lib/idGenerator'
import { sniffImageDimensionsFromBytes } from '~/lib/imageDimensions'

type PublishRequest = Omit<Extract<Parameters<typeof workerArtifact.publishArtifact>[1], { $typeName?: never }>, 'requestId'>
type ComputerCapture = NonNullable<MessageInitShape<typeof ArtifactComputerCaptureSchema>['capture']>
type ComputerProvenance = Extract<MessageInitShape<typeof ArtifactComputerProvenanceSchema>, { $typeName?: never }>

/** An image that this client holds, with what it shows. */
interface ClientImage {
  source: Uint8Array
  mediaType: string
  fileName: string
  title: string
  provenance: Omit<ComputerProvenance, 'tabId'>
}

export interface UseComputerArtifactCaptureOptions {
  workerId: Accessor<string>
  tabId: Accessor<string>
  archived: Accessor<boolean>
  activeDisplayId: Accessor<string>
  onOpenArtifact: Accessor<((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined>
}

/** Each function reports its own failure to the user, and never rejects. */
export interface ComputerArtifactCapture {
  screenshotBusy: Accessor<boolean>
  saveScreenshot: () => void
  savePickCrop: (selection: PickWithPicture) => Promise<void>
  saveRecordingFrame: (recording: Pick<MediaRecordingSummary, 'startUnixMs'>, payload: SaveRecordingFramePayload) => Promise<void>
  saveRecordingClip: (req: { recordingId: string, startOffsetMs: number, endOffsetMs: number }) => Promise<void>
}

/**
 * Saves what a Computer pane shows to the artifacts of the Worker. The Worker takes a
 * screenshot and a clip itself. This client sends the image of a selection and of a
 * decoded video frame, because only this client has it.
 */
export function useComputerArtifactCapture(opts: UseComputerArtifactCaptureOptions): ComputerArtifactCapture {
  const [screenshotBusy, setScreenshotBusy] = createSignal(false)
  const canPublish = () => opts.workerId() !== '' && !opts.archived()

  const publish = async (errorTitle: string, request: PublishRequest): Promise<void> => {
    const workerId = opts.workerId()
    try {
      const view = await workerArtifact.publishArtifact(workerId, { requestId: randomUUID(), ...request })
      const { revision } = view
      if (revision?.ref?.artifactId)
        invalidateArtifactHistory(workerId, revision.ref.artifactId)
      const address = artifactViewAddress(view)
      const openArtifact = opts.onOpenArtifact()
      showInfoToast(
        'Saved to Artifacts',
        address && openArtifact
          ? {
              label: 'Open Artifact',
              run: () => openArtifact(workerId, address, revision?.title || undefined),
            }
          : undefined,
      )
    }
    catch (err) {
      showWarnToast(errorTitle, err)
    }
  }

  const publishCapture = (errorTitle: string, capture: ComputerCapture) =>
    publish(errorTitle, { computerCapture: { tabId: opts.tabId(), capture } })

  const publishImage = (errorTitle: string, { provenance, ...image }: ClientImage) =>
    publish(errorTitle, {
      kind: ArtifactKind.IMAGE,
      ...image,
      computerProvenance: { tabId: opts.tabId(), ...provenance },
    })

  const saveScreenshot = () => {
    if (!canPublish() || screenshotBusy())
      return
    setScreenshotBusy(true)
    void publishCapture('Cannot save screenshot to Artifacts', {
      case: 'screenshot',
      value: { displayId: opts.activeDisplayId(), format: StillImageFormat.PNG },
    }).finally(() => setScreenshotBusy(false))
  }

  const savePickCrop = async ({ pick, cropPng }: PickWithPicture) => {
    if (!canPublish())
      return
    const errorTitle = 'Cannot save crop to Artifacts'
    const size = sniffImageDimensionsFromBytes(cropPng)
    if (!size) {
      showWarnToast(errorTitle, new Error('The selection has no valid image dimensions.'))
      return
    }
    const subject = pick.regionPick
      ? 'region'
      : 'element'
    await publishImage(errorTitle, {
      source: cropPng,
      mediaType: 'image/png',
      fileName: `computer-${subject}-${Date.now()}.png`,
      title: `Desktop ${subject} (${Math.round(pick.bounds?.width ?? 0)}×${Math.round(pick.bounds?.height ?? 0)})`,
      provenance: {
        captureKind: ArtifactComputerCaptureKind.PICK_CROP,
        displayId: pick.displayId || opts.activeDisplayId(),
        appName: pick.appName,
        elementLabel: pick.regionPick
          ? pick.name
          : `${pick.role} ${pick.name}`.trim(),
        capturedAtUnixMs: pick.capturedAtUnixMs,
        imageWidth: size.width,
        imageHeight: size.height,
      },
    })
  }

  const saveRecordingFrame: ComputerArtifactCapture['saveRecordingFrame'] = async (recording, payload) => {
    if (!canPublish())
      return
    const errorTitle = 'Cannot save recording frame'
    const offsetMs = Math.max(0, Math.round(payload.offsetMs))
    if (payload.mode === 'index') {
      await publishCapture(errorTitle, {
        case: 'recordingFrame',
        value: { recordingId: payload.recordingId, frame: { case: 'stillIndex', value: payload.frameIndex } },
      })
      return
    }
    await publishImage(errorTitle, {
      source: payload.imageBytes,
      mediaType: payload.mediaType,
      fileName: `computer-frame-${offsetMs}ms.${payload.mediaType === 'image/png' ? 'png' : 'jpg'}`,
      title: `Desktop recording frame (${offsetMs} ms)`,
      provenance: {
        captureKind: ArtifactComputerCaptureKind.RECORDING_FRAME,
        displayId: opts.activeDisplayId(),
        capturedAtUnixMs: recording.startUnixMs + BigInt(offsetMs),
        imageWidth: payload.width,
        imageHeight: payload.height,
      },
    })
  }

  const saveRecordingClip: ComputerArtifactCapture['saveRecordingClip'] = async ({ recordingId, startOffsetMs, endOffsetMs }) => {
    if (!canPublish())
      return
    await publishCapture('Cannot save recording clip', {
      case: 'recordingClip',
      value: {
        recordingId,
        startOffsetMs: BigInt(Math.max(0, Math.floor(startOffsetMs))),
        endOffsetMs: BigInt(Math.max(0, Math.floor(endOffsetMs))),
      },
    })
  }

  return { screenshotBusy, saveScreenshot, savePickCrop, saveRecordingFrame, saveRecordingClip }
}
