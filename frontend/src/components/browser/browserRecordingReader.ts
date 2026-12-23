import type { BrowserRecordedFrame, ReadBrowserRecordingResponse } from '~/generated/proto/leapmux/v1/browser_pb'
import { largestIndexWhere } from '~/lib/binarySearch'
import { createLogger } from '~/lib/logger'

const log = createLogger('browserRecordingReader')

/** How many frames one `ReadBrowserRecording` asks for. */
export const RECORDING_PAGE_FRAMES = 30

/**
 * How far from the playhead's page the reader keeps frames: that page and
 * one on each side. A page holds at most 8 MiB, so the reader holds at most
 * three pages of bytes, however long the recording is.
 */
const KEPT_PAGE_DISTANCE = 1

/** Reads up to `limit` frames of a recording from `fromIndex`, or seeks directly when `fromTimeUnixMs` is given. */
export type RecordingPageRead = (fromIndex: number, limit: number, fromTimeUnixMs?: number) => Promise<ReadBrowserRecordingResponse>

/** One read of a recording: the frames from `from` up to `next`. */
interface RecordingPage {
  from: number
  next: number
  end: boolean
  /** Recorded timestamp (unix ms) for each frame in `[from, next)`. */
  times: number[]
  /** Highest sought timestamp proved to resolve inside this page by a Worker `fromTimeUnixMs` seek. */
  coveredUntil: number
  /** The page's frames; undefined after the reader dropped them to save memory. */
  frames: BrowserRecordedFrame[] | undefined
}

export interface RecordingReader {
  /**
   * The frame that shows at `timeUnixMs`: the last frame recorded at or
   * before it, or the first frame for a time before every frame. Undefined
   * for a recording with no frame.
   */
  frameAt: (timeUnixMs: number) => Promise<BrowserRecordedFrame | undefined>
  /**
   * Read the next page now when the frame at `index` sits in a page whose
   * following page is not yet loaded, so playback finds it there.
   */
  prefetchAfter: (index: number) => void
}

/**
 * The frames of one recording, read in pages through `read`.
 *
 * A recording stores a frame only when the picture changed. Cached pages stay
 * sorted and pairwise disjoint; forward or backward jumps into an uncached
 * region seek directly via `fromTimeUnixMs` in a single Worker RPC instead of
 * streaming discarded intermediate pages, while sequential playback prefetches
 * adjacent pages by `fromIndex`. Only the bytes of pages near the playhead are
 * retained (`KEPT_PAGE_DISTANCE`); revisiting a dropped page reloads it by
 * index. Reads run one at a time.
 */
