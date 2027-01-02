import type { RecordedPictures } from './mediaRecordingReader'
import type { MediaRecordedStill } from '~/generated/proto/leapmux/v1/media_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { MediaRecordedStillSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { deferred, settle } from '~/test-support/async'
import {
  createCompanionDecodeReader,
  createMediaStillsReader,
  formatPlayerTime,
  MAX_KEPT_STILL_BYTES,
  RECORDING_PAGE_FRAMES,
  stillIndexForOffsetMs,
} from './mediaRecordingReader'

function recordedStill(index: number, offsetMs: number, image: Uint8Array<ArrayBuffer> = new Uint8Array([index])): MediaRecordedStill {
  return create(MediaRecordedStillSchema, { index, offsetMs: BigInt(offsetMs), mediaType: 'image/jpeg', image })
}

/** The result of `promise`, or 'pending' when it did not settle after all queued work. */
async function settledValue<T>(promise: Promise<T>): Promise<T | 'pending'> {
  return Promise.race([promise, settle().then(() => 'pending' as const)])
}

describe('formatPlayerTime', () => {
  it('states minutes and seconds, and hours from one hour on', () => {
    expect(formatPlayerTime(0)).toBe('00:00')
    expect(formatPlayerTime(42_999)).toBe('00:42')
    expect(formatPlayerTime(3_599_999)).toBe('59:59')
    expect(formatPlayerTime(3_600_000)).toBe('1:00:00')
    expect(formatPlayerTime(3_723_000)).toBe('1:02:03')
  })

  it('states no negative time', () => {
    expect(formatPlayerTime(-10)).toBe('00:00')
  })
})

describe('stillIndexForOffsetMs', () => {
  it('finds the last still at or before an offset', () => {
    const offsets = [0n, 1000n, 2500n, 5000n]
    expect(stillIndexForOffsetMs(offsets, 0)).toBe(0)
    expect(stillIndexForOffsetMs(offsets, 999)).toBe(0)
    expect(stillIndexForOffsetMs(offsets, 1000)).toBe(1)
    expect(stillIndexForOffsetMs(offsets, 4999)).toBe(2)
    expect(stillIndexForOffsetMs(offsets, 99_000)).toBe(3)
  })

  it('finds the first still for an offset before it, and none in an empty recording', () => {
    expect(stillIndexForOffsetMs([15_000n, 17_000n], 0)).toBe(0)
    expect(stillIndexForOffsetMs([], 500)).toBeUndefined()
  })
})

