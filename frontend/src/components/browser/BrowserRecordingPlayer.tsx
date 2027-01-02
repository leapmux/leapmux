import type { Component } from 'solid-js'
import type { SaveRecordingFramePayload } from '~/components/media/MediaRecordingPlayer'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import { workerBrowser } from '~/api/workerRpc'
import { MediaRecordingPlayer } from '~/components/media/MediaRecordingPlayer'

export interface BrowserRecordingPlayerProps {
  workerId: string
  tabId: string
  /** A finished recording of the tab. */
  recording: MediaRecordingSummary
  /** Whether the workspace is archived (disables saving frames/clips). */
  archived?: boolean | undefined
  /** Injectable codec check for tests. */
  canPlayFmp4Video?: (() => boolean) | undefined
  /** Save the exact currently displayed frame to Artifacts. */
  onSaveFrame?: ((payload: SaveRecordingFramePayload) => Promise<void>) | undefined
  /** Save an fMP4 clip (`<= 10 MiB`) to Artifacts. */
  onSaveClip?: ((req: { recordingId: string, startOffsetMs: number, endOffsetMs: number }) => Promise<void>) | undefined
  onClose: () => void
}

/**
 * Browser tab wrapper over the shared codec-aware `MediaRecordingPlayer`.
 * Preserves `data-testid="browser-recording-player"` and `data-frame-index`
 * for Browser unit tests and Playwright E2E helpers.
 */
export const BrowserRecordingPlayer: Component<BrowserRecordingPlayerProps> = props => (
  <MediaRecordingPlayer
    recordingId={props.recording.recordingId}
    startUnixMs={props.recording.startUnixMs}
    endUnixMs={props.recording.endUnixMs}
    archived={props.archived}
    testIdPrefix="browser-recording"
    canPlayFmp4Video={props.canPlayFmp4Video}
    readRecording={read => workerBrowser.readBrowserRecording(props.workerId, { tabId: props.tabId, read })}
    onSaveFrame={props.onSaveFrame}
    onSaveClip={props.onSaveClip}
    onClose={props.onClose}
  />
)
