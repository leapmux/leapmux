import type { Landmark } from '~/stores/chatLandmarks'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { assertNever } from '~/lib/assertNever'

export type LandmarkRole
  = | 'prompt'
    | 'answer'
    | 'turn-waiting'
    | 'turn-continued'
    | 'turn-interrupted'
    | 'turn-failed'
    | 'agent-error'
    | 'report'
    | 'compaction'
    | 'failed-row'

export type LandmarkLane = 'reader' | 'attention' | 'ambient'

export interface TimelineEntry extends Landmark {
  role: LandmarkRole
  /** Whether the "Errors" filter, error count, scroll-rail density error tint, and `chat.nextError` count the entry. */
  countsAsError: boolean
}

export const LANDMARK_LANES: Record<LandmarkRole, LandmarkLane> = {
  'prompt': 'reader',
  'answer': 'reader',
  'turn-failed': 'attention',
  'agent-error': 'attention',
  'turn-interrupted': 'attention',
  'turn-waiting': 'attention',
  'turn-continued': 'ambient',
  'report': 'ambient',
  'compaction': 'ambient',
  'failed-row': 'ambient',
}

export const LANDMARK_PRIORITY: Record<LandmarkRole, number> = {
  'prompt': 3,
  'answer': 2,
  'turn-failed': 7,
  'agent-error': 6,
  'turn-interrupted': 5,
  'turn-waiting': 4,
  'turn-continued': 1,
  'report': 1,
  'compaction': 1,
  'failed-row': 2,
}

function classifyRole(
  landmark: Landmark,
  nextActedByReader: boolean,
): { role: LandmarkRole, nextReaderAction?: boolean } | null {
  switch (landmark.kind) {
    case LandmarkKind.USER_MESSAGE:
      return { role: 'prompt', nextReaderAction: true }
    case LandmarkKind.CONTROL_RESPONSE:
      return { role: 'answer', nextReaderAction: true }
    case LandmarkKind.TURN_END: {
      let role: LandmarkRole
      if (landmark.completion === MessageCompletion.ERROR)
        role = 'turn-failed'
      else if (landmark.completion === MessageCompletion.INTERRUPTED)
        role = 'turn-interrupted'
      else
        role = nextActedByReader ? 'turn-waiting' : 'turn-continued'
      return { role, nextReaderAction: false }
    }
    case LandmarkKind.SUBAGENT_REPORT:
      return { role: 'report', nextReaderAction: false }
    case LandmarkKind.COMPACTION:
      return { role: 'compaction' }
    case LandmarkKind.AGENT_ERROR:
      return { role: 'agent-error', nextReaderAction: false }
    case LandmarkKind.FAILED_ROW:
      return { role: 'failed-row' }
    case LandmarkKind.UNSPECIFIED:
      return null
    default:
      return assertNever(landmark.kind)
  }
}

function markGroupErrors(entries: TimelineEntry[], start: number, end: number): void {
  if (start >= end)
    return
  let firstAgentError = -1
  let turnFailedIndex = -1
  for (let i = start; i < end; i++) {
    const role = entries[i]!.role
    if (role === 'agent-error' && firstAgentError === -1)
      firstAgentError = i
    if (role === 'turn-failed')
      turnFailedIndex = i
  }
  if (firstAgentError !== -1) {
    entries[firstAgentError]!.countsAsError = true
    return
  }
  if (turnFailedIndex !== -1) {
    entries[turnFailedIndex]!.countsAsError = true
    return
  }
  for (let i = start; i < end; i++) {
    if (entries[i]!.role === 'failed-row')
      entries[i]!.countsAsError = true
  }
}

/**
 * Derive the timeline entries (with roles and per-turn error counts) from stored landmarks.
 * Runs in O(n) in two linear passes: backward for turn-waiting vs turn-continued, forward
 * for turn-group error consolidation.
 */
export function timelineEntries(landmarks: readonly Landmark[], agentWorking: boolean): TimelineEntry[] {
  const n = landmarks.length
  if (n === 0)
    return []

  const reversed: TimelineEntry[] = []
  let nextActedByReader = !agentWorking
  for (let i = n - 1; i >= 0; i--) {
    const landmark = landmarks[i]!
    const classified = classifyRole(landmark, nextActedByReader)
    if (!classified)
      continue
    if (classified.nextReaderAction !== undefined)
      nextActedByReader = classified.nextReaderAction
    reversed.push({
      ...landmark,
      role: classified.role,
      countsAsError: false,
    })
  }
  reversed.reverse()

  let groupStart = 0
  for (let i = 0; i < reversed.length; i++) {
    const entry = reversed[i]!
    if (entry.kind === LandmarkKind.USER_MESSAGE && i > groupStart) {
      markGroupErrors(reversed, groupStart, i)
      groupStart = i
    }
    if (entry.kind === LandmarkKind.TURN_END) {
      markGroupErrors(reversed, groupStart, i + 1)
      groupStart = i + 1
    }
  }
  if (groupStart < reversed.length)
    markGroupErrors(reversed, groupStart, reversed.length)

  return reversed
}
