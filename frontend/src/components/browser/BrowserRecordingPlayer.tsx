import type { Component } from 'solid-js'
import type { BrowserRecordedFrame, BrowserRecording, ReadBrowserRecordingResponse } from '~/generated/proto/leapmux/v1/browser_pb'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import X from 'lucide-solid/icons/x'
import { createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { clamp } from '~/lib/clamp'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { errorText } from '~/styles/shared.css'
import { fitFrame } from './browserGeometry'
import * as styles from './BrowserPane.css'

const log = createLogger('BrowserRecordingPlayer')

/** How many frames one `ReadBrowserRecording` asks for. */
export const RECORDING_PAGE_FRAMES = 30

/**
 * How far from the playhead's page the reader keeps frames: that page and
 * one on each side. A page holds at most 8 MiB, so the reader holds at most
 * three pages of bytes, however long the recording is.
 */
const KEPT_PAGE_DISTANCE = 1

/** How often the playhead moves while the player plays: about 30 times a second. */
const PLAYER_TICK_MS = 33

/** Reads up to `limit` frames of a recording from `fromIndex`. */
export type RecordingPageRead = (fromIndex: number, limit: number) => Promise<ReadBrowserRecordingResponse>

/** One read of a recording: the frames from `from` up to `next`. */
interface RecordingPage {
  from: number
  next: number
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
   * Read the next page now when the frame at `index` sits in the last page
   * read, so playback finds it there.
   */
  prefetchAfter: (index: number) => void
}

/**
 * The frames of one recording, read in pages through `read`.
 *
 * A recording stores a frame only when the picture changed, so a time maps to
 * a frame only through the recorded times. The reader keeps the time of every
 * frame that it read, reads forward in order, page after page from each
 * response's `next_index`, until it passes the time asked for, and keeps the
 * bytes of the pages near the playhead only. A seek backwards reads its page
 * again. Reads run one at a time, so pages arrive in order.
 */
export function createRecordingReader(read: RecordingPageRead): RecordingReader {
  const pages: RecordingPage[] = []
  // times[i] is the recorded time of frame i, for every frame read so far.
  const times: number[] = []
  let ended = false
  let chain: Promise<unknown> = Promise.resolve()

  const serial = <T,>(op: () => Promise<T>): Promise<T> => {
    const result = chain.then(op)
    chain = result.catch(() => {})
    return result
  }

  /** Keep the bytes of the pages near `center` only. */
  const keepAround = (center: number) => {
    pages.forEach((page, i) => {
      if (Math.abs(i - center) > KEPT_PAGE_DISTANCE)
        page.frames = undefined
    })
  }

  /** Read the page after the last one read, record its times, and report whether more frames follow. */
  const readNext = async (): Promise<boolean> => {
    const from = pages.at(-1)?.next ?? 0
    const response = await read(from, RECORDING_PAGE_FRAMES)
    const next = response.end
      ? from + response.frames.length
      : response.nextIndex
    // A page that moves nothing forward would make the next read the same
    // read, forever.
    if (!response.end && next <= from)
      throw new Error(`The Worker sent no frame from frame ${from}, before the end of the recording.`)
    for (const frame of response.frames)
      times[frame.index] = Number(frame.timeUnixMs)
    pages.push({ from, next, frames: response.frames })
    ended = response.end
    keepAround(pages.length - 1)
    return !ended
  }

  const pageIndexOf = (frameIndex: number) => pages.findIndex(page => frameIndex >= page.from && frameIndex < page.next)

  const frameAt = (timeUnixMs: number) => serial(async () => {
    let more = !ended
    while (more && (times.length === 0 || times.at(-1)! <= timeUnixMs))
      more = await readNext()
    if (times.length === 0)
      return undefined
    // The last frame at or before the time: times only grow with the index.
    let low = 0
    let high = times.length - 1
    while (low < high) {
      const mid = Math.ceil((low + high) / 2)
      if (times[mid]! <= timeUnixMs)
        low = mid
      else
        high = mid - 1
    }
    const pageIndex = pageIndexOf(low)
    const page = pages[pageIndex]!
    if (!page.frames)
      page.frames = (await read(page.from, page.next - page.from)).frames
    keepAround(pageIndex)
    return page.frames.find(frame => frame.index === low)
  })

  const prefetchAfter = (index: number) => {
    if (ended || pageIndexOf(index) !== pages.length - 1)
      return
    void serial(async () => {
      if (!ended && pageIndexOf(index) === pages.length - 1)
        await readNext()
    }).catch(err => log.debug('a recording page did not arrive ahead of playback; the playhead reads it when it gets there', { err }))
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

export interface BrowserRecordingPlayerProps {
  workerId: string
  tabId: string
  /** A finished recording of the tab. */
  recording: BrowserRecording
  onClose: () => void
}

/**
 * Plays a recording of a Browser tab over the page area, with a scrubber, until
 * the user closes it. It reads the frames through `ReadBrowserRecording` in
 * pages of `RECORDING_PAGE_FRAMES`, and draws each frame at its recorded time.
 *
 * Each frame is decoded, drawn, and its bitmap closed at once, as the live
 * viewport does; the pane stops decoding live frames while the player shows,
 * so the two never hold decoded bitmaps at the same time.
 *
 * The root carries `data-frame-index`, the index of the frame on the canvas,
 * for tests.
 */
export const BrowserRecordingPlayer: Component<BrowserRecordingPlayerProps> = (props) => {
  // One player plays one recording: the pane mounts a new player for another.
  const recording = untrack(() => props.recording)
  const start = Number(recording.startUnixMs)
  const duration = Math.max(0, Number(recording.endUnixMs - recording.startUnixMs))
  const reader = createRecordingReader((fromIndex, limit) => workerBrowser.readBrowserRecording(props.workerId, {
    tabId: props.tabId,
    recordingId: recording.recordingId,
    fromIndex,
    limit,
  }))

  const [position, setPosition] = createSignal(0)
  const [playing, setPlaying] = createSignal(false)
  const [frameIndex, setFrameIndex] = createSignal<number>()
  const [error, setError] = createSignal<string>()
  let stage!: HTMLDivElement
  let canvas!: HTMLCanvasElement
  let disposed = false
  // The frame on the canvas; its bytes draw it again after a resize.
  let shown: BrowserRecordedFrame | undefined
  // Draws run one at a time, so a resize never draws an older frame last.
  let painting: Promise<void> = Promise.resolve()

  /** Draw `frame`, and report whether the canvas now shows it. */
  const paint = async (frame: BrowserRecordedFrame): Promise<boolean> => {
    let bitmap: ImageBitmap | undefined
    try {
      bitmap = await createImageBitmap(new Blob([frame.jpeg as BlobPart], { type: 'image/jpeg' }))
      if (disposed)
        return false
      const rect = stage.getBoundingClientRect()
      const dpr = window.devicePixelRatio > 0
        ? window.devicePixelRatio
        : 1
      canvas.width = Math.round(rect.width * dpr)
      canvas.height = Math.round(rect.height * dpr)
      const context = canvas.getContext('2d')
      // A recorded frame states no size in CSS px; the screencast sized it
      // for a viewer's device pixels, which this screen's ratio approximates.
      const drawn = fitFrame(rect, { width: bitmap.width / dpr, height: bitmap.height / dpr })
      if (!context)
        return false
      context.clearRect(0, 0, canvas.width, canvas.height)
      if (drawn)
        context.drawImage(bitmap, drawn.x * dpr, drawn.y * dpr, drawn.width * dpr, drawn.height * dpr)
      return true
    }
    catch (err) {
      log.debug('a recorded frame did not decode; the player keeps the previous picture', { index: frame.index, err })
      return false
    }
    finally {
      bitmap?.close()
    }
  }

  /** Queue a draw of `frame` after the draws before it, and report whether it drew. */
  const draw = (frame: BrowserRecordedFrame): Promise<boolean> => {
    const drawn = painting.then(() => paint(frame))
    painting = drawn.then(() => undefined)
    return drawn
  }

  // The position that the canvas should show, in ms from the start, and
  // whether a loop that shows it runs. A position that changes while the loop
  // reads is shown when the read ends; the positions between are skipped.
  let wanted = 0
  let showing = false

  // Playback: the playhead follows the wall clock from where it last started
  // or moved.
  let timer: ReturnType<typeof setTimeout> | undefined
  let baseWall = 0
  let basePosition = 0

  const pause = () => {
    clearTimeout(timer)
    timer = undefined
    setPlaying(false)
  }

  const show = (at: number) => {
    wanted = at
    if (showing)
      return
    showing = true
    void (async () => {
      try {
        let target: number
        do {
          target = wanted
          const frame = await reader.frameAt(start + target)
          if (disposed)
            return
          // A frame that did not decode leaves the previous picture, which
          // stays the frame on the canvas, the one that a resize draws again.
          if (frame && frame.index !== shown?.index && await draw(frame)) {
            if (disposed)
              return
            shown = frame
            setFrameIndex(frame.index)
          }
          if (frame)
            reader.prefetchAfter(frame.index)
        } while (wanted !== target)
      }
      catch (err) {
        if (!disposed) {
          setError(`Cannot read the recording: ${formatErrorMessage(err)}`)
          pause()
        }
      }
      finally {
        showing = false
      }
    })()
  }

  const tick = () => {
    const at = Math.min(duration, basePosition + (Date.now() - baseWall))
    setPosition(at)
    show(at)
    if (at >= duration) {
      pause()
      return
    }
    timer = setTimeout(tick, PLAYER_TICK_MS)
  }

  const play = () => {
    if (playing() || duration <= 0)
      return
    if (position() >= duration)
      setPosition(0)
    basePosition = position()
    baseWall = Date.now()
    setError(undefined)
    setPlaying(true)
    show(basePosition)
    timer = setTimeout(tick, PLAYER_TICK_MS)
  }

  const seek = (at: number) => {
    const next = clamp(at, 0, duration)
    setPosition(next)
    basePosition = next
    baseWall = Date.now()
    show(next)
  }

  onMount(() => {
    const observer = createRafResizeObserver(() => {
      if (shown)
        void draw(shown)
    })
    observer?.observe(stage)
    // Play shows the first frame; a recording that lasted no time does not
    // play, so it shows its frame here.
    show(0)
    play()
    onCleanup(() => {
      disposed = true
      observer?.disconnect()
      clearTimeout(timer)
      shown = undefined
      // A zero size releases the canvas's backing store.
      canvas.width = 0
      canvas.height = 0
    })
  })

  return (
    <div
      class={styles.player}
      data-testid="browser-recording-player"
      data-recording-id={recording.recordingId}
      data-frame-index={frameIndex()}
    >
      <div class={styles.playerBar}>
        <IconButton
          icon={playing()
            ? Pause
            : Play}
          size="md"
          title={playing()
            ? 'Pause'
            : 'Play'}
          data-testid="browser-recording-toggle"
          onClick={() => playing()
            ? pause()
            : play()}
        />
        <input
          type="range"
          class={styles.playerScrubber}
          min={0}
          max={duration}
          step={1}
          value={position()}
          aria-label="Playback position"
          aria-valuetext={formatPlayerTime(position())}
          data-testid="browser-recording-scrubber"
          onInput={e => seek(Number(e.currentTarget.value))}
        />
        <span class={styles.playerTime} data-testid="browser-recording-time">
          {`${formatPlayerTime(position())} / ${formatPlayerTime(duration)}`}
        </span>
        <button
          type="button"
          class={`outline small ${styles.labeledButton}`}
          data-testid="browser-recording-close"
          onClick={() => props.onClose()}
        >
          <Icon icon={X} size="sm" />
          Close player
        </button>
      </div>
      <Show when={error()}>
        {message => <p class={`${errorText} ${styles.playerError}`} role="alert">{message()}</p>}
      </Show>
      <div ref={stage} class={styles.playerStage}>
        <canvas ref={canvas} class={styles.canvas} aria-hidden="true" />
      </div>
    </div>
  )
}
