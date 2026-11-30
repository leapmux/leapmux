import type { CardLane, ScrubGeometry } from './scrubModel'
import type { Landmark } from '~/stores/chatLandmarks'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { railYToSeq } from '../chatScrollRailGeometry'
import { timelineEntries } from './landmark'
import { railYOfSeq } from './railLayout'
import {
  cardLaneFor,
  countValidEntries,
  fineScrubGain,
  LENS_FINE_GAIN_MAX,
  LENS_FINE_GAIN_MIN,
  lensRows,
  resolveScrubTarget,
  scrubLevel,
  stepScrubTarget,
} from './scrubModel'

function entriesFor(seqs: number[]) {
  const landmarks: Landmark[] = seqs.map(seq => ({
    seq: BigInt(seq),
    kind: LandmarkKind.USER_MESSAGE,
    completion: MessageCompletion.UNSPECIFIED,
    atMs: seq * 1000,
  }))
  return timelineEntries(landmarks, false)
}

function cardTopEdge(lane: CardLane, heightPx: number): number {
  if (heightPx <= lane.heightPx)
    return lane.topPx + (lane.heightPx - heightPx) / 2
  return lane.edge === 'top'
    ? lane.topPx
    : lane.topPx + lane.heightPx - heightPx
}

describe('scrubLevel', () => {
  it('enters level 1 at 64 px and stays until below 52 px', () => {
    expect(scrubLevel(0, 63)).toBe(0)
    expect(scrubLevel(0, 64)).toBe(1)
    expect(scrubLevel(1, 52)).toBe(1)
    expect(scrubLevel(1, 51)).toBe(0)
  })
})

describe('countValidEntries', () => {
  it('counts only entries whose sequences lie within a valid range', () => {
    const range = { minSeq: 10n, maxSeq: 100n }
    expect(countValidEntries([], range)).toBe(0)
    expect(countValidEntries(entriesFor([10, 20]), { minSeq: 100n, maxSeq: 10n })).toBe(0)
    expect(countValidEntries(entriesFor([5, 10, 20, 30, 120]), range)).toBe(3)
    expect(countValidEntries(entriesFor([1, 5, 120, 200]), range)).toBe(0)
  })
})

describe('fineScrubGain', () => {
  it('scales fine gain with landmark density and clamps to the configured limits', () => {
    expect(fineScrubGain(0, 600)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(1, 600)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(10, 600)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(300, 600)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(600, 600)).toBe(0.0625)
    expect(fineScrubGain(1200, 600)).toBe(0.03125)
    expect(fineScrubGain(5000, 600)).toBe(LENS_FINE_GAIN_MIN)
    expect(fineScrubGain(100, 0)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(100, -10)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(Number.NaN, 600)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(100, Number.NaN)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(Number.POSITIVE_INFINITY, Number.POSITIVE_INFINITY)).toBe(LENS_FINE_GAIN_MAX)
    expect(fineScrubGain(100, Number.POSITIVE_INFINITY)).toBe(LENS_FINE_GAIN_MAX)
  })
})

