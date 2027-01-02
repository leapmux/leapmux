import type { RecordingPlayback, RecordingPlaybackCallbacks } from './recordingPlayback'
import type { PaneRect } from '~/components/browser/browserGeometry'
import { createSignal } from 'solid-js'
import { fitFrame } from '~/components/browser/browserGeometry'
import { formatErrorMessage } from '~/lib/errors'
import { canvasSourceToPng } from './canvasPng'
import * as styles from './MediaRecordingPlayer.css'
import { stillIndexForOffsetMs } from './mediaRecordingReader'
import { PLAYBACK_TICK_MS } from './recordingPlayback'

export interface VideoPlaybackOptions extends RecordingPlaybackCallbacks {
  stage: () => HTMLElement
  /** The complete fMP4 file. */
  file: Blob
  /** The time of each still, which gives the index of the shown picture. */
  stillOffsetsMs: readonly bigint[]
  testId: string
  /** The browser stopped the video by itself. */
  onPause: () => void
  /** The browser cannot decode the video. It calls this once, and no other callback after it. */
  onUndecodable: () => void
}

/** Plays a recording in a `<video>` element, whose own clock gives the position. */
export function createVideoPlayback(opts: VideoPlaybackOptions): RecordingPlayback {
  const url = URL.createObjectURL(opts.file)
  const [frameIndex, setFrameIndex] = createSignal<number>()
  const [showsFrame, setShowsFrame] = createSignal(false)
  const [pictureRect, setPictureRect] = createSignal<PaneRect>()
  let video!: HTMLVideoElement
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  // Each start and each stop ends the start before it, whose promise can still be open.
  let run = 0

  /** Whether the element shows a decoded picture of its present position. */
  const hasFrame = () => video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA && !video.seeking
  const updateShowsFrame = () => setShowsFrame(hasFrame())

  const fail = () => {
    if (disposed)
      return
    disposed = true
    opts.onUndecodable()
  }

  /** The video fills the stage as `object-fit: contain` does, so a small picture grows. */
  const measure = () => {
    const size = { width: video.videoWidth, height: video.videoHeight }
    setPictureRect(fitFrame(opts.stage().getBoundingClientRect(), size, true) ?? undefined)
  }

  const updateFrameIndex = (atMs: number) => {
    const index = stillIndexForOffsetMs(opts.stillOffsetsMs, atMs)
    if (index !== undefined)
      setFrameIndex(index)
  }

  const stop = () => {
    run++
    clearTimeout(timer)
    timer = undefined
    if (!video.paused)
      video.pause()
  }

  const tick = () => {
    if (video.ended) {
      opts.onEnd()
      return
    }
    if (video.paused) {
      opts.onPause()
      return
    }
    const at = video.currentTime * 1000
    opts.onPosition(at)
    updateFrameIndex(at)
    timer = setTimeout(tick, PLAYBACK_TICK_MS)
  }

  return {
    show: async (atMs) => {
      if (Math.abs(video.currentTime * 1000 - atMs) > 50)
        video.currentTime = atMs / 1000
      updateFrameIndex(atMs)
      opts.onShown()
    },
    start: (fromMs) => {
      const current = ++run
      video.currentTime = fromMs / 1000
      void video.play().then(() => {
        if (current === run)
          tick()
      }).catch((err: unknown) => {
        if (current !== run)
          return
        // A web browser can reject the playback before it reports the decode error.
        if (video.error)
          fail()
        else
          opts.onError(`Cannot play the recording: ${formatErrorMessage(err)}`)
      })
    },
    stop,
    resize: measure,
    frameIndex,
    pictureRect,
    canSaveFrame: showsFrame,
    frame: async () => {
      const offsetMs = Math.round(video.currentTime * 1000)
      const { videoWidth: width, videoHeight: height } = video
      const imageBytes = hasFrame() && width > 0 && height > 0
        ? await canvasSourceToPng(video, { x: 0, y: 0, width, height })
        : undefined
      if (!imageBytes)
        throw new Error('No decoded video frame is currently displayed.')
      return { mode: 'image', offsetMs, imageBytes, mediaType: 'image/png', width, height }
    },
    View: () => (
      <video
        ref={video}
        class={styles.mediaVideo}
        src={url}
        playsinline
        muted
        data-testid={opts.testId}
        onLoadedMetadata={() => {
          // A runtime that decodes no video track of the file reports no error.
          if (video.videoWidth === 0)
            fail()
          else
            measure()
        }}
        onLoadedData={updateShowsFrame}
        onSeeking={updateShowsFrame}
        onSeeked={updateShowsFrame}
        onError={fail}
        onEnded={() => {
          if (!disposed)
            opts.onEnd()
        }}
      />
    ),
    dispose: () => {
      disposed = true
      stop()
      URL.revokeObjectURL(url)
    },
  }
}
