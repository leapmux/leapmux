import type { Component } from 'solid-js'
import type { BrowserActivityEntry, BrowserRecording } from '~/generated/proto/leapmux/v1/browser_pb'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { formatErrorMessage } from '~/lib/errors'
import { errorText } from '~/styles/shared.css'
import { hostOfOrigin } from './BrowserApprovalBanner'
import * as styles from './BrowserPane.css'
import { formatPlayerTime } from './BrowserRecordingPlayer'

/**
 * How many of the newest log entries the drawer reads. The Worker keeps up to
 * 1,000; the drawer reads the log again after every agent action, so it asks
 * for fewer, and says so when the log holds more.
 */
export const ACTIVITY_LIMIT = 200

/** The result of an action that succeeded, as the Worker states it. */
const RESULT_OK = 'ok'

export interface BrowserActivityPanelProps {
  workerId: string
  tabId: string
  /**
   * `BrowserState.activity_seq`, the seq of the newest entry. The drawer reads
   * the log again each time it changes, which every agent action does, even
   * one that changes neither the pages nor the controller.
   */
  activitySeq: bigint
  /**
   * `BrowserState.recording_id`, the recording in progress. The drawer lists
   * the recordings again each time it changes, which a start and a stop do.
   */
  recordingId: string
  /** The name of an agent tab; undefined when this client does not know the tab. */
  agentName: (agentId: string) => string | undefined
  /** Play a finished recording. */
  onPlay: (recording: BrowserRecording) => void
  onClose: () => void
}

/**
 * A read that runs one call at a time. A request while a call runs asks for
 * one more call after it, so a burst of changes costs at most two calls, and
 * the last call reads the newest state. `read` reports its own failure.
 */
function createSerialRead(read: () => Promise<void>): () => void {
  let running = false
  let again = false
  const run = async () => {
    running = true
    try {
      do {
        again = false
        await read()
      } while (again)
    }
    finally {
      running = false
    }
  }
  return () => {
    if (running) {
      again = true
      return
    }
    void run()
  }
}

/** A time of day as `HH:MM:SS`, in this client's time zone, on a 24-hour clock. */
export function formatClockTime(unixMs: bigint): string {
  const time = new Date(Number(unixMs))
  return [
    time.getHours(),
    time.getMinutes(),
    time.getSeconds(),
  ]
    .map(part => String(part).padStart(2, '0'))
    .join(':')
}

/** Why a recording cannot play; undefined when it can. */
function unplayableReason(recording: BrowserRecording): string | undefined {
  if (recording.endUnixMs === 0n)
    return 'The recording still runs. Stop it to play it.'
  if (recording.frameCount === 0)
    return 'The recording holds no frame.'
  return undefined
}

/** A recording's line: when it started, and how long it ran. */
function recordingLabel(recording: BrowserRecording): string {
  const start = formatClockTime(recording.startUnixMs)
  if (recording.endUnixMs === 0n)
    return `${start} · recording now`
  return `${start} · ${formatPlayerTime(Number(recording.endUnixMs - recording.startUnixMs))}`
}

/**
 * The activity drawer of a Browser tab, on the right of the page area: the
 * tab's recordings, then its activity log, newest last.
 *
 * The log lists each action that an agent took in the tab: the time, the
 * agent, the verb and the ref, then the element or the origin, and the result.
 * The drawer reads the log when it opens and again each time the Worker's
 * `activity_seq` changes, and keeps the newest entry in view while the user
 * reads at the end of the list.
 */
