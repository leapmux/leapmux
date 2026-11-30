import type { Landmark } from '~/stores/chatLandmarks'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { buildEpisodes, episodeIndexAt } from './episodes'
import { timelineEntries } from './landmark'

function lm(
  seq: number,
  kind: LandmarkKind,
  completion = MessageCompletion.UNSPECIFIED,
  atMs = new Date(2026, 10, 26, 10, seq).getTime(),
): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    completion,
    atMs,
  }
}

describe('buildEpisodes', () => {
  it('starts an episode at each prompt', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(5, LandmarkKind.USER_MESSAGE),
      lm(6, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    const episodes = buildEpisodes(entries, false)
    expect(episodes).toHaveLength(2)
    expect(episodes[0]?.start?.seq).toBe(1n)
    expect(episodes[0]?.firstSeq).toBe(1n)
    expect(episodes[0]?.entries.map(e => e.seq)).toEqual([2n])
    expect(episodes[1]?.start?.seq).toBe(5n)
    expect(episodes[1]?.firstSeq).toBe(5n)
    expect(episodes[1]?.entries.map(e => e.seq)).toEqual([6n])
  })

  it('puts landmarks before the first prompt into an episode with no start', () => {
    const entries = timelineEntries([
      lm(2, LandmarkKind.SUBAGENT_REPORT),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(4, LandmarkKind.USER_MESSAGE),
    ], false)
    const episodes = buildEpisodes(entries, false)
    expect(episodes).toHaveLength(2)
    expect(episodes[0]?.start).toBeUndefined()
    expect(episodes[0]?.firstSeq).toBe(2n)
    expect(episodes[0]?.entries.map(e => e.seq)).toEqual([2n, 3n])
    expect(episodes[1]?.start?.seq).toBe(4n)
  })

  it('counts turns, reports and errors', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(4, LandmarkKind.AGENT_ERROR),
      lm(5, LandmarkKind.SUBAGENT_REPORT),
      lm(6, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(7, LandmarkKind.SUBAGENT_REPORT),
      lm(8, LandmarkKind.SUBAGENT_REPORT),
      lm(9, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    const [ep] = buildEpisodes(entries, false)
    expect(ep?.turns).toBe(3)
    expect(ep?.reports).toBe(3)
    expect(ep?.errors).toBe(3)
  })

  it('counts a failed turn once', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.AGENT_ERROR),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    const [ep] = buildEpisodes(entries, false)
    expect(ep?.errors).toBe(1)
    expect(ep?.state).toBe('failed')
  })

  it('does not count an interrupted turn as an error', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
    ], false)
    const [ep] = buildEpisodes(entries, false)
    expect(ep?.errors).toBe(0)
    expect(ep?.state).toBe('interrupted')
  })

  it('computes every row of the episode state table', () => {
    // turn-failed (not last and last) -> failed
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.ERROR),
      lm(3, LandmarkKind.USER_MESSAGE),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false), false).map(e => e.state)).toEqual(['failed', 'failed'])

    // agent-error with no turn end -> failed
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.AGENT_ERROR),
    ], true), true)[0]?.state).toBe('failed')

    // turn-interrupted (not last and last) -> interrupted
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
      lm(3, LandmarkKind.USER_MESSAGE),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
    ], false), false).map(e => e.state)).toEqual(['interrupted', 'interrupted'])

    // turn-waiting: last -> waiting; earlier -> done
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(3, LandmarkKind.USER_MESSAGE),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false), false).map(e => e.state)).toEqual(['done', 'waiting'])

    // turn-continued or none: last + agentWorking -> working; otherwise -> done
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], true), true)[0]?.state).toBe('working')

    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
    ], true), true)[0]?.state).toBe('working')

    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
    ], false), false)[0]?.state).toBe('done')

    // Earlier episode whose last turn was turn-continued (e.g. report after turn end) -> done
    expect(buildEpisodes(timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(3, LandmarkKind.SUBAGENT_REPORT),
      lm(4, LandmarkKind.USER_MESSAGE),
    ], true), true).map(e => e.state)).toEqual(['done', 'working'])
  })

  it('gives the start and the end time of an episode', () => {
    const t1 = new Date(2026, 10, 26, 13, 0).getTime()
    const t2 = new Date(2026, 10, 26, 13, 45).getTime()
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE, MessageCompletion.UNSPECIFIED, t1),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE, t2),
    ], false)
    const [ep] = buildEpisodes(entries, false)
    expect(ep?.startAtMs).toBe(t1)
    expect(ep?.endAtMs).toBe(t2)
  })
})

describe('episodeIndexAt', () => {
  const episodes = buildEpisodes(timelineEntries([
    lm(10, LandmarkKind.USER_MESSAGE),
    lm(15, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    lm(20, LandmarkKind.USER_MESSAGE),
    lm(30, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
  ], false), false)

  it('finds the episode containing a sequence, at its firstSeq, below the first episode, and with no episode', () => {
    expect(episodeIndexAt(episodes, 15n)).toBe(0)
    expect(episodeIndexAt(episodes, 20n)).toBe(1)
    expect(episodeIndexAt(episodes, 25n)).toBe(1)
    expect(episodeIndexAt(episodes, 5n)).toBe(0)
    expect(episodeIndexAt([], 5n)).toBe(-1)
  })
})
