import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserRecordedFrameSchema, BrowserRecording, ReadBrowserRecordingResponse } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserRecordingSchema, ReadBrowserRecordingResponseSchema } from '~/generated/proto/leapmux/v1/browser_pb'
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
const { createRecordingReader, formatPlayerTime, RECORDING_PAGE_FRAMES } = await import('./browserRecordingReader')

/** The recording's start, in unix ms. */
const START = 1_000_000

/**
 * A recording of `count` frames, one every `everyMs` from START, served the way
 * the Worker serves it: up to `limit` frames from `fromIndex`, but never more
 * than `pageCap` at once, as the 8 MiB cap shortens a page.
 */
function recordingSource(count: number, everyMs: number, pageCap = Number.POSITIVE_INFINITY) {
  const reads: Array<{ fromIndex: number, limit: number, fromTimeUnixMs?: number }> = []
  const read = vi.fn(async (fromIndex: number, limit: number, fromTimeUnixMs?: number): Promise<ReadBrowserRecordingResponse> => {
    reads.push(fromTimeUnixMs !== undefined
      ? { fromIndex, limit, fromTimeUnixMs }
      : { fromIndex, limit })
    let startIdx = fromIndex
    if (fromIndex === 0 && fromTimeUnixMs !== undefined && fromTimeUnixMs > 0 && count > 0) {
      if (START > fromTimeUnixMs) {
        startIdx = 0
      }
      else {
        startIdx = Math.min(count - 1, Math.floor((fromTimeUnixMs - START) / everyMs))
      }
    }
    const end = Math.min(count, startIdx + Math.min(limit, pageCap))
    const frames: Array<MessageInitShape<typeof BrowserRecordedFrameSchema>> = []
    for (let index = startIdx; index < end; index++) {
      frames.push({
        index,
        timeUnixMs: BigInt(START + index * everyMs),
        jpeg: new Uint8Array([index]),
      })
    }
    return create(ReadBrowserRecordingResponseSchema, { frames, end: end >= count, nextIndex: end })
  })
  return { read, reads }
}

describe('formatPlayerTime', () => {
  it('states minutes and seconds', () => {
    expect(formatPlayerTime(0)).toBe('00:00')
    expect(formatPlayerTime(42_999)).toBe('00:42')
    expect(formatPlayerTime(117_000)).toBe('01:57')
  })

  it('states hours from one hour on', () => {
    expect(formatPlayerTime(3_723_000)).toBe('1:02:03')
  })

  it('states no negative time', () => {
    expect(formatPlayerTime(-5)).toBe('00:00')
  })

  it('switches to hours at exactly one hour', () => {
    expect(formatPlayerTime(3_599_999)).toBe('59:59')
    expect(formatPlayerTime(3_600_000)).toBe('1:00:00')
    expect(formatPlayerTime(36_000_000)).toBe('10:00:00')
  })
})

