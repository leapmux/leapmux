import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { after, appendPosition, first, insertAt, isValidRank, mid, positionAtInsertIdx, spaced } from '~/lib/lexorank'

const goRankVectors = JSON.parse(readFileSync(resolve(import.meta.dirname, '../../../testdata/lexorank_insert_at.json'), 'utf8')) as {
  name: string
  positions: string[]
  spaced?: boolean
  ranks: string[]
  respaced?: Record<number, string[]>
}[]

describe('lexorank', () => {
  describe('first', () => {
    it('should return a non-empty string', () => {
      expect(first()).toBeTruthy()
      expect(first()).toBe('n')
    })
  })

  describe('isValidRank', () => {
    it.each(['b', 'n', 'z', 'an', 'ab', 'zz'])('accepts %j', (rank) => {
      expect(isValidRank(rank)).toBe(true)
    })

    it.each(['', 'a', 'na', 'A', 'nN', '0', 'n1', 'n ', '`n', 'n{', 'é', 'n\n'])('refuses %j', (rank) => {
      expect(isValidRank(rank)).toBe(false)
    })
  })

  describe('after', () => {
    it('should return a rank after the given string', () => {
      const a = first()
      const b = after(a)
      expect(b > a).toBe(true)
    })

    it('should produce strictly increasing sequence', () => {
      let prev = first()
      for (let i = 0; i < 10; i++) {
        const next = after(prev)
        expect(next > prev).toBe(true)
        prev = next
      }
    })

    it('carries through trailing z and leaves insertion space', () => {
      expect(['', 'n', 'nn', 'y', 'z', 'zz', 'nz', 'naz', 'yzz', 'zaazz'].map(after))
        .toEqual(['n', 'o', 'no', 'z', 'zaaab', 'zzaaab', 'ob', 'nbb', 'zab', 'zabab'])
      let rank = ''
      for (let i = 0; i < 10_000; i++) {
        const next = after(rank)
        const between = mid(rank, next)
        expect(isValidRank(next) && next.length <= 5).toBe(true)
        expect(isValidRank(between) && rank < between && between < next).toBe(true)
        rank = next
      }
    })
  })

  describe('mid', () => {
    it('should return first() when both args are empty', () => {
      expect(mid('', '')).toBe(first())
    })

    it('should return rank before b when a is empty', () => {
      const b = 'n'
      const result = mid('', b)
      expect(result < b).toBe(true)
      expect(result.length).toBeGreaterThan(0)
    })

    it('should return rank after a when b is empty', () => {
      const a = 'n'
      const result = mid(a, '')
      expect(result > a).toBe(true)
    })

    it('should return rank between a and b', () => {
      const a = 'b'
      const b = 'z'
      const result = mid(a, b)
      expect(result > a).toBe(true)
      expect(result < b).toBe(true)
    })

    it('advances a lower suffix starting with z between adjacent letters', () => {
      for (const lower of ['azpn', 'ayzpn', 'azzzn']) {
        const rank = mid(lower, 'ban')
        expect(rank > lower).toBe(true)
        expect(rank < 'ban').toBe(true)
        expect(mid('ban', lower)).toBe(rank)
      }
    })

    it('should handle adjacent characters', () => {
      const a = 'a'
      const b = 'b'
      const result = mid(a, b)
      expect(result > a).toBe(true)
      expect(result < b).toBe(true)
    })

    it('should produce valid mid for sequential insertions', () => {
      const ranks: string[] = [
        first(),
      ]
      for (let i = 0; i < 20; i++) {
        const prev = ranks[ranks.length - 1]!
        const next = mid(prev, '')
        expect(next > prev).toBe(true)
        ranks.push(next)
      }

      // All ranks should be strictly ordered.
      for (let i = 1; i < ranks.length; i++) {
        expect((ranks[i] ?? '') > (ranks[i - 1] ?? '')).toBe(true)
      }
    })

    it('should produce valid mid for insertions between bounds', () => {
      const lo = 'a'
      let hi = 'z'
      for (let i = 0; i < 20; i++) {
        const m = mid(lo, hi)
        expect(m > lo).toBe(true)
        expect(m < hi).toBe(true)
        hi = m
      }
    })

    it('should handle equal strings', () => {
      const result = mid('nn', 'nn')
      expect(result > 'nn').toBe(true)
    })
  })

  describe('positionAtInsertIdx', () => {
    it('returns first() for an empty list', () => {
      expect(positionAtInsertIdx([], 0)).toBe(first())
    })

    it('returns rank before head when inserting at index 0', () => {
      const items = [
        { position: 'n' },
        { position: 'p' },
      ]
      const result = positionAtInsertIdx(items, 0)
      expect(result < 'n').toBe(true)
    })

    it('returns rank between neighbours for an interior index', () => {
      const items = [
        { position: 'a' },
        { position: 'm' },
        { position: 'z' },
      ]
      const result = positionAtInsertIdx(items, 1)
      expect(result > 'a').toBe(true)
      expect(result < 'm').toBe(true)
    })

    it('returns rank after tail when inserting at length', () => {
      const items = [
        { position: 'b' },
        { position: 'n' },
      ]
      const result = positionAtInsertIdx(items, items.length)
      expect(result > 'n').toBe(true)
    })

    it('treats missing positions as empty (head/tail edges)', () => {
      // The head item carries no `position` key at all: missing, not undefined.
      const itemsHead = [
        {},
        { position: 'n' },
      ]
      const headResult = positionAtInsertIdx(itemsHead, 1)
      // prevPos is empty (missing → ''), nextPos is 'n', so this is mid('', 'n').
      expect(headResult < 'n').toBe(true)
      expect(headResult.length).toBeGreaterThan(0)
    })
  })
})

