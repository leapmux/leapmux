import { describe, expect, it } from 'vitest'
import { fuzzyRank } from './fuzzyRank'

describe('fuzzyRank', () => {
  it('orders exact > prefix > word-boundary > subsequence matches', () => {
    const exact = fuzzyRank('review', 'review')!
    const prefix = fuzzyRank('review', 'review-pr')!
    const boundary = fuzzyRank('review', 'code-review')!
    const subseq = fuzzyRank('review', 'r_e_v_i_e_w_tool')!

    expect(exact.score).toBeGreaterThan(prefix.score)
    expect(prefix.score).toBeGreaterThan(boundary.score)
    expect(boundary.score).toBeGreaterThan(subseq.score)
    expect(exact.indices).toEqual([0, 1, 2, 3, 4, 5])
  })

  it('uses smart-case (case-insensitive for lowercase queries, case-sensitive when uppercase is present)', () => {
    expect(fuzzyRank('chat', 'ChatInput.tsx')).not.toBeNull()
    expect(fuzzyRank('CI', 'ChatInput.tsx')).not.toBeNull()
    expect(fuzzyRank('CI', 'chatinput.tsx')).toBeNull()
  })

  it('keeps viable subsequences and maps case expansions to the original text', () => {
    expect.soft(fuzzyRank('ab', 'xaxb-a.txt')?.indices).toEqual([1, 3])
    expect(fuzzyRank('x', 'İx')?.indices).toEqual([1])
  })

  it('returns null when query cannot match target', () => {
    expect(fuzzyRank('xyz', 'review')).toBeNull()
    expect(fuzzyRank('toolong', 'short')).toBeNull()
  })
})
