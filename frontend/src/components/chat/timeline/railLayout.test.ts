import type { Landmark } from '~/stores/chatLandmarks'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { scrollbarThumbInsetPx } from '~/styles/tokens'
import { LANDMARK_LANES, timelineEntries } from './landmark'
import {
  RAIL_ATTENTION_LEFT_PX,
  RAIL_DENSITY_HEIGHT_PX,
  RAIL_DENSITY_LEFT_PX,
  RAIL_DENSITY_PITCH_PX,
  RAIL_DENSITY_WIDTH_PX,
  RAIL_MARK_GAP_PX,
  RAIL_MARK_PITCH_PX,
  RAIL_MARK_SIZE_PX,
  RAIL_READER_LEFT_PX,
  RAIL_TRACK_INSET_PX,
  RAIL_TRACK_WIDTH_PX,
} from './railDimensions'
import { layoutRail, RAIL_DAY_TICK_MIN_GAP_PX, railLayoutsEqual, railYOfSeq, seqFraction } from './railLayout'

function lm(
  seq: number,
  kind: LandmarkKind,
  completion = MessageCompletion.UNSPECIFIED,
  atMs = new Date(2026, 10, 26, 12, 0).getTime(),
): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    completion,
    atMs,
  }
}

/**
 * Deterministic 2,074-landmark timeline over sequences 2..24,263 matching the production
 * workload counts (116 prompts, 36 answers, 845 turn ends with 2 interrupted, 960 reports,
 * 44 compactions, 73 failed rows).
 */
function denseTimeline(): Landmark[] {
  let seed = 0x12345678
  const nextRand = () => {
    seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0
    return seed / 0x100000000
  }

  const kinds: Array<{ kind: LandmarkKind, completion: MessageCompletion }> = []
  for (let i = 0; i < 116; i++)
    kinds.push({ kind: LandmarkKind.USER_MESSAGE, completion: MessageCompletion.UNSPECIFIED })
  for (let i = 0; i < 36; i++)
    kinds.push({ kind: LandmarkKind.CONTROL_RESPONSE, completion: MessageCompletion.UNSPECIFIED })
  for (let i = 0; i < 843; i++)
    kinds.push({ kind: LandmarkKind.TURN_END, completion: MessageCompletion.COMPLETE })
  for (let i = 0; i < 2; i++)
    kinds.push({ kind: LandmarkKind.TURN_END, completion: MessageCompletion.INTERRUPTED })
  for (let i = 0; i < 960; i++)
    kinds.push({ kind: LandmarkKind.SUBAGENT_REPORT, completion: MessageCompletion.UNSPECIFIED })
  for (let i = 0; i < 44; i++)
    kinds.push({ kind: LandmarkKind.COMPACTION, completion: MessageCompletion.UNSPECIFIED })
  for (let i = 0; i < 73; i++)
    kinds.push({ kind: LandmarkKind.FAILED_ROW, completion: MessageCompletion.ERROR })

  // Fisher-Yates shuffle with the fixed LCG.
  for (let i = kinds.length - 1; i > 0; i--) {
    const j = Math.floor(nextRand() * (i + 1))
    const tmp = kinds[i]!
    kinds[i] = kinds[j]!
    kinds[j] = tmp
  }

  // Spread 2,074 unique ascending sequences across [2, 24263].
  const startSeq = 2
  const endSeq = 24263
  const step = (endSeq - startSeq) / (kinds.length - 1)
  const baseMs = new Date(2026, 10, 24, 9, 0).getTime()
  const landmarks: Landmark[] = []
  let prevSeq = 1
  for (let i = 0; i < kinds.length; i++) {
    const ideal = Math.round(startSeq + i * step)
    const seq = Math.max(prevSeq + 1, Math.min(endSeq - (kinds.length - 1 - i), ideal))
    prevSeq = seq
    const item = kinds[i]!
    landmarks.push({
      seq: BigInt(seq),
      kind: item.kind,
      completion: item.completion,
      atMs: baseMs + i * 60_000,
    })
  }
  return landmarks
}

