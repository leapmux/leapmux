import type { ChatTailFollowerExtras } from './chatScrollTailFollower'
import type { ChatSeek, ChatSeekExtras } from './chatSeek'
import type { ChatScrollApi, ChatTimelineProps } from './ChatView'
import type { ScrollContext } from './useChatScroll'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { create } from '@bufbuild/protobuf'
import { cleanup, render } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { AgentChatMessageSchema, LandmarkKind, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { chatHistoryPositionToSavedScroll, savedScrollToChatHistoryPosition } from '~/stores/navigationHistory.types'
import { createChatTailFollower } from './chatScrollTailFollower'
import { createChatSeek } from './chatSeek'

const scrollSpies = vi.hoisted(() => ({
  jumpToTail: vi.fn(),
  jumpToAnchor: vi.fn(),
  jumpToSeq: vi.fn(),
  getScrollState: vi.fn(),
}))

vi.mock('./useChatScroll', async () => {
  const actual = await vi.importActual<typeof import('./useChatScroll')>('./useChatScroll')
  return {
    ...actual,
    useChatScroll: (...args: Parameters<typeof actual.useChatScroll>) => {
      const real = actual.useChatScroll(...args)
      return {
        ...real,
        getScrollState: () => scrollSpies.getScrollState() ?? real.getScrollState(),
        jumpToTail: (signal?: AbortSignal) => scrollSpies.jumpToTail(signal),
        jumpToAnchor: (anchor: { seq: bigint, offsetWithinRow: number }, signal?: AbortSignal) =>
          scrollSpies.jumpToAnchor(anchor, signal),
        jumpToSeq: (seq: bigint, alignOffsetPx?: number, landing?: 'nearest' | 'at-or-after' | 'exact', signal?: AbortSignal) =>
          scrollSpies.jumpToSeq(seq, alignOffsetPx, landing, signal),
      }
    },
  }
})

const { ChatView } = await import('./ChatView')

function createDeferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(r => (resolve = r))
  return { promise, resolve }
}

function makeMessage(id: string, seq: number): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    seq: BigInt(seq),
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({ type: 'user', message: { content: `Message ${seq}` } })),
  })
}

function makeTimeline(): ChatTimelineProps {
  return {
    loaded: true,
    minSeq: 1n,
    maxSeq: 10n,
    landmarks: [
      { seq: 1n, kind: LandmarkKind.USER_MESSAGE, completion: MessageCompletion.UNSPECIFIED, atMs: 1_000 },
      { seq: 5n, kind: LandmarkKind.USER_MESSAGE, completion: MessageCompletion.UNSPECIFIED, atMs: 5_000 },
      { seq: 10n, kind: LandmarkKind.USER_MESSAGE, completion: MessageCompletion.UNSPECIFIED, atMs: 10_000 },
    ],
    labelFor: seq => `Prompt ${seq}`,
    warmLabels: async () => {},
    readPosition: {
      enabled: false,
      get: async () => ({ seq: 0n, readAtMs: undefined }),
      advance: async () => {},
    },
  }
}

