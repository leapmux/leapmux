import type { MediaRecordingPlayerProps, SaveRecordingFramePayload } from './MediaRecordingPlayer'
import type { RecordingRead } from './mediaRecordingReader'
import type { MediaRecordedStill, MediaRecordingPage, MediaTimelineEvent } from '~/generated/proto/leapmux/v1/media_pb'
import type { BrowserCanvasStubs } from '~/test-support/browserCanvas'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { showWarnToast } from '~/components/common/Toast'
import { MediaRecordedStillSchema, MediaRecordingFormat, MediaRecordingPageSchema, MediaTimelineEventSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { deferred, flush } from '~/test-support/async'
import { installBrowserCanvasStubs } from '~/test-support/browserCanvas'
import { MediaRecordingPlayer } from './MediaRecordingPlayer'

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

// happy-dom does not define the constants of `readyState`.
Object.defineProperty(HTMLMediaElement, 'HAVE_CURRENT_DATA', { value: 2, configurable: true })

const MIB = 1 << 20

interface FakeRecording {
  format: MediaRecordingFormat
  /** The time of each frame. The stills of the recording are the same frames. */
  offsetsMs: number[]
  durationMs: number
  companionDecodeAvailable?: boolean
  video?: Uint8Array
  timeline?: MediaTimelineEvent[]
}

/** 100 frames, one every 100 ms. */
const HUNDRED_FRAMES = Array.from({ length: 100 }, (_, index) => index * 100)

/** The Worker's side of `readRecording` for one recording. */
function fakeWorker(recording: FakeRecording) {
  const { offsetsMs, video = new Uint8Array(0) } = recording
  const framesFrom = (start: number, limit: number, firstIndex: number): MediaRecordedStill[] => offsetsMs
    .slice(start, start + limit)
    .map((offsetMs, i) => create(MediaRecordedStillSchema, {
      index: firstIndex + i,
      offsetMs: BigInt(offsetMs),
      mediaType: 'image/jpeg',
      image: new Uint8Array([start + i]),
    }))
  return vi.fn(async ({ includeTimeline, range }: RecordingRead): Promise<MediaRecordingPage> => {
    const page = create(MediaRecordingPageSchema, {
      format: recording.format,
      durationMs: BigInt(recording.durationMs),
      stillOffsetsMs: includeTimeline ? offsetsMs.map(BigInt) : [],
      timeline: includeTimeline ? recording.timeline ?? [] : [],
      companionDecodeAvailable: recording.companionDecodeAvailable ?? false,
      videoBytes: BigInt(video.byteLength),
    })
    switch (range?.case) {
      case 'decoded': {
        const limit = range.value.limit || 30
        const start = Math.max(0, offsetsMs.findLastIndex(at => at <= Number(range.value.fromOffsetMs)))
        page.stills = framesFrom(start, limit, 0)
        page.stillsEnd = start + limit >= offsetsMs.length
        page.nextOffsetMs = BigInt(offsetsMs[start + limit] ?? 0)
        break
      }
      case 'stills': {
        const limit = range.value.limit || 30
        const start = range.value.fromIndex ?? 0
        page.stills = framesFrom(start, limit, start)
        page.stillsEnd = start + limit >= offsetsMs.length
        break
      }
      case 'video': {
        const start = Number(range.value.byteOffset)
        page.mp4Bytes = video.subarray(start, start + range.value.maxBytes!)
        break
      }
      default:
        throw new Error('a read of a recording needs a range')
    }
    return page
  })
}

/** The ranges that the player asked for, in order. */
const rangesOf = (readRecording: { mock: { calls: Array<[RecordingRead]> } }) => readRecording.mock.calls.map(([{ range }]) => range)
/** The first byte of a read of the video; undefined for each other read. */
const videoOffset = ({ range }: RecordingRead) => range?.case === 'video' ? Number(range.value.byteOffset) : undefined

describe('MediaRecordingPlayer', () => {
  let canvas: BrowserCanvasStubs
  let createObjectURL: ReturnType<typeof vi.fn<(blob: Blob) => string>>

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    canvas = installBrowserCanvasStubs()
    createObjectURL = vi.fn(() => 'blob:mock-mp4')
    vi.stubGlobal('URL', {
      ...URL,
      createObjectURL,
      revokeObjectURL: vi.fn(),
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    vi.clearAllMocks()
  })

  /** Let the fake clock run, and the reads and draws that it starts settle. */
  async function advance(ms = 0) {
    await vi.advanceTimersByTimeAsync(ms)
    await flush()
  }

  function renderPlayer(recording: FakeRecording, overrides: Partial<MediaRecordingPlayerProps> = {}) {
    const readRecording = fakeWorker(recording)
    const result = render(() => (
      <MediaRecordingPlayer
        recordingId="rec"
        startUnixMs={1000n}
        endUnixMs={1000n + BigInt(recording.durationMs)}
        readRecording={readRecording}
        onClose={vi.fn()}
        {...overrides}
      />
    ))
    return { ...result, readRecording }
  }

  const player = () => screen.getByTestId('media-recording-player')
  const toggle = () => screen.getByTestId('media-recording-toggle')
  const scrubber = () => screen.getByTestId('media-recording-scrubber') as HTMLInputElement
  const saveFrameButton = () => screen.getByTestId('media-recording-save-frame')
  const saveClipButton = () => screen.getByTestId('media-recording-save-clip')

  function scrubTo(offsetMs: number) {
    fireEvent.input(scrubber(), { target: { value: String(offsetMs) } })
  }

  /** A save callback, and the time of the frame that the player shows, which it takes from a click on Save Frame. */
  function frameSaver() {
    const onSaveFrame = vi.fn(async (_payload: SaveRecordingFramePayload) => {})
    const shownOffsetMs = async () => {
      onSaveFrame.mockClear()
      fireEvent.click(saveFrameButton())
      await advance()
      return onSaveFrame.mock.calls[0]?.[0].offsetMs
    }
    return { onSaveFrame, shownOffsetMs }
  }

  function observeStage() {
    let callback!: ResizeObserverCallback
    vi.stubGlobal('ResizeObserver', class {
      constructor(notify: ResizeObserverCallback) {
        callback = notify
      }

      observe() {}
      unobserve() {}
      disconnect() {}
    })
    return async () => {
      callback([{ target: player() } as unknown as ResizeObserverEntry], {} as ResizeObserver)
      await advance(16)
    }
  }

  describe.each([
    ['mjpeg', { format: MediaRecordingFormat.MJPEG }],
    ['fmp4-decode-fallback', { format: MediaRecordingFormat.FMP4, companionDecodeAvailable: true }],
    ['fmp4-stills', { format: MediaRecordingFormat.FMP4 }],
  ])('on the canvas in the mode %s', (mode, fields) => {
    const recording: FakeRecording = { ...fields, offsetsMs: HUNDRED_FRAMES, durationMs: 9900 }

    it('plays each frame at its time, and stops at the end', async () => {
      const { onSaveFrame, shownOffsetMs } = frameSaver()
      renderPlayer(recording, { onSaveFrame })
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', mode)
      expect(toggle()).toHaveAccessibleName('Pause')
      await advance(1050)
      expect(await shownOffsetMs()).toBe(1000)
      await advance(9000)
      expect(await shownOffsetMs()).toBe(9900)
      expect(toggle()).toHaveAccessibleName('Play')
      expect(scrubber().value).toBe('9900')
    })

    // The saved frame must be the one on the canvas, and a frame that did not
    // decode left the previous picture there.
    it('keeps the frame on the canvas when the frame at a new position does not decode', async () => {
      const { onSaveFrame, shownOffsetMs } = frameSaver()
      renderPlayer(recording, { onSaveFrame })
      await advance()
      fireEvent.click(toggle())
      vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('not a JPEG'))
      scrubTo(7550)
      await advance()
      expect(await shownOffsetMs()).toBe(0)
      scrubTo(7550)
      await advance()
      expect(await shownOffsetMs(), 'the frame draws when it decodes the next time').toBe(7500)
    })

    it('keeps playing, with no error, past a frame that does not decode', async () => {
      const { onSaveFrame, shownOffsetMs } = frameSaver()
      vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('not a JPEG'))
      renderPlayer(recording, { onSaveFrame })
      await advance()
      await advance(1050)
      expect(screen.queryByRole('alert')).toBeNull()
      expect(await shownOffsetMs()).toBe(1000)
      expect(toggle()).toHaveAccessibleName('Pause')
    })

    it('waits for a nonempty stage to report a painted frame', async () => {
      const measure = vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 0, 0))
      const resize = observeStage()
      renderPlayer(recording, { onSaveFrame: vi.fn(async () => {}) })
      await advance()
      fireEvent.click(toggle())
      expect(canvas.context.drawImage).not.toHaveBeenCalled()
      expect(player()).not.toHaveAttribute('data-frame-index')
      expect(saveFrameButton()).toBeDisabled()

      measure.mockReturnValue(new DOMRect(0, 0, 640, 400))
      await resize()
      expect(canvas.context.drawImage).toHaveBeenCalledOnce()
      expect(player()).toHaveAttribute('data-frame-index', '0')
      expect(saveFrameButton()).toBeEnabled()
    })

    it('plays nothing for a recording that lasted no time, and shows its frame', async () => {
      const { readRecording } = renderPlayer({ ...recording, offsetsMs: [0], durationMs: 0 })
      await advance()
      expect(player()).toHaveAttribute('data-frame-index', '0')
      expect(toggle()).toHaveAccessibleName('Play')

      const reads = readRecording.mock.calls.length
      fireEvent.click(toggle())
      await advance(1000)
      expect(toggle()).toHaveAccessibleName('Play')
      expect(screen.getByTestId('media-recording-time')).toHaveTextContent('00:00 / 00:00')
      expect(readRecording).toHaveBeenCalledTimes(reads)
    })

    it.each([
      // A frame of 1280x800 device px is 640x400 CSS px on a 2x screen. It fits
      // the stage without a change of its size, and sits in its middle.
      [2, { width: 1000, height: 900 }, { width: 2000, height: 1800 }, [360, 500, 1280, 800]],
      // A ratio of zero or Infinity reads as one: the frame is 1280x800 CSS px,
      // and shrinks by half to fit the height of the stage.
      [0, { width: 1000, height: 400 }, { width: 1000, height: 400 }, [180, 0, 640, 400]],
      [Number.POSITIVE_INFINITY, { width: 1000, height: 400 }, { width: 1000, height: 400 }, [180, 0, 640, 400]],
    ])('draws a frame centred in the stage, in device px, at a device pixel ratio of %s', async (ratio, stageSize, canvasSize, placement) => {
      vi.stubGlobal('devicePixelRatio', ratio)
      vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, stageSize.width, stageSize.height))
      renderPlayer(recording)
      await advance()
      const element = player().querySelector('canvas')!
      expect({ width: element.width, height: element.height }).toEqual(canvasSize)
      expect(canvas.context.clearRect).toHaveBeenCalledWith(0, 0, canvasSize.width, canvasSize.height)
      expect(canvas.context.imageSmoothingQuality).toBe('high')
      expect(canvas.context.drawImage).toHaveBeenCalledExactlyOnceWith(canvas.bitmaps[0], ...placement)
    })

    it('clears a failed read after a scrub that succeeds', async () => {
      const { onSaveFrame, shownOffsetMs } = frameSaver()
      const readRecording = fakeWorker(recording)
      readRecording.mockRejectedValueOnce(new Error('temporary outage'))
      renderPlayer(recording, { readRecording, onSaveFrame })
      await advance()
      expect(screen.getByRole('alert')).toHaveTextContent('Cannot read the recording: temporary outage')
      expect(toggle()).toHaveAccessibleName('Play')

      scrubTo(1000)
      await advance()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(await shownOffsetMs()).toBe(1000)
    })

    it('plays forward when the wall clock steps backward', async () => {
      let wall = 10_000
      vi.spyOn(Date, 'now').mockImplementation(() => wall)
      const { onSaveFrame, shownOffsetMs } = frameSaver()
      renderPlayer(recording, { onSaveFrame })
      await advance()
      wall -= 5000
      await advance(500)
      expect(Number(scrubber().value)).toBeGreaterThanOrEqual(400)
      expect(await shownOffsetMs()).toBeGreaterThanOrEqual(400)
    })

    // The callback tells the user about its own failure, so the player must
    // not show a second warning for it.
    it('enables Save Frame again, and adds no warning, when the save callback rejects', async () => {
      const unhandled: unknown[] = []
      const onUnhandled = (reason: unknown) => {
        unhandled.push(reason)
      }
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      process.on('unhandledRejection', onUnhandled)
      try {
        const save = deferred<void>()
        renderPlayer(recording, { onSaveFrame: () => save.promise })
        await advance()
        fireEvent.click(saveFrameButton())
        await advance()
        expect(saveFrameButton()).toBeDisabled()
        save.reject(new Error('save frame failed'))
        await advance()
        expect(saveFrameButton()).toBeEnabled()
        expect(showWarnToast).not.toHaveBeenCalled()
        expect(unhandled).toEqual([])
      }
      finally {
        process.off('unhandledRejection', onUnhandled)
      }
    })
  })

  it.each([
    ['mjpeg', MediaRecordingFormat.MJPEG],
    ['fmp4-stills', MediaRecordingFormat.FMP4],
  ])('reads the stills 30 at a time while it plays in the mode %s', async (_mode, format) => {
    const { readRecording } = renderPlayer({ format, offsetsMs: HUNDRED_FRAMES, durationMs: 9900 })
    await advance()
    await advance(9900)
    expect(player()).toHaveAttribute('data-frame-index', '99')
    expect(rangesOf(readRecording)).toEqual([0, 30, 60, 90].map(fromIndex => ({ case: 'stills', value: { fromIndex, limit: 30 } })))
  })

  it('shows the last frame of a static period in the companion fallback', async () => {
    const { onSaveFrame, shownOffsetMs } = frameSaver()
    renderPlayer({
      format: MediaRecordingFormat.FMP4,
      offsetsMs: [0, 1914, 10_000],
      durationMs: 60_000,
      companionDecodeAvailable: true,
    }, { onSaveFrame })
    await advance()
    fireEvent.click(toggle())
    scrubTo(5000)
    await advance()
    expect(await shownOffsetMs()).toBe(1914)
    scrubTo(60_000)
    await advance()
    expect(await shownOffsetMs()).toBe(10_000)
  })

  it('saves the decoded bytes, jumps to a timeline event, and saves a clip in the companion fallback', async () => {
    const onSaveFrame = vi.fn(async (_payload: SaveRecordingFramePayload) => {})
    const onSaveClip = vi.fn(async () => {})
    const { readRecording } = renderPlayer({
      format: MediaRecordingFormat.FMP4,
      offsetsMs: [0, 3000],
      durationMs: 5000,
      companionDecodeAvailable: true,
      timeline: [create(MediaTimelineEventSchema, { offsetMs: 2500n, kind: 'agent_action', label: 'click', detail: 'Login' })],
    }, { onSaveFrame, onSaveClip })
    await advance()
    expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
    expect(screen.queryByTestId('media-recording-fallback-banner')).toBeNull()
    expect(rangesOf(readRecording)[1]).toEqual({ case: 'decoded', value: { fromOffsetMs: 0n, limit: 30, targetFps: 15 } })

    // Save Frame publishes the exact decoded bytes, and never the index of another still.
    fireEvent.click(saveFrameButton())
    await advance()
    expect(onSaveFrame).toHaveBeenCalledWith({
      mode: 'image',
      recordingId: 'rec',
      offsetMs: 0,
      mediaType: 'image/jpeg',
      imageBytes: new Uint8Array([0]),
      width: 1280,
      height: 800,
    })

    const item = screen.getByTestId('media-recording-timeline-item')
    expect(item).toHaveTextContent('00:02clickLogin')
    // The list refers to elements of old snapshots, so the player offers no script of it.
    expect(screen.queryByRole('button', { name: /script/i })).toBeNull()
    fireEvent.click(item)
    await advance()
    expect(scrubber().value).toBe('2000')

    fireEvent.click(saveClipButton())
    await advance()
    expect(onSaveClip).toHaveBeenCalledWith({ recordingId: 'rec', startOffsetMs: 0, endOffsetMs: 5000 })
  })

  describe('the marks of an action on the picture', () => {
    /** A click in the middle of the picture at 2 s, which changed a part of it, and a key at 4 s without a point. */
    const timeline = [
      create(MediaTimelineEventSchema, {
        offsetMs: 2000n,
        kind: 'agent_action',
        label: 'click',
        x: 0.5,
        y: 0.25,
        changedPercent: 6.44,
        changedArea: { x: 0.25, y: 0.5, width: 0.5, height: 0.1 },
      }),
      create(MediaTimelineEventSchema, { offsetMs: 4000n, kind: 'agent_action', label: 'press', changedPercent: 0.01 }),
      create(MediaTimelineEventSchema, { offsetMs: 9000n, kind: 'agent_action', label: 'move', x: 0, y: 0 }),
    ]
    const mark = () => screen.queryByTestId('media-recording-click-mark')
    const box = () => screen.queryByTestId('media-recording-change-box')

    // A picture of 1600x900 fills 711x400 of a stage of 800x400, from x = 44.
    it.each([
      ['mjpeg', { format: MediaRecordingFormat.MJPEG }],
      ['fmp4-decode-fallback', { format: MediaRecordingFormat.FMP4, companionDecodeAvailable: true }],
      ['fmp4-stills', { format: MediaRecordingFormat.FMP4 }],
    ])('follow the drawn picture in the mode %s, and go away after the action', async (mode, fields) => {
      vi.stubGlobal('devicePixelRatio', 1)
      const measure = vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 800, 400))
      installBrowserCanvasStubs({ width: 1600, height: 900 })
      const resize = observeStage()
      renderPlayer({ ...fields, offsetsMs: HUNDRED_FRAMES, durationMs: 9900, timeline })
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', mode)
      fireEvent.click(toggle())
      expect([mark(), box()]).toEqual([null, null])

      scrubTo(1500)
      await advance()
      const left = (share: number) => (800 - 400 * 16 / 9) / 2 + share * 400 * 16 / 9
      expect(mark()!.style.left).toBe(`${left(0.5)}px`)
      expect(mark()!.style.top).toBe('100px')
      expect(Number.parseFloat(box()!.style.left)).toBeCloseTo(left(0.25))
      expect(Number.parseFloat(box()!.style.width)).toBeCloseTo(0.5 * 400 * 16 / 9)
      expect([box()!.style.top, box()!.style.height]).toEqual(['200px', '40px'])

      measure.mockReturnValue(new DOMRect(0, 0, 1600, 900))
      await resize()
      expect([mark()!.style.left, mark()!.style.top]).toEqual(['800px', '225px'])

      scrubTo(4000)
      await advance()
      expect([mark(), box()]).toEqual([null, null])
      // The corner of the picture is a point, and no absent one.
      scrubTo(9000)
      await advance()
      expect([mark()!.style.left, mark()!.style.top]).toEqual(['0px', '0px'])
      expect(box()).toBeNull()
    })

    it('belong to the nearest of two actions', async () => {
      const at = (offsetMs: number, x: number) => create(MediaTimelineEventSchema, { offsetMs: BigInt(offsetMs), kind: 'agent_action', label: 'click', x, y: 0.5 })
      renderPlayer({ format: MediaRecordingFormat.MJPEG, offsetsMs: HUNDRED_FRAMES, durationMs: 9900, timeline: [at(1000, 0.25), at(1400, 0.75)] })
      await advance()
      fireEvent.click(toggle())
      const shownAt = async (offsetMs: number) => {
        scrubTo(offsetMs)
        await advance()
        return mark()!.style.left
      }
      expect(await shownAt(1100)).toBe('160px')
      expect(await shownAt(1300)).toBe('480px')
    })

    it('have a text in the list of the actions', async () => {
      renderPlayer({ format: MediaRecordingFormat.MJPEG, offsetsMs: HUNDRED_FRAMES, durationMs: 9900, timeline })
      await advance()
      expect(screen.getAllByTestId('media-recording-timeline-item').map(item => item.textContent)).toEqual([
        '00:02click6.4% changed',
        '00:04pressLess than 0.1% changed',
        '00:09move',
      ])
    })
  })

  it('states that it shows stills when neither the video nor the companion can decode', async () => {
    renderPlayer({ format: MediaRecordingFormat.FMP4, offsetsMs: [0], durationMs: 3000 })
    await advance()
    expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-stills')
    expect(screen.getByTestId('media-recording-fallback-banner')).toHaveTextContent('Full-motion video decoding is unavailable')
  })

  describe('save clip', () => {
    const recordingOf = (durationMs: number, firstMs = 0): FakeRecording => ({
      format: MediaRecordingFormat.FMP4,
      offsetsMs: [firstMs, firstMs + 2000],
      durationMs,
    })

    it.each([
      ['the whole of a recording shorter than a clip, at its end', recordingOf(8000), 8000, [0, 8000]],
      ['the last 10 seconds at the end', recordingOf(60_000), 60_000, [50_000, 60_000]],
      ['the last 10 seconds when less remains', recordingOf(60_000), 55_000, [50_000, 60_000]],
      ['10 seconds from the playhead', recordingOf(60_000), 20_000, [20_000, 30_000]],
      // A static page can produce its first keyframe late. No video exists before it.
      ['from the first keyframe', recordingOf(19_000, 15_000), 0, [15_000, 19_000]],
    ])('saves %s', async (_case, recording, at, [startOffsetMs, endOffsetMs]) => {
      const onSaveClip = vi.fn(async () => {})
      renderPlayer(recording, { onSaveClip })
      await advance()
      fireEvent.click(toggle())
      scrubTo(at)
      await advance()
      fireEvent.click(saveClipButton())
      await advance()
      expect(onSaveClip).toHaveBeenCalledExactlyOnceWith({ recordingId: 'rec', startOffsetMs, endOffsetMs })
    })

    it('is enabled again, and adds no warning, when the save callback rejects', async () => {
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      renderPlayer(recordingOf(8000), { onSaveClip: () => Promise.reject(new Error('save clip failed')) })
      await advance()
      fireEvent.click(saveClipButton())
      await advance()
      expect(saveClipButton()).toBeEnabled()
      expect(showWarnToast).not.toHaveBeenCalled()
    })
  })

  describe('in a runtime that plays the video', () => {
    const recording: FakeRecording = {
      format: MediaRecordingFormat.FMP4,
      offsetsMs: [0, 1000],
      durationMs: 5100,
      companionDecodeAvailable: true,
      video: new Uint8Array([1, 2, 3]),
    }
    const canPlayFmp4Video = () => true
    let media: { paused: boolean, ended: boolean, error: MediaError | null }
    let play: ReturnType<typeof vi.fn<() => Promise<void>>>

    beforeEach(() => {
      media = { paused: true, ended: false, error: null }
      play = vi.fn(async () => {
        media.paused = false
        media.ended = false
      })
      vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(play)
      vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {
        media.paused = true
      })
      vi.spyOn(HTMLMediaElement.prototype, 'paused', 'get').mockImplementation(() => media.paused)
      vi.spyOn(HTMLMediaElement.prototype, 'ended', 'get').mockImplementation(() => media.ended)
      vi.spyOn(HTMLMediaElement.prototype, 'error', 'get').mockImplementation(() => media.error)
    })

    const video = () => screen.getByTestId('media-recording-video') as HTMLVideoElement

    /** Give the video a decoded frame, as the `loadeddata` event reports it. */
    function loadVideoData() {
      Object.defineProperties(video(), {
        videoWidth: { value: 640, configurable: true },
        videoHeight: { value: 400 },
        readyState: { value: HTMLMediaElement.HAVE_CURRENT_DATA },
      })
      fireEvent(video(), new Event('loadedmetadata'))
      fireEvent(video(), new Event('loadeddata'))
    }

    it('starts the clock when the video plays, and saves the frame that it shows', async () => {
      const playback = deferred<void>()
      play.mockReturnValueOnce(playback.promise)
      const png = new Uint8Array([0x89, 0x50, 0x4E, 0x47])
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((callback) => {
        callback(new Blob([png], { type: 'image/png' }))
      })
      const onSaveFrame = vi.fn(async (_payload: SaveRecordingFramePayload) => {})
      const bytes = deferred<void>()
      const worker = fakeWorker(recording)
      renderPlayer(recording, {
        canPlayFmp4Video,
        onSaveFrame,
        readRecording: async (read) => {
          if (videoOffset(read) !== undefined)
            await bytes.promise
          return worker(read)
        },
      })
      await advance(500)
      expect(toggle()).toHaveAccessibleName('Pause')
      expect(play).not.toHaveBeenCalled()

      bytes.resolve()
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-video')
      expect(video()).toHaveAttribute('src', 'blob:mock-mp4')
      loadVideoData()
      await advance(500)
      expect(play).toHaveBeenCalledOnce()
      expect(scrubber().value).toBe('0')

      media.paused = false
      playback.resolve()
      video().currentTime = 1.25
      await advance(150)
      expect(player()).toHaveAttribute('data-frame-index', '1')
      fireEvent.click(saveFrameButton())
      await advance()
      expect(canvas.context.drawImage).toHaveBeenLastCalledWith(video(), 0, 0, 640, 400, 0, 0, 640, 400)
      expect(onSaveFrame).toHaveBeenCalledWith({
        mode: 'image',
        recordingId: 'rec',
        offsetMs: 1250,
        imageBytes: png,
        mediaType: 'image/png',
        width: 640,
        height: 400,
      })
    })

    it('shows the first still and the progress while the video loads', async () => {
      const resize = observeStage()
      const large = { ...recording, video: new Uint8Array(10 * MIB) }
      const worker = fakeWorker(large)
      const rest = deferred<void>()
      renderPlayer(large, {
        canPlayFmp4Video,
        onSaveFrame: vi.fn(async () => {}),
        readRecording: async (read) => {
          if (videoOffset(read))
            await rest.promise
          return worker(read)
        },
      })
      await advance()
      expect(canvas.context.drawImage).toHaveBeenCalledOnce()
      expect(screen.queryByTestId('media-recording-video')).toBeNull()
      expect(screen.getByTestId('media-recording-loading')).toHaveTextContent('Loading 10%')
      expect(worker.mock.calls[0]?.[0], 'the video needs one still').toMatchObject({ includeTimeline: true, range: { case: 'stills', value: { fromIndex: 0, limit: 1 } } })
      expect(saveFrameButton()).toBeDisabled()

      await resize()
      expect(canvas.context.drawImage, 'a resize draws the still again').toHaveBeenCalledTimes(2)

      rest.resolve()
      await advance()
      expect(video()).toBeInTheDocument()
      expect(screen.queryByTestId('media-recording-loading')).toBeNull()
    })

    it('loads the video with three requests at a time, and joins the bytes in their order', async () => {
      const bytes = new Uint8Array(4.5 * MIB)
      for (let mib = 0; mib < 5; mib++)
        bytes.fill(mib, mib * MIB, (mib + 1) * MIB)
      const large = { ...recording, video: bytes }
      const worker = fakeWorker(large)
      const pending: Array<{ offset: number, release: () => void }> = []
      renderPlayer(large, {
        canPlayFmp4Video,
        readRecording: async (read) => {
          const offset = videoOffset(read)
          if (offset) {
            const turn = deferred<void>()
            pending.push({ offset: offset / MIB, release: () => turn.resolve() })
            await turn.promise
          }
          return worker(read)
        },
      })
      await advance()
      expect(pending.map(read => read.offset)).toEqual([1, 2, 3])
      pending[2]!.release()
      await advance()
      expect(pending.map(read => read.offset)).toEqual([1, 2, 3, 4])
      for (const read of [pending[3]!, pending[1]!, pending[0]!])
        read.release()
      await advance()
      const joined = new Uint8Array(await createObjectURL.mock.calls[0]![0].arrayBuffer())
      expect(joined.byteLength).toBe(bytes.byteLength)
      expect([0, 1, 2, 3, 4].map(mib => joined[mib * MIB])).toEqual([0, 1, 2, 3, 4])
    })

    it('states an incomplete video, and loads it again when the user plays again', async () => {
      const worker = fakeWorker(recording)
      let truncated = true
      renderPlayer(recording, {
        canPlayFmp4Video,
        readRecording: async (read) => {
          const page = await worker(read)
          if (truncated)
            page.mp4Bytes = page.mp4Bytes.subarray(0, 2)
          return page
        },
      })
      await advance()
      expect(screen.getByRole('alert')).toHaveTextContent('Cannot read the recording: The Worker sent 2 of the 3 bytes of the video.')
      expect(toggle()).toHaveAccessibleName('Play')
      expect(screen.queryByTestId('media-recording-loading')).toBeNull()

      truncated = false
      fireEvent.click(toggle())
      await advance()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(video()).toBeInTheDocument()
    })

    it('stops the other video reads after one failed', async () => {
      const large = { ...recording, video: new Uint8Array(10 * MIB) }
      const worker = fakeWorker(large)
      const offsets: number[] = []
      renderPlayer(large, {
        canPlayFmp4Video,
        readRecording: async (read) => {
          const offset = videoOffset(read)
          if (offset !== undefined) {
            offsets.push(offset / MIB)
            if (offset === MIB)
              throw new Error('the Worker is offline')
            if (offset > 0)
              await new Promise(resolve => setTimeout(resolve, 100))
          }
          return worker(read)
        },
      })
      await advance()
      expect(screen.getByRole('alert')).toHaveTextContent('the Worker is offline')
      await advance(1000)
      expect(offsets).toEqual([0, 1, 2, 3])
      expect(screen.queryByTestId('media-recording-loading')).toBeNull()
    })

    it('uses the companion for a recording whose video holds no bytes', async () => {
      renderPlayer({ ...recording, video: new Uint8Array(0) }, { canPlayFmp4Video })
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
    })

    // The recording can last longer than its video, as when the Worker dropped the last pictures.
    it('moves to the end when the video ends, and plays again from the start', async () => {
      renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      loadVideoData()
      await advance()
      video().currentTime = 4.96
      await advance(40)
      expect(scrubber().value).toBe('4960')
      media.ended = true
      media.paused = true
      fireEvent(video(), new Event('ended'))
      await advance()
      expect(scrubber().value).toBe('5100')
      expect(toggle()).toHaveAccessibleName('Play')

      fireEvent.click(toggle())
      await advance()
      expect(video().currentTime).toBe(0)
      expect(toggle()).toHaveAccessibleName('Pause')
    })

    it('moves to the end also when the clock finds the end before the event', async () => {
      renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      loadVideoData()
      await advance()
      video().currentTime = 4.96
      media.ended = true
      media.paused = true
      await advance(40)
      expect(scrubber().value).toBe('5100')
      expect(toggle()).toHaveAccessibleName('Play')
    })

    it('marks an action on a small video, which the stage enlarges', async () => {
      const resize = observeStage()
      const timeline = [create(MediaTimelineEventSchema, { offsetMs: 1000n, kind: 'agent_action', label: 'click', x: 0.5, y: 0.25, changedArea: { x: 0, y: 0, width: 0.5, height: 1 } })]
      const measure = vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 1280, 1000))
      renderPlayer({ ...recording, timeline }, { canPlayFmp4Video })
      await advance()
      fireEvent.click(toggle())
      scrubTo(1000)
      await advance()
      // No size is known before the metadata of the video.
      expect(screen.queryByTestId('media-recording-click-mark')).toBeNull()
      loadVideoData()
      // 640x400 becomes 1280x800, in the middle of the height of 1000.
      const { left, top } = screen.getByTestId('media-recording-click-mark').style
      expect([left, top]).toEqual(['640px', '300px'])
      const { left: boxLeft, top: boxTop, width, height } = screen.getByTestId('media-recording-change-box').style
      expect([boxLeft, boxTop, width, height]).toEqual(['0px', '100px', '640px', '800px'])

      measure.mockReturnValue(new DOMRect(0, 0, 320, 200))
      await resize()
      expect(screen.getByTestId('media-recording-click-mark').style.left).toBe('160px')
    })

    it('enables Save Frame only while the video shows a decoded frame', async () => {
      renderPlayer(recording, { canPlayFmp4Video, onSaveFrame: vi.fn(async () => {}) })
      await advance()
      expect(video()).toBeInTheDocument()
      expect(saveFrameButton()).toBeDisabled()
      loadVideoData()
      expect(saveFrameButton()).toBeEnabled()

      const seeking = vi.spyOn(video(), 'seeking', 'get').mockReturnValue(true)
      fireEvent(video(), new Event('seeking'))
      expect(saveFrameButton()).toBeDisabled()
      seeking.mockReturnValue(false)
      fireEvent(video(), new Event('seeked'))
      expect(saveFrameButton()).toBeEnabled()
    })

    it('states that it cannot save a frame that the web browser does not capture', async () => {
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(callback => callback(null))
      const onSaveFrame = vi.fn(async () => {})
      renderPlayer(recording, { canPlayFmp4Video, onSaveFrame })
      await advance()
      loadVideoData()
      fireEvent.click(saveFrameButton())
      await advance()
      expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot save frame', expect.any(Error))
      expect(onSaveFrame).not.toHaveBeenCalled()
      expect(saveFrameButton()).toBeEnabled()
    })

    it.each<[string, () => void]>([
      ['the video reports an error', () => {
        fireEvent(video(), new Event('error'))
      }],
      ['the file has no video track that the runtime decodes', () => {
        Object.defineProperty(video(), 'videoWidth', { value: 0 })
        fireEvent(video(), new Event('loadedmetadata'))
      }],
    ])('plays on from the same position with the companion when %s', async (_case, fail) => {
      const onSaveFrame = vi.fn(async (_payload: SaveRecordingFramePayload) => {})
      const { readRecording } = renderPlayer({ ...recording, offsetsMs: [0, 1000, 2000] }, { canPlayFmp4Video, onSaveFrame })
      await advance()
      loadVideoData()
      await advance()
      video().currentTime = 1.2
      await advance(40)
      const element = video()
      const reads = readRecording.mock.calls.length
      canvas.context.drawImage.mockClear()

      fail()
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
      expect(screen.queryByTestId('media-recording-video')).toBeNull()
      expect(toggle()).toHaveAccessibleName('Pause')
      expect(canvas.context.drawImage).toHaveBeenCalledOnce()
      expect(rangesOf(readRecording).slice(reads)).toEqual([
        { case: 'decoded', value: { fromOffsetMs: 1200n, limit: 30, targetFps: 15 } },
      ])

      fireEvent(element, new Event('error'))
      await advance(850)
      expect(player()).toHaveAttribute('data-frame-index', '1')
      expect(screen.queryByRole('alert')).toBeNull()
      expect(toggle()).toHaveAccessibleName('Pause')
    })

    it('releases the file of the video when the companion replaces it, and when the player closes', async () => {
      const first = renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      fireEvent(video(), new Event('error'))
      await advance()
      expect(URL.revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:mock-mp4')
      first.unmount()

      vi.mocked(URL.revokeObjectURL).mockClear()
      const second = renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      second.unmount()
      expect(URL.revokeObjectURL).toHaveBeenCalledExactlyOnceWith('blob:mock-mp4')
    })

    it('does not start when the user paused it while the video loaded', async () => {
      const bytes = deferred<void>()
      const worker = fakeWorker(recording)
      renderPlayer(recording, {
        canPlayFmp4Video,
        readRecording: async (read) => {
          if (videoOffset(read) !== undefined)
            await bytes.promise
          return worker(read)
        },
      })
      await advance()
      fireEvent.click(toggle())
      bytes.resolve()
      await advance(500)
      expect(video()).toBeInTheDocument()
      expect(play).not.toHaveBeenCalled()
      expect(toggle()).toHaveAccessibleName('Play')
    })

    it('stays paused when the video fails while it is paused', async () => {
      renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      fireEvent.click(toggle())
      fireEvent(video(), new Event('error'))
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
      expect(toggle()).toHaveAccessibleName('Play')
    })

    // Chromium rejects the playback before it dispatches the error event.
    it('uses the companion when the playback rejects because the video does not decode', async () => {
      play.mockImplementationOnce(async () => {
        media.error = {} as MediaError
        throw new DOMException('no supported source', 'NotSupportedError')
      })
      renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
      expect(screen.queryByRole('alert')).toBeNull()
      expect(toggle()).toHaveAccessibleName('Pause')
    })

    it('states a playback that the web browser refuses, and keeps the video', async () => {
      play.mockRejectedValueOnce(new Error('the page has no user gesture'))
      renderPlayer(recording, { canPlayFmp4Video })
      await advance()
      expect(screen.getByRole('alert')).toHaveTextContent('Cannot play the recording: the page has no user gesture')
      expect(video()).toBeInTheDocument()
      expect(toggle()).toHaveAccessibleName('Play')
    })

    it('shows an MJPEG recording from its first still, and reads on from the next one', async () => {
      const { readRecording } = renderPlayer({ format: MediaRecordingFormat.MJPEG, offsetsMs: HUNDRED_FRAMES, durationMs: 9900 }, { canPlayFmp4Video })
      await advance()
      expect(player()).toHaveAttribute('data-frame-index', '0')
      expect(rangesOf(readRecording)).toEqual([
        { case: 'stills', value: { fromIndex: 0, limit: 1 } },
        { case: 'stills', value: { fromIndex: 1, limit: 30 } },
      ])
    })
  })

  it('downloads no video when the runtime plays MP4 files but no H.264', async () => {
    vi.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockImplementation(type => type.includes('avc1') ? '' : 'maybe')
    const { readRecording } = renderPlayer({
      format: MediaRecordingFormat.FMP4,
      offsetsMs: [0, 1000],
      durationMs: 5000,
      companionDecodeAvailable: true,
      video: new Uint8Array([1]),
    })
    await advance()
    expect(player()).toHaveAttribute('data-playback-mode', 'fmp4-decode-fallback')
    expect(rangesOf(readRecording).map(range => range?.case)).toEqual(['stills', 'decoded'])
  })
})
