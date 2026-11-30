import type { Landmark, RailRangeInputs } from '~/stores/chatLandmarks'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { LandmarkKind, LandmarkSchema, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  createLandmarksStore,
  landmarkFromProto,
  landmarkOfMessage,
  removeLandmarkAt,
  resolveRailRange,
  upsertLandmarkSorted,
} from '~/stores/chatLandmarks'

/** Run a body with a fresh store inside a reactive root (its store needs an owner). */
function withStore(body: (s: ReturnType<typeof createLandmarksStore>) => void) {
  createRoot((dispose) => {
    body(createLandmarksStore())
    dispose()
  })
}

const U = LandmarkKind.USER_MESSAGE
const C = LandmarkKind.CONTROL_RESPONSE
const T = LandmarkKind.TURN_END
const UNSPEC = MessageCompletion.UNSPECIFIED

function lm(seq: bigint, kind: LandmarkKind = U, completion: MessageCompletion = UNSPEC, atMs = 1000): Landmark {
  return { seq, kind, completion, atMs }
}

describe('upsertLandmarkSorted', () => {
  it('inserts in ascending order and keeps the reference for an equal landmark', () => {
    let list = upsertLandmarkSorted([], lm(5n, U))
    list = upsertLandmarkSorted(list, lm(2n, U))
    list = upsertLandmarkSorted(list, lm(8n, C))
    const same = upsertLandmarkSorted(list, lm(5n, U))
    expect(same).toBe(list)
    expect(list.map(m => m.seq)).toEqual([2n, 5n, 8n])
    expect(list.map(m => m.kind)).toEqual([U, U, C])
  })

  it('replaces the entry when the completion differs', () => {
    const initial = upsertLandmarkSorted([], lm(5n, T, MessageCompletion.UNSPECIFIED))
    const updated = upsertLandmarkSorted(initial, lm(5n, T, MessageCompletion.ERROR))
    expect(updated).not.toBe(initial)
    expect(updated).toEqual([
      lm(5n, T, MessageCompletion.ERROR),
    ])
  })
})

describe('removeLandmarkAt', () => {
  it('drops the seq and returns the same reference when absent', () => {
    const list = upsertLandmarkSorted(upsertLandmarkSorted([], lm(1n, U)), lm(2n, C))
    expect(removeLandmarkAt(list, 1n).map(m => m.seq)).toEqual([2n])
    expect(removeLandmarkAt(list, 99n)).toBe(list)
  })
})

describe('landmarkOfMessage', () => {
  it('returns undefined for the kind UNSPECIFIED and non-positive sequences', () => {
    expect(landmarkOfMessage({
      seq: 5n,
      landmarkKind: LandmarkKind.UNSPECIFIED,
      completion: MessageCompletion.COMPLETE,
      createdAt: '2026-11-25T01:53:41.146Z',
    })).toBeUndefined()
    expect(landmarkOfMessage({
      seq: 0n,
      landmarkKind: LandmarkKind.USER_MESSAGE,
      completion: MessageCompletion.UNSPECIFIED,
      createdAt: '2026-11-25T01:53:41.146Z',
    })).toBeUndefined()
  })

  it('gives atMs 0 for an unreadable createdAt', () => {
    expect(landmarkOfMessage({
      seq: 7n,
      landmarkKind: LandmarkKind.TURN_END,
      completion: MessageCompletion.ERROR,
      createdAt: 'not-a-timestamp',
    })).toEqual({
      seq: 7n,
      kind: LandmarkKind.TURN_END,
      completion: MessageCompletion.ERROR,
      atMs: 0,
    })
  })

  it('parses a valid createdAt in landmarkFromProto', () => {
    const ts = '2026-11-25T01:53:41.146Z'
    const proto = create(LandmarkSchema, {
      seq: 7n,
      kind: LandmarkKind.FAILED_ROW,
      completion: MessageCompletion.ERROR,
      createdAt: ts,
    })
    expect(landmarkFromProto(proto)).toEqual({
      seq: 7n,
      kind: LandmarkKind.FAILED_ROW,
      completion: MessageCompletion.ERROR,
      atMs: Date.parse(ts),
    })
  })
})