describe('railYOfSeq', () => {
  it('places seq 1 at 17 and seq 10 at 107 for range 1..10, rail 124 and thumb 24', () => {
    expect(railYOfSeq(1n, { minSeq: 1n, maxSeq: 10n }, 124, 24)).toBeCloseTo(17, 5)
    expect(railYOfSeq(10n, { minSeq: 1n, maxSeq: 10n }, 124, 24)).toBeCloseTo(107, 5)
  })

  it('returns null for a range that seqSpan refuses', () => {
    const tooWide = BigInt(Number.MAX_SAFE_INTEGER) + 2n
    expect(railYOfSeq(5n, { minSeq: 1n, maxSeq: tooWide }, 200, 24)).toBeNull()
    expect(railYOfSeq(5n, { minSeq: 10n, maxSeq: 1n }, 200, 24)).toBeNull()
  })
})

describe('seqFraction', () => {
  it('centers a sequence on its message band', () => {
    // span = (10 - 1) + 1 = 10; seq 1 -> 0.5/10, seq 10 -> 9.5/10
    expect(seqFraction(1n, { minSeq: 1n, maxSeq: 10n })).toBeCloseTo(0.05, 5)
    expect(seqFraction(10n, { minSeq: 1n, maxSeq: 10n })).toBeCloseTo(0.95, 5)
  })

  it('handles huge bigint seqs by converting only deltas', () => {
    const big = 9_000_000_000n
    expect(seqFraction(big + 50n, { minSeq: big, maxSeq: big + 100n })).toBeCloseTo(0.5, 3)
  })

  it('fails closed (null) on an unsafe or inverted range, not fraction 0', () => {
    const tooWide = BigInt(Number.MAX_SAFE_INTEGER) + 2n
    expect(seqFraction(5n, { minSeq: 1n, maxSeq: tooWide })).toBeNull()
    expect(seqFraction(5n, { minSeq: 10n, maxSeq: 1n })).toBeNull()
  })
})

describe('railDimensions', () => {
  it('packs 5-2-5 non-overlapping lanes inside the 16 px track aligned with scrollbarThumb', () => {
    expect(RAIL_TRACK_INSET_PX).toBe(scrollbarThumbInsetPx)
    expect(RAIL_MARK_SIZE_PX).toBe(5)
    expect(RAIL_DENSITY_WIDTH_PX).toBe(2)
    expect(RAIL_TRACK_WIDTH_PX).toBe(16)
    expect(RAIL_MARK_PITCH_PX).toBe(RAIL_MARK_SIZE_PX + RAIL_MARK_GAP_PX)
    expect(RAIL_DENSITY_PITCH_PX).toBe(RAIL_DENSITY_HEIGHT_PX)

    // [2, 7) attention | [7, 9) density spine | [9, 14) reader inside [2, 14) painted thumb.
    expect(RAIL_ATTENTION_LEFT_PX).toBe(RAIL_TRACK_INSET_PX)
    expect(RAIL_ATTENTION_LEFT_PX + RAIL_MARK_SIZE_PX).toBe(RAIL_DENSITY_LEFT_PX)
    expect(RAIL_DENSITY_LEFT_PX + RAIL_DENSITY_WIDTH_PX).toBe(RAIL_READER_LEFT_PX)
    expect(RAIL_READER_LEFT_PX + RAIL_MARK_SIZE_PX + RAIL_TRACK_INSET_PX).toBe(RAIL_TRACK_WIDTH_PX)
  })
})