describe('stepScrubTarget', () => {
  const range = { minSeq: 1n, maxSeq: 100n }

  it('steps forward and backward from present, boundary, and absent landmarks within range', () => {
    const entries = entriesFor([10, 20, 30, 120])
    const candidates = { entries, origin: undefined }

    expect(stepScrubTarget({ kind: 'landmark', entry: entries[1]! }, 1, candidates, range)?.seq).toBe(30n)
    expect(stepScrubTarget({ kind: 'landmark', entry: entries[1]! }, -1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'landmark', entry: entries[0]! }, -1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'landmark', entry: entries[2]! }, 1, candidates, range)?.seq).toBe(30n)

    const absent = entriesFor([15])[0]!
    expect(stepScrubTarget({ kind: 'landmark', entry: absent }, 1, candidates, range)?.seq).toBe(20n)
    expect(stepScrubTarget({ kind: 'landmark', entry: absent }, -1, candidates, range)?.seq).toBe(10n)
  })

  it('steps from position targets including matching entries and out-of-range positions', () => {
    const entries = entriesFor([10, 20, 30, 120])
    const candidates = { entries, origin: undefined }

    expect(stepScrubTarget({ kind: 'position', seq: 15n }, 1, candidates, range)?.seq).toBe(20n)
    expect(stepScrubTarget({ kind: 'position', seq: 15n }, -1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'position', seq: 20n }, 1, candidates, range)?.seq).toBe(30n)
    expect(stepScrubTarget({ kind: 'position', seq: 20n }, -1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'position', seq: 1n }, -1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'position', seq: 1n }, 1, candidates, range)?.seq).toBe(10n)
    expect(stepScrubTarget({ kind: 'position', seq: 150n }, 1, candidates, range)?.seq).toBe(30n)
    expect(stepScrubTarget({ kind: 'position', seq: 150n }, -1, candidates, range)?.seq).toBe(30n)
  })

  it('steps from origin targets with or without origin metadata and returns null when empty', () => {
    const entries = entriesFor([10, 20, 30, 120])

    expect(stepScrubTarget(
      { kind: 'origin' },
      1,
      {
        entries,
        origin: { px: 50, seq: 25n },
      },
      range,
    )?.seq).toBe(30n)
    expect(stepScrubTarget(
      { kind: 'origin' },
      -1,
      {
        entries,
        origin: { px: 50, seq: 25n },
      },
      range,
    )?.seq).toBe(20n)
    expect(stepScrubTarget(
      { kind: 'origin' },
      1,
      {
        entries,
        origin: { px: 50, seq: 20n },
      },
      range,
    )?.seq).toBe(30n)
    expect(stepScrubTarget(
      { kind: 'origin' },
      -1,
      {
        entries,
        origin: { px: 50, seq: 20n },
      },
      range,
    )?.seq).toBe(10n)
    expect(stepScrubTarget(
      { kind: 'origin' },
      1,
      { entries, origin: undefined },
      range,
    )?.seq).toBe(10n)
    expect(stepScrubTarget(
      { kind: 'origin' },
      -1,
      { entries, origin: undefined },
      range,
    )?.seq).toBe(10n)

    expect(stepScrubTarget(
      { kind: 'position', seq: 50n },
      1,
      {
        entries: entriesFor([120]),
        origin: undefined,
      },
      range,
    )).toBeNull()
    expect(stepScrubTarget(
      { kind: 'position', seq: 50n },
      -1,
      { entries: [], origin: undefined },
      range,
    )).toBeNull()
  })
})