afterEach(() => {
  cleanup()
  scrollSpies.jumpToTail.mockReset()
  scrollSpies.jumpToAnchor.mockReset()
  scrollSpies.jumpToSeq.mockReset()
  scrollSpies.getScrollState.mockReset()
})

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
    let activeJumpController: AbortController | undefined
    const onSaveViewportScroll = vi.fn()
    let pendingFetch = createDeferred<boolean>()
    const onJumpToSeq = vi.fn(() => pendingFetch.promise)
    const abandonHistoryJump = vi.fn(() => {
      activeJumpController?.abort()
      activeJumpController = undefined
    })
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
      beginHistoryJump: () => {
        activeJumpController?.abort()
        activeJumpController = new AbortController()
        return activeJumpController.signal
      },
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
        nearestId: (seq: bigint) => (seq === 99n ? 'm-99' : undefined),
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

    // Positive control: a non-aborted hidden fetch that lands on a resolved row saves viewport scroll.
    const control = new AbortController()
    const controlPending = seek.jumpToAnchor({ seq: 99n, offsetWithinRow: 12 }, control.signal)
    visible = false
    pendingFetch.resolve(true)
    expect(await controlPending).toBe('failed')
    expect(onSaveViewportScroll).toHaveBeenCalledWith({
      anchor: { id: 'm-99', offsetWithinRow: 12, seq: 99n },
      atBottom: false,
      hasMoreNewer: false,
    })

    // Active seek aborted mid-fetch while tab hides calls abandonHistoryJump and skips onSaveViewportScroll
    // even when the underlying fetch resolves true with a matching loaded row.
    onSaveViewportScroll.mockClear()
    abandonHistoryJump.mockClear()
    visible = true
    pendingFetch = createDeferred<boolean>()
    const controller = new AbortController()
    const pending = seek.jumpToAnchor({ seq: 99n, offsetWithinRow: 12 }, controller.signal)
    visible = false
    controller.abort()
    pendingFetch.resolve(true)

    const outcome = await pending
    expect(outcome).toBe('failed')
    expect(abandonHistoryJump).toHaveBeenCalledTimes(1)
    expect(onSaveViewportScroll).not.toHaveBeenCalled()
    expect(requestPlace).not.toHaveBeenCalled()
  })

  it('cancels jumpToTail via AbortSignal before and during an out-of-window fetch', async () => {
    let hasNewer = true
    let pendingFetch = createDeferred<boolean>()
    let activeJumpController: AbortController | undefined
    const abandonHistoryJump = vi.fn(() => {
      activeJumpController?.abort()
      activeJumpController = undefined
    })
    const jumpToLatest = vi.fn(() => pendingFetch.promise)
    const requestPlace = vi.fn().mockResolvedValue(true)
    const listEl = document.createElement('div')

    const ctx = {
      getVisibleEl: () => listEl,
      abandonHistoryJump,
      cancelScrollAnimation: vi.fn(),
      retakeScrollControl: vi.fn(),
      beginHistoryJump: () => {
        activeJumpController?.abort()
        activeJumpController = new AbortController()
        return activeJumpController.signal
      },
      settleHistoryJump: (sig: AbortSignal) => !sig.aborted,
      followTail: vi.fn(),
      followRequested: () => true,
      leaveFollow: vi.fn(),
      hasNewerMessages: () => hasNewer,
      checkPosition: vi.fn(),
      requestPlace,
    } as unknown as ScrollContext

    const extras: ChatTailFollowerExtras = {
      jumpToLatest,
      animateToBottom: vi.fn(),
    }

    const tailFollower = createChatTailFollower(ctx, extras)

    // Pre-aborted signal returns 'failed' without invoking jumpToLatest or requestPlace.
    const preAborted = new AbortController()
    preAborted.abort()
    expect(await tailFollower.jumpToTail(preAborted.signal)).toBe('failed')
    expect(jumpToLatest).not.toHaveBeenCalled()
    expect(requestPlace).not.toHaveBeenCalled()

    // Active jumpToTail aborted mid-fetch invokes abandonHistoryJump and skips tail placement
    // even when hasNewerMessages clears and the fetch resolves true.
    const controller = new AbortController()
    const pending = tailFollower.jumpToTail(controller.signal)
    expect(jumpToLatest).toHaveBeenCalledTimes(1)
    abandonHistoryJump.mockClear()
    controller.abort()
    hasNewer = false
    pendingFetch.resolve(true)

    expect(await pending).toBe('failed')
    expect(abandonHistoryJump).toHaveBeenCalledTimes(1)
    expect(requestPlace).not.toHaveBeenCalled()

    // Positive control & post-fetch placement abort: non-aborted fetch reaches requestPlace with signal,
    // and aborting during requestPlace resolves 'failed'.
    hasNewer = true
    pendingFetch = createDeferred<boolean>()
    const placeDeferred = createDeferred<boolean>()
    requestPlace.mockImplementationOnce((_place: unknown, _show: unknown, sig?: AbortSignal) => {
      sig?.addEventListener('abort', () => placeDeferred.resolve(false), { once: true })
      return placeDeferred.promise
    })
    const placeController = new AbortController()
    const pendingPlace = tailFollower.jumpToTail(placeController.signal)
    hasNewer = false
    pendingFetch.resolve(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(requestPlace).toHaveBeenCalledWith({ kind: 'tail' }, undefined, placeController.signal)
    placeController.abort()
    expect(await pendingPlace).toBe('failed')
  })

  it('routes ChatView seekFromHistory across tail, anchor, and message without creating a chat origin or emitting onJumpCommitted', async () => {
    let api: ChatScrollApi | undefined
    const [externalOrigin, setExternalOriginSignal] = createSignal<SavedViewportScroll | undefined>(undefined)
    const setExternalOrigin = vi.fn((next: SavedViewportScroll | undefined) => setExternalOriginSignal(next))
    const onJumpCommitted = vi.fn()
    let currentScrollState: SavedViewportScroll = {
      atBottom: false,
      hasMoreNewer: false,
      anchor: { id: 'm1', seq: 1n, offsetWithinRow: 0 },
    }
    scrollSpies.getScrollState.mockImplementation(() => currentScrollState)
    scrollSpies.jumpToTail.mockImplementation(async () => {
      currentScrollState = { atBottom: true, hasMoreNewer: false }
      return 'moved'
    })
    scrollSpies.jumpToAnchor.mockImplementation(async (anchor: { seq: bigint, offsetWithinRow: number }) => {
      currentScrollState = {
        atBottom: false,
        hasMoreNewer: false,
        anchor: { id: `m${anchor.seq}`, seq: anchor.seq, offsetWithinRow: anchor.offsetWithinRow },
      }
      return 'moved'
    })
    scrollSpies.jumpToSeq.mockImplementation(async (seq: bigint) => {
      currentScrollState = {
        atBottom: false,
        hasMoreNewer: false,
        anchor: { id: `m${seq}`, seq, offsetWithinRow: 0 },
      }
      return 'moved'
    })

    const { queryByTestId } = render(() => (
      <PreferencesProvider>
        <ChatView
          messages={[makeMessage('m1', 1), makeMessage('m5', 5), makeMessage('m10', 10)]}
          timeline={makeTimeline()}
          onScrollApiReady={(ready) => { api = ready }}
          globalHistory={{
            getExternalOrigin: externalOrigin,
            setExternalOrigin,
            onJumpCommitted,
          }}
        />
      </PreferencesProvider>
    ))

    expect(api?.seekFromHistory).toBeDefined()

    // Pre-aborted signal returns 'failed' without calling scroll methods.
    const preAborted = new AbortController()
    preAborted.abort()
    expect(await api!.seekFromHistory!({ kind: 'tail' }, preAborted.signal)).toBe('failed')
    expect(scrollSpies.jumpToTail).not.toHaveBeenCalled()

    // Seek to tail, anchor, and message through ChatView's seekFromHistory API.
    const controller = new AbortController()
    expect(await api!.seekFromHistory!({ kind: 'tail' }, controller.signal)).toBe('moved')
    expect(scrollSpies.jumpToTail).toHaveBeenCalledExactlyOnceWith(controller.signal)

    expect(await api!.seekFromHistory!({ kind: 'anchor', seq: '5', offsetWithinRow: 24 }, controller.signal)).toBe('moved')
    expect(scrollSpies.jumpToAnchor).toHaveBeenCalledExactlyOnceWith({ seq: 5n, offsetWithinRow: 24 }, controller.signal)

    expect(await api!.seekFromHistory!({ kind: 'message', seq: '10', messageId: 'm10' }, controller.signal)).toBe('moved')
    expect(scrollSpies.jumpToSeq).toHaveBeenCalledExactlyOnceWith(10n, undefined, undefined, controller.signal)

    // History replay must never record a chat origin, enable Back, or emit onJumpCommitted.
    expect(setExternalOrigin).not.toHaveBeenCalled()
    expect(onJumpCommitted).not.toHaveBeenCalled()
    expect(untrack(externalOrigin)).toBeUndefined()
    expect(queryByTestId('chat-episode-header-back')).toBeNull()
  })
})
