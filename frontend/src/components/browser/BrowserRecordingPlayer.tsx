import type { Component } from 'solid-js'
import type { BrowserRecordedFrame, BrowserRecording } from '~/generated/proto/leapmux/v1/browser_pb'
import Camera from 'lucide-solid/icons/camera'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import X from 'lucide-solid/icons/x'
import { createMemo, createSignal, onCleanup, onMount, Show, untrack } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { clamp } from '~/lib/clamp'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { errorText } from '~/styles/shared.css'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedJpeg } from './browserCanvas'
import { fitFrame } from './browserGeometry'
import * as styles from './BrowserPane.css'
import { createRecordingReader, formatPlayerTime } from './browserRecordingReader'

const log = createLogger('BrowserRecordingPlayer')

/** How often the playhead moves while the player plays: about 30 times a second. */
const PLAYER_TICK_MS = 33

export interface BrowserRecordingPlayerProps {
  workerId: string
  tabId: string
  /** A finished recording of the tab. */
  recording: BrowserRecording
  /** Whether the workspace is archived (disables saving a frame). */
  archived?: boolean | undefined
  /** Save the currently displayed frame index to Artifacts. */
  onSaveFrame?: ((recordingId: string, frameIndex: number) => Promise<void>) | undefined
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
  const formattedDuration = formatPlayerTime(duration)
  const reader = createRecordingReader((fromIndex, limit, fromTimeUnixMs) => workerBrowser.readBrowserRecording(props.workerId, {
    tabId: props.tabId,
    recordingId: recording.recordingId,
    fromIndex,
    limit,
    ...(fromTimeUnixMs !== undefined && fromTimeUnixMs > 0
      ? {
          fromTimeUnixMs: BigInt(Math.floor(fromTimeUnixMs)),
        }
      : {}),
  }), start)

  const [position, setPosition] = createSignal(0)
  const formattedPosition = createMemo(() => formatPlayerTime(position()))
  const [playing, setPlaying] = createSignal(false)
  const [frameIndex, setFrameIndex] = createSignal<number>()
  const [savingFrame, setSavingFrame] = createSignal(false)
  const [error, setError] = createSignal<string>()
  let stage!: HTMLDivElement
  let canvas!: HTMLCanvasElement
  let disposed = false
  let needsRedraw = false

  /** Draw `frame` and update the marker when the canvas shows it. */
  const paint = async (frame: BrowserRecordedFrame) => {
    try {
      await withDecodedJpeg(frame.jpeg, (bitmap) => {
        if (disposed)
          return
        // Use the stage's current size even if it changed during the decode.
        needsRedraw = false
        const rect = stage.getBoundingClientRect()
        const dpr = currentDevicePixelRatio()
        // A recorded frame states no size in CSS px; the screencast sized it
        // for a viewer's device pixels, which this screen's ratio approximates.
        const drawn = fitFrame(rect, { width: bitmap.width / dpr, height: bitmap.height / dpr })
        if (!blitCanvasBitmap(canvas, bitmap, rect, drawn, dpr)) {
          clearCanvas(canvas)
          setFrameIndex(undefined)
          return
        }
        setFrameIndex(frame.index)
      })
    }
    catch (err) {
      log.debug('a recorded frame did not decode; the player keeps the previous picture', { index: frame.index, err })
    }
  }

  // The position that the canvas should show, in ms from the start, and
  // whether a loop that shows it runs. A position that changes while the loop
  // reads is shown when the read ends; the positions between are skipped.
  let wanted = 0
  let showing = false

  // Playback: the playhead follows monotonic time from where it last started
  // or moved.
  let timer: ReturnType<typeof setTimeout> | undefined
  let baseMono = 0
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
          setError(undefined)
          const redraw = needsRedraw
          needsRedraw = false
          if (frame && (redraw || frame.index !== frameIndex()))
            await paint(frame)
          if (disposed)
            return
          if (frame)
            reader.prefetchAfter(frame.index)
        } while (wanted !== target || needsRedraw)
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
    const at = clamp(basePosition + (performance.now() - baseMono), 0, duration)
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
    baseMono = performance.now()
    setError(undefined)
    setPlaying(true)
    show(basePosition)
    timer = setTimeout(tick, PLAYER_TICK_MS)
  }

  const seek = (at: number) => {
    const next = clamp(at, 0, duration)
    setPosition(next)
    setError(undefined)
    basePosition = next
    baseMono = performance.now()
    show(next)
  }

  onMount(() => {
    const observer = createRafResizeObserver(() => {
      needsRedraw = true
      show(wanted)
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
      clearCanvas(canvas)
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
          aria-valuetext={formattedPosition()}
          data-testid="browser-recording-scrubber"
          onInput={e => seek(Number(e.currentTarget.value))}
        />
        <span class={styles.playerTime} data-testid="browser-recording-time">
          {`${formattedPosition()} / ${formattedDuration}`}
        </span>
        <Show when={props.onSaveFrame}>
          {saveFrame => (
            <IconButton
              icon={Camera}
              size="md"
              title={props.archived ? 'Unarchive this workspace to save frames' : 'Save frame as artifact'}
              data-testid="browser-recording-save-frame"
              state={savingFrame()
                ? IconButtonState.Loading
                : props.archived || frameIndex() === undefined
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
              onClick={() => {
                const idx = frameIndex()
                if (idx === undefined || savingFrame() || props.archived)
                  return
                setSavingFrame(true)
                void saveFrame()(recording.recordingId, idx)
                  .catch(() => {})
                  .finally(() => setSavingFrame(false))
              }}
            />
          )}
        </Show>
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
