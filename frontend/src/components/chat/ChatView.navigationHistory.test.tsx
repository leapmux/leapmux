import type { ChatSeek, ChatSeekExtras } from './chatSeek'
import type { ScrollContext } from './useChatScroll'
import { describe, expect, it, vi } from 'vitest'
import { chatHistoryPositionToSavedScroll, savedScrollToChatHistoryPosition } from '~/stores/navigationHistory.types'
import { createChatSeek } from './chatSeek'

function createDeferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(r => (resolve = r))
  return { promise, resolve }
}

describe('ChatView navigation history helpers and seek cancellation', () => {
  it('round-trips SavedViewportScroll and ChatHistoryPosition across tail, anchor, and bigint seq', () => {
    const tailPos = savedScrollToChatHistoryPosition({ atBottom: true, hasMoreNewer: false })
    expect(tailPos).toEqual({ kind: 'tail' })
    expect(chatHistoryPositionToSavedScroll(tailPos!)).toEqual({ atBottom: true, hasMoreNewer: false })

    const bigSeq = 9007199254740995123n
    const anchorPos = savedScrollToChatHistoryPosition({
      atBottom: false,
      hasMoreNewer: false,
      anchor: { id: 'm-1', seq: bigSeq, offsetWithinRow: 18.5 },
    })
    expect(anchorPos).toEqual({
      kind: 'anchor',
      seq: '9007199254740995123',
      offsetWithinRow: 18.5,
    })
    expect(chatHistoryPositionToSavedScroll(anchorPos!)).toEqual({
      atBottom: false,
      hasMoreNewer: false,
      anchor: { id: '', seq: bigSeq, offsetWithinRow: 18.5 },
    })

    expect(chatHistoryPositionToSavedScroll({ kind: 'message', seq: '42', messageId: 'm-42' })).toEqual({
      atBottom: false,
      hasMoreNewer: false,
      anchor: { id: 'm-42', seq: 42n, offsetWithinRow: 0 },
    })
  })

  it('aborts an in-flight history fetch via AbortSignal without saving viewport scroll on hidden tabs', async () => {
    let visible = true
    const fetchDeferred = createDeferred<boolean>()
    const onSaveViewportScroll = vi.fn()
    const onJumpToSeq = vi.fn(() => fetchDeferred.promise)
    const jumpController = new AbortController()
    const abandonHistoryJump = vi.fn(() => jumpController.abort())
    const settleHistoryJump = vi.fn()
    const requestPlace = vi.fn().mockResolvedValue(true)

    const listEl = document.createElement('div')
    const ctx = {
      getEl: () => listEl,
      getVisibleEl: () => (visible ? listEl : undefined),
      beginScrollCommand: vi.fn(),
      cancelScrollAnimation: vi.fn(),
      retakeScrollControl: vi.fn(),
      leaveFollow: vi.fn(),
      beginHistoryJump: () => jumpController.signal,
      settleHistoryJump: (sig: AbortSignal) => {
        settleHistoryJump(sig)
        return !sig.aborted
      },
      abandonHistoryJump,
      requestPlace,
      hasNewerMessages: () => false,
      checkPosition: vi.fn(),
      placeAt: vi.fn(() => true),
      loadedRows: {
        exactId: () => undefined,
        nearestId: () => undefined,
      },
      virt: {
        scrollTopNearAnchor: () => null,
        placementScrollTopOf: (top: number) => top,
      },
    } as unknown as ScrollContext

    const extras: ChatSeekExtras = {
      messages: () => [],
      onJumpToSeq,
      onSaveViewportScroll,
    }

    const seek: ChatSeek = createChatSeek(ctx, extras)

    // Pre-aborted signal returns 'failed' immediately without starting a fetch.
    const preAborted = new AbortController()
    preAborted.abort()
    expect(await seek.jumpToSeq(50n, undefined, undefined, preAborted.signal)).toBe('failed')
    expect(onJumpToSeq).not.toHaveBeenCalled()

    // Active seek aborted mid-fetch while tab hides calls abandonHistoryJump and skips onSaveViewportScroll.
    const controller = new AbortController()
    const pending = seek.jumpToAnchor({ seq: 99n, offsetWithinRow: 12 }, controller.signal)
    visible = false
    controller.abort()
    fetchDeferred.resolve(false)

    const outcome = await pending
    expect(outcome).toBe('failed')
    expect(abandonHistoryJump).toHaveBeenCalledTimes(1)
    expect(onSaveViewportScroll).not.toHaveBeenCalled()
    expect(requestPlace).not.toHaveBeenCalled()
  })
})
