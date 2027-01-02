import type { Component } from 'solid-js'
import type { ComputerAuditEntry } from '~/generated/proto/leapmux/v1/computer_pb'
import type { MediaRecordingSummary } from '~/generated/proto/leapmux/v1/media_pb'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerComputer } from '~/api/workerRpc'
import { formatClockTime } from '~/components/browser/clockTime'
import { pickHeaderActions } from '~/components/browser/PickPopover.css'
import { RecordingsSection } from '~/components/browser/RecordingsSection'
import { ClippedText } from '~/components/common/ClippedText'
import { IconButton } from '~/components/common/IconButton'
import { ComputerAuditActorKind, ComputerAuditEventKind } from '~/generated/proto/leapmux/v1/storage_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createSerialRead } from '~/lib/serialRead'
import { errorText } from '~/styles/shared.css'
import * as styles from './ComputerPane.css'

export interface ComputerActivityPanelProps {
  workerId: string
  tabId: string
  sessionGeneration: bigint
  /**
   * `ComputerState.audit_seq`, the number of the newest entry. The panel reads the log
   * again each time it changes.
   */
  auditSeq: bigint
  /**
   * The session shows its desktop. The Worker refuses a list of the recordings while
   * Computer Use is disabled, so the panel reads the list again when this becomes true.
   */
  live: boolean
  recording: boolean
  activeRecordingId: string
  agentName: (agentId: string) => string | undefined
  onPlay: (recording: MediaRecordingSummary) => void
  onClose: () => void
}

function actorLabel(kind: ComputerAuditActorKind, actorId: string, resolveAgent: (id: string) => string | undefined): string {
  switch (kind) {
    case ComputerAuditActorKind.AGENT:
      return resolveAgent(actorId) ?? (actorId || 'Agent')
    case ComputerAuditActorKind.VIEWER:
      return 'You'
    case ComputerAuditActorKind.LOCAL:
      return 'Local user'
    case ComputerAuditActorKind.SYSTEM:
      return 'System'
    default:
      return actorId || 'System'
  }
}

function eventKindLabel(kind: ComputerAuditEventKind): string {
  switch (kind) {
    case ComputerAuditEventKind.SESSION_OPEN:
      return 'Session opened'
    case ComputerAuditEventKind.SESSION_CLOSE:
      return 'Session closed'
    case ComputerAuditEventKind.LEASE_CHANGE:
      return 'Control'
    case ComputerAuditEventKind.ACTION:
      return 'Action'
    case ComputerAuditEventKind.HANDOFF:
      return 'Handoff'
    case ComputerAuditEventKind.PRIVATE_ENTRY:
      return 'Private Entry'
    case ComputerAuditEventKind.POLICY_CHANGE:
      return 'Policy'
    case ComputerAuditEventKind.PAUSE:
      return 'Paused'
    case ComputerAuditEventKind.INTERRUPTION:
      return 'Interruption'
    default:
      return 'Event'
  }
}

const AGENT_ID = /\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b/g

/** The text of an entry, with the title of each agent that is open instead of its ID. */
function detailText(entry: ComputerAuditEntry, resolveAgent: (id: string) => string | undefined): string {
  const detail = entry.detail.replace(AGENT_ID, id => resolveAgent(id) ?? id)
  return [entry.surfaceApp, detail].filter(Boolean).join(' · ')
}

/**
 * Redacted live Audit & Action Log plus Recordings list drawer.
 */