describe('createMediaStillsReader', () => {
  /**
   * A recording of `count` stills, one every 100 ms, served the way the Worker
   * serves it: up to `limit` stills, but never more than `pageCap` at once, as
   * the limit of 8 MiB shortens a page.
   */
  function stillsSource(count: number, options: { pageCap?: number, image?: Uint8Array<ArrayBuffer> } = {}) {
    const offsetsMs = Array.from({ length: count }, (_, index) => BigInt(index * 100))
    const read = vi.fn(async (from: number, limit: number): Promise<RecordedPictures> => {
      const end = Math.min(count, from + limit, from + (options.pageCap ?? Number.POSITIVE_INFINITY))
      const stills: MediaRecordedStill[] = []
      for (let index = from; index < end; index++)
        stills.push(recordedStill(index, index * 100, options.image))
      return { stills, stillsEnd: end >= count, nextOffsetMs: 0n }
    })
    return { offsetsMs, read }
  }

  it('reads the first page for the start', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read)
    expect((await reader.frameAt(0))?.index).toBe(0)
    expect(read.mock.calls).toEqual([[0, RECORDING_PAGE_FRAMES]])
  })

  it('shows the last frame at or before an offset, and the last frame after the end', async () => {
    const { offsetsMs, read } = stillsSource(10)
    const reader = createMediaStillsReader(offsetsMs, read)
    expect((await reader.frameAt(299))?.index).toBe(2)
    expect((await reader.frameAt(300))?.index).toBe(3)
    expect((await reader.frameAt(99_000))?.index).toBe(9)
  })

  it('shows nothing, and reads nothing, for a recording with no frame', async () => {
    const { offsetsMs, read } = stillsSource(0)
    const reader = createMediaStillsReader(offsetsMs, read)
    expect(await reader.frameAt(0)).toBeUndefined()
    reader.readAhead()
    await settle()
    expect(read).not.toHaveBeenCalled()
  })

  it('shows the stills that the caller has without a read', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read, [recordedStill(0, 0)])
    expect((await reader.frameAt(50))?.index).toBe(0)
    expect(read).not.toHaveBeenCalled()
    reader.readAhead()
    await settle()
    expect(read.mock.calls).toEqual([[1, RECORDING_PAGE_FRAMES]])
  })

  it('reads one page from the wanted frame for a seek, also when the pages are short', async () => {
    const { offsetsMs, read } = stillsSource(100, { pageCap: 16 })
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    read.mockClear()
    expect((await reader.frameAt(2_950))?.index).toBe(29)
    expect(read.mock.calls).toEqual([[29, RECORDING_PAGE_FRAMES]])
  })

  it('reads only the missing frames before a page that it keeps', async () => {
    const { offsetsMs, read } = stillsSource(150)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(12_000)
    read.mockClear()
    expect((await reader.frameAt(11_000))?.index).toBe(110)
    expect((await reader.frameAt(11_900))?.index).toBe(119)
    expect((await reader.frameAt(12_500))?.index).toBe(125)
    expect(read.mock.calls).toEqual([[110, 10]])
  })

  it('reads one page ahead of playback, and not two', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    reader.readAhead()
    reader.readAhead()
    await settle()
    reader.readAhead()
    await settle()
    expect(read.mock.calls).toEqual([[0, 30], [30, 30]])

    await reader.frameAt(3_000)
    reader.readAhead()
    await settle()
    expect(read.mock.calls.slice(2)).toEqual([[60, 30]])
  })

  it('continues a short page from the frame where it ended', async () => {
    const { offsetsMs, read } = stillsSource(100, { pageCap: 25 })
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    reader.readAhead()
    await settle()
    expect(read.mock.calls).toEqual([[0, 30], [25, 30]])
    expect((await reader.frameAt(4_000))?.index).toBe(40)
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('reads nothing ahead of the end of a recording', async () => {
    const { offsetsMs, read } = stillsSource(10)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(900)
    read.mockClear()
    reader.readAhead()
    await settle()
    expect(read).not.toHaveBeenCalled()
  })

  it('shows a frame in memory while a read ahead is pending', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    read.mockReturnValueOnce(deferred<RecordedPictures>().promise)
    reader.readAhead()
    expect(await settledValue(reader.frameAt(100))).toMatchObject({ index: 1 })
  })

  it('waits for the pending read ahead that holds the wanted frame, and reads it once', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    const following = deferred<RecordedPictures>()
    read.mockReturnValueOnce(following.promise)
    reader.readAhead()
    const wanted = reader.frameAt(3_100)
    expect(await settledValue(wanted)).toBe('pending')
    following.resolve({ stills: [recordedStill(30, 3_000), recordedStill(31, 3_100)], stillsEnd: false, nextOffsetMs: 0n })
    expect((await wanted)?.index).toBe(31)
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('reads the wanted frame when the pending read ahead ends before it', async () => {
    const { offsetsMs, read } = stillsSource(100, { pageCap: 16 })
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    reader.readAhead()
    expect((await reader.frameAt(4_000))?.index).toBe(40)
    expect(read.mock.calls).toEqual([[0, 30], [16, 30], [40, 30]])
  })

  it('does not wait for a pending read ahead after a seek to another place', async () => {
    const { offsetsMs, read } = stillsSource(200)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    read.mockReturnValueOnce(deferred<RecordedPictures>().promise)
    reader.readAhead()
    expect(await settledValue(reader.frameAt(15_000))).toMatchObject({ index: 150 })
  })

  it('does not repeat a read ahead that failed, and reads its frames when the playhead gets there', async () => {
    const { offsetsMs, read } = stillsSource(100)
    const reader = createMediaStillsReader(offsetsMs, read)
    await reader.frameAt(0)
    read.mockRejectedValueOnce(new Error('the Worker is offline'))
    for (let step = 0; step < 5; step++) {
      reader.readAhead()
      await settle()
    }
    expect(read).toHaveBeenCalledTimes(2)
    expect((await reader.frameAt(3_000))?.index).toBe(30)
    reader.readAhead()
    await settle()
    expect(read.mock.calls).toEqual([[0, 30], [30, 30], [30, 30], [60, 30]])
  })

  it('reads on after a read that failed', async () => {
    const { offsetsMs, read } = stillsSource(100)
    read.mockRejectedValueOnce(new Error('the Worker is offline'))
    const reader = createMediaStillsReader(offsetsMs, read)
    await expect(reader.frameAt(0)).rejects.toThrow('the Worker is offline')
    expect((await reader.frameAt(0))?.index).toBe(0)
  })

  it.each([
    ['no frame', []],
    ['only other frames', [recordedStill(51, 5_100)]],
  ])('refuses a page that holds %s, and reads the frame again the next time', async (_case, stills) => {
    const { offsetsMs, read } = stillsSource(100)
    read.mockResolvedValueOnce({ stills, stillsEnd: false, nextOffsetMs: 0n })
    const reader = createMediaStillsReader(offsetsMs, read)
    await expect(reader.frameAt(5_000)).rejects.toThrow('The Worker sent no frame from frame 50, before the end of the recording.')
    expect((await reader.frameAt(5_000))?.index).toBe(50)
  })

  // Frames of 512 KiB: a response holds 16 of them, and the reader keeps 48.
  describe('for large frames', () => {
    const image = new Uint8Array(512 << 10)
    const keptFrames = MAX_KEPT_STILL_BYTES / image.byteLength

    it('drops the frames far behind the playhead, and reads them again after a seek back', async () => {
      const { offsetsMs, read } = stillsSource(300, { pageCap: 16, image })
      const reader = createMediaStillsReader(offsetsMs, read)
      for (let index = 0; index < 200; index++) {
        expect((await reader.frameAt(index * 100))?.index).toBe(index)
        reader.readAhead()
        await settle()
      }
      const played = read.mock.calls.map(([from]) => from)
      expect(new Set(played).size, 'playback reads no frame twice').toBe(played.length)

      read.mockClear()
      await reader.frameAt(19_900 - 10 * 100)
      expect(read, 'a short step back reads nothing').not.toHaveBeenCalled()
      expect((await reader.frameAt((199 - keptFrames) * 100))?.index).toBe(199 - keptFrames)
      expect((await reader.frameAt(0))?.index).toBe(0)
      expect(read).toHaveBeenCalledTimes(2)
    })

    it('keeps the frame at the playhead when it drops the frames ahead of it', async () => {
      const { offsetsMs, read } = stillsSource(300, { pageCap: 16, image })
      const reader = createMediaStillsReader(offsetsMs, read)
      for (const index of [250, 200, 150, 100])
        expect((await reader.frameAt(index * 100))?.index).toBe(index)
      read.mockClear()
      expect((await reader.frameAt(10_000))?.index).toBe(100)
      expect((await reader.frameAt(15_000))?.index).toBe(150)
      expect(read).not.toHaveBeenCalled()
      expect((await reader.frameAt(26_500))?.index).toBe(265)
      expect(read, 'the reader dropped the frames farthest ahead').toHaveBeenCalledOnce()
    })
  })
})

