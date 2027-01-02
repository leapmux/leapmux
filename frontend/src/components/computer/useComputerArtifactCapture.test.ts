import type { ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactComputerCaptureKind, ArtifactKind, ArtifactRevisionViewSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ComputerPickSchema } from '~/generated/proto/leapmux/v1/computer_pb'
import { StillImageFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { deferred, settle } from '~/test-support/async'
import { pngBytes } from '~/test-support/imageBytes'
import { useComputerArtifactCapture } from './useComputerArtifactCapture'

const publishArtifact = vi.hoisted(() => vi.fn<(workerId: string, request: unknown) => Promise<ArtifactRevisionView>>())
vi.mock('~/api/workerRpc', () => ({ workerArtifact: { publishArtifact } }))
vi.mock('~/components/common/Toast', () => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))

const onOpenArtifact = vi.fn()

beforeEach(() => {
  vi.clearAllMocks()
  publishArtifact.mockReset().mockResolvedValue(create(ArtifactRevisionViewSchema, {
    revision: { title: 'Capture', ref: { artifactId: 'artifact-1', revisionId: 'revision-1' } },
    source: { reference: { case: 'library', value: true } },
  }))
})

function mount(facts: { workerId?: string, archived?: boolean } = {}) {
  const [workerId] = createSignal(facts.workerId ?? 'worker-1')
  return createRoot(() => useComputerArtifactCapture({
    workerId,
    tabId: () => 'comp-1',
    archived: () => facts.archived ?? false,
    activeDisplayId: () => 'main',
    onOpenArtifact: () => onOpenArtifact,
  }))
}

type Capture = ReturnType<typeof mount>

const ELEMENT = {
  pick: create(ComputerPickSchema, {
    pickId: 'pick-1',
    displayId: 'second',
    appName: 'Editor',
    role: 'button',
    name: 'Save',
    bounds: { x: 10, y: 20, width: 80.4, height: 30 },
    capturedAtUnixMs: 5_000n,
  }),
  cropPng: new Uint8Array(pngBytes(160, 60)),
}
const RECORDING = { startUnixMs: 1_000n }
const INDEX_FRAME = { mode: 'index', recordingId: 'rec-1', frameIndex: 3, offsetMs: 1_500.4 } as const

describe('useComputerArtifactCapture', () => {
  it.each<[string, (capture: Capture) => unknown, unknown]>([
    ['a screenshot of the active display', capture => capture.saveScreenshot(), { case: 'screenshot', value: { displayId: 'main', format: StillImageFormat.PNG } }],
    ['a recorded still', capture => capture.saveRecordingFrame(RECORDING, INDEX_FRAME), { case: 'recordingFrame', value: { recordingId: 'rec-1', frame: { case: 'stillIndex', value: 3 } } }],
    ['a clip', capture => capture.saveRecordingClip({ recordingId: 'rec-1', startOffsetMs: 10.9, endOffsetMs: 20.9 }), { case: 'recordingClip', value: { recordingId: 'rec-1', startOffsetMs: 10n, endOffsetMs: 20n } }],
  ])('lets the Worker capture %s, and offers to open the artifact', async (_name, save, capture) => {
    void save(mount())
    await settle()
    expect(publishArtifact).toHaveBeenCalledExactlyOnceWith('worker-1', {
      requestId: expect.any(String),
      computerCapture: { tabId: 'comp-1', capture },
    })
    expect(showInfoToast).toHaveBeenCalledExactlyOnceWith('Saved to Artifacts', { label: 'Open Artifact', run: expect.any(Function) })
    vi.mocked(showInfoToast).mock.calls[0]![1]!.run()
    expect(onOpenArtifact).toHaveBeenCalledExactlyOnceWith('worker-1', expect.objectContaining({ ref: expect.objectContaining({ artifactId: 'artifact-1' }) }), 'Capture')
  })

  it('publishes one screenshot at a time, and permits the next one after a failure', async () => {
    const reply = deferred<ArtifactRevisionView>()
    publishArtifact.mockReturnValueOnce(reply.promise)
    const capture = mount()
    capture.saveScreenshot()
    capture.saveScreenshot()
    expect(capture.screenshotBusy()).toBe(true)
    expect(publishArtifact).toHaveBeenCalledOnce()
    const failure = new Error('the disk is full')
    reply.reject(failure)
    await settle()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot save screenshot to Artifacts', failure)
    expect(capture.screenshotBusy()).toBe(false)
  })

  it.each([
    ['an element', ELEMENT, /^computer-element-\d+\.png$/, 'Desktop element (80×30)', 'button Save'],
    ['a region', { ...ELEMENT, pick: create(ComputerPickSchema, { ...ELEMENT.pick, regionPick: true, role: 'region', name: '80×30' }) }, /^computer-region-\d+\.png$/, 'Desktop region (80×30)', '80×30'],
  ])('publishes the picture that this client made of %s, with what it shows', async (_name, selection, fileName, title, elementLabel) => {
    await mount().savePickCrop(selection)
    expect(publishArtifact).toHaveBeenCalledExactlyOnceWith('worker-1', {
      requestId: expect.any(String),
      kind: ArtifactKind.IMAGE,
      source: selection.cropPng,
      mediaType: 'image/png',
      fileName: expect.stringMatching(fileName),
      title,
      computerProvenance: {
        tabId: 'comp-1',
        captureKind: ArtifactComputerCaptureKind.PICK_CROP,
        displayId: 'second',
        appName: 'Editor',
        elementLabel,
        capturedAtUnixMs: 5_000n,
        imageWidth: 160,
        imageHeight: 60,
      },
    })
  })

  it.each([true, false])('refuses a selection whose image is damaged (region: %s)', async (regionPick) => {
    await mount().savePickCrop({ pick: create(ComputerPickSchema, { regionPick }), cropPng: Uint8Array.of(1, 2) })
    expect(publishArtifact).not.toHaveBeenCalled()
    expect(showWarnToast).toHaveBeenCalledOnce()
  })

  it.each([
    ['an archived workspace', { archived: true }],
    ['a tab without a Worker', { workerId: '' }],
  ])('publishes nothing from %s', async (_name, facts) => {
    const capture = mount(facts)
    capture.saveScreenshot()
    await capture.savePickCrop(ELEMENT)
    await capture.saveRecordingFrame(RECORDING, INDEX_FRAME)
    await capture.saveRecordingClip({ recordingId: 'rec-1', startOffsetMs: 0, endOffsetMs: 1 })
    expect(publishArtifact).not.toHaveBeenCalled()
    expect(capture.screenshotBusy()).toBe(false)
  })
})
