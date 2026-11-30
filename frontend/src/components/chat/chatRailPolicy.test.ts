import type { ChatRowItem } from './chatRowItem'
import { describe, expect, it } from 'vitest'
import { canRenderSeqRailThumb, resolveScrollbarOwner } from './chatRailPolicy'
import { rowStartSeqs } from './chatScrollRailGeometry'

describe('chatRailPolicy', () => {
  describe('resolveScrollbarOwner', () => {
    const items = (seqs: bigint[]): ChatRowItem[] => seqs.map((seq, i) => ({ id: `m${i}`, hasSpanLines: false, seq }))
    // The window-shape half of ScrollbarOwnerInputs (itemCount + precomputed rowSeqs), so a test
    // states a window as its seqs and mirrors how ChatView memoizes rowStartSeqs once per commit.
    const window = (seqs: bigint[]) => ({
      itemCount: seqs.length,
      rowSeqs: rowStartSeqs(items(seqs)),
    })
    const base = {
      loaded: true,
      ...window([1n, 2n, 3n]),
      range: { minSeq: 1n, maxSeq: 3n },
      hasMoreOlder: false,
      hasMoreNewer: false,
      totalHeight: 5000,
      viewportHeight: 500,
    }

    it('an unseeded rail leaves the native scrollbar in charge', () => {
      expect(resolveScrollbarOwner({ ...base, loaded: false })).toBe('native')
    })

    it('an empty window scrolls with neither bar', () => {
      expect(resolveScrollbarOwner({
        ...base,
        ...window([]),
        range: { minSeq: 0n, maxSeq: 0n },
      })).toBe('none')
    })

    it('the rail owns scrolling for a multi-seq history that overflows', () => {
      expect(resolveScrollbarOwner(base)).toBe('rail')
    })

    it('neither bar shows when the whole history is loaded and fits', () => {
      expect(resolveScrollbarOwner({ ...base, totalHeight: 400 })).toBe('none')
    })

    it('the passed viewportHeight is the overflow measure (ChatView passes the content-box height)', () => {
      expect(resolveScrollbarOwner({ ...base, totalHeight: 502, viewportHeight: 500 })).toBe('rail')
      expect(resolveScrollbarOwner({ ...base, totalHeight: 532, viewportHeight: 500 })).toBe('rail')
      expect(resolveScrollbarOwner({ ...base, totalHeight: 532, viewportHeight: 532 })).toBe('none')
      expect(resolveScrollbarOwner({ ...base, totalHeight: 500, viewportHeight: 500 })).toBe('none')
    })

    it('the rail still owns scrolling when the loaded content fits but more history is off-window', () => {
      expect(resolveScrollbarOwner({ ...base, totalHeight: 400, hasMoreNewer: true })).toBe('rail')
    })

    it('hands a single-seq overflowing history back to the NATIVE bar (the strand fix)', () => {
      expect(canRenderSeqRailThumb(rowStartSeqs(items([7n])), { minSeq: 7n, maxSeq: 7n })).toBe(true)
      expect(resolveScrollbarOwner({
        ...base,
        ...window([7n]),
        range: { minSeq: 7n, maxSeq: 7n },
      })).toBe('native')
    })

    it('hands an invalid-sequence window to the native bar', () => {
      expect(resolveScrollbarOwner({
        ...base,
        ...window([0n, 0n]),
        range: { minSeq: 1n, maxSeq: 3n },
      })).toBe('native')
    })
  })
})