describe('createCompanionDecodeReader', () => {
  /**
   * A video with frames at `samplesMs`, served the way the Worker serves it: a
   * page starts at the last frame at or before the offset, and `nextOffsetMs`
   * is the time of the first frame after the page.
   */
  function decodedSource(samplesMs: readonly number[], pageCap = RECORDING_PAGE_FRAMES) {
    return vi.fn(async (fromOffsetMs: number, _targetFps: number): Promise<RecordedPictures> => {
      const start = Math.max(0, samplesMs.findLastIndex(at => at <= fromOffsetMs))
      const page = samplesMs.slice(start, start + pageCap)
      const next = samplesMs[start + pageCap]
      return {
        stills: page.map((at, index) => recordedStill(index, at)),
        stillsEnd: next === undefined,
        nextOffsetMs: BigInt(next ?? 0),
      }
    })
  }

  const offsetOf = (still: MediaRecordedStill | undefined) => still && Number(still.offsetMs)

  it('shows the frames of one page without another read', async () => {
    const read = decodedSource([0, 500, 1000, 1500], 2)
    const reader = createCompanionDecodeReader(read, 15)
    expect(offsetOf(await reader.frameAt(0))).toBe(0)
    expect(offsetOf(await reader.frameAt(499))).toBe(0)
    expect(offsetOf(await reader.frameAt(500.7))).toBe(500)
    expect(offsetOf(await reader.frameAt(999))).toBe(500)
    expect(read.mock.calls).toEqual([[0, 15]])
  })

  it('shows the last frame before a static period, and keeps it to the end of the recording', async () => {
    const read = decodedSource([0, 1914, 10_000, 10_066])
    const reader = createCompanionDecodeReader(read)
    expect(offsetOf(await reader.frameAt(5000))).toBe(1914)
    expect(offsetOf(await reader.frameAt(2050))).toBe(1914)
    expect(offsetOf(await reader.frameAt(40_000))).toBe(10_066)
    expect(read).toHaveBeenCalledOnce()
    expect(offsetOf(await createCompanionDecodeReader(read).frameAt(40_000))).toBe(10_066)
  })

  it('shows the first frame for an offset before it', async () => {
    const read = decodedSource([15_000, 16_000])
    const reader = createCompanionDecodeReader(read)
    expect(offsetOf(await reader.frameAt(0))).toBe(15_000)
    expect(offsetOf(await reader.frameAt(9000))).toBe(15_000)
    expect(read).toHaveBeenCalledOnce()
  })

  it('shows the frame at a seek also when a short page follows the present one', async () => {
    const read = decodedSource([0, 100, 200, 300, 400, 500, 600], 2)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    expect(offsetOf(await reader.frameAt(550))).toBe(500)
  })

  it('shows nothing for a video with no frame', async () => {
    const read = decodedSource([])
    const reader = createCompanionDecodeReader(read)
    expect(await reader.frameAt(0)).toBeUndefined()
    reader.readAhead()
    await settle()
    expect(read).toHaveBeenCalledOnce()
  })

  it('reads the next page ahead of playback once, and moves on to it', async () => {
    const read = decodedSource([0, 500, 1000, 1500, 2000, 2500], 2)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    reader.readAhead()
    reader.readAhead()
    await settle()
    reader.readAhead()
    await settle()
    expect(read.mock.calls.map(([from]) => from)).toEqual([0, 1000])
    expect(offsetOf(await reader.frameAt(1200))).toBe(1000)
    reader.readAhead()
    await settle()
    expect(read.mock.calls.map(([from]) => from)).toEqual([0, 1000, 2000])
  })

  it('shows a frame in memory while a read ahead is pending', async () => {
    const read = decodedSource([0, 500, 1000, 1500], 2)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    read.mockReturnValueOnce(deferred<RecordedPictures>().promise)
    reader.readAhead()
    expect(await settledValue(reader.frameAt(600))).toMatchObject({ offsetMs: 500n })
  })

  it('waits for the pending read ahead that holds the wanted frame', async () => {
    const read = decodedSource([0, 500, 1000, 1500], 2)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    reader.readAhead()
    expect(offsetOf(await reader.frameAt(1600))).toBe(1500)
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('drops a read ahead that arrives after a seek', async () => {
    const samples = Array.from({ length: 100 }, (_, index) => index * 100)
    const read = decodedSource(samples, 5)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    const late = deferred<RecordedPictures>()
    read.mockReturnValueOnce(late.promise)
    reader.readAhead()
    expect(offsetOf(await reader.frameAt(8000))).toBe(8000)
    late.resolve({ stills: [recordedStill(0, 500)], stillsEnd: false, nextOffsetMs: 600n })
    await settle()
    reader.readAhead()
    await settle()
    expect(read.mock.calls.at(-1)?.[0]).toBe(8500)
    expect(offsetOf(await reader.frameAt(8600))).toBe(8600)
  })

  it('keeps the last frame when the read ahead of a full last page finds no frame', async () => {
    const read = vi.fn(async (fromOffsetMs: number): Promise<RecordedPictures> => fromOffsetMs > 500
      ? { stills: [], stillsEnd: true, nextOffsetMs: 0n }
      : { stills: [recordedStill(0, 0), recordedStill(1, 500)], stillsEnd: false, nextOffsetMs: 501n })
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    reader.readAhead()
    expect(offsetOf(await reader.frameAt(700))).toBe(500)
    expect(offsetOf(await reader.frameAt(60_000))).toBe(500)
    reader.readAhead()
    await settle()
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('does not repeat a read ahead that failed, and reads its frames when the playhead gets there', async () => {
    const read = decodedSource([0, 500, 1000, 1500], 2)
    const reader = createCompanionDecodeReader(read)
    await reader.frameAt(0)
    read.mockRejectedValueOnce(new Error('the companion is offline'))
    for (let step = 0; step < 5; step++) {
      reader.readAhead()
      await settle()
    }
    expect(read).toHaveBeenCalledTimes(2)
    expect(offsetOf(await reader.frameAt(1000))).toBe(1000)
  })

  it('refuses an empty page before the end, and reads on the next time', async () => {
    const read = decodedSource([0, 500])
    read.mockResolvedValueOnce({ stills: [], stillsEnd: false, nextOffsetMs: 0n })
    const reader = createCompanionDecodeReader(read)
    await expect(reader.frameAt(65_000)).rejects.toThrow('The Worker sent no frame from 01:05, before the end of the recording.')
    expect(offsetOf(await reader.frameAt(65_000))).toBe(500)
  })
})
