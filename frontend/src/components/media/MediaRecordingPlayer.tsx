import type { Component } from 'solid-js'
import type { RecordingFrameReader, RecordingRead } from './mediaRecordingReader'
import type { DisplayedFrame, RecordingPlayback } from './recordingPlayback'
import type { PaneRect } from '~/components/browser/browserGeometry'
import type { MediaRecordedStill, MediaRecordingPage, MediaTimelineEvent } from '~/generated/proto/leapmux/v1/media_pb'
import Camera from 'lucide-solid/icons/camera'
import Film from 'lucide-solid/icons/film'
import Pause from 'lucide-solid/icons/pause'
import Play from 'lucide-solid/icons/play'
import X from 'lucide-solid/icons/x'
import { createMemo, createSignal, For, onCleanup, onMount, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { MediaRecordingFormat } from '~/generated/proto/leapmux/v1/media_pb'
import { clamp } from '~/lib/clamp'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { errorText } from '~/styles/shared.css'
import { createCanvasPlayback } from './canvasPlayback'
import * as styles from './MediaRecordingPlayer.css'
import {
  createCompanionDecodeReader,
  createMediaStillsReader,
  DEFAULT_DECODE_FALLBACK_FPS,
  formatPlayerTime,
  loadRecordingVideo,
  RECORDING_PAGE_FRAMES,
} from './mediaRecordingReader'
import { createVideoPlayback } from './videoPlayback'

const log = createLogger('MediaRecordingPlayer')

/** How much Save Clip saves: this long from the playhead, or the end of the recording when less remains. */
const DEFAULT_CLIP_WINDOW_MS = 10_000

/** Jump offset before a clicked timeline event so the user sees context before the action. */
const TIMELINE_PRE_ROLL_MS = 500

/** How long before and after an action the player marks its point and its change on the picture. */
const ACTION_MARK_MS = 600

/** The picture that Save Frame saves. */
export type SaveRecordingFramePayload = DisplayedFrame & { recordingId: string }

export interface MediaRecordingPlayerProps {
  recordingId: string
  startUnixMs: bigint
  endUnixMs: bigint
  readRecording: (read: RecordingRead) => Promise<MediaRecordingPage>
  archived?: boolean | undefined
  /** Prefix for `data-testid` attributes (default `'media-recording'`, `'browser-recording'` for Browser). */
  testIdPrefix?: string | undefined
  /** Injectable codec check for tests (defaults to `HTMLVideoElement.canPlayType`). */
  canPlayFmp4Video?: (() => boolean) | undefined
  /**
   * Save the exact currently displayed frame to Artifacts. The callback reports
   * its own failure to the user.
   */
  onSaveFrame?: ((payload: SaveRecordingFramePayload) => Promise<void>) | undefined
  /**
   * Save an fMP4 clip (`<= 10 MiB`) to Artifacts. Disabled on MJPEG recordings.
   * The callback reports its own failure to the user.
   */
  onSaveClip?: ((req: { recordingId: string, startOffsetMs: number, endOffsetMs: number }) => Promise<void>) | undefined
  onClose: () => void
}

type PlaybackMode = 'mjpeg' | 'fmp4-video' | 'fmp4-decode-fallback' | 'fmp4-stills'

function defaultCanPlayFmp4Video(): boolean {
  if (typeof document === 'undefined')
    return false
  try {
    const video = document.createElement('video')
    if (typeof video.canPlayType !== 'function')
      return false
    // The type without a codec gives "maybe" also when no H.264 decoder exists.
    return video.canPlayType('video/mp4; codecs="avc1.42E01E"') !== ''
  }
  catch {
    return false
  }
}

/** How much of the picture an action changed, such as `6.4% changed`; undefined when nothing changed. */
function changeText(changedPercent: number): string | undefined {
  if (!(changedPercent > 0))
    return undefined
  const rounded = Math.round(changedPercent * 10) / 10
  return rounded > 0
    ? `${rounded}% changed`
    : 'Less than 0.1% changed'
}

/**
 * Shared codec-aware recording player for both Browser and Computer Use tabs.
 *
 * - `MEDIA_RECORDING_FORMAT_MJPEG`: reads the full-cadence JPEG frames as
 *   `stills` onto `<canvas>`, disabling Save Clip with an explanatory
 *   `<Tooltip>`.
 * - `MEDIA_RECORDING_FORMAT_FMP4`: plays native `<video>` when the runtime
 *   decodes fMP4; falls back to the paced pictures of
 *   the companion (`decoded`) when `<video>` cannot decode and the companion is
 *   available; falls back to indexed stills with an explicit UI
 *   banner when neither is available.
 * - Save Frame always publishes the exact currently displayed frame without
 *   silently substituting an unrelated still.
 * - While an action of an agent plays, a ring marks the point that it used, and a
 *   box marks the area that it changed.
 */
export const MediaRecordingPlayer: Component<MediaRecordingPlayerProps> = (props) => {
  const recordingId = untrack(() => props.recordingId)
  const initialDuration = Math.max(0, Number(untrack(() => props.endUnixMs - props.startUnixMs)))
  const tid = (suffix: string) => `${props.testIdPrefix ?? 'media-recording'}-${suffix}`

  const [duration, setDuration] = createSignal(initialDuration)
  const [position, setPosition] = createSignal(0)
  const [playing, setPlaying] = createSignal(false)
  const [mode, setMode] = createSignal<PlaybackMode>('mjpeg')
  const [format, setFormat] = createSignal<MediaRecordingFormat>(MediaRecordingFormat.MJPEG)
  const [stillOffsetsMs, setStillOffsetsMs] = createSignal<readonly bigint[]>([])
  const [timeline, setTimeline] = createSignal<readonly MediaTimelineEvent[]>([])
  /** The playback on the stage. While a video loads, it is the one of the first still. */
  const [playback, setPlayback] = createSignal<RecordingPlayback>()
  /** How much of the video arrived, while the player loads it. */
  const [loadedPercent, setLoadedPercent] = createSignal<number>()
  const [savingFrame, setSavingFrame] = createSignal(false)
  const [savingClip, setSavingClip] = createSignal(false)
  const [error, setError] = createSignal<string>()

  const formattedDuration = createMemo(() => formatPlayerTime(duration()))
  const formattedPosition = createMemo(() => formatPlayerTime(position()))

  /** The action whose marks the picture shows: the nearest one that has a point or a changed area. */
  const markedAction = createMemo(() => {
    const at = position()
    let nearest: { event: MediaTimelineEvent, distance: number } | undefined
    for (const event of timeline()) {
      if (event.x === undefined && !event.changedArea)
        continue
      const distance = Math.abs(Number(event.offsetMs) - at)
      if (distance <= ACTION_MARK_MS && (!nearest || distance < nearest.distance))
        nearest = { event, distance }
    }
    return nearest?.event
  })
  const clickMark = () => {
    const picture = playback()?.pictureRect()
    const { x, y } = markedAction() ?? {}
    return picture && x !== undefined && y !== undefined
      ? { x: picture.x + x * picture.width, y: picture.y + y * picture.height }
      : undefined
  }
  const changeBox = (): PaneRect | undefined => {
    const picture = playback()?.pictureRect()
    const area = markedAction()?.changedArea
    return picture && area && {
      x: picture.x + area.x * picture.width,
      y: picture.y + area.y * picture.height,
      width: area.width * picture.width,
      height: area.height * picture.height,
    }
  }

  let stage!: HTMLDivElement
  let disposed = false
  // The playback that plays this recording. Undefined until the recording opened, and after an attempt that failed.
  let opening: Promise<RecordingPlayback | undefined> | undefined
  // Each start and each pause ends the start before it, which can still wait for its picture.
  let startRequest = 0

  const pause = () => {
    startRequest++
    playback()?.stop()
    setPlaying(false)
  }

  /** Stop at the end, so that Play starts again from the beginning. */
  const finish = () => {
    // The video can end before the recording, as when the Worker had no room for the last pictures.
    setPosition(duration())
    pause()
  }

  const fail = (message: string) => {
    setError(message)
    pause()
  }

  const callbacks = {
    onPosition: (at: number) => setPosition(clamp(at, 0, duration())),
    onShown: () => setError(undefined),
    onEnd: finish,
    onError: fail,
  }

  const putOnStage = (next: RecordingPlayback) => {
    playback()?.dispose()
    setPlayback(next)
    return next
  }

  const putCanvasOnStage = (reader: RecordingFrameReader, saves: 'index' | 'image') =>
    putOnStage(createCanvasPlayback({ ...callbacks, stage: () => stage, reader, durationMs: duration(), saves }))

  const putStillsOnStage = (firstStills: readonly MediaRecordedStill[], saves: 'index' | 'image') => {
    const readStills = (fromIndex: number, limit: number) => props.readRecording({
      recordingId,
      range: { case: 'stills', value: { fromIndex, limit } },
    })
    return putCanvasOnStage(createMediaStillsReader(stillOffsetsMs(), readStills, firstStills), saves)
  }

  /** Show an fMP4 recording on the canvas, because the `<video>` element cannot play it. */
  const putFmp4FallbackOnStage = ({ companionDecodeAvailable, stills }: MediaRecordingPage) => {
    if (!companionDecodeAvailable) {
      setMode('fmp4-stills')
      return putStillsOnStage(stills, 'image')
    }
    setMode('fmp4-decode-fallback')
    const readDecoded = (fromOffsetMs: number, targetFps: number) => props.readRecording({
      recordingId,
      range: { case: 'decoded', value: { fromOffsetMs: BigInt(fromOffsetMs), limit: RECORDING_PAGE_FRAMES, targetFps } },
    })
    return putCanvasOnStage(createCompanionDecodeReader(readDecoded, DEFAULT_DECODE_FALLBACK_FPS), 'image')
  }

  const putVideoOnStage = (file: Blob, first: MediaRecordingPage) => putOnStage(createVideoPlayback({
    ...callbacks,
    stage: () => stage,
    file,
    stillOffsetsMs: first.stillOffsetsMs,
    testId: tid('video'),
    onPause: pause,
    // Go on from the same position with the fallback.
    onUndecodable: () => {
      const resume = playing()
      pause()
      opening = Promise.resolve(putFmp4FallbackOnStage(first))
      if (resume)
        play()
      else
        void showPosition()
    },
  }))

  /** Read the first page, and put the playback for this recording on the stage. Undefined after the player closed. */
  const open = async (): Promise<RecordingPlayback | undefined> => {
    const canPlayVideo = (props.canPlayFmp4Video ?? defaultCanPlayFmp4Video)()
    const first = await props.readRecording({
      recordingId,
      includeTimeline: true,
      // The video needs only one still, as the picture while it loads.
      range: { case: 'stills', value: { fromIndex: 0, limit: canPlayVideo ? 1 : RECORDING_PAGE_FRAMES } },
    })
    if (disposed)
      return undefined
    setFormat(first.format)
    if (Number(first.durationMs) > duration())
      setDuration(Number(first.durationMs))
    setStillOffsetsMs(first.stillOffsetsMs)
    setTimeline(first.timeline)

    if (first.format !== MediaRecordingFormat.FMP4) {
      setMode('mjpeg')
      return putStillsOnStage(first.stills, 'index')
    }
    if (!canPlayVideo)
      return putFmp4FallbackOnStage(first)

    setMode('fmp4-video')
    await putOnStage(createCanvasPlayback({
      ...callbacks,
      // This picture says nothing about the video, so it ends no error.
      onShown: () => {},
      stage: () => stage,
      reader: { frameAt: async () => first.stills[0], readAhead: () => {} },
      durationMs: 0,
      saves: 'nothing',
    })).show(0)
    if (disposed)
      return undefined
    setLoadedPercent(0)
    const file = await loadRecordingVideo({
      recordingId,
      readRecording: props.readRecording,
      onProgress: setLoadedPercent,
      cancelled: () => disposed,
    }).finally(() => setLoadedPercent(undefined))
    if (disposed)
      return undefined
    return file
      ? putVideoOnStage(file, first)
      : putFmp4FallbackOnStage(first)
  }

  /** Show the picture at the position. The first call opens the recording, and a later one tries again after a failure. */
  async function showPosition(): Promise<void> {
    opening ??= open().catch((err: unknown) => {
      opening = undefined
      if (!disposed)
        fail(`Cannot read the recording: ${formatErrorMessage(err)}`)
      return undefined
    })
    await (await opening)?.show(position())
  }

  function play() {
    if (playing() || duration() <= 0)
      return
    if (position() >= duration())
      setPosition(0)
    setError(undefined)
    setPlaying(true)
    const request = ++startRequest
    void showPosition().then(() => {
      if (!disposed && request === startRequest)
        playback()?.start(position())
    })
  }

  const seek = (at: number) => {
    const next = clamp(at, 0, duration())
    setPosition(next)
    setError(undefined)
    void showPosition()
  }

  const saveFrameEnabled = () => !props.archived && !savingFrame() && playback()?.canSaveFrame() === true

  const handleSaveFrame = () => {
    const saveFrame = props.onSaveFrame
    if (!saveFrame || !saveFrameEnabled())
      return
    setSavingFrame(true)
    void (async () => {
      let frame: DisplayedFrame | undefined
      try {
        frame = await playback()?.frame()
      }
      catch (err) {
        showWarnToast('Cannot save frame', err)
        return
      }
      if (frame)
        await saveFrame({ recordingId, ...frame })
    })()
      .catch((err: unknown) => log.warn('the frame was not saved', { err }))
      .finally(() => setSavingFrame(false))
  }

  const canSaveClip = () => format() === MediaRecordingFormat.FMP4 && !props.archived && !savingClip() && duration() > 0

  const handleSaveClip = () => {
    const saveClip = props.onSaveClip
    if (!saveClip || !canSaveClip())
      return
    // A static Browser page may produce its first keyframe after the initial
    // clip window. No video exists before that frame.
    const first = Number(stillOffsetsMs()[0] ?? 0n)
    const startOffsetMs = Math.max(first, Math.min(Math.floor(position()), duration() - DEFAULT_CLIP_WINDOW_MS))
    const endOffsetMs = Math.min(duration(), startOffsetMs + DEFAULT_CLIP_WINDOW_MS)
    setSavingClip(true)
    void saveClip({ recordingId, startOffsetMs, endOffsetMs })
      .catch((err: unknown) => log.warn('the clip was not saved', { err }))
      .finally(() => setSavingClip(false))
  }

  onMount(() => {
    const observer = createRafResizeObserver(() => {
      const current = playback()
      if (current)
        current.resize()
      else
        void showPosition()
    })
    observer?.observe(stage)
    void showPosition()
    play()
    onCleanup(() => {
      disposed = true
      observer?.disconnect()
      playback()?.dispose()
    })
  })

  const clipTooltip = () => {
    if (props.archived)
      return 'Unarchive this workspace to save clips'
    if (format() !== MediaRecordingFormat.FMP4)
      return 'Video clip export requires an fMP4 recording'
    return 'Save Clip as Artifact (up to 10 MiB)'
  }

  return (
    <div
      class={styles.player}
      data-testid={tid('player')}
      data-recording-id={recordingId}
      data-playback-mode={mode()}
      data-frame-index={playback()?.frameIndex()}
    >
      <div class={styles.playerBar}>
        <IconButton
          icon={playing() ? Pause : Play}
          size="md"
          title={playing() ? 'Pause' : 'Play'}
          data-testid={tid('toggle')}
          onClick={() => playing() ? pause() : play()}
        />
        <div class={styles.scrubberWrap}>
          <input
            type="range"
            class={styles.playerScrubber}
            min={0}
            max={duration()}
            step={1}
            value={position()}
            aria-label="Playback position"
            aria-valuetext={formattedPosition()}
            data-testid={tid('scrubber')}
            onInput={e => seek(Number(e.currentTarget.value))}
          />
          <Show when={timeline().length > 0 && duration() > 0}>
            <div class={styles.markerTrack} aria-hidden="true">
              <For each={timeline()}>
                {ev => (
                  <Tooltip text={`${formatPlayerTime(Number(ev.offsetMs))} · ${ev.label}`}>
                    <button
                      type="button"
                      tabIndex={-1}
                      class={ev.kind === 'error' ? `${styles.markerDot} ${styles.markerDotError}` : styles.markerDot}
                      style={{ left: `${clamp((Number(ev.offsetMs) / duration()) * 100, 0, 100)}%` }}
                      onClick={() => seek(Math.max(0, Number(ev.offsetMs) - TIMELINE_PRE_ROLL_MS))}
                    />
                  </Tooltip>
                )}
              </For>
            </div>
          </Show>
        </div>
        <span class={styles.playerTime} data-testid={tid('time')}>
          {`${formattedPosition()} / ${formattedDuration()}`}
        </span>
        <Show when={loadedPercent() !== undefined}>
          <span class={styles.playerTime} data-testid={tid('loading')}>
            {`Loading ${loadedPercent()}%`}
          </span>
        </Show>
        <div class={styles.barActions}>
          <Show when={props.onSaveFrame}>
            <IconButton
              icon={Camera}
              size="md"
              title={props.archived ? 'Unarchive this workspace to save frames' : 'Save Frame as Artifact'}
              data-testid={tid('save-frame')}
              state={savingFrame()
                ? IconButtonState.Loading
                : saveFrameEnabled()
                  ? IconButtonState.Enabled
                  : IconButtonState.Disabled}
              onClick={handleSaveFrame}
            />
          </Show>
          <Show when={props.onSaveClip}>
            <IconButton
              icon={Film}
              size="md"
              title={clipTooltip()}
              data-testid={tid('save-clip')}
              state={savingClip()
                ? IconButtonState.Loading
                : canSaveClip()
                  ? IconButtonState.Enabled
                  : IconButtonState.Disabled}
              onClick={handleSaveClip}
            />
          </Show>
          <button
            type="button"
            class={`outline small ${styles.labeledButton}`}
            data-testid={tid('close')}
            onClick={() => props.onClose()}
          >
            <Icon icon={X} size="sm" />
            Close Player
          </button>
        </div>
      </div>
      <Show when={mode() === 'fmp4-stills'}>
        <div class={styles.fallbackBanner} role="status" data-testid={tid('fallback-banner')}>
          Full-motion video decoding is unavailable on this platform. Showing indexed keyframe stills.
        </div>
      </Show>
      <Show when={error()}>
        {message => <p class={`${errorText} ${styles.playerError}`} role="alert">{message()}</p>}
      </Show>
      <div class={styles.playerBody}>
        <div ref={stage} class={styles.playerStage}>
          <Show when={playback()} keyed>
            {current => <current.View />}
          </Show>
          <Show when={changeBox()}>
            {box => (
              <div
                class={styles.changeBox}
                style={{ left: `${box().x}px`, top: `${box().y}px`, width: `${box().width}px`, height: `${box().height}px` }}
                data-testid={tid('change-box')}
                aria-hidden="true"
              />
            )}
          </Show>
          <Show when={clickMark()}>
            {point => (
              <div
                class={styles.clickMark}
                style={{ left: `${point().x}px`, top: `${point().y}px` }}
                data-testid={tid('click-mark')}
                aria-hidden="true"
              />
            )}
          </Show>
        </div>
        <Show when={timeline().length > 0}>
          <aside class={styles.timelineSidebar} aria-label="Action timeline" data-testid={tid('timeline')}>
            <div class={styles.timelineHeader}>
              <span>Action timeline</span>
              <span>{timeline().length}</span>
            </div>
            <ul class={styles.timelineList}>
              <For each={timeline()}>
                {ev => (
                  <li>
                    <button
                      type="button"
                      class={styles.timelineItem}
                      data-testid={tid('timeline-item')}
                      onClick={() => seek(Math.max(0, Number(ev.offsetMs) - TIMELINE_PRE_ROLL_MS))}
                    >
                      <span class={styles.timelineItemTime}>{formatPlayerTime(Number(ev.offsetMs))}</span>
                      <span class={styles.timelineItemLabel}>{ev.label}</span>
                      <Show when={ev.detail}>
                        <span class={styles.timelineItemDetail}>{ev.detail}</span>
                      </Show>
                      <Show when={changeText(ev.changedPercent)}>
                        {text => <span class={styles.timelineItemDetail}>{text()}</span>}
                      </Show>
                    </button>
                  </li>
                )}
              </For>
            </ul>
          </aside>
        </Show>
      </div>
    </div>
  )
}
