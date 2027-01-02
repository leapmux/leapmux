import type { MessageInitShape } from '@bufbuild/protobuf'
import type { MediaRecordedStill, MediaRecordingPage, MediaRecordingReadSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { largestIndexWhere } from '~/lib/binarySearch'
import { createLogger } from '~/lib/logger'

const log = createLogger('mediaRecordingReader')

/** How many stills or decoded frames one request asks for. */
export const RECORDING_PAGE_FRAMES = 30

/** The paced frame rate of the pictures that the companion decodes. */
export const DEFAULT_DECODE_FALLBACK_FPS = 15

/** The most image bytes that the Worker sends in one response. */
const MAX_PAGE_BYTES = 8 << 20

/**
 * The most image bytes that the stills reader keeps, however long the
 * recording is. The frame at the playhead and the frames that the reader reads
 * ahead of it need at most two pages, so an eviction never removes them.
 */
export const MAX_KEPT_STILL_BYTES = 3 * MAX_PAGE_BYTES

/** One read of a recording: its bytes, its stills, or the pictures that the companion decodes. */
export type RecordingRead = MessageInitShape<typeof MediaRecordingReadSchema>

/** The part of a page that holds its pictures. */
export type RecordedPictures = Pick<MediaRecordingPage, 'stills' | 'stillsEnd' | 'nextOffsetMs'>

/** How many video bytes one request asks for. */
const VIDEO_CHUNK_BYTES = 1 << 20

/**
 * How many requests for video bytes run at a time, so that a slow round trip
 * does not leave the link idle. The replies share one channel with every other
 * call to the Worker, and each call has a deadline. Larger chunks or more
 * requests make those calls time out on a slow link.
 */
const VIDEO_READS_IN_FLIGHT = 3

export interface RecordingVideoOptions {
  recordingId: string
  readRecording: (read: RecordingRead) => Promise<MediaRecordingPage>
  onProgress: (percent: number) => void
  /** Nobody needs the video any more. */
  cancelled: () => boolean
}

/** Read the whole video file. Undefined when the recording holds no video, or after nobody needs it. */
export async function loadRecordingVideo({ recordingId, readRecording, onProgress, cancelled }: RecordingVideoOptions): Promise<Blob | undefined> {
  const readChunk = async (byteOffset: number) => {
    const { mp4Bytes, videoBytes } = await readRecording({
      recordingId,
      range: { case: 'video', value: { byteOffset: BigInt(byteOffset), maxBytes: VIDEO_CHUNK_BYTES } },
    })
    return { bytes: mp4Bytes, total: Number(videoBytes) }
  }
  const first = await readChunk(0)
  const { total } = first
  if (cancelled() || total === 0)
    return undefined

  const parts: Uint8Array[] = []
  const chunkCount = Math.ceil(total / VIDEO_CHUNK_BYTES)
  let received = 0
  let failed = false
  const keepChunk = (index: number, bytes: Uint8Array) => {
    parts[index] = bytes
    received += bytes.byteLength
    // The other reads can end after one failed, when nobody waits for the progress.
    if (!failed)
      onProgress(Math.floor(received / total * 100))
  }
  keepChunk(0, first.bytes)
  let nextChunk = 1
  const takeChunk = () => failed || cancelled() || nextChunk >= chunkCount
    ? undefined
    : nextChunk++
  const readChunks = async () => {
    for (let index = takeChunk(); index !== undefined; index = takeChunk())
      keepChunk(index, (await readChunk(index * VIDEO_CHUNK_BYTES)).bytes)
  }
  try {
    await Promise.all(Array.from({ length: VIDEO_READS_IN_FLIGHT }, readChunks))
  }
  catch (err) {
    failed = true
    throw err
  }
  if (cancelled())
    return undefined
  if (received !== total)
    throw new Error(`The Worker sent ${received} of the ${total} bytes of the video.`)
  return new Blob(parts as BlobPart[], { type: 'video/mp4' })
}

/** A playback time as `mm:ss`, or `h:mm:ss` from one hour on. */
export function formatPlayerTime(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000))
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor(total / 60) % 60
  const seconds = total % 60
  const mmss = `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
  return hours > 0
    ? `${hours}:${mmss}`
    : mmss
}

/**
 * Map a playhead offset in ms to the latest indexed still/frame at or before
 * `offsetMs` in O(log N) time using `stillOffsetsMs`. Returns `undefined` when
 * `stillOffsetsMs` is empty.
 */
export function stillIndexForOffsetMs(
  stillOffsetsMs: readonly (bigint | number)[],
  offsetMs: number,
): number | undefined {
  if (stillOffsetsMs.length === 0)
    return undefined
  return largestIndexWhere(stillOffsetsMs.length, mid => Number(stillOffsetsMs[mid]!) <= offsetMs)
}

/** The frames of one recording, for a playhead that plays or seeks. */
export interface RecordingFrameReader {
  /**
   * Move the playhead to `offsetMs`, and return the frame that shows there: the
   * last one at or before it, or the first one for a time before every frame.
   * Undefined for a recording with no frame.
   */
  frameAt: (offsetMs: number) => Promise<MediaRecordedStill | undefined>
  /** Start to read the frames that follow the playhead, so that playback finds them in memory. */
  readAhead: () => void
}

/**
 * Run at most one read ahead of the playhead at a time. It never delays a frame
 * that is in memory. A read that failed does not start again at each step of
 * the playhead: the playhead reads those frames when it gets there.
 */
function createReadAhead() {
  let pending: { from: number, to: number, done: Promise<void> } | undefined
  let failedFrom: number | undefined
  return {
    /** Read the positions from `from` up to `to`, unless a read is pending or this one failed before. */
    start: (from: number, to: number, read: () => Promise<void>) => {
      if (pending || from === failedFrom)
        return
      const done = read()
        .then(() => {
          failedFrom = undefined
        })
        .catch((err: unknown) => {
          failedFrom = from
          log.debug('a read ahead of the playhead failed; the playhead reads these frames when it gets there', { from, err })
        })
        .finally(() => {
          pending = undefined
        })
      pending = { from, to, done }
    },
    /** The end of the pending read when that read covers `position`. It never rejects. */
    covering: (position: number): Promise<void> | undefined =>
      pending && position >= pending.from && position < pending.to
        ? pending.done
        : undefined,
  }
}

/**
 * Reader for the stills of a recording: every frame of an `MJPEG` recording, or
 * the indexed keyframes of an `FMP4` one.
 *
 * `offsetsMs` holds the time of each still, so a seek reads from the wanted
 * still. The reader keeps the stills by their index and limits their bytes to
 * `MAX_KEPT_STILL_BYTES`. `firstStills` are stills that the caller has already.
 */
export function createMediaStillsReader(
  offsetsMs: readonly (bigint | number)[],
  readStills: (fromIndex: number, limit: number) => Promise<RecordedPictures>,
  firstStills: readonly MediaRecordedStill[] = [],
): RecordingFrameReader {
  const kept = new Map<number, MediaRecordedStill>()
  let keptBytes = 0
  let playhead = 0
  const ahead = createReadAhead()

  /** Drop the stills behind the playhead first, and then the ones farthest ahead of it. */
  const evict = () => {
    if (keptBytes <= MAX_KEPT_STILL_BYTES)
      return
    const indexes = [...kept.keys()].sort((a, b) => a - b)
    const behind = indexes.filter(index => index < playhead)
    const farthestAhead = indexes.filter(index => index > playhead).reverse()
    for (const index of [...behind, ...farthestAhead]) {
      keptBytes -= kept.get(index)!.image.byteLength
      kept.delete(index)
      if (keptBytes <= MAX_KEPT_STILL_BYTES)
        return
    }
  }

  const keep = (stills: readonly MediaRecordedStill[]) => {
    for (const still of stills) {
      if (kept.has(still.index))
        continue
      kept.set(still.index, still)
      keptBytes += still.image.byteLength
    }
    evict()
  }

  /** How many stills from the missing one at `from` one request can read before it reaches a kept one. */
  const missingFrom = (from: number): number => {
    let count = 1
    while (count < RECORDING_PAGE_FRAMES && !kept.has(from + count))
      count++
    return count
  }

  /** Read the still at `from`, and up to `limit - 1` stills after it. */
  const read = async (from: number, limit: number): Promise<MediaRecordedStill> => {
    const { stills } = await readStills(from, limit)
    const wanted = stills.find(still => still.index === from)
    if (!wanted)
      throw new Error(`The Worker sent no frame from frame ${from}, before the end of the recording.`)
    keep(stills)
    return wanted
  }

  const frameAt = async (offsetMs: number) => {
    const index = stillIndexForOffsetMs(offsetsMs, offsetMs)
    if (index === undefined)
      return undefined
    playhead = index
    // A page can end before the wanted still, because the Worker limits its bytes.
    if (!kept.has(index))
      await ahead.covering(index)
    return kept.get(index) ?? read(index, missingFrom(index))
  }

  const readAhead = () => {
    let from = playhead
    let bytes = 0
    for (let still = kept.get(from); still; still = kept.get(++from)) {
      bytes += still.image.byteLength
      if (from - playhead >= RECORDING_PAGE_FRAMES || bytes > MAX_PAGE_BYTES)
        return
    }
    if (from >= offsetsMs.length)
      return
    const limit = missingFrom(from)
    ahead.start(from, from + limit, async () => {
      await read(from, limit)
    })
  }

  keep(firstStills)
  return { frameAt, readAhead }
}

/** One response of decoded frames. It shows every time from `fromMs` up to `nextMs`. */
interface DecodedPage {
  fromMs: number
  /** The time of the first frame after this page, or Infinity for the last page. */
  nextMs: number
  /** Empty only when no frame follows `fromMs`. */
  frames: readonly MediaRecordedStill[]
}

/**
 * Reader for an `FMP4` recording that the companion decodes, for a runtime whose
 * `<video>` cannot (such as the Linux AppImage).
 *
 * The Worker starts a page at the last frame at or before `fromOffsetMs`, so a
 * page that starts inside a static period begins with the frame that shows
 * there. The reader keeps the page at the playhead and the page after it.
 */
export function createCompanionDecodeReader(
  readDecoded: (fromOffsetMs: number, targetFps: number) => Promise<RecordedPictures>,
  targetFps = DEFAULT_DECODE_FALLBACK_FPS,
): RecordingFrameReader {
  /** How long a full page plays when the picture changes all the time. */
  const pageSpanMs = RECORDING_PAGE_FRAMES * 1000 / targetFps
  let page: DecodedPage | undefined
  let following: DecodedPage | undefined
  const ahead = createReadAhead()

  const read = async (fromMs: number): Promise<DecodedPage> => {
    const result = await readDecoded(fromMs, targetFps)
    const first = result.stills[0]
    if (!first && !result.stillsEnd)
      throw new Error(`The Worker sent no frame from ${formatPlayerTime(fromMs)}, before the end of the recording.`)
    return {
      fromMs: first
        ? Math.min(fromMs, Number(first.offsetMs))
        : fromMs,
      nextMs: result.stillsEnd
        ? Number.POSITIVE_INFINITY
        : Number(result.nextOffsetMs),
      frames: result.stills,
    }
  }

  const frameIn = (from: DecodedPage | undefined, offsetMs: number): MediaRecordedStill | undefined => {
    if (!from || offsetMs < from.fromMs || offsetMs >= from.nextMs)
      return undefined
    return from.frames[largestIndexWhere(from.frames.length, i => Number(from.frames[i]!.offsetMs) <= offsetMs)]
  }

  /** The frame at `offsetMs` from the kept pages. It moves on to the following page when that one holds the frame. */
  const keptFrameAt = (offsetMs: number): MediaRecordedStill | undefined => {
    const next = frameIn(following, offsetMs)
    if (!next)
      return frameIn(page, offsetMs)
    page = following
    following = undefined
    return next
  }

  const frameAt = async (offsetMs: number) => {
    const fromMs = Math.max(0, Math.floor(offsetMs))
    let frame = keptFrameAt(fromMs)
    if (frame)
      return frame
    await ahead.covering(fromMs)
    frame = keptFrameAt(fromMs)
    if (frame)
      return frame
    page = await read(fromMs)
    following = undefined
    return frameIn(page, fromMs)
  }

  const readAhead = () => {
    const current = page
    if (!current || following || current.nextMs === Number.POSITIVE_INFINITY)
      return
    const cursor = current.nextMs
    ahead.start(cursor, cursor + pageSpanMs, async () => {
      const next = await read(cursor)
      if (page !== current)
        return
      if (next.frames.length > 0)
        following = next
      else
        current.nextMs = Number.POSITIVE_INFINITY
    })
  }

  return { frameAt, readAhead }
}
