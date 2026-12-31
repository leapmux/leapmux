import type { Accessor } from 'solid-js'
import type { ChatRowItem } from '../chatRowItem'
import type { PreparedGeometry } from '../chatScrollRailGeometry'
import type { RailScrollMetrics } from '../chatScrollRailMetrics'
import type { UseChatScrollResult } from '../useChatScroll'
import type { ChatVirtualizerRange, UseChatVirtualizerResult } from '../useChatVirtualizer'
import type { ChatNavigator, ChatNavigatorDeps } from './chatNavigator'
import type { Episode } from './episodes'
import type { TimelineEntry } from './landmark'
import type { LabelRequest } from './landmarkLabels'
import type { ReturnPoint } from './readPosition'
import type { ChatTimelineData, Landmark } from '~/stores/chatLandmarks'
import { createEffect, createMemo, createRenderEffect, createSignal, createUniqueId, onCleanup, untrack } from 'solid-js'
import { largestIndexWhere } from '~/lib/binarySearch'
import { shallowEqual } from '~/lib/shallowEqual'
import { ROW_ALIGN_OFFSET_PX } from '../chatLayoutShift'
import { resolveScrollbarOwner } from '../chatRailPolicy'
import { READ_DIVIDER_GAP_PX } from '../chatRowItem'
import { rowStartSeqs, seqAtContentY } from '../chatScrollRailGeometry'
import { createRailMetrics } from '../chatScrollRailMetrics'
import { createChatNavigator } from './chatNavigator'
import { buildEpisodes, episodeIndexAt } from './episodes'
import { timelineEntries } from './landmark'
import { labelRequestsFor } from './landmarkLabels'
import { sameLocalDay } from './landmarkTime'
import { outlineIsSheet } from './outlineModel'

const EMPTY_LANDMARKS: readonly Landmark[] = []

export interface OutlineCloseOptions {
  /** Return focus to the episode header toggle after closing. Defaults to true. */
  restoreFocus?: boolean
}

export function isEventInside(container: Element | undefined, event: Event): boolean {
  if (!container)
    return false
  if (typeof event.composedPath === 'function' && event.composedPath().includes(container))
    return true
  return event.target instanceof Node && container.contains(event.target)
}

export function isPointerReleaseInside(container: Element | undefined, event: PointerEvent): boolean {
  if (!container || !isEventInside(container, event))
    return false
  const rect = container.getBoundingClientRect()
  // jsdom reports a zero rect unless mocked; fall back to DOM target containment there.
  if (rect.width > 0 || rect.height > 0) {
    return (
      event.clientX >= rect.left
      && event.clientX <= rect.right
      && event.clientY >= rect.top
      && event.clientY <= rect.bottom
    )
  }
  return true
}

export interface ChatTimelineSource extends ChatTimelineData {
  labelFor: (seq: bigint) => string | undefined
  /** Resolves when every request has a cache entry, or a fetch failed. */
  warmLabels: (requests: readonly LabelRequest[]) => Promise<void>
}

export interface ReadDividerPlacement {
  rowId: string
  topPx: number
  heightPx: number
  atMs: number
}

export interface CreateChatTimelineDeps {
  timeline: () => ChatTimelineSource | undefined
  agentWorking: () => boolean
  virtualItems: () => readonly ChatRowItem[]
  scrollEl: () => HTMLDivElement | undefined
  viewportHeight: () => number
  listWidth: () => number
  hasOlderMessages: () => boolean
  hasNewerMessages: () => boolean
  stagedOlder: () => boolean
  stagedNewer: () => boolean
  awaitingFirstView: () => boolean
  returnPoint: () => ReturnPoint | undefined
  virt: Pick<UseChatVirtualizerResult, 'totalHeight' | 'geometryVersion' | 'contentTopOf' | 'layoutShift'> & {
    offsetOfIndex: (index: number) => number
    offsetOfId: (id: string) => number | undefined
    gapAboveOf: (id: string) => number
    range: () => ChatVirtualizerRange
  }
  scroll: Pick<UseChatScrollResult, 'atBottom' | 'isFollowingTracked' | 'getScrollState' | 'jumpToSeq' | 'jumpToAnchor' | 'scrollToBottom'>
  globalHistory?: Pick<ChatNavigatorDeps, 'getExternalOrigin' | 'setExternalOrigin' | 'onJumpCommitted' | 'jumpToExternalOrigin'> | undefined
}