export const BrowserActivityPanel: Component<BrowserActivityPanelProps> = (props) => {
  // Undefined until the first read answers.
  const [entries, setEntries] = createSignal<readonly BrowserActivityEntry[]>()
  const [logError, setLogError] = createSignal<string>()
  const [recordings, setRecordings] = createSignal<readonly BrowserRecording[]>([])
  const [recordingsError, setRecordingsError] = createSignal<string>()
  let logEl!: HTMLDivElement
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  /** Whether the log shows its end, so a new entry should stay in view. */
  const readingAtEnd = () => logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight < 8

  const readLog = createSerialRead(async () => {
    try {
      const response = await workerBrowser.inspectBrowser(props.workerId, {
        target: { tabId: props.tabId },
        query: {
          case: 'activity',
          value: { limit: ACTIVITY_LIMIT },
        },
      })
      if (disposed || response.result.case !== 'activity')
        return
      const follow = entries() === undefined || readingAtEnd()
      // The Worker appends an entry whole and never changes it, so an entry
      // read before keeps its object, and with it its row.
      const known = new Map((entries() ?? []).map(entry => [entry.seq, entry]))
      setEntries(response.result.value.entries.map(entry => known.get(entry.seq) ?? entry))
      setLogError(undefined)
      if (follow)
        logEl.scrollTop = logEl.scrollHeight
    }
    catch (err) {
      if (!disposed)
        setLogError(`Cannot read the activity log: ${formatErrorMessage(err)}`)
    }
  })

  const readRecordings = createSerialRead(async () => {
    try {
      const response = await workerBrowser.inspectBrowser(props.workerId, {
        target: { tabId: props.tabId },
        query: { case: 'recordings', value: {} },
      })
      if (disposed || response.result.case !== 'recordings')
        return
      setRecordings(response.result.value.recordings)
      setRecordingsError(undefined)
    }
    catch (err) {
      if (!disposed)
        setRecordingsError(`Cannot list the recordings: ${formatErrorMessage(err)}`)
    }
  })

  // Memos, because the pane reads these from a state that it replaces on
  // every event: an event that leaves them equal reads nothing.
  const workerId = createMemo(() => props.workerId)
  const tabId = createMemo(() => props.tabId)
  const activitySeq = createMemo(() => props.activitySeq)
  const recordingId = createMemo(() => props.recordingId)
  createEffect(on([workerId, tabId, activitySeq], () => readLog()))
  createEffect(on([workerId, tabId, recordingId], () => readRecordings()))

  const actorName = (agentId: string) => agentId
    ? props.agentName(agentId) ?? 'An agent'
    : 'You'

  return (
    <aside class={styles.activityPanel} aria-label="Activity" data-testid="browser-activity-panel">
      <div class={styles.activityHeader}>
        <h2 class={styles.activityHeading}>Activity</h2>
        <IconButton icon={X} size="md" title="Close activity" data-testid="browser-activity-close" onClick={() => props.onClose()} />
      </div>
      <Show when={recordings().length > 0 || recordingsError()}>
        <section class={styles.recordingsSection} data-testid="browser-recordings">
          <h3 class={styles.activityHeading}>Recordings</h3>
          <Show when={recordingsError()}>
            {message => <p class={`${errorText} ${styles.activityNote}`} role="alert">{message()}</p>}
          </Show>
          <ul class={styles.activityList}>
            <For each={recordings()}>
              {recording => (
                <li class={styles.recordingRow} data-testid="browser-recording" data-recording-id={recording.recordingId}>
                  <span class={styles.recordingLabel}>{recordingLabel(recording)}</span>
                  <Tooltip text={unplayableReason(recording) ?? ''}>
                    <button
                      type="button"
                      class={`outline small ${styles.labeledButton}`}
                      data-testid="browser-recording-play"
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
      <div ref={logEl} class={styles.activityLog} data-testid="browser-activity-log">
        <Show when={logError()}>
          {message => <p class={`${errorText} ${styles.activityNote}`} role="alert">{message()}</p>}
        </Show>
        <Show when={entries()}>
          {list => (
            <>
              <Show when={list().length >= ACTIVITY_LIMIT}>
                <p class={styles.activityNote}>{`Showing the newest ${ACTIVITY_LIMIT} actions.`}</p>
              </Show>
              <Show when={list().length > 0} fallback={<p class={styles.activityNote} data-testid="browser-activity-empty">No agent has acted in this tab yet.</p>}>
                <ol class={styles.activityList}>
                  <For each={list()}>
                    {entry => (
                      <li class={styles.activityEntry} data-testid="browser-activity-entry" data-seq={entry.seq.toString()}>
                        <div class={styles.activityLine}>
                          <span class={styles.activityTime}>{formatClockTime(entry.timeUnixMs)}</span>
                          <span class={styles.activityAgent}>{actorName(entry.agentId)}</span>
                          <span class={styles.activityVerb}>
                            {entry.ref
                              ? `${entry.verb} ${entry.ref}`
                              : entry.verb}
                          </span>
                        </div>
                        <div class={`${styles.activityLine} ${styles.activityDetail}`}>
                          <span class={styles.activityTarget}>{entry.element || hostOfOrigin(entry.origin)}</span>
                          <span
                            class={entry.result === RESULT_OK
                              ? styles.activityResult
                              : `${styles.activityResult} ${styles.activityResultFailed}`}
                            data-testid="browser-activity-result"
                          >
                            {entry.result}
                          </span>
                        </div>
                      </li>
                    )}
                  </For>
                </ol>
              </Show>
            </>
          )}
        </Show>
      </div>
    </aside>
  )
}
