import type { Accessor, Setter } from 'solid-js'
import type { BrowserArtifactCaptureActions, LastScreenshotFamily } from './BrowserToolbar'
import type { BrowserCapturePayload } from './publishBrowserCaptureArtifact'
import type { SaveRecordingFramePayload } from '~/components/media/MediaRecordingPlayer'
import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { BrowserDownload, BrowserPage, BrowserPick, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import { createEffect, createMemo, createSignal, on } from 'solid-js'
import { libraryArtifactAddress } from '~/components/artifacts/artifactCatalog'
import { showWarnToast } from '~/components/common/Toast'
import { BrowserImageFormat, BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { publishBrowserCaptureArtifact, publishBrowserRecordingFrameImageArtifact } from './publishBrowserCaptureArtifact'

export interface UseBrowserArtifactCaptureOptions {
  workerId: Accessor<string>
  tabId: Accessor<string>
  workingDir: Accessor<string | undefined>
  archived: Accessor<boolean>
  archivedReason: string
  state: Accessor<BrowserState | undefined>
  activePage: Accessor<BrowserPage | undefined>
  userControls: Accessor<boolean>
  onOpenArtifact: Accessor<((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined>
}

export interface BrowserArtifactCaptureController {
  canSaveArtifact: Accessor<boolean>
  screenshotVersionPickerOpen: Accessor<boolean>
  setScreenshotVersionPickerOpen: Setter<boolean>
  publishBrowserArtifact: (
    capture: BrowserCapturePayload,
    opts?: {
      base?: ArtifactAddress | undefined
      title?: string | undefined
    },
  ) => Promise<ArtifactRevisionView>
  artifactCapture: BrowserArtifactCaptureActions
  saveDownloadArtifact: (download: BrowserDownload) => Promise<void>
  saveRecordingFrameArtifact: (recording: Pick<MediaRecordingSummary, 'startUnixMs'>, payload: SaveRecordingFramePayload) => Promise<void>
  saveRecordingClipArtifact: (req: { recordingId: string, startOffsetMs: number, endOffsetMs: number }) => Promise<void>
  savePickCropArtifact: (pick: BrowserPick) => Promise<void>
  saveDiagnosticReportArtifact: () => void
}

/**
 * Owns browser-to-Artifacts capture state and actions: screenshots (and
 * screenshot revision chaining), viewport matrices, diagnostic reports,
 * downloads, recording frames, and element pick crops.
 */
export function useBrowserArtifactCapture(opts: UseBrowserArtifactCaptureOptions): BrowserArtifactCaptureController {
  const [savingArtifactCount, setSavingArtifactCount] = createSignal(0)
  const savingArtifact = () => savingArtifactCount() > 0
  const [lastScreenshotFamily, setLastScreenshotFamily] = createSignal<LastScreenshotFamily>()
  const [screenshotVersionPickerOpen, setScreenshotVersionPickerOpen] = createSignal(false)

  createEffect(on([opts.workerId, opts.tabId], () => {
    setLastScreenshotFamily(undefined)
    setScreenshotVersionPickerOpen(false)
  }, { defer: true }))

  const canSaveArtifact = createMemo(() => !opts.archived()
    && opts.workerId() !== ''
    && opts.state()?.status === BrowserSessionStatus.READY
    && !savingArtifact())

  const canSaveViewportMatrix = createMemo(() => canSaveArtifact() && opts.userControls())

  const publishBrowserArtifact = async (
    capture: BrowserCapturePayload,
    captureOpts?: {
      base?: ArtifactAddress | undefined
      title?: string | undefined
    },
  ): Promise<ArtifactRevisionView> => {
    const workerId = opts.workerId()
    if (opts.archived()) {
      const err = new Error(opts.archivedReason)
      showWarnToast('Cannot save to Artifacts', err)
      throw err
    }
    if (!workerId) {
      const err = new Error('This browser tab is not connected to a Worker.')
      showWarnToast('Cannot save to Artifacts', err)
      throw err
    }
    const tabId = opts.tabId()
    const openArtifact = opts.onOpenArtifact()
    setSavingArtifactCount(n => n + 1)
    try {
      const view = await publishBrowserCaptureArtifact({
        workerId,
        tabId,
        pageId: opts.activePage()?.pageId ?? '',
        workingDir: opts.workingDir() ?? '',
        capture,
        base: captureOpts?.base,
        title: captureOpts?.title,
        onOpenArtifact: openArtifact
          ? (address, title) => openArtifact(workerId, address, title)
          : undefined,
      })
      const rev = view.revision
      const artifactId = rev?.ref?.artifactId ?? ''
      const revisionId = rev?.ref?.revisionId ?? ''
      if (capture.case === 'screenshot' && artifactId && revisionId && rev
        && workerId === opts.workerId() && tabId === opts.tabId()) {
        setLastScreenshotFamily({
          artifactId,
          revisionId,
          ordinal: rev.ordinal,
          title: rev.title || 'Browser screenshot',
          fullPage: Boolean(capture.value.fullPage),
        })
      }
      return view
    }
    finally {
      setSavingArtifactCount(n => Math.max(0, n - 1))
    }
  }

  /** Publish an artifact capture whose failure is already surfaced by a toast. */
  const tryPublishBrowserArtifact = (
    capture: BrowserCapturePayload,
    captureOpts?: Parameters<typeof publishBrowserArtifact>[1],
  ): Promise<void> => publishBrowserArtifact(capture, captureOpts).then(() => undefined, () => undefined)

  const saveScreenshotArtifact = (fullPage: boolean) => {
    if (!canSaveArtifact())
      return
    void tryPublishBrowserArtifact({
      case: 'screenshot',
      value: {
        fullPage,
        format: BrowserImageFormat.PNG,
      },
    })
  }

  const saveNextScreenshotVersion = () => {
    const prior = lastScreenshotFamily()
    if (!prior || !canSaveArtifact())
      return
    void tryPublishBrowserArtifact(
      {
        case: 'screenshot',
        value: {
          fullPage: prior.fullPage,
          format: BrowserImageFormat.PNG,
        },
      },
      {
        base: libraryArtifactAddress(prior.artifactId, prior.revisionId),
        title: prior.title,
      },
    )
  }

  const saveDownloadArtifact = (download: BrowserDownload) => tryPublishBrowserArtifact({
    case: 'downloadId',
    value: download.downloadId,
  })

  const saveRecordingFrameArtifact = async (recording: Pick<MediaRecordingSummary, 'startUnixMs'>, payload: SaveRecordingFramePayload): Promise<void> => {
    if (payload.mode === 'index') {
      await tryPublishBrowserArtifact({
        case: 'recordingFrame',
        value: {
          recordingId: payload.recordingId,
          frame: { case: 'stillIndex', value: payload.frameIndex },
        },
      })
      return
    }
    const workerId = opts.workerId()
    if (opts.archived()) {
      showWarnToast('Cannot save to Artifacts', new Error(opts.archivedReason))
      return
    }
    if (!workerId) {
      showWarnToast('Cannot save to Artifacts', new Error('This browser tab is not connected to a Worker.'))
      return
    }
    const openArtifact = opts.onOpenArtifact()
    setSavingArtifactCount(n => n + 1)
    try {
      await publishBrowserRecordingFrameImageArtifact({
        workerId,
        tabId: opts.tabId(),
        workingDir: opts.workingDir() ?? '',
        imageBytes: payload.imageBytes,
        mediaType: payload.mediaType,
        offsetMs: payload.offsetMs,
        capturedAtUnixMs: recording.startUnixMs + BigInt(Math.round(payload.offsetMs)),
        width: payload.width,
        height: payload.height,
        onOpenArtifact: openArtifact
          ? (address, title) => openArtifact(workerId, address, title)
          : undefined,
      })
    }
    catch {
      // Toast already surfaced by publishBrowserRecordingFrameImageArtifact.
    }
    finally {
      setSavingArtifactCount(n => Math.max(0, n - 1))
    }
  }

  const saveRecordingClipArtifact = (req: { recordingId: string, startOffsetMs: number, endOffsetMs: number }) => tryPublishBrowserArtifact({
    case: 'recordingClip',
    value: {
      recordingId: req.recordingId,
      startOffsetMs: BigInt(Math.max(0, Math.floor(req.startOffsetMs))),
      endOffsetMs: BigInt(Math.max(0, Math.floor(req.endOffsetMs))),
    },
  })

  const savePickCropArtifact = (pick: BrowserPick) => tryPublishBrowserArtifact({
    case: 'pickId',
    value: pick.pickId,
  })

  const saveDiagnosticReportArtifact = () => {
    if (!canSaveArtifact())
      return
    void tryPublishBrowserArtifact({
      case: 'diagnosticReport',
      value: {
        includeScreenshot: true,
        fullPageScreenshot: false,
      },
    })
  }

  const saveViewportMatrixArtifact = () => {
    if (!canSaveViewportMatrix())
      return
    void tryPublishBrowserArtifact({
      case: 'viewportMatrix',
      value: {
        fullPage: false,
      },
    })
  }

  const artifactCapture: BrowserArtifactCaptureActions = {
    get canSave() {
      return canSaveArtifact()
    },
    get lastScreenshotFamily() {
      return lastScreenshotFamily()
    },
    onSaveScreenshot: saveScreenshotArtifact,
    onSaveNextScreenshotVersion: saveNextScreenshotVersion,
    onAddScreenshotAsVersion: () => setScreenshotVersionPickerOpen(true),
    get canSaveViewportMatrix() {
      return canSaveViewportMatrix()
    },
    onSaveViewportMatrix: saveViewportMatrixArtifact,
    onSaveDiagnosticReport: saveDiagnosticReportArtifact,
  }

  return {
    canSaveArtifact,
    screenshotVersionPickerOpen,
    setScreenshotVersionPickerOpen,
    publishBrowserArtifact,
    artifactCapture,
    saveDownloadArtifact,
    saveRecordingFrameArtifact,
    saveRecordingClipArtifact,
    savePickCropArtifact,
    saveDiagnosticReportArtifact,
  }
}
