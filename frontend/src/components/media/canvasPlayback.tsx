import type { RecordingFrameReader } from './mediaRecordingReader'
import type { RecordingPlayback, RecordingPlaybackCallbacks } from './recordingPlayback'
import type { PaneRect } from '~/components/browser/browserGeometry'
import type { MediaRecordedStill } from '~/generated/proto/leapmux/v1/media_pb'
import { createSignal } from 'solid-js'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedImage } from '~/components/browser/browserCanvas'
import { fitFrame } from '~/components/browser/browserGeometry'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import * as styles from './MediaRecordingPlayer.css'
import { PLAYBACK_TICK_MS } from './recordingPlayback'

const log = createLogger('canvasPlayback')

export interface CanvasPlaybackOptions extends RecordingPlaybackCallbacks {
  stage: () => HTMLElement
  reader: RecordingFrameReader
  durationMs: number
  /**
   * What Save Frame saves: the index of a still that the Worker holds, or the image
   * itself. `nothing` is for the picture that shows while a video loads.
   */
  saves: 'index' | 'image' | 'nothing'
}

/** Plays a recording as single pictures, each drawn on a canvas at its time. */
export function createCanvasPlayback(opts: CanvasPlaybackOptions): RecordingPlayback {
  const [shown, setShown] = createSignal<{ still: MediaRecordedStill, width: number, height: number, rect: PaneRect | undefined }>()
  let canvas!: HTMLCanvasElement
  let disposed = false
  let needsRedraw = false
  let wanted = 0
  let showing: Promise<void> | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  // The position of the running playback at the time `baseMono` of the monotonic clock.
  let basePosition = 0
  let baseMono = 0

  const paint = async (still: MediaRecordedStill) => {
    try {
      await withDecodedImage(still.image, still.mediaType || 'image/jpeg', (bitmap) => {
        if (disposed)
          return
        needsRedraw = false
        const rect = opts.stage().getBoundingClientRect()
        const dpr = currentDevicePixelRatio()
        const drawn = fitFrame(rect, { width: bitmap.width / dpr, height: bitmap.height / dpr })
        if (!blitCanvasBitmap(canvas, bitmap, rect, drawn, dpr)) {
          clearCanvas(canvas)
          setShown(undefined)
          return
        }
        setShown({ still, width: bitmap.width, height: bitmap.height, rect: drawn ?? undefined })
      })
    }
    catch (err) {
      log.debug('a recorded frame did not decode; keeping previous picture', { index: still.index, err })
    }
  }

  /** Draw the picture at `wanted`, and again while `wanted` or the stage changes meanwhile. */
  const showWanted = async (): Promise<void> => {
    try {
      let target: number
      do {
        target = wanted
        const still = await opts.reader.frameAt(target)
        if (disposed)
          return
        const redraw = needsRedraw
        needsRedraw = false
        const present = shown()?.still
        if (still && (redraw || still.index !== present?.index || still.offsetMs !== present.offsetMs))
          await paint(still)
        if (disposed)
          return
        opts.reader.readAhead()
      } while (wanted !== target || needsRedraw)
      opts.onShown()
    }
    catch (err) {
      if (!disposed)
        opts.onError(`Cannot read the recording: ${formatErrorMessage(err)}`)
    }
  }

  /** One run of `showWanted` at a time. A later position joins the present run. */
  const showPicture = (atMs: number): Promise<void> => {
    wanted = atMs
    showing ??= showWanted().finally(() => {
      showing = undefined
    })
    return showing
  }

  const stop = () => {
    clearTimeout(timer)
    timer = undefined
  }

  const rebase = (atMs: number) => {
    basePosition = atMs
    baseMono = performance.now()
  }

  const tick = () => {
    const at = Math.min(basePosition + (performance.now() - baseMono), opts.durationMs)
    opts.onPosition(at)
    void showPicture(at)
    if (at >= opts.durationMs) {
      stop()
      opts.onEnd()
      return
    }
    timer = setTimeout(tick, PLAYBACK_TICK_MS)
  }

  return {
    show: (atMs) => {
      rebase(atMs)
      return showPicture(atMs)
    },
    start: (fromMs) => {
      stop()
      rebase(fromMs)
      timer = setTimeout(tick, PLAYBACK_TICK_MS)
    },
    stop,
    resize: () => {
      needsRedraw = true
      void showPicture(wanted)
    },
    frameIndex: () => shown()?.still.index,
    pictureRect: () => shown()?.rect,
    canSaveFrame: () => opts.saves !== 'nothing' && shown() !== undefined,
    frame: async () => {
      const picture = shown()
      if (!picture)
        return undefined
      const { still, width, height } = picture
      const offsetMs = Number(still.offsetMs)
      return opts.saves === 'index'
        ? { mode: 'index', frameIndex: still.index, offsetMs }
        : { mode: 'image', offsetMs, imageBytes: still.image, mediaType: still.mediaType || 'image/jpeg', width, height }
    },
    View: () => <canvas ref={canvas} class={styles.mediaCanvas} aria-hidden="true" />,
    dispose: () => {
      disposed = true
      stop()
      clearCanvas(canvas)
    },
  }
}