export const ComputerActivityPanel: Component<ComputerActivityPanelProps> = (props) => {
  const [entries, setEntries] = createSignal<readonly ComputerAuditEntry[]>()
  const [logError, setLogError] = createSignal<string>()
  const [recordings, setRecordings] = createSignal<readonly MediaRecordingSummary[]>([])
  const [recordingsError, setRecordingsError] = createSignal<string>()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  // One read at a time: an agent that acts gives a new entry for each action.
  const refreshLog = createSerialRead(async () => {
    const workerId = props.workerId
    const tabId = props.tabId
    if (!workerId || !tabId)
      return
    try {
      // The reply also holds the entries that concern no tab, such as a change of the policy.
      const resp = await workerComputer.listComputerAuditLog(workerId, { tabId, limit: 100, beforeSeq: 0n })
      if (disposed || props.workerId !== workerId || props.tabId !== tabId)
        return
      setEntries(resp.entries)
      setLogError(undefined)
    }
    catch (err) {
      if (!disposed && props.workerId === workerId && props.tabId === tabId)
        setLogError(`Cannot read the audit log: ${formatErrorMessage(err)}`)
    }
  }, () => disposed)

  const refreshRecordings = createSerialRead(async () => {
    const workerId = props.workerId
    const tabId = props.tabId
    if (!workerId || !tabId)
      return
    try {
      const resp = await workerComputer.listComputerRecordings(workerId, { tabId })
      if (disposed || props.workerId !== workerId || props.tabId !== tabId)
        return
      setRecordings(resp.recordings)
      setRecordingsError(undefined)
    }
    catch (err) {
      if (!disposed && props.workerId === workerId && props.tabId === tabId)
        setRecordingsError(`Cannot list recordings: ${formatErrorMessage(err)}`)
    }
  }, () => disposed)

  const refreshAll = () => {
    refreshLog()
    refreshRecordings()
  }

  const workerId = createMemo(() => props.workerId)
  const tabId = createMemo(() => props.tabId)
  const generation = createMemo(() => props.sessionGeneration)
  const auditSeq = createMemo(() => props.auditSeq)
  const recordingKey = createMemo(() => `${props.live}:${props.recording}:${props.activeRecordingId}`)

  createEffect(on([workerId, tabId], () => {
    setEntries(undefined)
    setLogError(undefined)
    setRecordings([])
    setRecordingsError(undefined)
  }, { defer: true }))

  createEffect(on([workerId, tabId, generation, auditSeq], refreshLog))
  createEffect(on([workerId, tabId, recordingKey], refreshRecordings))

  return (
    <aside class={styles.activityPanel} aria-label="Computer Activity" data-testid="computer-activity-panel">
      <div class={styles.activityHeader}>
        <h2 class={styles.activityHeading}>Activity &amp; Recordings</h2>
        <div class={pickHeaderActions}>
          <IconButton
            icon={RefreshCw}
            size="md"
            title="Refresh"
            data-testid="computer-activity-refresh"
            onClick={refreshAll}
          />
          <IconButton
            icon={X}
            size="md"
            title="Close Activity"
            data-testid="computer-activity-close"
            onClick={() => props.onClose()}
          />
        </div>
      </div>

      <RecordingsSection
        recordings={recordings()}
        error={recordingsError()}
        testIdPrefix="computer"
        onPlay={recording => props.onPlay(recording)}
      />

      <div class={styles.activityLog} data-testid="computer-audit-log">
        <Show when={logError()}>
          {msg => <p class={`${errorText} ${styles.activityNote}`} role="alert">{msg()}</p>}
        </Show>
        <Show when={entries()}>
          {list => (
            <Show
              when={list().length > 0}
              fallback={<p class={styles.activityNote} data-testid="computer-audit-empty">No Computer Use events recorded yet.</p>}
            >
              <ol class={styles.activityList}>
                <For each={list()}>
                  {entry => (
                    <li class={styles.activityEntry} data-testid="computer-audit-entry" data-seq={entry.seq.toString()}>
                      <div class={styles.activityLine}>
                        <span class={styles.activityTime}>{formatClockTime(entry.occurredUnixMs)}</span>
                        <ClippedText text={actorLabel(entry.actorKind, entry.actorId, props.agentName)} focusWhenClipped />
                        <span class={styles.activityEventKind}>{eventKindLabel(entry.eventKind)}</span>
                      </div>
                      <Show when={entry.surfaceApp || entry.detail}>
                        <div class={styles.activityDetail}>
                          {detailText(entry, props.agentName)}
                        </div>
                      </Show>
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
