import type { MessageInitShape } from '@bufbuild/protobuf'
import type { RecordingRead } from '~/components/media/mediaRecordingReader'
import type { MediaRecordedStillSchema, MediaRecordingPage, MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MediaRecordingFormat, MediaRecordingPageSchema, MediaRecordingSummarySchema } from '~/generated/proto/leapmux/v1/media_pb'
import { deferred, flush } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'

const rpc = vi.hoisted(() => ({
  readBrowserRecording: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    readBrowserRecording: rpc.readBrowserRecording,
  },
}))

const { BrowserRecordingPlayer } = await import('./BrowserRecordingPlayer')

const START = 1_000_000

function mjpegRecordingSource(count: number, everyMs: number) {
  const stillOffsetsMs = Array.from({ length: count }, (_, i) => BigInt(i * everyMs))
  const read = vi.fn(async ({ includeTimeline, range }: RecordingRead): Promise<MediaRecordingPage> => {
    if (range?.case !== 'stills')
      throw new Error('an MJPEG recording has only stills')
    const { fromIndex: from = 0, limit = 30 } = range.value
    const end = Math.min(count, from + limit)
    const stills: Array<MessageInitShape<typeof MediaRecordedStillSchema>> = []
    for (let index = from; index < end; index++) {
      stills.push({
        index,
        offsetMs: BigInt(index * everyMs),
        timeUnixMs: BigInt(START + index * everyMs),
        mediaType: 'image/jpeg',
        image: new Uint8Array([index]),
      })
    }
    return create(MediaRecordingPageSchema, {
      format: MediaRecordingFormat.MJPEG,
      durationMs: BigInt(Math.max(0, (count - 1) * everyMs)),
      stillOffsetsMs: includeTimeline ? stillOffsetsMs : [],
      stills,
      stillsEnd: end >= count,
    })
  })
  return { read }
}

describe('BrowserRecordingPlayer', () => {
  let bitmaps: Array<{ close: ReturnType<typeof vi.fn> }>

  function recording(fields: { endUnixMs?: bigint, frameCount?: number } = {}): MediaRecordingSummary {
    return create(MediaRecordingSummarySchema, {
      recordingId: 'rec1',
      startUnixMs: BigInt(START),
      endUnixMs: fields.endUnixMs ?? BigInt(START + 9_900),
      frameCount: fields.frameCount ?? 100,
    })
  }

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    ;({ bitmaps } = installBrowserCanvasStubs())
    const source = mjpegRecordingSource(100, 100)
    rpc.readBrowserRecording.mockImplementation(async (_workerId: string, request: { read: RecordingRead }) =>
      source.read(request.read))
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    vi.clearAllMocks()
  })

  function renderPlayer(overrides: Partial<{ recording: MediaRecordingSummary, onClose: () => void }> = {}) {
    const onClose = overrides.onClose ?? vi.fn()
    render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={overrides.recording ?? recording()} onClose={onClose} />
    ))
    return { onClose }
  }

  const player = () => screen.getByTestId('browser-recording-player')

  async function advance(ms: number) {
    await vi.advanceTimersByTimeAsync(ms)
    await flush()
  }

  it('draws the first frame and plays from the start', async () => {
    renderPlayer()
    await advance(0)
    expect(rpc.readBrowserRecording).toHaveBeenCalledWith('w-1', {
      tabId: 'b1',
      read: { recordingId: 'rec1', includeTimeline: true, range: { case: 'stills', value: { fromIndex: 0, limit: 30 } } },
    })
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:00 / 00:09')
  })

  it('draws each frame at its recorded time and closes each bitmap', async () => {
    renderPlayer()
    await advance(0)
    await advance(1_050)
    expect(player()).toHaveAttribute('data-frame-index', '10')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:01 / 00:09')
    expect(bitmaps.length).toBeGreaterThan(1)
    for (const bitmap of bitmaps)
      expect(bitmap.close).toHaveBeenCalledOnce()
  })

  it('shows the frame at the scrubber position and jumps directly via stillOffsetsMs', async () => {
    renderPlayer()
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), {
      target: { value: '7550' },
    })
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '75')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:07 / 00:09')
    expect(screen.getByTestId('browser-recording-scrubber')).toHaveAttribute('aria-valuetext', '00:07')
  })

  it('pauses, plays on, and restarts from 0 after reaching the end', async () => {
    renderPlayer()
    await advance(0)
    await advance(500)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const paused = player().getAttribute('data-frame-index')
    await advance(2_000)
    expect(player()).toHaveAttribute('data-frame-index', paused!)

    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(9_600)
    expect(player()).toHaveAttribute('data-frame-index', '99')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')

    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
  })

  it('states a failed read, stops playing, and clears after retry', async () => {
    rpc.readBrowserRecording.mockRejectedValueOnce(new Error('the Worker is offline'))
    renderPlayer()
    await advance(0)
    expect(screen.getByRole('alert')).toHaveTextContent('Cannot read the recording: the Worker is offline')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')

    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(0)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(player()).toHaveAttribute('data-frame-index', '0')
  })

  it('saves exact frame index on MJPEG recordings unless archived and disables Save Clip', async () => {
    const onSaveFrame = vi.fn(async () => {})
    const onSaveClip = vi.fn(async () => {})
    const { unmount } = render(() => (
      <BrowserRecordingPlayer
        workerId="w-1"
        tabId="b1"
        recording={recording()}
        onSaveFrame={onSaveFrame}
        onSaveClip={onSaveClip}
        onClose={vi.fn()}
      />
    ))
    await advance(0)
    await advance(1_050)
    expect(screen.getByTestId('browser-recording-save-clip')).toBeDisabled()
    fireEvent.click(screen.getByTestId('browser-recording-save-frame'))
    await flush()
    expect(onSaveFrame).toHaveBeenCalledWith({
      mode: 'index',
      recordingId: 'rec1',
      frameIndex: 10,
      offsetMs: 1000,
    })
    unmount()

    render(() => (
      <BrowserRecordingPlayer
        workerId="w-1"
        tabId="b1"
        recording={recording()}
        archived
        onSaveFrame={onSaveFrame}
        onClose={vi.fn()}
      />
    ))
    await advance(0)
    expect(screen.getByTestId('browser-recording-save-frame')).toBeDisabled()
  })

  it('redraws when the stage resizes during decode and stops cleanly on unmount', async () => {
    let resized!: ResizeObserverCallback
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: ResizeObserverCallback) {
        resized = callback
      }

      observe() {}
      unobserve() {}
      disconnect() {}
    })
    const { unmount } = render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={recording()} onClose={vi.fn()} />
    ))
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const sought = deferred<ImageBitmap>()
    const bitmap = { width: 800, height: 800, close: vi.fn() } as unknown as ImageBitmap
    vi.mocked(createImageBitmap).mockReturnValueOnce(sought.promise)
    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), { target: { value: '100' } })
    await advance(0)
    resized([{ target: player() } as unknown as ResizeObserverEntry], {} as ResizeObserver)
    await advance(16)
    sought.resolve(bitmap)
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '1')

    const canvas = player().querySelector('canvas')!
    unmount()
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
  })
})