describe('layoutRail', () => {
  it('places one mark at the pitch below the y of its landmark', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 10n }, 124, 24)
    // y = 17 -> floor(17 / 6) * 6 = 12
    expect(layout.marks).toEqual([
      {
        lane: 'reader',
        topPx: 12,
        role: 'prompt',
        count: 1,
        firstSeq: 1n,
      },
    ])
  })

  it('merges two landmarks of one lane in the same pitch cell with the higher-priority role', () => {
    // Reader lane: answer (2) + prompt (3) -> prompt
    const readerEntries = timelineEntries([
      lm(1, LandmarkKind.CONTROL_RESPONSE),
      lm(2, LandmarkKind.USER_MESSAGE),
    ], false)
    const readerLayout = layoutRail(readerEntries, { minSeq: 1n, maxSeq: 1000n }, 124, 24)
    expect(readerLayout.marks).toEqual([
      {
        lane: 'reader',
        topPx: 12,
        role: 'prompt',
        count: 2,
        firstSeq: 1n,
      },
    ])

    // Attention lane: turn-waiting (4) + turn-failed (7) -> turn-failed
    const attentionEntries = timelineEntries([
      lm(1, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      lm(2, LandmarkKind.USER_MESSAGE),
      lm(3, LandmarkKind.TURN_END, MessageCompletion.ERROR),
    ], false)
    const attentionLayout = layoutRail(attentionEntries, { minSeq: 1n, maxSeq: 1000n }, 124, 24)
    const attentionMarks = attentionLayout.marks.filter(m => m.lane === 'attention')
    expect(attentionMarks).toEqual([
      {
        lane: 'attention',
        topPx: 12,
        role: 'turn-failed',
        count: 2,
        firstSeq: 1n,
      },
    ])
  })

  it('keeps landmarks of two lanes apart at the same y', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 1000n }, 124, 24)
    expect(layout.marks).toEqual([
      {
        lane: 'reader',
        topPx: 12,
        role: 'prompt',
        count: 1,
        firstSeq: 1n,
      },
      {
        lane: 'attention',
        topPx: 12,
        role: 'turn-waiting',
        count: 1,
        firstSeq: 2n,
      },
    ])
  })

  it('gives density levels 1, 2 and 3 for 1, 3 and 4 ambient landmarks and flags failed-row errors', () => {
    const entries = timelineEntries([
      lm(1, LandmarkKind.SUBAGENT_REPORT),
      lm(501, LandmarkKind.SUBAGENT_REPORT),
      lm(502, LandmarkKind.COMPACTION),
      lm(503, LandmarkKind.SUBAGENT_REPORT),
      lm(997, LandmarkKind.SUBAGENT_REPORT),
      lm(998, LandmarkKind.SUBAGENT_REPORT),
      lm(999, LandmarkKind.SUBAGENT_REPORT),
      lm(1000, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 1000n }, 224, 24)
    expect(layout.density).toHaveLength(3)
    expect(layout.density[0]).toMatchObject({ level: 1, hasError: false })
    expect(layout.density[1]).toMatchObject({ level: 2, hasError: false })
    expect(layout.density[2]).toMatchObject({ level: 3, hasError: true })
  })

  it('flags red density only for failed rows that count as errors', () => {
    // Turn 1 has a TURN_END(ERROR), so its failed row is consolidated (countsAsError = false).
    // Turn 2 has a standalone failed row (countsAsError = true).
    const entries = timelineEntries([
      lm(10, LandmarkKind.USER_MESSAGE),
      lm(11, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(12, LandmarkKind.TURN_END, MessageCompletion.ERROR),
      lm(900, LandmarkKind.USER_MESSAGE),
      lm(901, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
      lm(902, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 1000n }, 224, 24)
    expect(layout.density).toHaveLength(2)
    expect(layout.density[0]).toMatchObject({ level: 1, hasError: false })
    expect(layout.density[1]).toMatchObject({ level: 1, hasError: true })
  })

  it('draws an agent error in the attention lane', () => {
    const entries = timelineEntries([
      lm(5, LandmarkKind.AGENT_ERROR),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 10n }, 124, 24)
    expect(layout.marks).toEqual([
      {
        lane: 'attention',
        topPx: expect.any(Number),
        role: 'agent-error',
        count: 1,
        firstSeq: 5n,
      },
    ])
  })

  it('places a day tick at a day change and drops a tick within 16 px of the previous one', () => {
    const day1 = new Date(2026, 10, 24, 10, 0).getTime()
    const day2 = new Date(2026, 10, 25, 10, 0).getTime()
    const day3 = new Date(2026, 10, 26, 10, 0).getTime()
    const day4 = new Date(2026, 10, 27, 10, 0).getTime()
    const entries = timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE, MessageCompletion.UNSPECIFIED, day1),
      lm(50, LandmarkKind.USER_MESSAGE, MessageCompletion.UNSPECIFIED, day2),
      lm(52, LandmarkKind.USER_MESSAGE, MessageCompletion.UNSPECIFIED, day3), // too close (< 16 px)
      lm(95, LandmarkKind.USER_MESSAGE, MessageCompletion.UNSPECIFIED, day4),
    ], false)
    const layout = layoutRail(entries, { minSeq: 1n, maxSeq: 100n }, 224, 24)
    expect(layout.dayTicksPx).toHaveLength(2)
    expect(layout.dayTicksPx[1]! - layout.dayTicksPx[0]!).toBeGreaterThanOrEqual(RAIL_DAY_TICK_MIN_GAP_PX)
  })

  it('returns an empty layout for rail height 0 and for an inverted range', () => {
    const entries = timelineEntries([
      lm(5, LandmarkKind.USER_MESSAGE),
    ], false)
    expect(layoutRail(entries, { minSeq: 1n, maxSeq: 10n }, 0, 24)).toEqual({ marks: [], density: [], dayTicksPx: [] })
    expect(layoutRail(entries, { minSeq: 10n, maxSeq: 1n }, 200, 24)).toEqual({ marks: [], density: [], dayTicksPx: [] })
  })

  it.each([560, 900])('preserves every mark count and non-overlapping positions on the dense timeline at %d px', (railHeightPx) => {
    const landmarks = denseTimeline()
    expect(landmarks).toHaveLength(2074)
    const entries = timelineEntries(landmarks, false)
    const range = { minSeq: 2n, maxSeq: 24263n }
    const layout = layoutRail(entries, range, railHeightPx, 24)

    for (const lane of ['reader', 'attention'] as const) {
      const expected = entries.filter(e => LANDMARK_LANES[e.role] === lane).length
      const laneMarks = layout.marks.filter(m => m.lane === lane)
      const total = laneMarks.reduce((sum, m) => sum + m.count, 0)
      expect(total).toBe(expected)

      const seenTop = new Set<number>()
      for (const mark of laneMarks) {
        expect(mark.topPx % RAIL_MARK_PITCH_PX).toBe(0)
        expect(mark.topPx).toBeGreaterThanOrEqual(0)
        expect(mark.topPx).toBeLessThan(railHeightPx)
        expect(seenTop.has(mark.topPx)).toBe(false)
        seenTop.add(mark.topPx)
      }
    }
  })
})

describe('railLayoutsEqual', () => {
  const base = layoutRail(
    timelineEntries([
      lm(1, LandmarkKind.USER_MESSAGE),
      lm(5, LandmarkKind.SUBAGENT_REPORT),
      lm(10, LandmarkKind.TURN_END, MessageCompletion.COMPLETE, new Date(2026, 10, 27, 12, 0).getTime()),
    ], false),
    { minSeq: 1n, maxSeq: 10n },
    200,
    24,
  )

  it('returns true for structurally equal layouts', () => {
    const copy = {
      marks: base.marks.map(m => ({ ...m })),
      density: base.density.map(d => ({ ...d })),
      dayTicksPx: [...base.dayTicksPx],
    }
    expect(railLayoutsEqual(base, copy)).toBe(true)
  })

  it('returns false when a count or length differs', () => {
    const diffCount = {
      ...base,
      marks: base.marks.map((m, idx) => (idx === 0
        ? { ...m, count: m.count + 1 }
        : { ...m })),
    }
    expect(railLayoutsEqual(base, diffCount)).toBe(false)
    expect(railLayoutsEqual(base, {
      ...base,
      marks: base.marks.slice(0, 1),
    })).toBe(false)
  })
})
