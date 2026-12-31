import type { ChatNavigator } from './chatNavigator'
import type { Landmark } from '~/stores/chatLandmarks'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { createEffect, createMemo, createRoot, createSignal } from 'solid-js'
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
        return 'moved' as const
      })
      const jumpToAnchor = vi.fn().mockResolvedValue('moved')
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

  it('uses an explicit origin option and scrolls to bottom for an atBottom origin', async () => {
    await createRoot(async (dispose) => {
      const jumpToSeq = vi.fn().mockResolvedValue('moved')
      const jumpToAnchor = vi.fn().mockResolvedValue('moved')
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
        jumpToSeq: vi.fn().mockResolvedValue('moved'),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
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
      const jumpToSeq = vi.fn().mockResolvedValue('moved')

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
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
      const jumpToSeq = vi.fn().mockResolvedValue('moved')

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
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

  it('does not record a Back origin when jumpToSeq returns unchanged, and still advances steps when clamped at the bottom', async () => {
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
          return 'unchanged' as const
        state = makeState(seq, 0, false)
        return 'moved' as const
      })

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
      })

      // Step to 20n does not move (clamped at bottom): no Back origin recorded.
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

  it('records an explicit origin when jumpToSeq returns unchanged because preview scrolling already reached the target', async () => {
    await createRoot(async (dispose) => {
      const state = makeState(7n, 0, false)
      const jumpToSeq = vi.fn().mockResolvedValue('unchanged')
      const jumpToAnchor = vi.fn().mockResolvedValue('moved')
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

  it('records neither origin nor lastLanding when jumpToSeq fails without moving the viewport', async () => {
    await createRoot(async (dispose) => {
      const entries = timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false)
      const state = makeState(10n, 0, false)
      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: () => 10,
        scrollState: () => state,
        jumpToSeq: vi.fn().mockResolvedValue('failed'),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
      })

      expect(await nav.jumpTo(1n, {
        origin: makeState(20n, 0, true),
      })).toBe(false)
      expect(nav.canGoBack()).toBe(false)
      expect(nav.canStep('prompt', -1)).toBe(true)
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
          return 'moved' as const
        }
        state = makeState(seq, 0, false)
        setSeqAtTop(Number(seq))
        return 'moved' as const
      })

      const nav = createChatNavigator({
        entries: () => entries,
        seqAtViewportTop: seqAtTop,
        scrollState: () => state,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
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

  it('does not record origin when moved is true but landing matches explicit origin', async () => {
    await createRoot(async (dispose) => {
      const originState: SavedViewportScroll = { atBottom: true, hasMoreNewer: false }
      let state: SavedViewportScroll = makeState(5n, 10, false)
      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: () => 5,
        scrollState: () => state,
        jumpToSeq: vi.fn(async () => {
          state = { atBottom: true, hasMoreNewer: false }
          return 'moved' as const
        }),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
      })

      await nav.jumpTo(20n, { origin: originState })
      expect(nav.canGoBack()).toBe(false)
      dispose()
    })
  })

  it('invalidates anchor-less atBottom lastLanding when the live tail grows or user scrolls away and back', async () => {
    await createRoot(async (dispose) => {
      const [entries, setEntries] = createSignal(timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false))
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(15)
      const [atBottom, setAtBottom] = createSignal(true)
      const [scrollTop, setScrollTop] = createSignal(1000)
      const jumpToSeq = vi.fn(async () => 'moved' as const)

      const nav = createChatNavigator({
        entries,
        seqAtViewportTop: seqAtTop,
        atBottom,
        scrollTop,
        scrollState: () => ({
          atBottom: atBottom(),
          hasMoreNewer: false,
        }),
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
      })

      // Step to bottom-clamped last prompt (20n) while remaining in anchor-less tail-follow.
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(nav.canStep('prompt', 1)).toBe(false)
      expect(nav.canStep('prompt', -1)).toBe(true)

      // Live tail grows with new prompts 30n and 40n, advancing viewport top to 35.
      setEntries(timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
        lm(30, LandmarkKind.USER_MESSAGE),
        lm(40, LandmarkKind.USER_MESSAGE),
      ], false))
      setSeqAtTop(35)
      setScrollTop(1800)

      // Stepping forward must target 40n (not stale 30n backward from pinned 20n),
      // and stepping backward must target 30n (not 10n).
      nav.step('prompt', 1)
      expect(jumpToSeq).toHaveBeenLastCalledWith(40n, undefined)
      nav.step('prompt', -1)
      expect(jumpToSeq).toHaveBeenLastCalledWith(30n, undefined)

      // Scrolling away from the bottom and back to the exact same position must also keep lastLanding cleared.
      setAtBottom(false)
      setSeqAtTop(30)
      setScrollTop(1500)
      setAtBottom(true)
      setSeqAtTop(35)
      setScrollTop(1800)
      expect(nav.canStep('prompt', 1)).toBe(true)
      dispose()
    })
  })

  it('reactively updates canStep on atBottom and bottom-clamped scrollTop changes without polling scrollState on steady scrolling', async () => {
    await createRoot(async (dispose) => {
      const [entries, setEntries] = createSignal(timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false))
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(10)
      const [atBottom, setAtBottom] = createSignal(false)
      const [scrollTop, setScrollTop] = createSignal(500)
      let state = makeState(10n, 0, false)
      const scrollState = vi.fn(() => state)
      const jumpToSeq = vi.fn(async (seq: bigint) => {
        if (seq === 20n) {
          state = makeState(15n, 0, false)
          setSeqAtTop(15)
          setAtBottom(false)
          setScrollTop(900)
          return 'moved' as const
        }
        return 'moved' as const
      })

      const nav = createChatNavigator({
        entries,
        seqAtViewportTop: seqAtTop,
        atBottom,
        scrollTop,
        scrollState,
        jumpToSeq,
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
      })

      let nextMemoRuns = 0
      const canNext = createMemo(() => {
        nextMemoRuns++
        return nav.canStep('prompt', 1)
      })
      const observed: boolean[] = []
      createEffect(() => {
        observed.push(canNext())
      })

      expect(canNext()).toBe(true)
      const runsAfterInit = nextMemoRuns
      expect(scrollState).toHaveBeenCalledTimes(0)

      // Steady-state fractional scroll inside the same row must not re-run canStep or read scrollState.
      setSeqAtTop(10.3)
      setSeqAtTop(10.6)
      setScrollTop(520)
      expect(nextMemoRuns).toBe(runsAfterInit)
      expect(scrollState).toHaveBeenCalledTimes(0)

      // Adding a non-prompt landmark must not invalidate canStep('prompt', 1).
      setEntries(timelineEntries([
        lm(1, LandmarkKind.USER_MESSAGE),
        lm(2, LandmarkKind.TURN_END, MessageCompletion.COMPLETE),
        lm(10, LandmarkKind.USER_MESSAGE),
        lm(20, LandmarkKind.USER_MESSAGE),
      ], false))
      expect(nextMemoRuns).toBe(runsAfterInit)

      // Bottom-clamped step to 20n disables canNext reactively.
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(canNext()).toBe(false)
      expect(observed.at(-1)).toBe(false)

      // Toggling atBottom at unchanged seqAtViewportTop reactively re-enables canNext and clears lastLanding.
      state = makeState(15n, 0, true)
      setAtBottom(true)
      expect(canNext()).toBe(true)
      expect(observed.at(-1)).toBe(true)

      // After lastLanding clears, further scrolling must not call scrollState.
      const callsAfterClear = scrollState.mock.calls.length
      setSeqAtTop(15.4)
      setScrollTop(904)
      expect(scrollState).toHaveBeenCalledTimes(callsAfterClear)

      // Re-land bottom-clamped at 20n, then scroll within the clamped region (seqAtTop unchanged, scrollTop changes).
      state = makeState(15n, 0, false)
      setSeqAtTop(15)
      setAtBottom(false)
      setScrollTop(900)
      nav.step('prompt', 1)
      await Promise.resolve()
      expect(canNext()).toBe(false)

      state = makeState(15n, 6, false)
      setScrollTop(906)
      expect(canNext()).toBe(true)
      dispose()
    })
  })

  it('auto-clears Back origin when returning to bottom or mid-transcript origin, and via clearOrigin', async () => {
    await createRoot(async (dispose) => {
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(20)
      const [atBottom, setAtBottom] = createSignal(true)
      const [scrollTop, setScrollTop] = createSignal(1000)
      let state: SavedViewportScroll = { atBottom: true, hasMoreNewer: false }
      const scrollToBottom = vi.fn()
      const jumpToAnchor = vi.fn().mockResolvedValue('moved')

      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: seqAtTop,
        atBottom,
        scrollTop,
        scrollState: () => state,
        jumpToSeq: vi.fn(async (seq: bigint) => {
          state = makeState(seq, 0, false)
          setSeqAtTop(Number(seq))
          setAtBottom(false)
          setScrollTop(Number(seq) * 50)
          return 'moved' as const
        }),
        jumpToAnchor,
        scrollToBottom,
      })

      // 1. Jump away from bottom -> Back activates; manually scrolling back to bottom clears it.
      await nav.jumpTo(5n)
      expect(nav.canGoBack()).toBe(true)

      state = { atBottom: true, hasMoreNewer: false }
      setAtBottom(true)
      setSeqAtTop(20)
      setScrollTop(1000)
      expect(nav.canGoBack()).toBe(false)

      // 2. Jump from mid-transcript row 10n (offset 30) to 2n -> Back activates;
      //    scrolling back to row 10n offset 30 clears it automatically.
      state = makeState(10n, 30, false)
      setAtBottom(false)
      setSeqAtTop(10.3)
      setScrollTop(530)
      await nav.jumpTo(2n)
      expect(nav.canGoBack()).toBe(true)

      state = makeState(10n, 30, false)
      setSeqAtTop(10.3)
      setScrollTop(530)
      expect(nav.canGoBack()).toBe(false)

      // 3. clearOrigin clears Back without invoking scrollToBottom or jumpToAnchor.
      await nav.jumpTo(1n)
      expect(nav.canGoBack()).toBe(true)
      nav.clearOrigin()
      expect(nav.canGoBack()).toBe(false)
      expect(scrollToBottom).not.toHaveBeenCalled()
      expect(jumpToAnchor).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('records Back origin on jumpToBottom from scrolled-up state and auto-clears an atBottom origin', async () => {
    await createRoot(async (dispose) => {
      const [seqAtTop, setSeqAtTop] = createSignal<number | null>(10)
      const [atBottom, setAtBottom] = createSignal(false)
      const [scrollTop, setScrollTop] = createSignal(400)
      let state: SavedViewportScroll = makeState(10n, 16, false)
      const scrollToBottom = vi.fn(() => {
        state = { atBottom: true, hasMoreNewer: false }
        setAtBottom(true)
        setSeqAtTop(20)
        setScrollTop(1200)
      })
      const jumpToAnchor = vi.fn().mockResolvedValue('moved')

      const nav = createChatNavigator({
        entries: () => [],
        seqAtViewportTop: seqAtTop,
        atBottom,
        scrollTop,
        scrollState: () => state,
        jumpToSeq: vi.fn(async (seq: bigint) => {
          state = makeState(seq, 0, false)
          setSeqAtTop(Number(seq))
          setAtBottom(false)
          setScrollTop(Number(seq) * 40)
          return 'moved' as const
        }),
        jumpToAnchor,
        scrollToBottom,
      })

      // 1. Jumping to bottom when scrolled up records the prior anchor as Back origin.
      nav.jumpToBottom()
      expect(scrollToBottom).toHaveBeenCalledTimes(1)
      expect(nav.canGoBack()).toBe(true)
      nav.back()
      expect(jumpToAnchor).toHaveBeenCalledWith({ seq: 10n, offsetWithinRow: 16 })
      expect(nav.canGoBack()).toBe(false)

      // 2. Starting at bottom, jumping up, then jumping back to bottom auto-clears the atBottom origin.
      state = { atBottom: true, hasMoreNewer: false }
      setAtBottom(true)
      setSeqAtTop(20)
      setScrollTop(1200)
      await nav.jumpTo(5n)
      expect(nav.canGoBack()).toBe(true)
      nav.jumpToBottom()
      expect(scrollToBottom).toHaveBeenCalledTimes(2)
      expect(nav.canGoBack()).toBe(false)
      dispose()
    })
  })

  it('persists one-origin state across remount via external origin bridge and delegates back to jumpToExternalOrigin', async () => {
    let externalOrigin: SavedViewportScroll | undefined
    const onJumpCommitted = vi.fn()
    const jumpToExternalOrigin = vi.fn(() => true)
    let state: SavedViewportScroll = makeState(20n, 0, false)

    const createMounted = () => createRoot((dispose) => {
      const nav = createChatNavigator({
        entries: () => timelineEntries([
          lm(1, LandmarkKind.USER_MESSAGE),
          lm(10, LandmarkKind.USER_MESSAGE),
          lm(20, LandmarkKind.USER_MESSAGE),
        ], false),
        seqAtViewportTop: () => (state.atBottom ? 20 : Number(state.anchor?.seq ?? 20n)),
        scrollState: () => state,
        jumpToSeq: vi.fn(async (seq: bigint) => {
          state = makeState(seq, 0, false)
          return 'moved' as const
        }),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
        globalHistory: {
          externalOrigin: {
            get: () => externalOrigin,
            set: (origin: SavedViewportScroll | undefined) => { externalOrigin = origin },
          },
          onJumpCommitted,
          jumpToExternalOrigin,
        },
      })
      return { nav, dispose }
    })

    const first = createMounted()
    await first.nav.jumpTo(10n)
    await first.nav.jumpTo(1n)
    // One-origin semantics: 20 -> 10 -> 1 keeps 20 as origin.
    expect(externalOrigin).toEqual(makeState(20n, 0, false))
    expect(onJumpCommitted).toHaveBeenCalledTimes(2)
    first.dispose()

    // Remount simulator: origin 20 survives unmount/remount and back() delegates to jumpToExternalOrigin.
    const second = createMounted()
    expect(second.nav.canGoBack()).toBe(true)
    second.nav.back()
    expect(jumpToExternalOrigin).toHaveBeenCalledTimes(1)
    second.dispose()
  })

  it('passes requestedOrigin rather than post-preview scrollState to onJumpCommitted during scroll-rail scrub', async () => {
    const pressOrigin = makeState(20n, 0, false)
    // Simulate ChatScrollRail preview-scrolling near target seq 2 before committing the jump.
    let state: SavedViewportScroll = makeState(2n, 0, false)
    const onJumpCommitted = vi.fn()
    let nav!: ChatNavigator
    const dispose = createRoot((d) => {
      nav = createChatNavigator({
        entries: () => timelineEntries([
          lm(1, LandmarkKind.USER_MESSAGE),
          lm(2, LandmarkKind.USER_MESSAGE),
          lm(20, LandmarkKind.USER_MESSAGE),
        ], false),
        seqAtViewportTop: () => Number(state.anchor?.seq ?? 2n),
        scrollState: () => state,
        jumpToSeq: vi.fn(async (seq: bigint) => {
          state = makeState(seq, 0, false)
          return 'moved' as const
        }),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
        globalHistory: {
          onJumpCommitted,
        },
      })
      return d
    })
    try {
      await nav.jumpTo(2n, { origin: pressOrigin })
      expect(onJumpCommitted).toHaveBeenCalledExactlyOnceWith(pressOrigin, makeState(2n, 0, false), 'visit')
    }
    finally {
      dispose()
    }
  })

  it('skips globalHistory.onJumpCommitted when jumpToLoadedMessage sets recordHistory to false', async () => {
    let state: SavedViewportScroll = makeState(20n, 0, false)
    const onJumpCommitted = vi.fn()
    let nav!: ChatNavigator
    const dispose = createRoot((d) => {
      nav = createChatNavigator({
        entries: () => timelineEntries([lm(1, LandmarkKind.USER_MESSAGE), lm(20, LandmarkKind.USER_MESSAGE)], false),
        seqAtViewportTop: () => Number(state.anchor?.seq ?? 1n),
        scrollState: () => state,
        jumpToSeq: vi.fn().mockResolvedValue('moved'),
        jumpToAnchor: vi.fn().mockResolvedValue('moved'),
        scrollToBottom: vi.fn(),
        globalHistory: { onJumpCommitted },
      })
      return d
    })
    try {
      const outcome = await nav.jumpToLoadedMessage(1n, async () => {
        state = { atBottom: true, hasMoreNewer: false }
        return 'moved'
      }, { recordHistory: false })
      expect(outcome).toBe('moved')
      expect(onJumpCommitted).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })
})
