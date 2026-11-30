import type { Landmark } from '~/stores/chatLandmarks'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { buildEpisodes } from './episodes'
import { timelineEntries } from './landmark'
import { outlineIsSheet, outlineRows } from './outlineModel'

function lm(seq: number, kind: LandmarkKind, completion = MessageCompletion.UNSPECIFIED): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    completion,
    atMs: new Date(2026, 10, 26, 13, seq).getTime(),
  }
}

describe('outlineIsSheet', () => {
  it('is true at 559 px and false at 560 px', () => {
    expect(outlineIsSheet(559)).toBe(true)
    expect(outlineIsSheet(560)).toBe(false)
  })
})

describe('outlineRows', () => {
  const episodes = buildEpisodes(timelineEntries([
    lm(1, LandmarkKind.USER_MESSAGE),
    lm(2, LandmarkKind.SUBAGENT_REPORT),
    lm(3, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
    lm(4, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    lm(5, LandmarkKind.USER_MESSAGE),
    lm(6, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
    lm(7, LandmarkKind.AGENT_ERROR),
    lm(8, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    lm(9, LandmarkKind.USER_MESSAGE),
    lm(10, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
  ], false), false)

  it('returns an empty list when there are no episodes', () => {
    expect(outlineRows({
      episodes: [],
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })).toEqual([])
  })

  it('lists one row per episode when filter is all and nothing is expanded', () => {
    const rows = outlineRows({
      episodes,
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })
    expect(rows.map(r => (r.kind === 'episode'
      ? r.episode.firstSeq
      : null))).toEqual([1n, 5n, 9n])
  })

  it('lists entries after an expanded episode', () => {
    const rows = outlineRows({
      episodes,
      filter: 'all',
      expanded: new Set([1n]),
      promptMatches: undefined,
      returnPoint: undefined,
    })
    expect(rows.map(r => (r.kind === 'episode'
      ? `ep:${r.episode.firstSeq}`
      : r.kind === 'entry'
        ? `en:${r.entry.seq}`
        : 'since')))
      .toEqual([
        'ep:1',
        'en:2',
        'en:3',
        'en:4',
        'ep:5',
        'ep:9',
      ])
  })

  it('lists only attention-lane entries under attention with no episode rows', () => {
    const rows = outlineRows({
      episodes,
      filter: 'attention',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })
    expect(rows.every(r => r.kind === 'entry')).toBe(true)
    expect(rows.map(r => (r.kind === 'entry'
      ? r.entry.seq
      : null))).toEqual([4n, 7n, 8n, 10n])
  })

  it('lists entries with countsAsError under errors: failed row of complete turn, agent error of failed turn, and no interrupted turn', () => {
    const rows = outlineRows({
      episodes,
      filter: 'errors',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })
    expect(rows.map(r => (r.kind === 'entry'
      ? r.entry.seq
      : null))).toEqual([3n, 7n])
  })

  it('lists report entries under reports', () => {
    const rows = outlineRows({
      episodes,
      filter: 'reports',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })
    expect(rows.map(r => (r.kind === 'entry'
      ? r.entry.seq
      : null))).toEqual([2n])
  })

  it('applies a prompt filter to episodes and flat filters, excluding episodes with no start', () => {
    const withOpening = buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.SUBAGENT_REPORT),
      lm(2, LandmarkKind.USER_MESSAGE),
      lm(3, LandmarkKind.SUBAGENT_REPORT),
      lm(4, LandmarkKind.USER_MESSAGE),
      lm(5, LandmarkKind.SUBAGENT_REPORT),
    ], false), false)

    // Without promptMatches, the episode with no start shows.
    expect(outlineRows({
      episodes: withOpening,
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: undefined,
    })).toHaveLength(3)

    // With promptMatches, an episode with no start never matches.
    const matched = outlineRows({
      episodes: withOpening,
      filter: 'all',
      expanded: new Set(),
      promptMatches: ep => ep.firstSeq === 4n,
      returnPoint: undefined,
    })
    expect(matched.map(r => (r.kind === 'episode'
      ? r.episode.firstSeq
      : null))).toEqual([4n])

    const flatMatched = outlineRows({
      episodes: withOpening,
      filter: 'reports',
      expanded: new Set(),
      promptMatches: ep => ep.firstSeq === 4n,
      returnPoint: undefined,
    })
    expect(flatMatched.map(r => (r.kind === 'entry'
      ? r.entry.seq
      : null))).toEqual([5n])
  })

  it('places a since row before the first row above returnPoint, counting failed turns once, and omits it at the tail', () => {
    const atMs = new Date(2026, 10, 26, 13, 4).getTime()
    const rows = outlineRows({
      episodes,
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: { seq: 4n, atMs },
    })
    expect(rows[0]?.kind).toBe('episode')
    expect(rows[1]).toEqual({
      kind: 'since',
      atMs,
      turns: 2,
      errors: 1,
    })
    expect(rows[2]?.kind).toBe('episode')

    const atTail = outlineRows({
      episodes,
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: { seq: 10n, atMs },
    })
    expect(atTail.some(r => r.kind === 'since')).toBe(false)
  })

  it('places a since row before a collapsed episode containing unread turns, and inside it when expanded', () => {
    const atMs = new Date(2026, 10, 26, 13, 6).getTime()
    // Episode 2 starts at seq 5 and has entries 6, 7, 8. Return point is seq 6 (mid-episode).
    const collapsed = outlineRows({
      episodes: episodes.slice(0, 2),
      filter: 'all',
      expanded: new Set(),
      promptMatches: undefined,
      returnPoint: { seq: 6n, atMs },
    })
    expect(collapsed.map(r => (r.kind === 'episode'
      ? `ep:${r.episode.firstSeq}`
      : r.kind === 'entry'
        ? `en:${r.entry.seq}`
        : 'since'))).toEqual(['ep:1', 'since', 'ep:5'])

    const expanded = outlineRows({
      episodes: episodes.slice(0, 2),
      filter: 'all',
      expanded: new Set([5n]),
      promptMatches: undefined,
      returnPoint: { seq: 6n, atMs },
    })
    expect(expanded.map(r => (r.kind === 'episode'
      ? `ep:${r.episode.firstSeq}`
      : r.kind === 'entry'
        ? `en:${r.entry.seq}`
        : 'since'))).toEqual([
      'ep:1',
      'ep:5',
      'en:6',
      'since',
      'en:7',
      'en:8',
    ])
  })
})
