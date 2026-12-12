import { describe, expect, it, vi } from 'vitest'
import { FOLLOW_TOLERANCE_PX } from './chatScrollGeometry'
import { createSeenScrollPosition, currentDelta, directDelta } from './chatScrollSeenPosition'
import { makeFakeScrollDiv } from './useChatScroll.testkit'

/**
 * A list of `scrollHeight` px in a 500px view at `scrollTop`, and a seen position that noted
 * it, as the scroll handler or an own write does. By default: 5000px at its bottom, 4500.
 */
function notedAt(scrollTop = 4500, scrollHeight = 5000) {
  const div = makeFakeScrollDiv()
  div.setClientHeight(500)
  div.setScrollHeight(scrollHeight)
  div.setScrollTop(scrollTop)
  const seen = createSeenScrollPosition()
  seen.note(div.el)
  return { div, seen }
}

/** A list at its bottom, 4500, that the seen position noted (see notedAt). */
const atBottom = () => notedAt()

describe('createSeenScrollPosition', () => {
  it('starts at 0', () => {
    const seen = createSeenScrollPosition()
    expect(seen.preview(makeFakeScrollDiv().el).sample).toEqual({ rawTop: 0, maxTop: 0, height: 0 })
  })

  it('finds no upward move before the first note', () => {
    const div = makeFakeScrollDiv()
    div.setClientHeight(500)
    div.setScrollHeight(5000)
    const seen = createSeenScrollPosition()
    const observation = seen.preview(div.el)
    expect(seen.hasUnseenUpwardMove(observation)).toBe(false)
    expect(observation).toMatchObject({
      sample: { maxTop: 4500 },
      contactTop: undefined,
    })
  })

  it('returns the clamped position of the last note', () => {
    const { div, seen } = atBottom()
    // A rubber-band overscroll at the top: the raw position is below 0.
    div.setRawScrollTop(-20)
    seen.note(div.el)
    expect(seen.preview(div.el)).toMatchObject({
      sample: { rawTop: -20 },
      motionOriginTop: 0,
    })
    div.setScrollTop(1200)
    seen.note(div.el)
    expect(seen.preview(div.el)).toMatchObject({
      sample: { rawTop: 1200 },
      motionOriginTop: 1200,
    })
  })

  it('clamps the seen position of an overscroll at the bottom to the maximum', () => {
    const { div, seen } = atBottom()
    div.setRawScrollTop(4530)
    seen.note(div.el)
    expect(seen.preview(div.el)).toMatchObject({
      sample: { rawTop: 4530 },
      motionOriginTop: 4500,
    })
    div.setScrollTop(4499)
    expect(currentDelta(seen.preview(div.el))).toBe(-1)
  })

  describe('hasUnseenRawMove', () => {
    it('finds no move at the noted position', () => {
      const { div, seen } = atBottom()
      expect(seen.hasUnseenRawMove(div.el)).toBe(false)
    })

    it('finds a move with no event in either direction', () => {
      const { div, seen } = atBottom()
      div.setScrollTop(4499)
      expect(seen.hasUnseenRawMove(div.el)).toBe(true)
      div.setScrollTop(4000)
      seen.note(div.el)
      div.setScrollTop(4100)
      expect(seen.hasUnseenRawMove(div.el)).toBe(true)
    })

    it('compares the raw position, not the clamped one', () => {
      const { div, seen } = atBottom()
      // A rubber-band overscroll at the top: the clamped position stays 0 while the raw
      // position moves.
      div.setRawScrollTop(-20)
      seen.note(div.el)
      expect(seen.hasUnseenRawMove(div.el)).toBe(false)
      div.setRawScrollTop(0)
      expect(seen.hasUnseenRawMove(div.el)).toBe(true)
    })

    it('finds the clamp of a taller viewport as a raw move', () => {
      const { div, seen } = atBottom()
      div.setClientHeight(600)
      expect(div.getScrollTop()).toBe(4400)
      expect(seen.hasUnseenRawMove(div.el)).toBe(true)
    })
  })

  describe('preview', () => {
    it.each([5000, 5040])('retains contact through a reversal with content height %i', (height) => {
      const { div, seen } = atBottom()
      div.setClientHeight(600)
      div.setScrollHeight(height)
      seen.noteRange(div.el)
      div.setClientHeight(520)
      seen.noteRange(div.el)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: height - 520 },
        contactTop: 4400,
      })
      for (const top of [4399, 4398]) {
        div.setScrollTop(top)
        seen.noteRange(div.el)
        const observation = seen.preview(div.el)
        expect(observation.contactTop).toBe(4400)
        expect(seen.hasUnseenUpwardMove(observation)).toBe(false)
      }
      div.setScrollTop(4397.5)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      div.setScrollTop(height - 520)
      seen.note(div.el)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: height - 520 },
        contactTop: undefined,
      })
    })

    it.each([
      [4500, 600],
      [4500, 500],
      [4499, 500],
    ])('rejects an inferred clamp after observing %i before resizing to %i', (top, height) => {
      const { div, seen } = atBottom()
      div.setScrollHeight(5200)
      div.setClientHeight(600)
      expect(div.getScrollTop()).toBe(4500)
      div.setScrollTop(top)
      seen.noteRange(div.el)
      div.setClientHeight(height)
      div.setScrollTop(4400)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    it('keeps a drag that precedes growth', () => {
      const { div, seen } = atBottom()
      div.setScrollTop(4400)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      div.setClientHeight(600)
      const observation = seen.preview(div.el)
      expect(observation).toMatchObject({
        sample: { maxTop: 4600 },
        contactTop: undefined,
      })
      expect(seen.hasUnseenUpwardMove(observation)).toBe(true)
    })

    it('keeps half a pixel of direct travel past a measured contraction', () => {
      const { div, seen } = atBottom()
      seen.beginInput(div.el)
      div.setClientHeight(600)
      div.setRawScrollTop(4399.5)
      seen.noteRange(div.el, true)
      div.setScrollHeight(5040)
      expect(directDelta(seen.preview(div.el, true))).toBe(-0.5)
    })

    it('measures fractional growth between equal client heights', () => {
      const { div, seen } = atBottom()
      vi.spyOn(div.el, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 0, 500.4))
      div.setScrollHeight(5040)
      div.setRawScrollTop(4499.5)
      expect(seen.preview(div.el).contactTop).toBeCloseTo(4499.6)
    })

    it('is the maximum position of the note while nothing changes', () => {
      const { div, seen } = notedAt(4000)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4500 },
        contactTop: undefined,
      })
    })

    it('forgets a contraction that only a preview saw', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      expect(seen.preview(div.el).contactTop).toBe(4400)
      div.setScrollHeight(5200)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4700 },
        contactTop: undefined,
      })
    })

    it('keeps the contact that noteRange recorded', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      seen.noteRange(div.el)
      div.setScrollHeight(4950)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      expect(seen.preview(div.el).contactTop).toBe(4400)
    })

    it('lowers the maximum of the note by the growth of the viewport, also after the content grew again', () => {
      const { div, seen } = atBottom()
      // The viewport grows by 100px: the maximum is 4400. The content then grows by 40px.
      div.setClientHeight(600)
      div.setScrollHeight(5040)
      expect(div.el.scrollHeight - div.el.clientHeight).toBe(4440)
      expect(seen.preview(div.el).contactTop).toBe(4400)
    })

    it('ignores a viewport that shrinks', () => {
      const { div, seen } = atBottom()
      div.setClientHeight(400)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4600 },
        contactTop: undefined,
      })
    })

    it('measures the growth of the viewport from the last note', () => {
      const { div, seen } = atBottom()
      div.setClientHeight(600)
      seen.note(div.el)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4400 },
        contactTop: undefined,
      })
      div.setScrollHeight(5040)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4440 },
        contactTop: undefined,
      })
      div.setClientHeight(650)
      expect(div.getScrollTop()).toBe(4390)
      expect(seen.preview(div.el).contactTop).toBe(4390)
    })

    it('keeps the earlier contraction when the viewport grows first', () => {
      const { div, seen } = atBottom()
      div.setClientHeight(600)
      seen.note(div.el)
      div.setClientHeight(650)
      div.setScrollHeight(5040)
      expect(div.getScrollTop()).toBe(4350)
      expect(seen.preview(div.el).contactTop).toBe(4350)
    })

    it('never goes below 0', () => {
      // A list of 600px in a 500px view, at its bottom, 100. The viewport grows by 400px.
      const { div, seen } = notedAt(100, 600)
      div.setClientHeight(900)
      div.setScrollHeight(2000)
      expect(seen.preview(div.el).contactTop).toBe(0)
    })

    it('drops the recorded range at the next note', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      seen.note(div.el)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 4700 },
        contactTop: undefined,
      })
    })

    it('records no contact while a short list becomes scrollable', () => {
      // 300px of content in a 500px view: the list cannot scroll.
      const { div, seen } = notedAt(0, 300)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 0 },
        motionOriginTop: 0,
        contactTop: undefined,
      })
      div.setClientHeight(800)
      expect(seen.preview(div.el)).toMatchObject({
        sample: { maxTop: 0 },
        contactTop: undefined,
      })
      div.setClientHeight(200)
      const observation = seen.preview(div.el)
      expect(observation).toMatchObject({
        sample: { maxTop: 100 },
        contactTop: undefined,
      })
      expect(seen.hasUnseenUpwardMove(observation)).toBe(false)
    })
  })

  describe('pending displacement', () => {
    function observe({ div, seen }: ReturnType<typeof notedAt>, active = true) {
      const result = seen.preview(div.el, active)
      expect(seen.preview(div.el, active)).toEqual(result)
      for (let i = 0; i < 2; i++) {
        seen.noteRange(div.el, active)
        expect(seen.preview(div.el, active)).toEqual(result)
      }
      return result
    }

    it.each([
      {
        path: [1800, 2000],
        prior: 0,
        current: 0,
      },
      {
        path: [2200, 1900],
        prior: 200,
        current: 0,
      },
      {
        path: [2200, 1900, 1700],
        prior: 200,
        current: -200,
      },
      {
        path: [2200, 1900, 1700, 1900],
        prior: 200,
        current: 0,
      },
      {
        path: [1999.5, 1900.5],
        prior: -0.5,
        current: 0,
      },
      {
        path: [1900],
        prior: 0,
        current: 0,
      },
    ])('retains the latest displacement along $path', ({ path, prior, current }) => {
      const h = notedAt(2000)
      const { div, seen } = h
      seen.beginInput(div.el)
      let contracted = false
      for (const top of path) {
        if (!contracted && (top === 1900 || top === 1900.5)) {
          contracted = true
          div.setScrollHeight(2400)
          div.setRawScrollTop(top)
          expect(observe(h).contactTop).toBe(1900)
          div.setScrollHeight(5000)
          expect(div.getScrollTop()).toBe(top)
        }
        else {
          div.setScrollTop(top)
        }
        observe(h)
      }
      const pending = observe(h)
      expect(pending.priorDelta).toBe(prior)
      expect(pending.priorDirectDelta).toBe(prior)
      expect(currentDelta(pending)).toBe(current)
      expect(directDelta(pending)).toBe(current)
      seen.note(div.el)
      const reset = observe(h)
      expect(reset).toMatchObject({ priorDelta: 0, priorDirectDelta: 0, contactTop: undefined })
      expect(currentDelta(reset)).toBe(0)
      expect(directDelta(reset)).toBe(0)
    })

    it.each([4399, 4400])('keeps an uninterrupted drag across a shrinking maximum of %i', (maxTop) => {
      const h = notedAt(4400)
      const { div, seen } = h
      seen.beginInput(div.el)
      div.setScrollTop(4399)
      observe(h)
      div.setScrollHeight(maxTop + 500)
      div.setScrollTop(4398)
      observe(h)
      div.setScrollHeight(5000)
      div.setScrollTop(4400)
      const returned = observe(h)
      expect(returned).toMatchObject({ priorDelta: 0, priorDirectDelta: 0, contactTop: undefined })
      expect(currentDelta(returned)).toBe(0)
      expect(directDelta(returned)).toBe(0)
      expect(seen.hasUnseenUpwardMove(returned)).toBe(false)
    })

    it('keeps a direct return separate from a passive approach', () => {
      const h = notedAt(2000)
      const { div, seen } = h
      div.setScrollTop(2200)
      seen.beginInput(div.el)
      for (const top of [2200, 2000, 2200, 2000]) {
        div.setScrollTop(top)
        const sample = observe(h)
        expect(currentDelta(sample)).toBe(top - 2000)
        expect(directDelta(sample)).toBe(top - 2200)
      }
      div.setScrollHeight(2400)
      expect(observe(h)).toMatchObject({ priorDelta: 0, priorDirectDelta: -200 })
    })

    it.each([1, 2])('allows passive travel to cancel across %i stationary presses', (count) => {
      const h = notedAt(2000)
      h.div.setScrollTop(2200)
      for (let i = 0; i < count; i++) {
        h.seen.beginInput(h.div.el)
        expect(directDelta(observe(h))).toBe(0)
      }
      h.div.setScrollTop(2000)
      expect(currentDelta(observe(h, false))).toBe(0)
    })

    it.each([848.8, 848.3])('uses exact endpoints on a fractional return to %f', (end) => {
      const h = notedAt(800)
      h.div.setScrollTop(848.8)
      h.seen.beginInput(h.div.el)
      h.div.setScrollTop(2898.4)
      observe(h)
      h.div.setScrollTop(end)
      expect(directDelta(observe(h))).toBe(end === 848.8
        ? 0
        : -0.5)
    })
  })

  describe('hasUnseenUpwardMove', () => {
    it('finds no move at the noted position', () => {
      const { div, seen } = atBottom()
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('finds a move up past the follow tolerance with no event', () => {
      const { div, seen } = atBottom()
      div.setScrollTop(4500 - FOLLOW_TOLERANCE_PX - 0.5)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      div.setScrollTop(1000)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    it('finds no move of at most the follow tolerance', () => {
      const { div, seen } = atBottom()
      div.setScrollTop(4500 - FOLLOW_TOLERANCE_PX)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('finds no upward move for a move down', () => {
      const { div, seen } = notedAt(4000)
      div.setScrollTop(4200)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('finds no move after the event of the move noted it', () => {
      const { div, seen } = atBottom()
      div.setScrollTop(4000)
      seen.note(div.el)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('reads a clamp that a shrink forced as no move, with no record', () => {
      const { div, seen } = atBottom()
      // The content shrinks by 100px: the browser clamps the view to the new maximum.
      div.setScrollHeight(4900)
      expect(div.getScrollTop()).toBe(4400)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('reads a clamp that no check recorded as a move once the content grows again', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      // The predicate records nothing, so the growth hides the clamp.
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      div.setScrollHeight(5200)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    it('keeps a clamp that noteRange recorded forced after the content grows again', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      // A move of the reader above the clamped position still counts.
      div.setScrollTop(4400 - FOLLOW_TOLERANCE_PX - 1)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    it('keeps the contact that noteRange recorded', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      seen.noteRange(div.el)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
    })

    it('records no clamp in noteRange for a range that holds the position', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(5200)
      seen.noteRange(div.el)
      div.setScrollTop(4300)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    it('drops the recorded clamp at the next note', () => {
      const { div, seen } = atBottom()
      div.setScrollHeight(4900)
      seen.noteRange(div.el)
      div.setScrollHeight(5200)
      div.setScrollTop(4700)
      seen.note(div.el)
      div.setScrollTop(4600)
      expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
    })

    describe('a viewport that grows taller', () => {
      it('reads the clamp as no move', () => {
        const { div, seen } = atBottom()
        div.setClientHeight(600)
        expect(div.getScrollTop()).toBe(4400)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      })

      it('reads the clamp as no move after the content grows again, with no record', () => {
        const { div, seen } = atBottom()
        // A send shrinks the composer, so the list grows by 100px and the browser clamps the
        // view to 4400. The thinking indicator then adds 40px, and no check ran in between.
        div.setClientHeight(600)
        div.setScrollHeight(5040)
        expect(div.getScrollTop()).toBe(4400)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      })

      it('finds a move of the reader beyond the growth of the viewport', () => {
        const { div, seen } = atBottom()
        div.setClientHeight(600)
        div.setScrollHeight(5040)
        div.setScrollTop(4400 - FOLLOW_TOLERANCE_PX)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
        div.setScrollTop(4400 - FOLLOW_TOLERANCE_PX - 0.5)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      })

      it('finds a move of a reader far above the bottom, whom the growth cannot clamp', () => {
        // The reader is at 3000, 1500px above the bottom. A viewport that grows by 100px
        // lowers the maximum to 4400, which is still far below the reader.
        const { div, seen } = notedAt(3000)
        div.setClientHeight(600)
        expect(div.getScrollTop()).toBe(3000)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
        div.setScrollTop(3000 - FOLLOW_TOLERANCE_PX - 0.5)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      })

      it('accounts only for the part of the growth that reaches a reader near the bottom', () => {
        // The reader is at 4450, 50px above the bottom. A viewport that grows by 100px lowers
        // the maximum to 4400, so the clamp moves the reader by 50px, and no farther.
        const { div, seen } = notedAt(4450)
        div.setClientHeight(600)
        div.setScrollHeight(5040)
        expect(div.getScrollTop()).toBe(4400)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
        div.setScrollTop(4400 - FOLLOW_TOLERANCE_PX - 0.5)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      })

      it('finds a move up under a viewport that shrinks', () => {
        const { div, seen } = atBottom()
        div.setClientHeight(400)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
        div.setScrollTop(4490)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(true)
      })

      it('finds a bounce back from an overscroll at the bottom as no move', () => {
        const { div, seen } = atBottom()
        div.setRawScrollTop(4530)
        seen.note(div.el)
        div.setScrollHeight(5200)
        div.setScrollTop(4500)
        expect(seen.hasUnseenUpwardMove(seen.preview(div.el))).toBe(false)
      })
    })
  })
})
