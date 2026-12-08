import type { Component } from 'solid-js'
import type { BrowserActivityEntry, BrowserRecording } from '~/generated/proto/leapmux/v1/browser_pb'
import ClipboardList from 'lucide-solid/icons/clipboard-list'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerBrowser } from '~/api/workerRpc'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { BROWSER_ACTIVITY_MAX_ENTRIES } from '~/generated/contracts/browser-activity'
import { formatErrorMessage } from '~/lib/errors'
import { extractUrlHost } from '~/lib/url'
import { errorText } from '~/styles/shared.css'
import * as styles from './BrowserPane.css'
import { formatPlayerTime } from './browserRecordingReader'

function hostOfOrigin(origin: string): string {
  return extractUrlHost(origin) || origin
}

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
  /** Whether a diagnostic report can be saved right now. */
  canSaveDiagnosticReport?: boolean | undefined
  /** Save a diagnostic report artifact for the active page. */
  onSaveDiagnosticReport?: (() => void) | undefined
  onClose: () => void
}

/**
 * A read that runs one call at a time. A request while a call runs asks for
 * one more call after it, so a burst of changes costs at most two calls, and
 * the last call reads the newest state. `read` reports its own failure.
 */
function createSerialRead(read: () => Promise<void>, isDisposed: () => boolean): () => void {
  let running = false
  let again = false
  const run = async () => {
    running = true
    try {
      while (!isDisposed()) {
        again = false
        await read()
        if (!again)
          break
      }
    }
    finally {
      running = false
    }
  }
  return () => {
    if (isDisposed())
      return
    if (running) {
      again = true
      return
    }
    void run().catch(() => {})
  }
}

/**
 * Reuse existing entry references for unchanged seqs in a full snapshot without
 * allocating a map; both lists are sorted by ascending seq.
 */
function mergeSortedEntries(
  prev: readonly BrowserActivityEntry[] | undefined,
  incoming: readonly BrowserActivityEntry[],
): BrowserActivityEntry[] {
  if (!prev || prev.length === 0 || incoming.length === 0 || incoming.at(-1)!.seq < prev.at(-1)!.seq)
    return [...incoming]
  const merged: BrowserActivityEntry[] = []
  let pi = 0
  for (const entry of incoming) {
    while (pi < prev.length && prev[pi]!.seq < entry.seq)
      pi++
    merged.push(pi < prev.length && prev[pi]!.seq === entry.seq
      ? prev[pi]!
      : entry)
  }
  return merged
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

  const isDisposed = () => disposed

  const readLog = createSerialRead(async () => {
    const targetWorkerId = props.workerId
    const targetTabId = props.tabId
    const targetSeq = props.activitySeq
    const isCurrent = () => !disposed && props.workerId === targetWorkerId && props.tabId === targetTabId
    const prev = entries()
    const lastSeq = prev && prev.length > 0
      ? prev.at(-1)!.seq
      : 0n
    const delta = prev !== undefined && targetSeq > lastSeq
      ? Number(targetSeq - lastSeq)
      : 0
    const incremental = delta > 0 && delta < BROWSER_ACTIVITY_MAX_ENTRIES
    const limit = incremental
      ? Math.min(BROWSER_ACTIVITY_MAX_ENTRIES, delta + 1)
      : BROWSER_ACTIVITY_MAX_ENTRIES
    try {
      const response = await workerBrowser.inspectBrowser(targetWorkerId, {
        target: { tabId: targetTabId },
        query: {
          case: 'activity',
          value: { limit },
        },
      })
      if (!isCurrent() || response.result.case !== 'activity')
        return
      const incoming = response.result.value.entries
      let nextEntries: BrowserActivityEntry[]
      if (incremental && prev !== undefined) {
        const hasGap = incoming.length >= limit && incoming[0]!.seq > lastSeq + 1n
        if (hasGap) {
          const full = await workerBrowser.inspectBrowser(targetWorkerId, {
            target: { tabId: targetTabId },
            query: {
              case: 'activity',
              value: { limit: BROWSER_ACTIVITY_MAX_ENTRIES },
            },
          })
          if (!isCurrent() || full.result.case !== 'activity')
            return
          nextEntries = mergeSortedEntries(prev, full.result.value.entries)
        }
        else if (incoming.length === 0) {
          nextEntries = []
        }
        else if (prev.length > 0 && incoming.at(-1)!.seq < lastSeq) {
          nextEntries = [...incoming]
        }
        else {
          const added = incoming.filter(entry => entry.seq > lastSeq)
          const merged = added.length > 0
            ? [
                ...prev,
                ...added,
              ]
            : [...prev]
          nextEntries = merged.length > BROWSER_ACTIVITY_MAX_ENTRIES
            ? merged.slice(merged.length - BROWSER_ACTIVITY_MAX_ENTRIES)
            : merged
        }
      }
      else {
        nextEntries = mergeSortedEntries(prev, incoming)
      }
      const follow = entries() === undefined || readingAtEnd()
      setEntries(nextEntries)
      setLogError(undefined)
      if (follow)
        logEl.scrollTop = logEl.scrollHeight
    }
    catch (err) {
      if (isCurrent())
        setLogError(`Cannot read the activity log: ${formatErrorMessage(err)}`)
    }
  }, isDisposed)

  const readRecordings = createSerialRead(async () => {
    const targetWorkerId = props.workerId
    const targetTabId = props.tabId
    const isCurrent = () => !disposed && props.workerId === targetWorkerId && props.tabId === targetTabId
    try {
      const response = await workerBrowser.inspectBrowser(targetWorkerId, {
        target: { tabId: targetTabId },
        query: { case: 'recordings', value: {} },
      })
      if (!isCurrent() || response.result.case !== 'recordings')
        return
      setRecordings(response.result.value.recordings)
      setRecordingsError(undefined)
    }
    catch (err) {
      if (isCurrent())
        setRecordingsError(`Cannot list the recordings: ${formatErrorMessage(err)}`)
    }
  }, isDisposed)

  // Memos, because the pane reads these from a state that it replaces on
  // every event: an event that leaves them equal reads nothing.
  const workerId = createMemo(() => props.workerId)
  const tabId = createMemo(() => props.tabId)
  const activitySeq = createMemo(() => props.activitySeq)
  const recordingId = createMemo(() => props.recordingId)
  createEffect(on([workerId, tabId], () => {
    setEntries(undefined)
    setLogError(undefined)
    setRecordings([])
    setRecordingsError(undefined)
  }, { defer: true }))
  createEffect(on([workerId, tabId, activitySeq], () => readLog()))
  createEffect(on([workerId, tabId, recordingId], () => readRecordings()))

  const actorName = (agentId: string) => agentId
    ? props.agentName(agentId) ?? 'An agent'
    : 'You'

  return (
    <aside class={styles.activityPanel} aria-label="Activity" data-testid="browser-activity-panel">
      <div class={styles.activityHeader}>
        <h2 class={styles.activityHeading}>Activity</h2>
        <div class={styles.pickHeaderActions}>
          <Show when={props.onSaveDiagnosticReport}>
            {saveReport => (
              <IconButton
                icon={ClipboardList}
                size="md"
                title="Save diagnostic report"
                data-testid="browser-activity-save-diagnostic-report"
                state={props.canSaveDiagnosticReport
                  ? IconButtonState.Enabled
                  : IconButtonState.Disabled}
                onClick={() => saveReport()()}
              />
            )}
          </Show>
          <IconButton icon={X} size="md" title="Close activity" data-testid="browser-activity-close" onClick={() => props.onClose()} />
        </div>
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
          )}
        </Show>
      </div>
    </aside>
  )
}