describe('createRecordingReader', () => {
  it('reads the first page of 30 frames for the start', async () => {
    const { read, reads } = recordingSource(100, 100)
    const frame = await createRecordingReader(read, START).frameAt(START)
    expect(frame?.index).toBe(0)
    expect(reads).toEqual([
      { fromIndex: 0, limit: RECORDING_PAGE_FRAMES },
    ])
  })

  it('seeks directly via fromTimeUnixMs for a later uncached time without reading intermediate pages', async () => {
    const { read, reads } = recordingSource(100, 100)
    const frame = await createRecordingReader(read, START).frameAt(START + 6_550)
    expect(frame?.index).toBe(65)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30, fromTimeUnixMs: START + 6_550 },
    ])
  })

  it('seeks into an uncached gap left between an earlier page and a forward jump', async () => {
    const { read, reads } = recordingSource(150, 100)
    const reader = createRecordingReader(read, START)
    expect((await reader.frameAt(START))?.index).toBe(0)
    expect((await reader.frameAt(START + 12_000))?.index).toBe(120)
    reads.length = 0

    // Seeking into the gap [30..120) must hit the Worker once with fromTimeUnixMs instead of returning frame 29.
    expect((await reader.frameAt(START + 5_050))?.index).toBe(50)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30, fromTimeUnixMs: START + 5_050 },
    ])
    // Frames inside that newly fetched page [50..80) now serve from memory.
    reads.length = 0
    expect((await reader.frameAt(START + 6_200))?.index).toBe(62)
    expect(reads).toEqual([])
  })

  // The Worker stops a page before the response passes 8 MiB, so a page can
  // be shorter than asked; sequential prefetch starts where that page ended.
  it('follows next_index after a page shorter than asked', async () => {
    const { read, reads } = recordingSource(100, 100, 25)
    const reader = createRecordingReader(read, START)
    expect((await reader.frameAt(START))?.index).toBe(0)
    reader.prefetchAfter(0)
    await waitFor(() => expect(reads).toHaveLength(2))
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 25, limit: 30 },
    ])
    expect((await reader.frameAt(START + 4_000))?.index).toBe(40)
    expect(reads).toHaveLength(2)
  })

  it('shows the last frame recorded at or before a time', async () => {
    const { read } = recordingSource(10, 1_000)
    const reader = createRecordingReader(read, START)
    expect((await reader.frameAt(START + 2_999))?.index).toBe(2)
    expect((await reader.frameAt(START + 3_000))?.index).toBe(3)
  })

  it('shows the first frame for a time before it, and the last one after the end', async () => {
    const { read } = recordingSource(10, 1_000)
    const reader = createRecordingReader(read, START)
    expect((await reader.frameAt(START - 500))?.index).toBe(0)
    expect((await reader.frameAt(START + 99_000))?.index).toBe(9)
  })

  it('shows nothing for a recording with no frame', async () => {
    const { read } = recordingSource(0, 1_000)
    expect(await createRecordingReader(read, START).frameAt(START)).toBeUndefined()
  })

  // The reader keeps the bytes of the pages near the playhead only, so a
  // seek back to an evicted page reads its page again, from the same index.
  it('reads a page again after a seek back to it', async () => {
    const { read, reads } = recordingSource(150, 100)
    const reader = createRecordingReader(read, START)
    await reader.frameAt(START)
    await reader.frameAt(START + 3_000)
    await reader.frameAt(START + 6_000)
    await reader.frameAt(START + 9_000)
    reads.length = 0

    expect((await reader.frameAt(START + 100))?.index).toBe(1)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
    ])
  })

  // A dropped page is read again for exactly its frames, so its frames keep
  // their indexes and the next page still starts where it ended.
  it('reads a dropped page again for exactly the frames that it held', async () => {
    const { read, reads } = recordingSource(150, 100, 25)
    const reader = createRecordingReader(read, START)
    await reader.frameAt(START)
    await reader.frameAt(START + 2_500)
    await reader.frameAt(START + 5_000)
    await reader.frameAt(START + 7_500)
    reads.length = 0

    expect((await reader.frameAt(START + 100))?.index).toBe(1)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 25 },
    ])
  })

  // Reads run one at a time, so two calls at once read each page once.
  it('reads each page once for two calls at once', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read, START)
    const frames = await Promise.all([
      reader.frameAt(START + 4_000),
      reader.frameAt(START + 4_000),
    ])
    expect(frames.map(frame => frame?.index)).toEqual([40, 40])
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30, fromTimeUnixMs: START + 4_000 },
    ])
  })

  it('reads on after a read that failed', async () => {
    const { read, reads } = recordingSource(100, 100)
    const failing = vi.fn<typeof read>()
      .mockRejectedValueOnce(new Error('the Worker is offline'))
      .mockImplementation(read)
    const reader = createRecordingReader(failing, START)
    await expect(reader.frameAt(START)).rejects.toThrow('the Worker is offline')
    expect((await reader.frameAt(START))?.index).toBe(0)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
    ])
  })

  it('keeps the pages near the playhead, so a step to the next frame reads nothing', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read, START)
    await reader.frameAt(START)
    await reader.frameAt(START + 3_500)
    reads.length = 0
    expect((await reader.frameAt(START + 2_800))?.index).toBe(28)
    expect(reads).toEqual([])
  })

  it('reads the next page ahead of playback in the last page read', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read, START)
    await reader.frameAt(START)
    reader.prefetchAfter(0)
    await waitFor(() => expect(reads).toHaveLength(2))
    expect(reads[1]).toEqual({ fromIndex: 30, limit: 30 })
    reader.prefetchAfter(0)
    await flush()
    expect(reads).toHaveLength(2)
  })

  it('reads nothing ahead of the end of a recording', async () => {
    const { read, reads } = recordingSource(10, 100)
    const reader = createRecordingReader(read, START)
    await reader.frameAt(START)
    reader.prefetchAfter(9)
    await flush()
    await flush()
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
    ])
  })

  // A page ahead of playback that does not arrive is read again when the
  // playhead gets there.
  it('reads a page again at the playhead after the read ahead of it failed', async () => {
    const { read, reads } = recordingSource(100, 100)
    let failNext = false
    const reader = createRecordingReader(async (fromIndex, limit, fromTimeUnixMs) => {
      if (failNext) {
        failNext = false
        reads.push(fromTimeUnixMs !== undefined
          ? { fromIndex, limit, fromTimeUnixMs }
          : { fromIndex, limit })
        throw new Error('the Worker is offline')
      }
      return read(fromIndex, limit, fromTimeUnixMs)
    }, START)
    await reader.frameAt(START)
    failNext = true
    reader.prefetchAfter(0)
    await waitFor(() => expect(reads).toHaveLength(2))

    expect((await reader.frameAt(START + 3_500))?.index).toBe(35)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 30, limit: 30 },
      { fromIndex: 0, limit: 30, fromTimeUnixMs: START + 3_500 },
    ])
  })

  it('refuses a page that moves nothing forward after the first page', async () => {
    const { read } = recordingSource(100, 100)
    const reader = createRecordingReader(async (fromIndex, limit, fromTimeUnixMs) => fromTimeUnixMs === undefined && fromIndex === 0
      ? read(fromIndex, limit)
      : create(ReadBrowserRecordingResponseSchema, { frames: [], end: false, nextIndex: fromIndex }), START)
    await expect(reader.frameAt(START + 5_000)).rejects.toThrow('The Worker sent no frame from frame 0, before the end of the recording.')
  })

  it('refuses a page that moves nothing forward before the end', async () => {
    const read = vi.fn(async () => create(ReadBrowserRecordingResponseSchema, { frames: [], end: false, nextIndex: 0 }))
    await expect(createRecordingReader(read, START).frameAt(START)).rejects.toThrow('The Worker sent no frame from frame 0, before the end of the recording.')
    expect(read).toHaveBeenCalledOnce()
  })

  it('finds a same-millisecond frame on the next page instead of stopping at the prior page\'s lastTime', async () => {
    // Page 0 holds [0..2) ending at START+100; page 1 holds [2..4) starting at START+100.
    const read = vi.fn(async (fromIndex: number, _limit: number): Promise<ReadBrowserRecordingResponse> => {
      if (fromIndex === 0) {
        return create(ReadBrowserRecordingResponseSchema, {
          frames: [
            {
              index: 0,
              timeUnixMs: BigInt(START),
              jpeg: new Uint8Array([0]),
            },
            {
              index: 1,
              timeUnixMs: BigInt(START + 100),
              jpeg: new Uint8Array([1]),
            },
          ],
          end: false,
          nextIndex: 2,
        })
      }
      return create(ReadBrowserRecordingResponseSchema, {
        frames: [
          {
            index: 2,
            timeUnixMs: BigInt(START + 100),
            jpeg: new Uint8Array([2]),
          },
          {
            index: 3,
            timeUnixMs: BigInt(START + 200),
            jpeg: new Uint8Array([3]),
          },
        ],
        end: true,
        nextIndex: 4,
      })
    })
    const reader = createRecordingReader(read, START)
    expect((await reader.frameAt(START))?.index).toBe(0)
    reader.prefetchAfter(0)
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2))

    expect((await reader.frameAt(START + 100))?.index).toBe(2)
  })

  it('prefetches an evicted following page when playback returns to an earlier page', async () => {
    const { read, reads } = recordingSource(150, 100)
    const reader = createRecordingReader(read, START)
    // Load pages [0..30), [30..60), [60..90), [90..120) so pages 0 and 1 get evicted.
    await reader.frameAt(START)
    await reader.frameAt(START + 3_000)
    await reader.frameAt(START + 6_000)
    await reader.frameAt(START + 9_000)
    // Seek back to page 0: page 1 [30..60) is still in metadata, with evicted frames.
    await reader.frameAt(START)
    reads.length = 0

    reader.prefetchAfter(0)
    await waitFor(() => expect(reads).toHaveLength(1))
    expect(reads[0]).toEqual({ fromIndex: 30, limit: 30 })
  })

  it('does not permanently cache an empty or partial reload of an evicted page', async () => {
    const { read } = recordingSource(150, 100)
    let failReloadOnce = true
    const flaky = vi.fn(async (fromIndex: number, limit: number, fromTimeUnixMs?: number): Promise<ReadBrowserRecordingResponse> => {
      if (failReloadOnce && fromIndex === 0 && fromTimeUnixMs === undefined && limit === 30) {
        // First initial call succeeds; trigger failure only on the reload after eviction.
        if (flaky.mock.calls.length > 1) {
          failReloadOnce = false
          return create(ReadBrowserRecordingResponseSchema, { frames: [], end: false, nextIndex: 0 })
        }
      }
      return read(fromIndex, limit, fromTimeUnixMs)
    })
    const reader = createRecordingReader(flaky, START)
    await reader.frameAt(START)
    await reader.frameAt(START + 3_000)
    await reader.frameAt(START + 6_000)
    await reader.frameAt(START + 9_000)

    await expect(reader.frameAt(START + 100)).rejects.toThrow('The Worker sent no frame')
    // Retry after failed reload must still reload and return frame 1 instead of caching [].
    expect((await reader.frameAt(START + 100))?.index).toBe(1)
  })
})