describe('appendPosition', () => {
  it('sorts after the last item', () => {
    expect(appendPosition([
      { position: 'n' },
      { position: 'u' },
    ]) > 'u').toBe(true)
  })

  it('returns the first rank for an empty list', () => {
    expect(appendPosition([])).toBe(first())
  })

  it('keeps producing distinct ranks when appended repeatedly', () => {
    // The collision this replaced: three call sites each computed the append
    // rank by hand, and a hardcoded constant would have landed every new item
    // on the same position, leaving the SQL planner to shuffle the tied rows.
    const items: { position: string }[] = []
    for (let i = 0; i < 8; i++) {
      items.push({
        position: appendPosition(items),
      })
    }
    const ranks = items.map(i => i.position)
    expect(new Set(ranks).size).toBe(ranks.length)
    expect([...ranks].sort()).toEqual(ranks)
  })
})

describe('mid with a descending pair', () => {
  // `between` subtracts one character code from another to find a gap. Given a
  // descending pair it reported a gap where there was none: for two adjacent
  // characters it answered a rank EQUAL to the lower bound, which collides with
  // the row that bound names, and two rows that share a rank are ordered by
  // whatever the SQL planner picks.
  //
  // The Go original computes the same subtraction on a `byte`, so a descending
  // pair wrapped there instead of going negative -- the two ports disagreed on
  // the same input. Both now normalize the pair.
  const descending: readonly (readonly [string, string])[] = [
    ['nng', 'nn'], // a panel dragged below Archived
    ['o', 'n'], // adjacent characters: the collision case
    ['n', 'a'],
    ['zz', 'aa'],
    ['nn', 'n'],
  ]

  it('answers a rank strictly between the two, whichever order they arrive in', () => {
    for (const [hi, lo] of descending) {
      const m = mid(hi, lo)
      expect(m > lo, `mid(${hi}, ${lo}) = ${m} must sort after ${lo}`).toBe(true)
      expect(m < hi, `mid(${hi}, ${lo}) = ${m} must sort before ${hi}`).toBe(true)
    }
  })

  it('does not depend on the argument order', () => {
    for (const [hi, lo] of descending)
      expect(mid(hi, lo)).toBe(mid(lo, hi))
  })
})

describe('insertAt', () => {
  it('places rows at the start, middle and end', () => {
    expect(insertAt([], 0)).toEqual({ rank: 'n', respaced: [] })
    expect(insertAt(['n', 'o'], 0).rank).toBe('g')
    expect(insertAt(['b', 'y'], 1).rank).toBe('m')
    expect(insertAt(['n', 'o'], 2).rank).toBe('p')
    expect(insertAt(['n', 'n'], 1)).toEqual({ rank: 'mn', respaced: ['gn', 'sn'] })
    expect(insertAt(['a', 'b'], 0)).toEqual({ rank: 'gn', respaced: ['mn', 'sn'] })
    expect(insertAt(['é'], 0)).toEqual({ rank: 'in', respaced: ['qn'] })
  })

  it.each(goRankVectors)('matches the Go ranks and respaced peers for $name', (vector) => {
    const { positions, ranks, respaced } = vector
    if (vector.spaced)
      expect(spaced(positions.length)).toEqual(positions)
    expect(ranks).toHaveLength(positions.length + 1)
    const input = Object.freeze([...positions])
    for (let index = 0; index <= positions.length; index++) {
      expect(insertAt(input, index), `index ${index}`).toEqual({ rank: ranks[index], respaced: respaced?.[index] ?? [] })
    }
  })

  it('rejects counts and indices outside the valid range', () => {
    expect(() => spaced(0)).toThrow(new RangeError('A positive item count is required.'))
    expect(() => spaced(-1)).toThrow(new RangeError('A positive item count is required.'))
    expect(() => insertAt([], 1)).toThrow(new RangeError('The insertion index is outside the list.'))
    expect(() => insertAt([], -1)).toThrow(new RangeError('The insertion index is outside the list.'))
  })
})
