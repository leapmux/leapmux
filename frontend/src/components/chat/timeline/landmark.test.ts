import type { Landmark } from '~/stores/chatLandmarks'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { LANDMARK_LANES, LANDMARK_PRIORITY, timelineEntries } from './landmark'

function lm(
  seq: number,
  kind: LandmarkKind,
  completion = MessageCompletion.UNSPECIFIED,
  atMs = seq * 1000,
): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    completion,
    atMs,
  }
}

describe('timelineEntries', () => {
  it('returns an empty list for no landmark', () => {
    expect(timelineEntries([], false)).toEqual([])
    expect(timelineEntries([], true)).toEqual([])
  })

  it('gives each kind its role', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.CONTROL_RESPONSE),
      lm(3, LandmarkKind.SUBAGENT_REPORT),
      lm(4, LandmarkKind.COMPACTION),
      lm(5, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(6, LandmarkKind.AGENT_ERROR),
      lm(7, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    expect(entries.map(e => e.role)).toEqual([
      'prompt',
      'answer',
      'report',
      'compaction',
      'failed-row',
      'agent-error',
      'turn-waiting',
    ])
    expect(LANDMARK_LANES.prompt).toBe('reader')
    expect(LANDMARK_LANES['agent-error']).toBe('attention')
    expect(LANDMARK_LANES['failed-row']).toBe('ambient')
    expect(LANDMARK_PRIORITY['turn-failed']).toBeGreaterThan(LANDMARK_PRIORITY['agent-error'])
  })

  it('reads a failed and an interrupted turn from the completion', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.ERROR),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
    ], false)
    expect(entries.map(e => e.role)).toEqual(['turn-failed', 'turn-interrupted'])
  })

  it('gives turn-waiting to a turn end that a prompt or an answer follows', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(2, LandmarkKind.USER_MESSAGE),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(4, LandmarkKind.CONTROL_RESPONSE),
    ], true)
    expect(entries[0]?.role).toBe('turn-waiting')
    expect(entries[2]?.role).toBe('turn-waiting')
  })

  it('gives turn-continued to a turn end that a report, another turn end, or an agent error follows', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(2, LandmarkKind.SUBAGENT_REPORT),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(5, LandmarkKind.AGENT_ERROR),
    ], false)
    expect(entries[0]?.role).toBe('turn-continued')
    expect(entries[2]?.role).toBe('turn-continued')
    expect(entries[3]?.role).toBe('turn-continued')
  })

  it('skips a compaction and a failed row when it looks for what followed', () => {
    const entries = timelineEntries([
      lm(5, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(6, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(7, LandmarkKind.COMPACTION),
      lm(8, LandmarkKind.USER_MESSAGE),
    ], true)
    expect(entries[0]?.role).toBe('turn-waiting')
  })

  it('gives agent-error to AGENT_ERROR and failed-row to FAILED_ROW', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.AGENT_ERROR),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
    ], false)
    expect(entries.map(e => e.role)).toEqual(['agent-error', 'failed-row'])
  })

  it('reads the last turn end from agentWorking', () => {
    expect(timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)[0]?.role).toBe('turn-waiting')
    expect(timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], true)[0]?.role).toBe('turn-continued')
  })

  it('sets countsAsError false for non-error roles including interrupted turns', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.CONTROL_RESPONSE),
      lm(3, LandmarkKind.SUBAGENT_REPORT),
      lm(4, LandmarkKind.COMPACTION),
      lm(5, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
      lm(6, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    expect(entries.every(e => !e.countsAsError)).toBe(true)
  })

  it('counts one error at the agent error for a turn with failed rows, an agent error and a failed turn end', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(4, LandmarkKind.AGENT_ERROR),
      lm(5, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([4n])
  })

  it('carries the count on a failed turn end when no agent error is in its turn', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([3n])
  })

  it('counts one error at the agent error when a turn with an agent error ends complete', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.AGENT_ERROR),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([3n])
  })

  it('counts each failed row on its own when a turn ends complete with no agent error', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([2n, 3n])
  })

  it('counts two errors for two consecutive failed turns with nothing between them', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.AGENT_ERROR),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.ERROR),
      lm(3, LandmarkKind.AGENT_ERROR),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([1n, 3n])
  })

  it('counts two errors for a failed turn end followed by an agent error before the next prompt', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.ERROR),
      lm(2, LandmarkKind.AGENT_ERROR),
      lm(3, LandmarkKind.USER_MESSAGE),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([1n, 2n])
  })

  it('does not split a group on a report or an answer inside a turn', () => {
    const withReport = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.SUBAGENT_REPORT),
      lm(4, LandmarkKind.AGENT_ERROR),
      lm(5, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(withReport.filter(e => e.countsAsError).map(e => e.seq)).toEqual([4n])

    const withAnswer = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(3, LandmarkKind.CONTROL_RESPONSE),
      lm(4, LandmarkKind.AGENT_ERROR),
      lm(5, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(withAnswer.filter(e => e.countsAsError).map(e => e.seq)).toEqual([4n])
  })

  it('counts one error at the first agent error when a turn has two agent errors', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.AGENT_ERROR),
      lm(3, LandmarkKind.AGENT_ERROR),
      lm(4, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    expect(entries.filter(e => e.countsAsError).map(e => e.seq)).toEqual([2n])
  })
})