describe('BrowserRecordingPlayer', () => {
  let bitmaps: Array<{ close: ReturnType<typeof vi.fn> }>

  function recording(fields: { endUnixMs?: bigint, frameCount?: number } = {}): BrowserRecording {
    return create(BrowserRecordingSchema, {
      recordingId: 'rec1',
      startUnixMs: BigInt(START),
      endUnixMs: fields.endUnixMs ?? BigInt(START + 9_900),
      frameCount: fields.frameCount ?? 100,
    })
  }

  // The playhead follows a fake clock. These tests advance it and assert at
  // once: `waitFor` polls on a timer, which the fake clock holds.
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    ;({ bitmaps } = installBrowserCanvasStubs())
    const source = recordingSource(100, 100)
    rpc.readBrowserRecording.mockImplementation(async (_workerId: string, request: { fromIndex: number, limit: number, fromTimeUnixMs?: bigint }) =>
      source.read(request.fromIndex, request.limit, request.fromTimeUnixMs !== undefined
        ? Number(request.fromTimeUnixMs)
        : undefined))
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    vi.clearAllMocks()
  })

  function renderPlayer(overrides: Partial<{ recording: BrowserRecording, onClose: () => void }> = {}) {
    const onClose = overrides.onClose ?? vi.fn()
    render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={overrides.recording ?? recording()} onClose={onClose} />
    ))
    return { onClose }
  }

  const player = () => screen.getByTestId('browser-recording-player')

  /** Let the fake clock run, and the reads and draws that it starts settle. */
  async function advance(ms: number) {
    await vi.advanceTimersByTimeAsync(ms)
    await flush()
  }

  it('draws the first frame and plays from the start', async () => {
    renderPlayer()
    await advance(0)
    expect(rpc.readBrowserRecording).toHaveBeenCalledWith('w-1', {
      tabId: 'b1',
      recordingId: 'rec1',
      fromIndex: 0,
      limit: 30,
    })
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:00 / 00:09')
  })

  // The playhead moves every 33 ms; at 1,023 ms it shows frame 10, which the
  // recording took at 1,000 ms.
  it('draws each frame at its recorded time, and closes each bitmap after drawing it', async () => {
    renderPlayer()
    await advance(0)
    await advance(1_050)
    expect(player()).toHaveAttribute('data-frame-index', '10')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:01 / 00:09')
    expect(bitmaps.length).toBeGreaterThan(1)
    for (const bitmap of bitmaps)
      expect(bitmap.close).toHaveBeenCalledOnce()
  })

  it('pages through the frames 30 at a time, following next_index, while it plays', async () => {
    renderPlayer()
    await advance(0)
    await advance(9_900)
    expect(player()).toHaveAttribute('data-frame-index', '99')
    const froms = rpc.readBrowserRecording.mock.calls.map(call => (call[1] as { fromIndex: number, limit: number }))
    expect(froms.filter(read => read.limit === 30).map(read => read.fromIndex)).toEqual([0, 30, 60, 90])
    // It stops at the end.
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:09 / 00:09')
  })

  it('pauses, and plays on from where it paused', async () => {
    renderPlayer()
    await advance(0)
    await advance(500)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const paused = player().getAttribute('data-frame-index')
    await advance(2_000)
    expect(player()).toHaveAttribute('data-frame-index', paused!)

    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(1_000)
    expect(Number(player().getAttribute('data-frame-index'))).toBeGreaterThan(Number(paused))
  })

  it('shows the frame at the scrubber\'s position', async () => {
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

  it('plays again from the start after the end', async () => {
    renderPlayer()
    await advance(0)
    await advance(10_000)
    expect(player()).toHaveAttribute('data-frame-index', '99')
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
  })

  it('states a failed read, and stops playing', async () => {
    rpc.readBrowserRecording.mockRejectedValue(new Error('this browser tab has no recording rec1'))
    renderPlayer()
    await advance(0)
    expect(screen.getByRole('alert')).toHaveTextContent('Cannot read the recording: this browser tab has no recording rec1')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')
    expect(player()).not.toHaveAttribute('data-frame-index')
  })

  it('clears a failed read, and plays, when the user plays again', async () => {
    rpc.readBrowserRecording.mockRejectedValueOnce(new Error('the Worker is offline'))
    renderPlayer()
    await advance(0)
    expect(screen.getByRole('alert')).toHaveTextContent('Cannot read the recording: the Worker is offline')

    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(0)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
  })

  // data-frame-index states the frame on the canvas, and a frame that did not
  // decode left the previous picture there.
  it('keeps the index of the frame on the canvas when the frame at a new position does not decode', async () => {
    renderPlayer()
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    expect(player()).toHaveAttribute('data-frame-index', '0')
    vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('not a JPEG'))
    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), {
      target: { value: '7550' },
    })
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '0')
    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), {
      target: { value: '7550' },
    })
    await advance(0)
    expect(player(), 'the frame draws when it decodes the next time').toHaveAttribute('data-frame-index', '75')
  })

  it('keeps playing, with no error, past a frame that does not decode', async () => {
    vi.mocked(createImageBitmap).mockRejectedValueOnce(new Error('not a JPEG'))
    renderPlayer()
    await advance(0)
    await advance(1_050)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(player()).toHaveAttribute('data-frame-index', '10')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Pause')
  })

  it.each([
    // A frame that the screencast sized for a 2x screen: 1280x800 device px
    // are 640x400 CSS px, which fit the stage whole and sit in its middle.
    [
      2,
      { width: 2000, height: 800 },
      [360, 0, 1280, 800],
    ],
    // A ratio of zero or Infinity reads as one: the frame is 1280x800 CSS px,
    // and shrinks by half to fit the stage's height.
    [
      0,
      { width: 1000, height: 400 },
      [180, 0, 640, 400],
    ],
    [
      Number.POSITIVE_INFINITY,
      { width: 1000, height: 400 },
      [180, 0, 640, 400],
    ],
  ])('draws a frame centred in the stage, in device px, with high smoothing quality at a device pixel ratio of %s', async (ratio, canvasSize, placement) => {
    vi.stubGlobal('devicePixelRatio', ratio)
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 1000, 400))
    const context = {
      clearRect: vi.fn(),
      drawImage: vi.fn(),
      imageSmoothingQuality: 'low',
    }
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as unknown as CanvasRenderingContext2D)
    renderPlayer()
    await advance(0)
    const canvas = player().querySelector('canvas')!
    expect({ width: canvas.width, height: canvas.height }).toEqual(canvasSize)
    expect(context.clearRect).toHaveBeenCalledWith(0, 0, canvasSize.width, canvasSize.height)
    expect(context.imageSmoothingQuality).toBe('high')
    expect(context.drawImage).toHaveBeenCalledExactlyOnceWith(bitmaps[0], ...placement)
  })

  it('draws the frame on the canvas again after the stage resizes', async () => {
    let resized!: ResizeObserverCallback
    vi.stubGlobal('ResizeObserver', class {
      constructor(callback: ResizeObserverCallback) {
        resized = callback
      }

      observe() {}
      unobserve() {}
      disconnect() {}
    })
    renderPlayer()
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const drawn = bitmaps.length
    expect(drawn).toBeGreaterThan(0)

    resized([
      {
        target: player(),
      } as unknown as ResizeObserverEntry,
    ], {} as ResizeObserver)
    await advance(16)
    expect(bitmaps).toHaveLength(drawn + 1)
    expect(player()).toHaveAttribute('data-frame-index', '0')
  })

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
    return () => callback([
      {
        target: player(),
      } as unknown as ResizeObserverEntry,
    ], {} as ResizeObserver)
  }

  it('redraws the sought frame when the stage resizes during its decode', async () => {
    const resize = observeStage()
    renderPlayer()
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const sought = deferred<ImageBitmap>()
    const bitmap = {
      width: 800,
      height: 800,
      close: vi.fn(),
    } as unknown as ImageBitmap
    vi.mocked(createImageBitmap).mockReturnValueOnce(sought.promise)
    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), {
      target: { value: '100' },
    })
    await advance(0)
    resize()
    await advance(16)

    sought.resolve(bitmap)
    await advance(0)
    const canvas = player().querySelector('canvas')!
    expect(canvas.getContext('2d')!.drawImage).toHaveBeenLastCalledWith(bitmap, expect.any(Number), expect.any(Number), expect.any(Number), expect.any(Number))
    expect(player()).toHaveAttribute('data-frame-index', '1')
  })

  it('waits for a nonempty stage to report a painted frame', async () => {
    const measure = vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 0, 0))
    const resize = observeStage()
    renderPlayer()
    await advance(0)
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    const canvas = player().querySelector('canvas')!
    expect(canvas.getContext('2d')!.drawImage).not.toHaveBeenCalled()
    expect(player()).not.toHaveAttribute('data-frame-index')
    measure.mockReturnValue(new DOMRect(0, 0, 640, 400))
    resize()
    await advance(16)
    expect(canvas.getContext('2d')!.drawImage).toHaveBeenCalledOnce()
    expect(player()).toHaveAttribute('data-frame-index', '0')
  })

  it('stops reading, and releases the canvas, when it unmounts', async () => {
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    const { unmount } = render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={recording()} onClose={vi.fn()} />
    ))
    await advance(0)
    const canvas = player().querySelector('canvas')!
    expect(canvas.width).toBeGreaterThan(0)
    expect(canvas.height).toBeGreaterThan(0)

    unmount()
    expect(canvas.width).toBe(0)
    expect(canvas.height).toBe(0)
    const reads = rpc.readBrowserRecording.mock.calls.length
    const drawn = bitmaps.length
    await advance(5_000)
    expect(rpc.readBrowserRecording.mock.calls.length).toBe(reads)
    expect(bitmaps).toHaveLength(drawn)
  })

  it('closes with Close player', async () => {
    const { onClose } = renderPlayer()
    fireEvent.click(screen.getByTestId('browser-recording-close'))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('plays nothing for a recording that lasted no time, and shows its frame', async () => {
    renderPlayer({
      recording: recording({
        endUnixMs: BigInt(START),
        frameCount: 1,
      }),
    })
    await advance(0)
    expect(player()).toHaveAttribute('data-frame-index', '0')
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')

    const reads = rpc.readBrowserRecording.mock.calls.length
    fireEvent.click(screen.getByTestId('browser-recording-toggle'))
    await advance(1_000)
    expect(screen.getByTestId('browser-recording-toggle')).toHaveAccessibleName('Play')
    expect(screen.getByTestId('browser-recording-time')).toHaveTextContent('00:00 / 00:00')
    expect(rpc.readBrowserRecording.mock.calls.length).toBe(reads)
  })

  it('saves the currently displayed frame via Save frame as artifact unless archived', async () => {
    const onSaveFrame = vi.fn(async () => {})
    const { unmount } = render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={recording()} onSaveFrame={onSaveFrame} onClose={vi.fn()} />
    ))
    await advance(0)
    await advance(1_050)
    fireEvent.click(screen.getByTestId('browser-recording-save-frame'))
    await flush()
    expect(onSaveFrame).toHaveBeenCalledWith('rec1', 10)
    unmount()

    render(() => (
      <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={recording()} archived onSaveFrame={onSaveFrame} onClose={vi.fn()} />
    ))
    await advance(0)
    expect(screen.getByTestId('browser-recording-save-frame')).toBeDisabled()
  })

  it('clears a prior error banner after a successful scrub', async () => {
    rpc.readBrowserRecording.mockRejectedValueOnce(new Error('temporary outage'))
    renderPlayer()
    await advance(0)
    expect(screen.getByRole('alert')).toHaveTextContent('temporary outage')

    fireEvent.input(screen.getByTestId('browser-recording-scrubber'), {
      target: { value: '1000' },
    })
    await advance(0)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(player()).toHaveAttribute('data-frame-index', '10')
  })

  it('keeps playback monotonic and non-negative if the wall clock steps backward', async () => {
    const dateNow = vi.spyOn(Date, 'now')
    let wall = 10_000
    dateNow.mockImplementation(() => wall)
    renderPlayer()
    await advance(0)
    // Simulate a backward wall-clock jump while monotonic performance.now() advances.
    wall -= 5_000
    await advance(500)
    const scrubber = screen.getByTestId('browser-recording-scrubber') as HTMLInputElement
    expect(Number(scrubber.value)).toBeGreaterThanOrEqual(400)
    expect(Number(player().getAttribute('data-frame-index'))).toBeGreaterThanOrEqual(4)
  })

  it('resets saving state without an unhandled rejection when onSaveFrame rejects', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const onSaveFrame = vi.fn(() => Promise.reject(new Error('save frame failed')))
      render(() => (
        <BrowserRecordingPlayer workerId="w-1" tabId="b1" recording={recording()} onSaveFrame={onSaveFrame} onClose={vi.fn()} />
      ))
      await advance(0)
      const saveBtn = screen.getByTestId('browser-recording-save-frame')
      fireEvent.click(saveBtn)
      await advance(0)
      expect(saveBtn).toBeEnabled()
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })
})
