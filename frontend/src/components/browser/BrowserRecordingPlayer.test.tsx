import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserRecordedFrameSchema, BrowserRecording, ReadBrowserRecordingResponse } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserRecordingSchema, ReadBrowserRecordingResponseSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { deferred, flush } from '~/test-support/async'

const rpc = vi.hoisted(() => ({
  readBrowserRecording: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    readBrowserRecording: rpc.readBrowserRecording,
  },
}))

const { BrowserRecordingPlayer, createRecordingReader, formatPlayerTime, RECORDING_PAGE_FRAMES } = await import('./BrowserRecordingPlayer')

/** The recording's start, in unix ms. */
const START = 1_000_000

/**
 * A recording of `count` frames, one every `everyMs` from START, served the way
 * the Worker serves it: up to `limit` frames from `fromIndex`, but never more
 * than `pageCap` at once, as the 8 MiB cap shortens a page.
 */
function recordingSource(count: number, everyMs: number, pageCap = Number.POSITIVE_INFINITY) {
  const reads: Array<{ fromIndex: number, limit: number }> = []
  const read = vi.fn(async (fromIndex: number, limit: number): Promise<ReadBrowserRecordingResponse> => {
    reads.push({ fromIndex, limit })
    const end = Math.min(count, fromIndex + Math.min(limit, pageCap))
    const frames: Array<MessageInitShape<typeof BrowserRecordedFrameSchema>> = []
    for (let index = fromIndex; index < end; index++) {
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
    const frame = await createRecordingReader(read).frameAt(START)
    expect(frame?.index).toBe(0)
    expect(reads).toEqual([
      { fromIndex: 0, limit: RECORDING_PAGE_FRAMES },
    ])
  })

  it('pages forward 30 frames at a time to reach a later time', async () => {
    const { read, reads } = recordingSource(100, 100)
    const frame = await createRecordingReader(read).frameAt(START + 6_550)
    expect(frame?.index).toBe(65)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 30, limit: 30 },
      { fromIndex: 60, limit: 30 },
    ])
  })

  // The Worker stops a page before the response passes 8 MiB, so a page can
  // be shorter than asked; the next read starts where that page ended.
  it('follows next_index after a page shorter than asked', async () => {
    const { read, reads } = recordingSource(100, 100, 25)
    const frame = await createRecordingReader(read).frameAt(START + 4_000)
    expect(frame?.index).toBe(40)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 25, limit: 30 },
    ])
  })

  it('shows the last frame recorded at or before a time', async () => {
    const { read } = recordingSource(10, 1_000)
    const reader = createRecordingReader(read)
    expect((await reader.frameAt(START + 2_999))?.index).toBe(2)
    expect((await reader.frameAt(START + 3_000))?.index).toBe(3)
  })

  it('shows the first frame for a time before it, and the last one after the end', async () => {
    const { read } = recordingSource(10, 1_000)
    const reader = createRecordingReader(read)
    expect((await reader.frameAt(START - 500))?.index).toBe(0)
    expect((await reader.frameAt(START + 99_000))?.index).toBe(9)
  })

  it('shows nothing for a recording with no frame', async () => {
    const { read } = recordingSource(0, 1_000)
    expect(await createRecordingReader(read).frameAt(START)).toBeUndefined()
  })

  // The reader keeps the bytes of the pages near the playhead only, so a
  // seek back to the start reads its page again, from the same index.
  it('reads a page again after a seek back to it', async () => {
    const { read, reads } = recordingSource(150, 100)
    const reader = createRecordingReader(read)
    expect((await reader.frameAt(START + 14_000))?.index).toBe(140)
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
    const reader = createRecordingReader(read)
    expect((await reader.frameAt(START + 14_000))?.index).toBe(140)
    reads.length = 0

    expect((await reader.frameAt(START + 100))?.index).toBe(1)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 25 },
    ])
  })

  // Reads run one at a time, so two calls at once read each page once.
  it('reads each page once for two calls at once', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read)
    const frames = await Promise.all([
      reader.frameAt(START + 4_000),
      reader.frameAt(START + 4_000),
    ])
    expect(frames.map(frame => frame?.index)).toEqual([40, 40])
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 30, limit: 30 },
    ])
  })

  it('reads on after a read that failed', async () => {
    const { read, reads } = recordingSource(100, 100)
    const failing = vi.fn<typeof read>()
      .mockRejectedValueOnce(new Error('the Worker is offline'))
      .mockImplementation(read)
    const reader = createRecordingReader(failing)
    await expect(reader.frameAt(START)).rejects.toThrow('the Worker is offline')
    expect((await reader.frameAt(START))?.index).toBe(0)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
    ])
  })

  it('keeps the pages near the playhead, so a step to the next frame reads nothing', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read)
    await reader.frameAt(START + 3_500)
    reads.length = 0
    expect((await reader.frameAt(START + 2_900))?.index).toBe(29)
    expect(reads).toEqual([])
  })

  it('reads the next page ahead of playback in the last page read', async () => {
    const { read, reads } = recordingSource(100, 100)
    const reader = createRecordingReader(read)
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
    const reader = createRecordingReader(read)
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
    const reader = createRecordingReader(async (fromIndex, limit) => {
      if (failNext) {
        failNext = false
        reads.push({ fromIndex, limit })
        throw new Error('the Worker is offline')
      }
      return read(fromIndex, limit)
    })
    await reader.frameAt(START)
    failNext = true
    reader.prefetchAfter(0)
    await waitFor(() => expect(reads).toHaveLength(2))

    expect((await reader.frameAt(START + 3_500))?.index).toBe(35)
    expect(reads).toEqual([
      { fromIndex: 0, limit: 30 },
      { fromIndex: 30, limit: 30 },
      { fromIndex: 30, limit: 30 },
    ])
  })

  it('refuses a page that moves nothing forward after the first page', async () => {
    const { read } = recordingSource(100, 100)
    const reader = createRecordingReader(async (fromIndex, limit) => fromIndex === 0
      ? read(fromIndex, limit)
      : create(ReadBrowserRecordingResponseSchema, { frames: [], end: false, nextIndex: fromIndex }))
    await expect(reader.frameAt(START + 5_000)).rejects.toThrow('The Worker sent no frame from frame 30, before the end of the recording.')
  })

  it('refuses a page that moves nothing forward before the end', async () => {
    const read = vi.fn(async () => create(ReadBrowserRecordingResponseSchema, { frames: [], end: false, nextIndex: 0 }))
    await expect(createRecordingReader(read).frameAt(START)).rejects.toThrow('The Worker sent no frame from frame 0, before the end of the recording.')
    expect(read).toHaveBeenCalledOnce()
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
    bitmaps = []
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 640, 400))
    vi.stubGlobal('createImageBitmap', vi.fn(async () => {
      const bitmap = {
        width: 1280,
        height: 800,
        close: vi.fn(),
      }
      bitmaps.push(bitmap)
      return bitmap
    }))
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      clearRect: vi.fn(),
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D)
    const source = recordingSource(100, 100)
    rpc.readBrowserRecording.mockImplementation(async (_workerId: string, request: { fromIndex: number, limit: number }) =>
      source.read(request.fromIndex, request.limit))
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
    // A ratio of zero reads as one: the frame is 1280x800 CSS px, and shrinks
    // by half to fit the stage's height.
    [
      0,
      { width: 1000, height: 400 },
      [180, 0, 640, 400],
    ],
  ])('draws a frame centred in the stage, in device px, at a device pixel ratio of %d', async (ratio, canvasSize, placement) => {
    vi.stubGlobal('devicePixelRatio', ratio)
    vi.spyOn(HTMLDivElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 1000, 400))
    const context = {
      clearRect: vi.fn(),
      drawImage: vi.fn(),
    }
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as unknown as CanvasRenderingContext2D)
    renderPlayer()
    await advance(0)
    const canvas = player().querySelector('canvas')!
    expect({ width: canvas.width, height: canvas.height }).toEqual(canvasSize)
    expect(context.clearRect).toHaveBeenCalledWith(0, 0, canvasSize.width, canvasSize.height)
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
})
