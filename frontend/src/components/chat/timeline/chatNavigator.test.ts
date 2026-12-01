import type { Landmark } from '~/stores/chatLandmarks'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { createChatNavigator } from './chatNavigator'
import { timelineEntries } from './landmark'

function lm(seq: number, kind: LandmarkKind, completion = MessageCompletion.UNSPECIFIED): Landmark {
  return {
    seq: BigInt(seq),
    kind,
    completion,
    atMs: seq * 1000,
  }
}

function makeState(seq: bigint | undefined, offsetWithinRow = 0, atBottom = false): SavedViewportScroll {
  return {
    anchor: seq !== undefined
      ? { id: `m-${seq}`, offsetWithinRow, seq }
      : { id: 'no-seq', offsetWithinRow },
    atBottom,
    hasMoreNewer: false,
  }
}

describe('createChatNavigator', () => {
  it('records the origin once over consecutive jumps and restores it with back', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false)
      let state: SavedViewportScroll | undefined = makeState(20n, 45)
      const jumpToSeq = vi.fn(async (seq: bigint) => {
        state = makeState(seq, 0)
        return true
      })
      const jumpToAnchor = vi.fn().mockResolvedValue(true)
      const scrollToBottom = vi.fn()
      const [seqAtTop] = createSignal<number | null>(20.4)

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor,
        scrollToBottom,
      })

      expect(nav.canGoBack()).toBe(false)
      await nav.jumpTo(10n, { alignOffsetPx: 40 })
      expect(jumpToSeq).toHaveBeenCalledWith(10n, 40)
      expect(nav.canGoBack()).toBe(true)

      await nav.jumpTo(1n)
      expect(nav.canGoBack()).toBe(true)

      nav.back()
      expect(nav.canGoBack()).toBe(false)
      expect(jumpToAnchor).toHaveBeenCalledWith({ seq: 20n, offsetWithinRow: 45 })
      dispose()
    })
  })

  it('uses an explicit origin option, scrolls to bottom for an atBottom origin, and dismisses without moving', async () => {
    await createRoot(async (dispose) => {
      const jumpToSeq = vi.fn().mockResolvedValue(true)
      const jumpToAnchor = vi.fn().mockResolvedValue(true)
      const scrollToBottom = vi.fn()
      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: () => 5,
        scrollState: () => makeState(5n, 10),
        jumpToSeq,
        jumpToAnchor,
        scrollToBottom,
      })

      await nav.jumpTo(1n, {
        origin: makeState(99n, 0, true),
      })
      expect(nav.canGoBack()).toBe(true)
      nav.back()
      expect(scrollToBottom).toHaveBeenCalledTimes(1)
      expect(jumpToAnchor).not.toHaveBeenCalled()
      expect(nav.canGoBack()).toBe(false)

      await nav.jumpTo(2n)
      expect(nav.canGoBack()).toBe(true)
      nav.dismissBack()
      expect(nav.canGoBack()).toBe(false)
      expect(scrollToBottom).toHaveBeenCalledTimes(1)
      expect(jumpToAnchor).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('records no origin when scrollState is absent or anchor has no seq', async () => {
    await createRoot(async (dispose) => {
      let state: SavedViewportScroll | undefined
      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: () => null,
        scrollState: () => state,
        jumpToSeq: vi.fn().mockResolvedValue(true),
        jumpToAnchor: vi.fn().mockResolvedValue(true),
        scrollToBottom: vi.fn(),
      })

      expect(nav.currentSeq()).toBeUndefined()
      await nav.jumpTo(1n)
      expect(nav.canGoBack()).toBe(false)

      state = makeState(undefined, 10, false)
      await nav.jumpTo(2n)
      expect(nav.canGoBack()).toBe(false)
      dispose()
    })
  })

  it('steps forward and backward between prompts, including consecutive steps near the end of the transcript', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
        lm(30, LandmarkKind.USER_MESSAGE),
      ], false)
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(10)
      let state: SavedViewportScroll = makeState(10n, 0)
      const jumpToSeq = vi.fn().mockResolvedValue(true)

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue(true),
        scrollToBottom: vi.fn(),
      })

      // Step forward from 10 -> 20. Suppose near the bottom the viewport stays at seq 10!
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(20n, undefined)

      // Second step forward measures from 20 (since scrollState hasn't moved) -> 30.
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(30n, undefined)

      // No prompt after 30 -> does nothing.
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenCalledTimes(2)

      // Reader scrolls to seq 25: next step measures from currentSeq (25) -> 20 backwards.
      state = makeState(25n, 0)
      setSeqAtTop(25.2)
      nav.step('prompt', -1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(20n, undefined)
      dispose()
    })
  })

  it('steps through attention landmarks and wraps errors once per failed turn, skipping interrupted turns', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(2, LandmarkKind.SUBAGENT_REPORT),
        lm(3, LandmarkKind.AGENT_ERROR),
        lm(4, LandmarkKind.AGENT_ERROR),
        lm(5, LandmarkKind.TURN_END, MessageCompletion.ERROR),
        lm(6, LandmarkKind.USER_MESSAGE),
        lm(7, LandmarkKind.TURN_END, MessageCompletion.INTERRUPTED),
        lm(8, LandmarkKind.USER_MESSAGE),
        lm(9, LandmarkKind.FAILED_ROW, MessageCompletion.ERROR),
        lm(10, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
      ], false)
      const [seqAtTop] = createSignal<number | null>(1)
      const state = makeState(1n, 0)
      const jumpToSeq = vi.fn().mockResolvedValue(true)

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue(true),
        scrollToBottom: vi.fn(),
      })

      // Attention lane skips prompt (1) and report (2) -> lands on agent-error (3).
      nav.step('attention', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(3n, undefined)

      // Error step from 3 skips second agent-error (4), turn-failed (5), interrupted (7) -> lands on failed-row (9).
      nav.step('error', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(9n, undefined)

      // Error step after last error (9) wraps to the first error (3).
      nav.step('error', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(3n, undefined)
      dispose()
    })
  })

  it('does not record a Back origin when jumpToSeq returns false, and still advances steps when clamped at the bottom', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(1, LandmarkKind.AGENT_ERROR),
        lm(5, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.AGENT_ERROR),
        lm(15, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.AGENT_ERROR),
      ], false)
      let state: SavedViewportScroll = makeState(10n, 0, true)
      const [seqAtTop] = createSignal<number | null>(10)
      const jumpToSeq = vi.fn(async (seq: bigint) => {
        if (seq === 20n)
          return false
        state = makeState(seq, 0, false)
        return true
      })

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue(true),
        scrollToBottom: vi.fn(),
      })

      // Step to 20n fails to move (clamped at bottom): no Back origin recorded.
      nav.step('error', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(20n, undefined)
      expect(nav.canGoBack()).toBe(false)

      // Next step must advance past 20n and wrap to 1n (which actually moves and records Back).
      nav.step('error', 1)
      await Promise.resolve()
      expect(jumpToSeq).toHaveBeenLastCalledWith(1n, undefined)
      expect(nav.canGoBack()).toBe(true)
      dispose()
    })
  })

  it('records an explicit origin when jumpToSeq returns false because preview scrolling already reached the target', async () => {
    await createRoot(async (dispose) => {
      const state = makeState(7n, 0, false)
      const jumpToSeq = vi.fn().mockResolvedValue(false)
      const jumpToAnchor = vi.fn().mockResolvedValue(true)
      const scrollToBottom = vi.fn()

      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: () => 7,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor,
        scrollToBottom,
      })

      // Explicit origin at the same spot does not record Back when jumpToSeq does not move.
      await nav.jumpTo(7n, {
        origin: makeState(7n, 0, false),
      })
      expect(nav.canGoBack()).toBe(false)

      // Explicit origin at bottom (before a live thumb drag preview-scrolled to seq 7) records Back.
      await nav.jumpTo(7n, {
        origin: makeState(9n, 0, true),
      })
      expect(nav.canGoBack()).toBe(true)
      nav.back()
      expect(scrollToBottom).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('reports canStep accurately across boundaries, bottom-clamped landings, and empty states', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(11, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false)
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(null)
      let state = makeState(1n, 0, false)
      const jumpToSeq = vi.fn().mockImplementation(async (seq: bigint) => {
        // Jumping to the last prompt (20n) clamps the viewport top at row 15n (bottom of scroll).
        if (seq === 20n) {
          state = makeState(15n, 0, true)
          setSeqAtTop(15)
          return true
        }
        state = makeState(seq, 0, false)
        setSeqAtTop(Number(seq))
        return true
      })

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue(true),
        scrollToBottom: vi.fn(),
      })

      // Null viewport top -> cannot step in either direction.
      expect(nav.canStep('prompt', -1)).toBe(false)
      expect(nav.canStep('prompt', 1)).toBe(false)

      // At the first prompt (1n): cannot step backward, can step forward.
      setSeqAtTop(1)
      expect(nav.canStep('prompt', -1)).toBe(false)
      expect(nav.canStep('prompt', 1)).toBe(true)

      // In the middle (10n): can step in both directions.
      state = makeState(10n, 0, false)
      setSeqAtTop(10)
      expect(nav.canStep('prompt', -1)).toBe(true)
      expect(nav.canStep('prompt', 1)).toBe(true)

      // Step to the last prompt (20n), which clamps viewport top at 15n:
      // lastLanding remembers 20n, so canStep('prompt', 1) becomes false.
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(nav.canStep('prompt', -1)).toBe(true)
      expect(nav.canStep('prompt', 1)).toBe(false)

      // Scrolling slightly within row 15n invalidates the clamped lastLanding,
      // restoring canStep('prompt', 1) so the user can step to 20n again.
      state = makeState(15n, 24, false)
      setSeqAtTop(15.2)
      expect(nav.canStep('prompt', 1)).toBe(true)
      dispose()
    })
  })
})
