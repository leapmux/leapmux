import type { TimelineEntry } from './landmark'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { largestIndexWhere } from '~/lib/binarySearch'

export type EpisodeState = 'working' | 'waiting' | 'failed' | 'interrupted' | 'done'

export interface Episode {
  /** The prompt that starts the episode. Absent for the landmarks before the first prompt. */
  start: TimelineEntry | undefined
  /** The landmarks of the episode after `start`, ascending. */
  entries: readonly TimelineEntry[]
  /** The sequence of `start`, or of the first entry when the episode has no start. */
  firstSeq: bigint
  startAtMs: number
  endAtMs: number
  /** Count of TURN_END landmarks in the episode. */
  turns: number
  /** Count of SUBAGENT_REPORT landmarks in the episode. */
  reports: number
  /** Count of entries whose `countsAsError` is true. */
  errors: number
  state: EpisodeState
}

function resolveEpisodeState(
  entries: readonly TimelineEntry[],
  isLast: boolean,
  agentWorking: boolean,
): EpisodeState {
  for (let i = entries.length - 1; i >= 0; i--) {
    const entry = entries[i]!
    if (entry.kind !== LandmarkKind.TURN_END && entry.kind !== LandmarkKind.AGENT_ERROR)
      continue
    if (entry.role === 'turn-failed' || entry.role === 'agent-error')
      return 'failed'
    if (entry.role === 'turn-interrupted')
      return 'interrupted'
    if (entry.role === 'turn-waiting')
      return isLast ? 'waiting' : 'done'
    // turn-continued
    return isLast && agentWorking
      ? 'working'
      : 'done'
  }
  return isLast && agentWorking
    ? 'working'
    : 'done'
}

/**
 * Group timeline entries into episodes. Each `USER_MESSAGE` starts a new episode;
 * landmarks before the first prompt form an opening episode with `start: undefined`.
 */
export function buildEpisodes(entries: readonly TimelineEntry[], agentWorking: boolean): Episode[] {
  if (entries.length === 0)
    return []

  const groups: Array<{ start: TimelineEntry | undefined, entries: TimelineEntry[] }> = []
  for (const entry of entries) {
    if (entry.kind === LandmarkKind.USER_MESSAGE) {
      groups.push({ start: entry, entries: [] })
    }
    else {
      let current = groups[groups.length - 1]
      if (!current) {
        current = { start: undefined, entries: [] }
        groups.push(current)
      }
      current.entries.push(entry)
    }
  }

  return groups.map((group, idx) => {
    const isLast = idx === groups.length - 1
    const first = group.start ?? group.entries[0]!
    const last = group.entries.length > 0
      ? group.entries[group.entries.length - 1]!
      : first
    let turns = 0
    let reports = 0
    let errors = 0
    for (const entry of group.entries) {
      if (entry.kind === LandmarkKind.TURN_END)
        turns++
      if (entry.kind === LandmarkKind.SUBAGENT_REPORT)
        reports++
      if (entry.countsAsError)
        errors++
    }
    return {
      start: group.start,
      entries: group.entries,
      firstSeq: first.seq,
      startAtMs: first.atMs,
      endAtMs: last.atMs,
      turns,
      reports,
      errors,
      state: resolveEpisodeState(group.entries, isLast, agentWorking),
    }
  })
}

/**
 * Index of the last episode whose `firstSeq` is at or below `seq`, 0 when `seq` is below
 * every episode, and -1 when `episodes` is empty.
 */
export function episodeIndexAt(episodes: readonly Episode[], seq: bigint): number {
  if (episodes.length === 0)
    return -1
  return largestIndexWhere(episodes.length, i => episodes[i]!.firstSeq <= seq)
}
