import type { Episode } from './episodes'
import type { TimelineEntry } from './landmark'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { episodeIndexAt } from './episodes'
import { LANDMARK_LANES } from './landmark'

export const OUTLINE_PANEL_MIN_WIDTH_PX = 560
export const OUTLINE_PANEL_WIDTH_PX = 340

export type OutlineFilter = 'all' | 'attention' | 'errors' | 'reports'

export interface OutlineCloseOptions {
  /** Return focus to the episode header toggle after closing. Defaults to true. */
  restoreFocus?: boolean
}

export interface SinceCounts {
  turns: number
  errors: number
}

export type OutlineRow
  = | { kind: 'episode', episode: Episode, index: number, expanded: boolean }
    | { kind: 'entry', entry: TimelineEntry }
    | { kind: 'since', atMs: number, turns: number, errors: number }

/** True when a message list of this width shows the outline as a drop-down sheet. */
export function outlineIsSheet(listWidthPx: number): boolean {
  return listWidthPx < OUTLINE_PANEL_MIN_WIDTH_PX
}

/** Count turns and errors strictly after `returnPointSeq`, skipping episodes before the return point. */
export function countSince(episodes: readonly Episode[], returnPointSeq: bigint): SinceCounts {
  let turns = 0
  let errors = 0
  const startIdx = Math.max(0, episodeIndexAt(episodes, returnPointSeq))
  for (let i = startIdx; i < episodes.length; i++) {
    const episode = episodes[i]!
    for (const entry of episode.entries) {
      if (entry.seq <= returnPointSeq)
        continue
      if (entry.kind === LandmarkKind.TURN_END)
        turns++
      if (entry.countsAsError)
        errors++
    }
  }
  return { turns, errors }
}

function rowHasContentAfter(row: OutlineRow, seq: bigint): boolean {
  if (row.kind === 'entry')
    return row.entry.seq > seq
  if (row.kind === 'episode') {
    if (row.episode.firstSeq > seq)
      return true
    // When collapsed, unread child entries belong under this episode so the divider follows it;
    // when expanded, those child entries precede the read ones and take the divider at the exact entry.
    if (!row.expanded) {
      const lastSeq = row.episode.entries.at(-1)?.seq
      return lastSeq !== undefined && lastSeq > seq
    }
    return false
  }
  return false
}

/** Build the descending (newest-first) outline rows for the given filter, expansion set (keyed by episode.firstSeq), prompt matcher, and return point. */
export function outlineRows(input: {
  episodes: readonly Episode[]
  filter: OutlineFilter
  expanded: ReadonlySet<bigint>
  promptMatches: ((episode: Episode) => boolean) | undefined
  returnPoint: { seq: bigint, atMs: number } | undefined
  sinceCounts?: SinceCounts | undefined
}): OutlineRow[] {
  const { episodes, filter, expanded, promptMatches, returnPoint, sinceCounts } = input
  if (episodes.length === 0)
    return []

  const rows: OutlineRow[] = []

  for (let index = episodes.length - 1; index >= 0; index--) {
    const episode = episodes[index]!
    if (promptMatches !== undefined) {
      if (episode.start === undefined || !promptMatches(episode))
        continue
    }
    if (filter === 'all') {
      const isExpanded = expanded.has(episode.firstSeq)
      rows.push({
        kind: 'episode',
        episode,
        index,
        expanded: isExpanded,
      })
      if (isExpanded) {
        for (let i = episode.entries.length - 1; i >= 0; i--)
          rows.push({ kind: 'entry', entry: episode.entries[i]! })
      }
    }
    else {
      for (let i = episode.entries.length - 1; i >= 0; i--) {
        const entry = episode.entries[i]!
        if (filter === 'attention' && LANDMARK_LANES[entry.role] === 'attention')
          rows.push({ kind: 'entry', entry })
        else if (filter === 'errors' && entry.countsAsError)
          rows.push({ kind: 'entry', entry })
        else if (filter === 'reports' && entry.role === 'report')
          rows.push({ kind: 'entry', entry })
      }
    }
  }

  if (returnPoint !== undefined) {
    let lastUnreadIdx = -1
    for (let i = rows.length - 1; i >= 0; i--) {
      if (rowHasContentAfter(rows[i]!, returnPoint.seq)) {
        lastUnreadIdx = i
        break
      }
    }
    if (lastUnreadIdx !== -1) {
      const counts = sinceCounts ?? countSince(episodes, returnPoint.seq)
      rows.splice(lastUnreadIdx + 1, 0, {
        kind: 'since',
        atMs: returnPoint.atMs,
        turns: counts.turns,
        errors: counts.errors,
      })
    }
  }

  return rows
}