describe('createLandmarksStore', () => {
  it('replaces landmarks, sorts and dedupes, and records the range on seed', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(8n, C),
        lm(2n, U),
        lm(8n, C),
      ], 1n, 10n)
      const st = s.get('a1')
      expect(st.loaded).toBe(true)
      expect(st.landmarks.map(m => m.seq)).toEqual([2n, 8n])
      expect(st.minSeq).toBe(1n)
      expect(st.seedMaxSeq).toBe(10n)
    })
  })

  it('ignores an unset range for min and max, keeping prior values', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(3n, U),
      ], 2n, 20n)
      s.seed('a1', [
        lm(3n, U),
        lm(5n, U),
      ], undefined, undefined)
      const st = s.get('a1')
      expect(st.minSeq).toBe(2n)
      expect(st.seedMaxSeq).toBe(20n)
      expect(st.landmarks.map(m => m.seq)).toEqual([3n, 5n])
    })
  })

  it('stays unloaded when the first seed has an indeterminate range, then loads on a good reseed', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(5n, U),
      ], undefined, undefined)
      expect(s.get('a1').loaded).toBe(false)
      s.seed('a1', [
        lm(5n, U),
      ], 4n, 8n)
      expect(s.get('a1').loaded).toBe(true)
      expect(s.get('a1').minSeq).toBe(4n)
    })
  })

  it('removes a cached landmark beyond the current history tail on reseed', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
        lm(9n, U),
      ], 1n, 9n)
      s.seed('a1', [
        lm(2n, U),
      ], 1n, 5n)
      expect(s.get('a1').landmarks.map(m => m.seq)).toEqual([2n])
    })
  })

  it('removes a cached landmark below the current history tail on reseed', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
        lm(4n, U),
      ], 1n, 5n)
      s.seed('a1', [
        lm(2n, U),
      ], 1n, 5n)
      expect(s.get('a1').landmarks.map(m => m.seq)).toEqual([2n])
    })
  })

  it('replaces the landmark of a sequence whose kind changed on note', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(5n, LandmarkKind.COMPACTION),
      ], 1n, 10n)
      const r0 = s.liveRevision('a1')
      s.note('a1', lm(5n, LandmarkKind.AGENT_ERROR))
      expect(s.get('a1').landmarks).toEqual([
        lm(5n, LandmarkKind.AGENT_ERROR),
      ])
      expect(s.liveRevision('a1')).toBeGreaterThan(r0)
    })
  })

  it('ignores invalid sequences and UNSPECIFIED kinds, and does not bump revision on equal re-note', () => {
    withStore((s) => {
      s.seed('a1', [], 1n, 5n)
      const r0 = s.liveRevision('a1')
      s.note('a1', lm(3n, C))
      const r1 = s.liveRevision('a1')
      expect(r1).toBeGreaterThan(r0)
      s.note('a1', lm(3n, C))
      s.note('a1', lm(0n, U))
      s.note('a1', lm(-1n, C))
      s.note('a1', lm(4n, LandmarkKind.UNSPECIFIED))
      expect(s.liveRevision('a1')).toBe(r1)
      expect(s.get('a1').landmarks).toEqual([
        lm(3n, C),
      ])
    })
  })

  it('lowers minSeq on note when empty or earlier, and does not raise minSeq for a later seq', () => {
    withStore((s) => {
      s.seed('a1', [], 0n, 0n)
      s.note('a1', lm(7n, U))
      expect(s.get('a1').minSeq).toBe(7n)
      s.note('a1', lm(9n, U))
      expect(s.get('a1').minSeq).toBe(7n)
    })
  })

  it('raises the live revision on remove for a sequence with no landmark', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
      ], 1n, 5n)
      const r0 = s.liveRevision('a1')
      s.remove('a1', 99n)
      expect(s.liveRevision('a1')).toBe(r0 + 1)
      s.remove('a1', 0n)
      s.remove('a1', -1n)
      expect(s.liveRevision('a1')).toBe(r0 + 1)
    })
  })

  it('removes a stored landmark and raises the live revision on clear', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
        lm(4n, C),
      ], 1n, 5n)
      const r0 = s.liveRevision('a1')
      s.clear('a1', 2n)
      expect(s.get('a1').landmarks).toEqual([
        lm(4n, C),
      ])
      expect(s.liveRevision('a1')).toBe(r0 + 1)
    })
  })

  it('keeps the list reference and live revision on clear for a sequence with no landmark', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
      ], 1n, 5n)
      const listBefore = s.get('a1').landmarks
      const r0 = s.liveRevision('a1')
      s.clear('a1', 9n)
      expect(s.get('a1').landmarks).toBe(listBefore)
      expect(s.liveRevision('a1')).toBe(r0)

      const attempt = s.beginSeed('a1')
      s.clear('a1', 9n)
      expect(s.get('a1').landmarks).toBe(listBefore)
      expect(s.liveRevision('a1')).toBe(r0)
      attempt.end()
    })
  })

  it('does not let a seed restore a landmark that clear removed during the seed', () => {
    withStore((s) => {
      const attempt = s.beginSeed('a1')
      s.clear('a1', 9n)
      s.seed('a1', [
        lm(9n, U),
        lm(12n, C),
      ], 1n, 12n, attempt)
      attempt.end()
      expect(s.get('a1').landmarks).toEqual([
        lm(12n, C),
      ])
    })
  })

  it('drops nothing from a later seed for a clear before beginSeed or after attempt end', () => {
    withStore((s) => {
      s.clear('a1', 9n)
      const first = s.beginSeed('a1')
      first.end()
      s.clear('a1', 10n)
      const second = s.beginSeed('a1')
      s.seed('a1', [
        lm(9n, U),
        lm(10n, C),
      ], 1n, 12n, second)
      second.end()
      expect(s.get('a1').landmarks).toEqual([
        lm(9n, U),
        lm(10n, C),
      ])
    })
  })

  it('keeps separate cleared sets across overlapping attempts and lets note re-establish a seq', () => {
    withStore((s) => {
      const first = s.beginSeed('a1')
      s.clear('a1', 9n)
      s.note('a1', lm(9n, U))
      const second = s.beginSeed('a1')
      s.seed('a1', [
        lm(9n, U),
      ], 1n, 12n, second)
      second.end()
      first.end()
      expect(s.get('a1').landmarks).toEqual([
        lm(9n, U),
      ])
    })
  })

  it('ends attempts on forget and keeps a newer attempt intact when an old attempt ends late', () => {
    withStore((s) => {
      const attemptA = s.beginSeed('a1')
      s.forget('a1')
      const attemptB = s.beginSeed('a1')
      attemptA.end()
      s.clear('a1', 9n)
      s.seed('a1', [
        lm(9n, U),
        lm(12n, C),
      ], 1n, 12n, attemptB)
      attemptB.end()
      expect(s.get('a1').landmarks).toEqual([
        lm(12n, C),
      ])
    })
  })

  it('clears the agent and resets its live revision on forget', () => {
    withStore((s) => {
      s.seed('a1', [
        lm(2n, U),
        lm(4n, C),
      ], 1n, 5n)
      s.remove('a1', 2n)
      expect(s.get('a1').landmarks).toEqual([
        lm(4n, C),
      ])
      expect(s.liveRevision('a1')).toBeGreaterThan(0)
      s.forget('a1')
      expect(s.get('a1').loaded).toBe(false)
      expect(s.get('a1').landmarks).toEqual([])
      expect(s.liveRevision('a1')).toBe(0)
    })
  })
})

