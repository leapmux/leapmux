import type { ChatRowItem } from '../chatRowItem'
import type { ChatTimelineSource, CreateChatTimelineDeps } from './createChatTimeline'
import type { ReturnPoint } from './readPosition'
import type { Landmark } from '~/stores/chatLandmarks'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { LandmarkKind, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { flush, inRoot } from '~/test-support/async'
import { READ_DIVIDER_GAP_PX } from '../chatRowItem'
import { createChatTimeline } from './createChatTimeline'

function makeLandmark(seq: bigint, kind: LandmarkKind, atMs = 1_000, completion = MessageCompletion.UNSPECIFIED): Landmark {
  return { seq, kind, atMs, completion }
}

function makeRow(id: string, seq: bigint, dividerAbove = false): ChatRowItem {
  return {
    id,
    seq,
    dividerAbove,
  } as unknown as ChatRowItem
}

function makeFixture(overrides: Partial<{
  timeline: ChatTimelineSource | undefined
  items: ChatRowItem[]
  atBottom: boolean
  hasNewerMessages: boolean
  returnPoint: ReturnPoint | undefined
  listWidth: number
  offsets: Map<string, number>
  gaps: Map<string, number>
  scrollTop: number
  clientHeight: number
  totalHeight: number
}> = {}) {
  const scrollEl = document.createElement('div')
  Object.defineProperty(scrollEl, 'scrollTop', {
    configurable: true,
    get: () => overrides.scrollTop ?? 0,
  })
  Object.defineProperty(scrollEl, 'clientHeight', {
    configurable: true,
    get: () => overrides.clientHeight ?? 400,
  })
  Object.defineProperty(scrollEl, 'scrollHeight', {
    configurable: true,
    get: () => overrides.totalHeight ?? (overrides.items?.length ?? 3) * 100,
  })
  const items = overrides.items ?? [
    makeRow('r1', 1n),
    makeRow('r2', 2n),
    makeRow('r3', 3n),
  ]
  const offsets = overrides.offsets ?? new Map(items.map((item, idx) => [item.id, idx * 100]))
  const gaps = overrides.gaps ?? new Map<string, number>()

  const warmLabelsSpy = vi.fn(async () => {})
  const defaultTimeline: ChatTimelineSource = {
    loaded: true,
    minSeq: 1n,
    maxSeq: 10n,
    landmarks: [
      makeLandmark(1n, LandmarkKind.USER_MESSAGE, 1_000),
      makeLandmark(2n, LandmarkKind.TURN_END, 2_000, MessageCompletion.COMPLETE),
      makeLandmark(5n, LandmarkKind.USER_MESSAGE, 5_000),
      makeLandmark(8n, LandmarkKind.TURN_END, 8_000, MessageCompletion.ERROR),
    ],
    labelFor: () => undefined,
    warmLabels: warmLabelsSpy,
  }

  const [timeline, setTimeline] = createSignal<ChatTimelineSource | undefined>(
    'timeline' in overrides
      ? overrides.timeline
      : defaultTimeline,
  )
  const [returnPoint, setReturnPoint] = createSignal<ReturnPoint | undefined>(overrides.returnPoint)
  const [listWidth, setListWidth] = createSignal(overrides.listWidth ?? 800)

  const deps: CreateChatTimelineDeps = {
    timeline,
    agentWorking: () => false,
    virtualItems: () => items,
    scrollEl: () => scrollEl,
    viewportHeight: () => overrides.clientHeight ?? 400,
    listWidth,
    hasOlderMessages: () => false,
    hasNewerMessages: () => overrides.hasNewerMessages ?? false,
    stagedOlder: () => false,
    stagedNewer: () => false,
    awaitingFirstView: () => false,
    returnPoint,
    virt: {
      offsetOfIndex: (idx) => {
        const item = items[idx]
        return item
          ? (offsets.get(item.id) ?? 0)
          : 0
      },
      offsetOfId: id => offsets.get(id),
      gapAboveOf: id => gaps.get(id) ?? 0,
      totalHeight: () => overrides.totalHeight ?? items.length * 100,
      geometryVersion: () => 0,
      contentTopOf: scrollTop => scrollTop,
      layoutShift: () => 0,
      range: () => ({ start: 0, end: items.length }),
    },
    scroll: {
      atBottom: () => overrides.atBottom ?? false,
      isFollowingTracked: () => false,
      getScrollState: () => undefined,
      jumpToSeq: vi.fn(async () => 'moved' as const),
      jumpToAnchor: vi.fn(async () => 'moved' as const),
      scrollToBottom: vi.fn(async () => {}),
    },
  }

  return {
    deps,
    warmLabelsSpy,
    setTimeline,
    setReturnPoint,
    setListWidth,
  }
}

describe('createChatTimeline', () => {
  it('returns maxSeq from computeSeenSeq at bottom when no newer rows remain', () => {
    createRoot((dispose) => {
      const { deps } = makeFixture({ atBottom: true, hasNewerMessages: false })
      const tl = createChatTimeline(deps)
      expect(tl.computeSeenSeq()).toBe(10n)
      dispose()
    })
  })

  it('clamps computeSeenSeq to loaded rows when not at bottom', () => {
    createRoot((dispose) => {
      const { deps } = makeFixture({
        atBottom: false,
        items: [
          makeRow('r5', 5n),
          makeRow('r6', 6n),
          makeRow('r7', 7n),
        ],
        scrollTop: 0,
        clientHeight: 150,
        totalHeight: 300,
      })
      const tl = createChatTimeline(deps)
      const seen = tl.computeSeenSeq()
      expect(seen).toBeDefined()
      expect(seen! >= 5n && seen! <= 7n).toBe(true)
      dispose()
    })
  })

  it('warms all prompt labels in a single batch with floorSeq 0n', () => {
    createRoot((dispose) => {
      const { deps, warmLabelsSpy } = makeFixture()
      const tl = createChatTimeline(deps)
      warmLabelsSpy.mockClear()
      tl.warmAllPromptLabels()
      expect(warmLabelsSpy).toHaveBeenCalledTimes(1)
      expect(warmLabelsSpy).toHaveBeenCalledWith([
        { seq: 1n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
        { seq: 5n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
      ])
      dispose()
    })
  })

  it('derives currentEpisode and currentLandmarkAtMs from viewport top', async () => {
    await inRoot(async () => {
      const { deps } = makeFixture({
        items: [
          makeRow('r1', 1n),
          makeRow('r5', 5n),
          makeRow('r8', 8n),
        ],
        scrollTop: 110,
        clientHeight: 200,
        totalHeight: 300,
      })
      const tl = createChatTimeline(deps)
      await flush()
      expect(tl.currentEpisode()?.start?.seq).toBe(5n)
      expect(tl.currentLandmarkAtMs()).toBe(5_000)
    })
  })

  it('computes readDividerPlacement only when dividerAbove row has READ_DIVIDER_GAP_PX', () => {
    createRoot((dispose) => {
      const items = [
        makeRow('r1', 1n),
        makeRow('r2', 2n, true),
      ]
      const offsets = new Map([
        ['r1', 0],
        ['r2', 100 + READ_DIVIDER_GAP_PX],
      ])
      const gaps = new Map([
        ['r2', READ_DIVIDER_GAP_PX],
      ])
      const { deps } = makeFixture({
        items,
        offsets,
        gaps,
        returnPoint: { seq: 1n, atMs: 1_234 },
      })
      const tl = createChatTimeline(deps)
      expect(tl.readDividerPlacement()).toEqual({
        rowId: 'r2',
        topPx: 100,
        heightPx: READ_DIVIDER_GAP_PX,
        atMs: 1_234,
      })
      dispose()
    })
  })

  it('toggles the outline and returns focus to the episode header button on close', async () => {
    await inRoot(async () => {
      const { deps } = makeFixture()
      const tl = createChatTimeline(deps)
      const button = document.createElement('button')
      const focusSpy = vi.spyOn(button, 'focus')
      tl.setEpisodeHeaderToggleEl(button)

      expect(tl.outlineOpen()).toBe(false)
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(true)
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(false)

      await flush()
      expect(focusSpy).toHaveBeenCalledTimes(1)
    })
  })

  it('skips returning focus when closeOutline receives restoreFocus false, when already closed, or when reopened immediately', async () => {
    await inRoot(async () => {
      const { deps } = makeFixture()
      const tl = createChatTimeline(deps)
      const button = document.createElement('button')
      const focusSpy = vi.spyOn(button, 'focus')
      tl.setEpisodeHeaderToggleEl(button)

      // Closing while already closed does not schedule focus restoration.
      tl.closeOutline()

      // Closing with restoreFocus: false keeps focus on whatever outside target took it.
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(true)
      tl.closeOutline({ restoreFocus: false })
      expect(tl.outlineOpen()).toBe(false)

      // Closing then reopening before the microtask runs does not steal focus back from the reopened outline.
      tl.toggleOutline()
      tl.closeOutline()
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(true)

      await flush()
      expect(focusSpy).not.toHaveBeenCalled()
    })
  })

  it('refuses to open the outline before landmarks load and closes it when loaded turns false', () => {
    createRoot((dispose) => {
      const { deps, setTimeline } = makeFixture({
        timeline: {
          loaded: false,
          minSeq: 0n,
          maxSeq: 0n,
          landmarks: [],
          labelFor: () => undefined,
          warmLabels: vi.fn(async () => {}),
        },
      })
      const tl = createChatTimeline(deps)
      const button = document.createElement('button')
      const focusSpy = vi.spyOn(button, 'focus')
      tl.setEpisodeHeaderToggleEl(button)

      // Toggling before loaded must not arm outlineOpen for a later surprise mount.
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(false)

      // Once loaded, opening works, and flipping loaded back to false closes without restoring focus.
      setTimeline({
        loaded: true,
        minSeq: 1n,
        maxSeq: 10n,
        landmarks: [
          makeLandmark(1n, LandmarkKind.USER_MESSAGE, 1_000),
        ],
        labelFor: () => undefined,
        warmLabels: vi.fn(async () => {}),
      })
      tl.toggleOutline()
      expect(tl.outlineOpen()).toBe(true)

      setTimeline({
        loaded: false,
        minSeq: 0n,
        maxSeq: 0n,
        landmarks: [],
        labelFor: () => undefined,
        warmLabels: vi.fn(async () => {}),
      })
      expect(tl.outlineOpen()).toBe(false)
      expect(focusSpy).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('ignores stale focus restoration when close, reopen, and restoreFocus false close happen in one turn', async () => {
    await inRoot(async () => {
      const { deps } = makeFixture()
      const tl = createChatTimeline(deps)
      const button = document.createElement('button')
      const focusSpy = vi.spyOn(button, 'focus')
      tl.setEpisodeHeaderToggleEl(button)

      tl.toggleOutline()
      tl.closeOutline()
      tl.toggleOutline()
      tl.closeOutline({ restoreFocus: false })

      await flush()
      expect(tl.outlineOpen()).toBe(false)
      expect(focusSpy).not.toHaveBeenCalled()
    })
  })

  it('suppresses only the paired click on the episode header toggle after an open pointerdown', async () => {
    await inRoot(async () => {
      const { deps } = makeFixture()
      const tl = createChatTimeline(deps)
      const button = document.createElement('button')
      document.body.append(button)
      try {
        vi.spyOn(button, 'getBoundingClientRect').mockReturnValue(
          new DOMRect(10, 10, 100, 32),
        )
        tl.setEpisodeHeaderToggleEl(button)
        tl.toggleOutline()
        expect(tl.outlineOpen()).toBe(true)

        // Window capture records the open press before outside dismissal closes the outline.
        button.dispatchEvent(new PointerEvent('pointerdown', {
          bubbles: true,
          button: 0,
          isPrimary: true,
          pointerId: 1,
          clientX: 20,
          clientY: 20,
        }))
        tl.closeOutline({ restoreFocus: false })
        expect(tl.outlineOpen()).toBe(false)

        // Paired click consumes the suppression and keeps the outline closed.
        tl.handleOutlineToggleClick()
        expect(tl.outlineOpen()).toBe(false)

        // The next click reopens the outline.
        tl.handleOutlineToggleClick()
        expect(tl.outlineOpen()).toBe(true)

        // A contextmenu event clears suppression so a later keyboard click reopens.
        button.dispatchEvent(new PointerEvent('pointerdown', {
          bubbles: true,
          button: 0,
          isPrimary: true,
          ctrlKey: true,
          pointerId: 2,
          clientX: 20,
          clientY: 20,
        }))
        tl.closeOutline({ restoreFocus: false })
        window.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }))
        tl.handleOutlineToggleClick()
        expect(tl.outlineOpen()).toBe(true)
      }
      finally {
        button.remove()
      }
    })
  })
})
