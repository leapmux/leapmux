import type { JSX } from 'solid-js'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import { For, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { formatPlayerTime } from '~/components/media/mediaRecordingReader'
import { errorText } from '~/styles/shared.css'
import * as styles from './BrowserPane.css'
import { formatClockTime } from './clockTime'

export interface RecordingsSectionProps {
  recordings: readonly MediaRecordingSummary[]
  /** Why the last read failed; undefined after a read that succeeded. */
  error: string | undefined
  /** Prefix for the `data-testid` attributes, such as `browser`. */
  testIdPrefix: string
  /** Play a finished recording. */
  onPlay: (recording: MediaRecordingSummary) => void
}

/** Why a recording cannot play; undefined when it can. */
function unplayableReason(recording: MediaRecordingSummary): string | undefined {
  if (recording.endUnixMs === 0n)
    return 'The recording still runs. Stop it to play it.'
  if (recording.frameCount === 0)
    return 'The recording holds no frame.'
  return undefined
}

/** A recording's line: when it started, and how long it ran. */
function recordingLabel(recording: MediaRecordingSummary): string {
  const start = formatClockTime(recording.startUnixMs)
  if (recording.endUnixMs === 0n)
    return `${start} · recording now`
  return `${start} · ${formatPlayerTime(Number(recording.endUnixMs - recording.startUnixMs))}`
}

/** The recordings of a Browser tab or of a Computer tab, above the log of its activity drawer. Renders nothing for a tab without one. */
export function RecordingsSection(props: RecordingsSectionProps): JSX.Element {
  return (
    <Show when={props.recordings.length > 0 || props.error}>
      <section class={styles.recordingsSection} data-testid={`${props.testIdPrefix}-recordings`}>
        <h3 class={styles.activityHeading}>Recordings</h3>
        <Show when={props.error}>
          {message => <p class={`${errorText} ${styles.activityNote}`} role="alert">{message()}</p>}
        </Show>
        <ul class={styles.activityList}>
          <For each={props.recordings}>
            {recording => (
              <li class={styles.recordingRow} data-testid={`${props.testIdPrefix}-recording`} data-recording-id={recording.recordingId}>
                <span class={styles.recordingLabel}>{recordingLabel(recording)}</span>
                <Tooltip text={unplayableReason(recording) ?? ''}>
                  <button
                    type="button"
                    class={`outline small ${styles.labeledButton}`}
                    data-testid={`${props.testIdPrefix}-recording-play`}
                    disabled={unplayableReason(recording) !== undefined}
                    onClick={() => props.onPlay(recording)}
                  >
                    Play
                  </button>
                </Tooltip>
              </li>
            )}
          </For>
        </ul>
      </section>
    </Show>
  )
}