describe('resolveRailRange', () => {
  function inputs(overrides: Partial<RailRangeInputs> = {}): RailRangeInputs {
    return {
      seededMinSeq: 10n,
      seedMaxSeq: 100n,
      liveMaxSeq: 0n,
      windowFirstSeq: undefined,
      windowLastSeq: undefined,
      hasOlderMessages: false,
      ...overrides,
    }
  }

  it('uses the loaded window head when the oldest page is loaded and seeded min otherwise', () => {
    expect(resolveRailRange(inputs({ hasOlderMessages: false, windowFirstSeq: 20n })).minSeq).toBe(20n)
    expect(resolveRailRange(inputs({ hasOlderMessages: false, windowFirstSeq: undefined })).minSeq).toBe(10n)
    expect(resolveRailRange(inputs({ hasOlderMessages: true, windowFirstSeq: 20n })).minSeq).toBe(10n)
  })

  it('resolves maxSeq from liveTail, seedMaxSeq, and window tail', () => {
    expect(resolveRailRange(inputs({ liveMaxSeq: 150n, windowLastSeq: 140n })).maxSeq).toBe(150n)
    expect(resolveRailRange(inputs({ liveMaxSeq: 0n, seedMaxSeq: 100n, windowLastSeq: undefined })).maxSeq).toBe(100n)
    expect(resolveRailRange(inputs({ liveMaxSeq: 0n, seedMaxSeq: 100n, windowLastSeq: 120n })).maxSeq).toBe(120n)
    expect(resolveRailRange(inputs({ liveMaxSeq: 150n, windowLastSeq: 200n })).maxSeq).toBe(200n)
    expect(resolveRailRange(inputs({ liveMaxSeq: 150n, windowLastSeq: 150n })).maxSeq).toBe(150n)
  })
})