export function createRecordingReader(read: RecordingPageRead, startUnixMs?: number): RecordingReader {
  const pages: RecordingPage[] = []
  let emptyRecording = false
  let chain: Promise<unknown> = Promise.resolve()
  let lastKeptCenter = -1

  const serial = <T>(op: () => Promise<T>): Promise<T> => {
    const result = chain.then(op)
    chain = result.catch(() => {})
    return result
  }

  /** Keep the bytes of the pages near `center` only. */
  const keepAround = (center: number) => {
    if (center === lastKeptCenter)
      return
    lastKeptCenter = center
    pages.forEach((page, i) => {
      if (Math.abs(i - center) > KEPT_PAGE_DISTANCE)
        page.frames = undefined
    })
  }

  const pageIndexOf = (frameIndex: number) => pages.findIndex(page => frameIndex >= page.from && frameIndex < page.next)

  /**
   * Insert a newly fetched page into `pages` while keeping `pages` sorted by
   * `from` and pairwise disjoint (trimming any partially overlapped existing
   * page so every frame belongs to at most one page).
   */
  const insertPage = (incoming: RecordingPage): number => {
    lastKeptCenter = -1
    const last = pages.at(-1)
    if (!last || last.next <= incoming.from) {
      pages.push(incoming)
      return pages.length - 1
    }
    const nextPages: RecordingPage[] = []
    let inserted = false
    let insertedIndex = -1
    for (const existing of pages) {
      if (existing.next <= incoming.from) {
        nextPages.push(existing)
        continue
      }
      if (existing.from >= incoming.next) {
        if (!inserted) {
          insertedIndex = nextPages.length
          nextPages.push(incoming)
          inserted = true
        }
        nextPages.push(existing)
        continue
      }
      // Trim any portion of `existing` that strictly precedes `incoming`.
      if (existing.from < incoming.from) {
        const keep = incoming.from - existing.from
        nextPages.push({
          from: existing.from,
          next: incoming.from,
          end: false,
          times: existing.times.slice(0, keep),
          coveredUntil: Number.NEGATIVE_INFINITY,
          frames: existing.frames?.slice(0, keep),
        })
      }
      if (!inserted) {
        insertedIndex = nextPages.length
        nextPages.push(incoming)
        inserted = true
      }
      // Trim any portion of `existing` that strictly follows `incoming`.
      if (existing.next > incoming.next) {
        const drop = incoming.next - existing.from
        nextPages.push({
          from: incoming.next,
          next: existing.next,
          end: existing.end,
          times: existing.times.slice(drop),
          coveredUntil: existing.coveredUntil,
          frames: existing.frames?.slice(drop),
        })
      }
    }
    if (!inserted) {
      insertedIndex = nextPages.length
      nextPages.push(incoming)
    }
    pages.splice(0, pages.length, ...nextPages)
    return insertedIndex
  }

  /** Find the cached page that provably covers `timeUnixMs`, or -1 when uncached. */
  const findCoveringPage = (timeUnixMs: number): number => {
    for (let i = 0; i < pages.length; i++) {
      const page = pages[i]!
      if (page.times.length === 0)
        continue
      const firstTime = page.times[0]!
      const lastTime = page.times.at(-1)!
      if (timeUnixMs < firstTime && page.from > 0)
        return -1
      if (timeUnixMs < lastTime || page.end || timeUnixMs <= page.coveredUntil)
        return i
      const next = pages[i + 1]
      if (next && next.from === page.next && next.times.length > 0 && timeUnixMs < next.times[0]!)
        return i
    }
    return -1
  }

  /** Pick the frame index inside `page` that shows at `timeUnixMs`. */
  const frameIndexInPage = (page: RecordingPage, timeUnixMs: number): number =>
    page.from + largestIndexWhere(page.times.length, mid => page.times[mid]! <= timeUnixMs)

  /** Read a page either by index (`fromTimeUnixMs === undefined`) or by timestamp seek. */
  const readPage = async (fromIndex: number, limit: number, fromTimeUnixMs?: number): Promise<number> => {
    const response = await read(fromIndex, limit, fromTimeUnixMs)
    if (response.frames.length === 0) {
      if (response.end) {
        if (fromIndex === 0)
          emptyRecording = true
        return -1
      }
      if (response.nextIndex <= fromIndex)
        throw new Error(`The Worker sent no frame from frame ${fromIndex}, before the end of the recording.`)
      return -1
    }
    const pageFrom = response.frames[0]!.index
    const pageNext = response.end
      ? pageFrom + response.frames.length
      : response.nextIndex
    if (!response.end && pageNext <= pageFrom)
      throw new Error(`The Worker sent no frame from frame ${pageFrom}, before the end of the recording.`)
    const pageTimes = response.frames.map(frame => Number(frame.timeUnixMs))
    const lastTime = pageTimes.at(-1)!
    const incoming: RecordingPage = {
      from: pageFrom,
      next: pageNext,
      end: response.end,
      times: pageTimes,
      coveredUntil: fromTimeUnixMs !== undefined && fromTimeUnixMs >= lastTime
        ? fromTimeUnixMs
        : Number.NEGATIVE_INFINITY,
      frames: response.frames,
    }
    return insertPage(incoming)
  }

  const frameAt = (timeUnixMs: number) => serial(async () => {
    if (emptyRecording)
      return undefined
    let pageIndex = findCoveringPage(timeUnixMs)
    if (pageIndex < 0) {
      const seekAtStart = pages.length === 0 && (timeUnixMs <= 0 || (startUnixMs !== undefined && timeUnixMs <= startUnixMs))
      if (seekAtStart || timeUnixMs <= 0)
        pageIndex = await readPage(0, RECORDING_PAGE_FRAMES)
      else
        pageIndex = await readPage(0, RECORDING_PAGE_FRAMES, Math.floor(timeUnixMs))
      if (pageIndex < 0)
        return undefined
      // If a non-seeking read at 0 did not reach `timeUnixMs` yet, page forward until covered.
      while (findCoveringPage(timeUnixMs) < 0) {
        const current = pages[pageIndex]!
        if (current.end)
          break
        const nextIndex = await readPage(current.next, RECORDING_PAGE_FRAMES)
        if (nextIndex < 0)
          break
        pageIndex = nextIndex
      }
      const covered = findCoveringPage(timeUnixMs)
      if (covered >= 0)
        pageIndex = covered
    }
    let page = pages[pageIndex]
    if (!page || page.times.length === 0)
      return undefined
    const targetFrameIndex = frameIndexInPage(page, timeUnixMs)
    while (page && !page.frames) {
      const reloaded = await readPage(page.from, page.next - page.from)
      if (reloaded < 0)
        return undefined
      pageIndex = pageIndexOf(targetFrameIndex)
      if (pageIndex < 0)
        return undefined
      page = pages[pageIndex]
    }
    if (!page?.frames)
      return undefined
    keepAround(pageIndex)
    return page.frames.find(frame => frame.index === targetFrameIndex)
  })

  const prefetchAfter = (index: number) => {
    const pi = pageIndexOf(index)
    if (pi < 0)
      return
    const page = pages[pi]!
    const following = pages[pi + 1]
    if (page.end || (following?.from === page.next && following.frames !== undefined))
      return
    const expectedNext = page.next
    void serial(async () => {
      const currentIdx = pageIndexOf(index)
      if (currentIdx < 0)
        return
      const current = pages[currentIdx]!
      const next = pages[currentIdx + 1]
      if (current.end || current.next !== expectedNext || (next?.from === current.next && next.frames !== undefined))
        return
      const limit = next?.from === current.next
        ? next.next - current.next
        : RECORDING_PAGE_FRAMES
      await readPage(current.next, limit)
      const anchor = pageIndexOf(index)
      if (anchor >= 0)
        keepAround(anchor)
    }).catch((err: unknown) => log.debug('a recording page did not arrive ahead of playback; the playhead reads it when it gets there', { err }))
  }

  return { frameAt, prefetchAfter }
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