export interface ChatTimelineController {
  data: Accessor<ChatTimelineSource | undefined>
  loaded: Accessor<boolean>
  entries: Accessor<TimelineEntry[]>
  episodes: Accessor<Episode[]>
  prepared: Accessor<PreparedGeometry>
  railMetrics: Accessor<RailScrollMetrics>
  railHasMoreOlder: () => boolean
  railHasMoreNewer: () => boolean
  railOwner: Accessor<ReturnType<typeof resolveScrollbarOwner> | null>
  hideNativeScrollbar: Accessor<boolean>
  computeSeenSeq: () => bigint | undefined
  navigator: ChatNavigator
  warmLabels: (seqs: readonly bigint[]) => void
  warmAllPromptLabels: () => void
  outlineId: string
  outlineOpen: Accessor<boolean>
  outlineSheet: Accessor<boolean>
  closeOutline: (options?: OutlineCloseOptions) => void
  toggleOutline: () => void
  handleOutlineToggleClick: () => void
  setEpisodeHeaderToggleEl: (el: HTMLButtonElement | undefined) => void
  nowMs: Accessor<number>
  currentEpisode: Accessor<Episode | undefined>
  currentLandmarkAtMs: Accessor<number>
  readDividerPlacement: Accessor<ReadDividerPlacement | undefined>
}

/**
 * Own the chat transcript's timeline reactive state: landmark entries, episodes,
 * rail geometry and scrollbar ownership, navigator, label warming, outline toggle,
 * day-bucket clock, and read-divider placement.
 */
