import type { Accessor, JSX } from 'solid-js'
import type { PaneRect } from '~/components/browser/browserGeometry'

/** The picture that a playback shows now: one that the Worker finds by its index, or the image itself. */
export type DisplayedFrame
  = | {
    mode: 'index'
    frameIndex: number
    offsetMs: number
  }
  | {
    mode: 'image'
    offsetMs: number
    imageBytes: Uint8Array
    mediaType: string
    width: number
    height: number
  }

/** What a playback tells the player. */
export interface RecordingPlaybackCallbacks {
  /** The running playback got to this position. */
  onPosition: (atMs: number) => void
  /** The picture at the wanted position shows, so an earlier error is over. */
  onShown: () => void
  /** The running playback got to the end of the recording. */
  onEnd: () => void
  /** The playback cannot go on. `message` says why, for the user. */
  onError: (message: string) => void
}

/**
 * One way to play a recording: in a `<video>` element, or as single pictures on a
 * canvas. The player keeps the bar, the position and the messages, and knows only
 * this interface.
 */
export interface RecordingPlayback {
  /**
   * Show the picture at `atMs`. A running playback goes on from there. The promise
   * never rejects: the callbacks say whether the picture shows.
   */
  show: (atMs: number) => Promise<void>
  /** Play from `fromMs` on, after `show` showed that picture. */
  start: (fromMs: number) => void
  /** Stop a running playback, or one that starts. */
  stop: () => void
  /** The stage has another size. */
  resize: () => void
  /** The index of the shown still, or of the last still before the shown picture; undefined without a picture. */
  frameIndex: Accessor<number | undefined>
  /** The part of the stage that the picture fills; undefined without a picture. */
  pictureRect: Accessor<PaneRect | undefined>
  canSaveFrame: Accessor<boolean>
  /** The picture that shows now; undefined for none. Rejects when the browser cannot give it. */
  frame: () => Promise<DisplayedFrame | undefined>
  /** The element that shows the picture. The player puts it on the stage before each other call. */
  View: () => JSX.Element
  dispose: () => void
}

/** How often the position advances during playback (~30 fps). */
export const PLAYBACK_TICK_MS = 33