describe('resolveScrubTarget', () => {
  // Range 1..100, rail 224 px, thumb 24 px -> travel 200 px over span 100 (2 px per seq).
  const geometry: ScrubGeometry = {
    range: { minSeq: 1n, maxSeq: 100n },
    railHeightPx: 224,
    thumbHeightPx: 24,
  }

  it('selects a landmark at 10 px from the caret and rejects one at 11 px', () => {
    const entries = entriesFor([50])
    const y = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    expect(resolveScrubTarget(y + 10, { entries, origin: undefined }, geometry)).toEqual({
      kind: 'landmark',
      entry: entries[0],
    })
    expect(resolveScrubTarget(y + 11, { entries, origin: undefined }, geometry).kind).toBe('position')
  })

  it('picks the landmark nearest in pixels when two are within reach', () => {
    const entries = entriesFor([48, 52])
    const y52 = railYOfSeq(52n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    expect(resolveScrubTarget(y52 - 1, { entries, origin: undefined }, geometry)).toEqual({
      kind: 'landmark',
      entry: entries[1],
    })
  })

  it('breaks equal-pixel ties by the sequence nearest to the caret sequence', () => {
    // Both entries sit 3 px from caretPx = 94 (y = 91 and y = 97), while caretSeq is 42n,
    // so the second entry (43n) is nearer in sequence space than the first (40n).
    const laterCloser = entriesFor([40, 43])
    const y40 = railYOfSeq(40n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const y43 = railYOfSeq(43n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    expect(Math.abs(y40 - 94)).toBe(Math.abs(y43 - 94))
    expect(railYToSeq(94, geometry.railHeightPx, geometry.thumbHeightPx, geometry.range)).toBe(42n)
    expect(resolveScrubTarget(94, { entries: laterCloser, origin: undefined }, geometry)).toEqual({
      kind: 'landmark',
      entry: laterCloser[1],
    })

    // Symmetric pair: both sit 3 px from caretPx = 190 (y = 187 and y = 193), while caretSeq
    // is 89n, so the first entry (88n) is nearer in sequence space than the second (91n).
    const earlierCloser = entriesFor([88, 91])
    const y88 = railYOfSeq(88n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const y91 = railYOfSeq(91n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    expect(Math.abs(y88 - 190)).toBe(Math.abs(y91 - 190))
    expect(railYToSeq(190, geometry.railHeightPx, geometry.thumbHeightPx, geometry.range)).toBe(89n)
    expect(resolveScrubTarget(190, { entries: earlierCloser, origin: undefined }, geometry)).toEqual({
      kind: 'landmark',
      entry: earlierCloser[0],
    })
  })

  it('prefers the origin when it is nearest or tied with a landmark within reach', () => {
    const entries = entriesFor([50])
    const y = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    expect(resolveScrubTarget(y, {
      entries,
      origin: { px: y, seq: 50n },
    }, geometry)).toEqual({ kind: 'origin' })
    expect(resolveScrubTarget(y + 4, {
      entries,
      origin: { px: y + 5, seq: 10n },
    }, geometry)).toEqual({ kind: 'origin' })
  })

  it('does not select the origin when the caret is more than 10 px from origin.px even if sequences match', () => {
    const y = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const target = resolveScrubTarget(y, {
      entries: [],
      origin: { px: y + 11, seq: 50n },
    }, geometry)
    expect(target.kind).toBe('position')
  })

  it('returns a position target with the caret sequence when no candidate is within reach or when there are no candidates', () => {
    const entries = entriesFor([10])
    const target = resolveScrubTarget(180, { entries, origin: undefined }, geometry)
    expect(target).toEqual({
      kind: 'position',
      seq: railYToSeq(180, geometry.railHeightPx, geometry.thumbHeightPx, geometry.range),
    })

    const empty = resolveScrubTarget(100, { entries: [], origin: undefined }, geometry)
    expect(empty).toEqual({
      kind: 'position',
      seq: railYToSeq(100, geometry.railHeightPx, geometry.thumbHeightPx, geometry.range),
    })
  })
})

describe('lensRows', () => {
  const geometry: ScrubGeometry = {
    range: { minSeq: 1n, maxSeq: 100n },
    railHeightPx: 224,
    thumbHeightPx: 24,
  }

  it('lists up to 3 rows on each side of the current landmark, and fewer at the start', () => {
    const entries = entriesFor([10, 20, 30, 40, 50, 60, 70, 80, 90])
    const y50 = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const midTarget = resolveScrubTarget(y50, { entries, origin: undefined }, geometry)
    const midRows = lensRows(midTarget, y50, { entries, origin: undefined }, geometry)
    expect(midRows).toHaveLength(7)
    expect(midRows.filter(r => r.current)).toHaveLength(1)
    expect(midRows[3]?.current).toBe(true)
    expect(midRows.map(r => (r.target.kind === 'landmark'
      ? r.target.entry.seq
      : null)))
      .toEqual([20n, 30n, 40n, 50n, 60n, 70n, 80n])

    const y10 = railYOfSeq(10n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const startTarget = resolveScrubTarget(y10, { entries, origin: undefined }, geometry)
    const startRows = lensRows(startTarget, y10, { entries, origin: undefined }, geometry)
    expect(startRows).toHaveLength(4)
    expect(startRows[0]?.current).toBe(true)
  })

  it('places the origin row at its y among the landmarks, and omits it when absent', () => {
    const entries = entriesFor([10, 30, 50, 70, 90])
    const y50 = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const y60 = railYOfSeq(60n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const target = resolveScrubTarget(y50, {
      entries,
      origin: { px: y60, seq: 60n },
    }, geometry)
    const rows = lensRows(target, y50, {
      entries,
      origin: { px: y60, seq: 60n },
    }, geometry)
    expect(rows.map(r => (r.target.kind === 'landmark'
      ? r.target.entry.seq
      : r.target.kind)))
      .toEqual([10n, 30n, 50n, 'origin', 70n, 90n])
    expect(rows.filter(r => r.current)).toEqual([
      { target, current: true },
    ])

    const withoutOrigin = lensRows(target, y50, { entries, origin: undefined }, geometry)
    expect(withoutOrigin.some(r => r.target.kind === 'origin')).toBe(false)
  })

  it('inserts a position row at the caret as the single current row', () => {
    const entries = entriesFor([10, 90])
    const y50 = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const target = resolveScrubTarget(y50, { entries, origin: undefined }, geometry)
    expect(target.kind).toBe('position')
    const rows = lensRows(target, y50, { entries, origin: undefined }, geometry)
    expect(rows).toEqual([
      {
        target: { kind: 'landmark', entry: entries[0]! },
        current: false,
      },
      { target, current: true },
      {
        target: { kind: 'landmark', entry: entries[1]! },
        current: false,
      },
    ])
  })

  it('excludes entries above range.maxSeq from resolveScrubTarget and lensRows', () => {
    const entries = entriesFor([10, 150])
    const yEnd = railYOfSeq(100n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const target = resolveScrubTarget(yEnd, { entries, origin: undefined }, geometry)
    expect(target.kind).toBe('position')
    const rows = lensRows(target, yEnd, { entries, origin: undefined }, geometry)
    expect(rows.some(r => r.target.kind === 'landmark' && r.target.entry.seq === 150n)).toBe(false)
  })

  it('breaks equal-y ties between position and origin by sequence order', () => {
    const y50 = railYOfSeq(50n, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)!
    const target = { kind: 'position' as const, seq: 50n }
    const rows = lensRows(target, y50, {
      entries: [],
      origin: { px: y50, seq: 40n },
    }, geometry)
    expect(rows.map(r => r.target.kind)).toEqual(['origin', 'position'])
  })
})

describe('cardLaneFor', () => {
  it('keeps a near-edge card inside the rail in the frame its preview grows it', () => {
    expect(cardTopEdge(cardLaneFor(8, 200), 32)).toBe(0)
    expect(cardTopEdge(cardLaneFor(8, 200), 51)).toBe(0)
    expect(cardTopEdge(cardLaneFor(192, 200), 32)).toBe(200 - 32)
    expect(cardTopEdge(cardLaneFor(192, 200), 51)).toBe(200 - 51)
  })

  it('centres a card on its caret when the card fits between the caret and the nearer rail edge', () => {
    expect(cardTopEdge(cardLaneFor(300, 600), 40)).toBe(280)
    expect(cardTopEdge(cardLaneFor(100, 600), 40)).toBe(80)
    expect(cardTopEdge(cardLaneFor(500, 600), 40)).toBe(480)
  })

  it('pushes a card in from the rail edge that it would cross, by its own height', () => {
    expect(cardTopEdge(cardLaneFor(8, 600), 40)).toBe(0)
    expect(cardTopEdge(cardLaneFor(0, 200), 120)).toBe(0)
    expect(cardTopEdge(cardLaneFor(200, 200), 120)).toBe(80)
  })

  it('centres each card on its own caret on a rail shorter than twice the card cap', () => {
    expect(cardTopEdge(cardLaneFor(40, 160), 40)).toBe(20)
    expect(cardTopEdge(cardLaneFor(120, 160), 40)).toBe(100)
  })

  it('places every card that fits the rail where a clamp on its laid-out height puts it', () => {
    const railPx = 300
    for (let dotPx = 0; dotPx <= railPx; dotPx += 5) {
      for (let heightPx = 0; heightPx <= railPx; heightPx += 7) {
        const clamped = Math.min(Math.max(dotPx - heightPx / 2, 0), railPx - heightPx)
        expect(cardTopEdge(cardLaneFor(dotPx, railPx), heightPx), `dot ${dotPx}, card ${heightPx}`).toBe(clamped)
      }
    }
  })

  it('reaches the nearer rail edge on both sides of its caret', () => {
    expect(cardLaneFor(30, 200)).toEqual({ topPx: 0, heightPx: 60, edge: 'top' })
    expect(cardLaneFor(100, 200)).toEqual({ topPx: 0, heightPx: 200, edge: 'top' })
    expect(cardLaneFor(150, 200)).toEqual({ topPx: 100, heightPx: 100, edge: 'bottom' })
  })

  it('fits a card as tall as the rail between both rail edges', () => {
    const railPx = 100
    for (let dotPx = 0; dotPx <= railPx; dotPx += 5)
      expect(cardTopEdge(cardLaneFor(dotPx, railPx), railPx), `dot ${dotPx}`).toBe(0)
  })

  it('treats a caret outside the rail as one on the nearer rail edge', () => {
    expect(cardLaneFor(-20, 200)).toEqual({ topPx: 0, heightPx: 0, edge: 'top' })
    expect(cardLaneFor(260, 200)).toEqual({ topPx: 200, heightPx: 0, edge: 'bottom' })
  })

  it('gives an empty lane at the rail top before the rail has a height', () => {
    expect(cardLaneFor(12, 0)).toEqual({ topPx: 0, heightPx: 0, edge: 'top' })
    expect(cardLaneFor(12, -5)).toEqual({ topPx: 0, heightPx: 0, edge: 'top' })
  })
})