export function createChatTimeline(deps: CreateChatTimelineDeps): ChatTimelineController {
  // Gate the row-seq scan on a STABLE presence boolean, NOT timeline's object reference: the host
  // rebuilds the timeline prop object on every landmarks / live-tail / window change (TileRenderer's
  // timelineProps memo), so a bare `timeline ?` here would re-run the O(n) scan on each of those
  // even when the row list is unchanged. `loaded` flips only when the timeline loads / clears,
  // so the scan reruns solely when virtualItems changes.
  //
  // On COARSE pointers messageList additionally suppresses the native bar unconditionally, so a
  // touch viewport that resolves to 'native' shows NEITHER bar. That is a deliberate exception,
  // recorded on resolveScrollbarOwner and messageListRailActive; the resolution below is unchanged.
  const data = createMemo(() => deps.timeline(), undefined, { equals: shallowEqual })
  const loaded = createMemo(() => Boolean(data()?.loaded))
  const rawLandmarks = createMemo(() => data()?.landmarks ?? EMPTY_LANDMARKS)
  const entries = createMemo(() =>
    timelineEntries(rawLandmarks(), deps.agentWorking()),
  )
  const episodes = createMemo(() =>
    buildEpisodes(entries(), deps.agentWorking()),
  )

  // Compute rowStartSeqs and PreparedGeometry whenever timeline.loaded is true (also when
  // no rail renders), because the navigator and the read position read them.
  const railRowSeqs = createMemo(() => (loaded()
    ? rowStartSeqs(deps.virtualItems())
    : null))
  const prepared = createMemo<PreparedGeometry>(() => ({
    geo: {
      items: deps.virtualItems(),
      offsetOfIndex: deps.virt.offsetOfIndex,
      totalHeight: deps.virt.totalHeight(),
    },
    rowSeqs: railRowSeqs(),
  }))
  const railMetrics = createRailMetrics({
    scrollEl: deps.scrollEl,
    geometry: () => deps.virt,
  })

  const railHasMoreOlder = (): boolean => deps.hasOlderMessages() || deps.stagedOlder()
  const railHasMoreNewer = (): boolean => deps.hasNewerMessages()
    || (deps.stagedNewer() && !deps.scroll.isFollowingTracked())
  const railOwner = createMemo<ReturnType<typeof resolveScrollbarOwner> | null>((previous) => {
    const tl = data()
    if (!tl)
      return null
    if (deps.awaitingFirstView() && previous !== null && previous !== undefined)
      return previous
    return resolveScrollbarOwner({
      loaded: tl.loaded,
      itemCount: deps.virtualItems().length,
      rowSeqs: railRowSeqs(),
      range: { minSeq: tl.minSeq, maxSeq: tl.maxSeq },
      hasMoreOlder: railHasMoreOlder(),
      hasMoreNewer: railHasMoreNewer(),
      totalHeight: deps.virt.totalHeight(),
      viewportHeight: deps.viewportHeight(),
    })
  })
  const hideNativeScrollbar = createMemo(() => {
    const owner = railOwner()
    return owner !== null && owner !== 'native'
  })

  const computeSeenSeq = (): bigint | undefined => untrack(() => {
    const tl = data()
    if (!tl || !tl.loaded)
      return undefined
    const items = deps.virtualItems()
    if (items.length === 0)
      return undefined
    if (deps.scroll.atBottom() && !railHasMoreNewer()) {
      return tl.maxSeq > 0n
        ? tl.maxSeq
        : items.at(-1)?.seq
    }
    const prep = prepared()
    const m = railMetrics()
    const bottomSeqF = seqAtContentY(prep, m.contentTop + m.clientHeight)
    const firstSeq = items[0]?.seq
    const lastSeq = items.at(-1)?.seq
    if (firstSeq === undefined || lastSeq === undefined)
      return undefined
    if (bottomSeqF === null || !Number.isFinite(bottomSeqF))
      return lastSeq
    const floored = BigInt(Math.floor(bottomSeqF))
    if (floored < firstSeq)
      return firstSeq
    if (floored > lastSeq)
      return lastSeq
    return floored
  })

  const seqAtViewportTop = createMemo<number | null>(() => {
    if (!loaded())
      return null
    return seqAtContentY(prepared(), railMetrics().contentTop + ROW_ALIGN_OFFSET_PX + 1)
  })

  const navigator = createChatNavigator({
    entries,
    seqAtViewportTop,
    atBottom: deps.scroll.atBottom,
    scrollTop: () => railMetrics().contentTop,
    scrollState: () => deps.scroll.getScrollState(),
    jumpToSeq: (seq, alignOffsetPx, landing) => landing !== undefined
      ? deps.scroll.jumpToSeq(seq, alignOffsetPx, landing)
      : deps.scroll.jumpToSeq(seq, alignOffsetPx),
    jumpToAnchor: anchor => deps.scroll.jumpToAnchor(anchor),
    scrollToBottom: () => deps.scroll.scrollToBottom(),
    getExternalOrigin: deps.globalHistory?.getExternalOrigin,
    setExternalOrigin: deps.globalHistory?.setExternalOrigin,
    onJumpCommitted: deps.globalHistory?.onJumpCommitted,
    jumpToExternalOrigin: deps.globalHistory?.jumpToExternalOrigin,
  })

  const warmLabels = (seqs: readonly bigint[]) => {
    const tl = untrack(data)
    if (!tl || seqs.length === 0)
      return
    const requests = labelRequestsFor(untrack(entries), seqs)
    if (requests.length > 0)
      untrack(() => void tl.warmLabels(requests))
  }

  const warmAllPromptLabels = () => {
    const tl = untrack(data)
    if (!tl)
      return
    const requests: LabelRequest[] = []
    for (const entry of untrack(entries)) {
      if (entry.role === 'prompt')
        requests.push({ seq: entry.seq, kind: entry.kind, floorSeq: 0n })
    }
    if (requests.length > 0)
      untrack(() => void tl.warmLabels(requests))
  }

  const outlineId = createUniqueId()
  const [rawOutlineOpen, setRawOutlineOpen] = createSignal(false)
  const outlineOpen = createMemo(() => loaded() && rawOutlineOpen())
  const outlineSheet = createMemo(() => outlineIsSheet(deps.listWidth()))
  let episodeHeaderToggleEl: HTMLButtonElement | undefined
  let outlineCloseGeneration = 0
  let clearToggleClickSuppression: (() => void) | undefined
  let listeningForTogglePress = false

  const setEpisodeHeaderToggleEl = (el: HTMLButtonElement | undefined) => {
    episodeHeaderToggleEl = el
  }

  const armToggleClickSuppression = (armingEvent: PointerEvent) => {
    clearToggleClickSuppression?.()
    const controller = new AbortController()
    const pointerId = armingEvent.pointerId

    const clear = () => {
      controller.abort()
      if (clearToggleClickSuppression === clear)
        clearToggleClickSuppression = undefined
    }

    // A later primary pointerdown starts a new gesture, so an unconsumed click
    // suppression from an earlier press never blocks a later click or tap.
    window.addEventListener('pointerdown', (event: PointerEvent) => {
      if (event === armingEvent || !event.isPrimary)
        return
      clear()
    }, { capture: true, signal: controller.signal })

    window.addEventListener('pointerup', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      if (!isPointerReleaseInside(episodeHeaderToggleEl, event))
        clear()
    }, { capture: true, signal: controller.signal })

    window.addEventListener('pointercancel', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      clear()
    }, { capture: true, signal: controller.signal })

    window.addEventListener('contextmenu', clear, { capture: true, signal: controller.signal })
    window.addEventListener('keydown', clear, { capture: true, signal: controller.signal })
    window.addEventListener('blur', clear, { signal: controller.signal })

    clearToggleClickSuppression = clear
  }

  const onWindowPointerDown = (event: PointerEvent) => {
    if (!event.isPrimary || event.button !== 0)
      return
    if (!isEventInside(episodeHeaderToggleEl, event))
      return
    // Window capture runs before ChatOutline's document capture closes the
    // outline on this same pointerdown, so the paired click on the episode
    // header toggle does not immediately reopen the outline.
    armToggleClickSuppression(event)
  }

  const syncTogglePressListener = (open: boolean) => {
    if (open === listeningForTogglePress)
      return
    listeningForTogglePress = open
    if (open)
      window.addEventListener('pointerdown', onWindowPointerDown, true)
    else
      window.removeEventListener('pointerdown', onWindowPointerDown, true)
  }

  onCleanup(() => {
    syncTogglePressListener(false)
    clearToggleClickSuppression?.()
  })

  const closeOutline = (options?: OutlineCloseOptions) => {
    syncTogglePressListener(false)
    if (!untrack(rawOutlineOpen))
      return
    const generation = ++outlineCloseGeneration
    setRawOutlineOpen(false)
    if (options?.restoreFocus !== false) {
      queueMicrotask(() => {
        if (outlineCloseGeneration === generation && !untrack(outlineOpen))
          episodeHeaderToggleEl?.focus()
      })
    }
  }

  const toggleOutline = () => {
    clearToggleClickSuppression?.()
    if (outlineOpen()) {
      closeOutline()
      return
    }
    if (!untrack(loaded))
      return
    outlineCloseGeneration++
    setRawOutlineOpen(true)
    syncTogglePressListener(true)
  }

  const handleOutlineToggleClick = () => {
    if (clearToggleClickSuppression !== undefined) {
      clearToggleClickSuppression()
      return
    }
    toggleOutline()
  }

  createRenderEffect(() => {
    if (!loaded()) {
      clearToggleClickSuppression?.()
      closeOutline({ restoreFocus: false })
    }
  })

  const [nowMs, setNowMs] = createSignal(Date.now(), { equals: sameLocalDay })
  createEffect(() => {
    if (!loaded())
      return
    setNowMs(Date.now())
    const timer = setInterval(() => setNowMs(Date.now()), 60_000)
    onCleanup(() => clearInterval(timer))
  })

  const currentEpisode = createMemo(() => {
    const eps = episodes()
    if (eps.length === 0)
      return undefined
    const cur = navigator.currentSeq()
    if (cur === undefined)
      return eps[0]
    const idx = episodeIndexAt(eps, cur)
    return idx >= 0
      ? eps[idx]
      : eps[0]
  })

  const currentLandmarkAtMs = createMemo(() => {
    const list = entries()
    if (list.length === 0)
      return 0
    const cur = navigator.currentSeq()
    if (cur === undefined)
      return currentEpisode()?.startAtMs ?? 0
    const idx = largestIndexWhere(list.length, i => list[i]!.seq <= cur)
    const entry = list[idx]
    return entry !== undefined && entry.seq <= cur
      ? entry.atMs
      : 0
  })

  // Keep the current episode's prompt label warm (also re-fetching after cache eviction).
  createEffect(() => {
    const tl = data()
    if (!tl?.loaded)
      return
    entries()
    const ep = currentEpisode()
    const startSeq = ep?.start?.seq
    if (startSeq === undefined)
      return
    if (tl.labelFor(startSeq) === undefined)
      warmLabels([startSeq])
  })

  const readDividerPlacement = createMemo<ReadDividerPlacement | undefined>(() => {
    const rp = deps.returnPoint()
    if (!rp)
      return undefined
    const items = deps.virtualItems()
    const { start, end } = deps.virt.range()
    for (let i = start; i < end; i++) {
      const item = items[i]
      if (item?.dividerAbove) {
        const gap = deps.virt.gapAboveOf(item.id)
        if (gap !== READ_DIVIDER_GAP_PX)
          return undefined
        const rowTop = deps.virt.offsetOfId(item.id)
        if (rowTop === undefined)
          return undefined
        return {
          rowId: item.id,
          topPx: rowTop - gap,
          heightPx: gap,
          atMs: rp.atMs,
        }
      }
    }
    return undefined
  })

  return {
    data,
    loaded,
    entries,
    episodes,
    prepared,
    railMetrics,
    railHasMoreOlder,
    railHasMoreNewer,
    railOwner,
    hideNativeScrollbar,
    computeSeenSeq,
    navigator,
    warmLabels,
    warmAllPromptLabels,
    outlineId,
    outlineOpen,
    outlineSheet,
    closeOutline,
    toggleOutline,
    handleOutlineToggleClick,
    setEpisodeHeaderToggleEl,
    nowMs,
    currentEpisode,
    currentLandmarkAtMs,
    readDividerPlacement,
  }
}
