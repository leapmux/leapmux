import type { Component, JSX } from 'solid-js'
import type { ResizeDir, ResizeRect } from '~/components/shell/ResizeHandles'
import type { SideChatPosition, SideChatSpot } from '~/stores/sideChats.store'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { createTopLayerPopover, measurePopoverSize, setTopLayerPopover, supportsTopLayerPopover } from '~/components/common/topLayerPopover'
import { ResizeHandles, resizeRect } from '~/components/shell/ResizeHandles'
import { clampWindowOpacity, opacityWheelStep } from '~/components/shell/windowOpacity'
import { useWindowPointerDrag } from '~/components/shell/windowPointerDrag'
import { clamp } from '~/lib/clamp'
import { shallowEqual } from '~/lib/shallowEqual'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import { useSideChats } from '~/stores/sideChats.store'
import { SideChatCard } from './SideChatCard'
import * as css from './SideChatFloatingLayer.css'
import { SIDE_CHAT_GAP_PX, SIDE_CHAT_MAX_HEIGHT_PX, SIDE_CHAT_MIN_SIZE, sideChatSpot } from './sideChatPlacement'

const CASCADE_PX = 24
const KEY_STEP_PX = 16
const SHEET_HEIGHT_RATIO = 0.7
/** The expected size before the first layout of a card. */
const FALLBACK_SIZE = { width: css.SIDE_CHAT_CARD_WIDTH, height: 220 }

const ARROW_STEPS: Record<string, SideChatPosition> = {
  ArrowLeft: { left: -KEY_STEP_PX, top: 0 },
  ArrowRight: { left: KEY_STEP_PX, top: 0 },
  ArrowUp: { left: 0, top: -KEY_STEP_PX },
  ArrowDown: { left: 0, top: KEY_STEP_PX },
}

/** Whether an event belongs to the title bar of the card and not to one of its buttons. */
function isOnHeader(event: Event): boolean {
  const target = event.target instanceof Element ? event.target : null
  return target?.closest('[data-side-chat-header]') != null && target.closest('button') === null
}

function FloatingSideChat(props: { chatId: string, phone: boolean }): JSX.Element {
  const store = useSideChats()
  const drag = useWindowPointerDrag()
  const [element, setElement] = createSignal<HTMLDivElement>()
  const [shown, setShown] = createSignal<SideChatPosition & { maxHeight: number, width?: number, height?: number | undefined }>({ left: SIDE_CHAT_GAP_PX, top: SIDE_CHAT_GAP_PX, maxHeight: SIDE_CHAT_MAX_HEIGHT_PX })
  const card = createMemo(() => store.get(props.chatId)?.card)
  const placement = createMemo(() => {
    const current = card()?.placement
    return current?.kind === 'floating' ? current : undefined
  })
  const dialog = createMemo(() => placement()?.dialog)
  /** The size that the user gave the card, within the viewport. A collapsed card shows only its title bar. */
  const chosenSize = () => {
    const size = placement()?.size
    if (!size)
      return undefined
    const viewport = readViewportRect()
    return {
      width: Math.min(size.width, viewport.right - viewport.left - 2 * SIDE_CHAT_GAP_PX),
      height: size.height === undefined || card()?.collapsed
        ? undefined
        : Math.min(size.height, viewport.bottom - viewport.top - 2 * SIDE_CHAT_GAP_PX),
    }
  }

  /** Keeps the whole card in the visible part of the page. */
  const fit = (position: SideChatPosition, height?: number): SideChatPosition => {
    const viewport = readViewportRect()
    // The chosen size is not on the screen yet when the user resizes the card.
    const measured = measurePopoverSize(element(), FALLBACK_SIZE)
    const chosen = chosenSize()
    const size = { width: chosen?.width ?? measured.width, height: height ?? chosen?.height ?? measured.height }
    const within = (value: number, length: number, start: number, end: number) =>
      clamp(value, start + SIDE_CHAT_GAP_PX, Math.max(start + SIDE_CHAT_GAP_PX, end - length - SIDE_CHAT_GAP_PX))
    return {
      left: within(position.left, size.width, viewport.left, viewport.right),
      top: within(position.top, size.height, viewport.top, viewport.bottom),
    }
  }

  /** The first place of the card, moved when another card is exactly there. */
  const firstSpot = (el: HTMLElement): SideChatSpot => {
    const viewport = readViewportRect()
    const size = measurePopoverSize(el, FALLBACK_SIZE)
    let spot = sideChatSpot(placement()?.anchor, size, viewport)
    const others = store.floating()
      .filter(other => other.id !== props.chatId)
      .flatMap(({ card: other }) => other.placement.kind === 'floating' && !other.placement.position ? other.placement.spot ?? [] : [])
    while (others.some(other => other.left === spot.left && other.top === spot.top && other.bottom === spot.bottom)) {
      // The cascade goes away from the quoted text, and each card stays large enough to use.
      const maxHeight = spot.maxHeight - CASCADE_PX
      if (maxHeight < SIDE_CHAT_MIN_SIZE.height)
        break
      const left = Math.min(spot.left + CASCADE_PX, viewport.right - size.width - SIDE_CHAT_GAP_PX)
      spot = spot.bottom === undefined
        ? { left, top: spot.top + CASCADE_PX, maxHeight }
        : { left, bottom: spot.bottom - CASCADE_PX, maxHeight }
    }
    return spot
  }

  const place = () => untrack(() => {
    const el = element()
    const current = placement()
    if (!el || !current)
      return
    const viewport = readViewportRect()
    const height = viewport.bottom - viewport.top
    if (props.phone) {
      const maxHeight = Math.round(height * SHEET_HEIGHT_RATIO)
      const size = measurePopoverSize(el, FALLBACK_SIZE)
      setShown({ left: viewport.left, top: viewport.bottom - Math.min(size.height, maxHeight), maxHeight })
      return
    }
    const available = height - 2 * SIDE_CHAT_GAP_PX
    if (current.position) {
      const size = chosenSize()
      setShown({ ...fit(current.position), ...size, maxHeight: size?.height === undefined ? Math.min(SIDE_CHAT_MAX_HEIGHT_PX, available) : available })
      return
    }
    const spot = current.spot ?? firstSpot(el)
    if (!current.spot)
      store.settle(props.chatId, spot)
    const maxHeight = Math.min(spot.maxHeight, available)
    const shownHeight = Math.min(measurePopoverSize(el, FALLBACK_SIZE).height, maxHeight)
    setShown({ ...fit({ left: spot.left, top: spot.top ?? spot.bottom - shownHeight }, shownHeight), maxHeight })
  })

  const moveTo = (position: SideChatPosition) => store.move(props.chatId, fit(position))

  /** Resizes the card from `start`, and stops the moved edges at the viewport. */
  const resizeFrom = (dir: ResizeDir, start: ResizeRect, dx: number, dy: number) => {
    const viewport = readViewportRect()
    const rect = resizeRect(dir, start, dx, dy, SIDE_CHAT_MIN_SIZE)
    const left = Math.max(rect.left, viewport.left + SIDE_CHAT_GAP_PX)
    const top = Math.max(rect.top, viewport.top + SIDE_CHAT_GAP_PX)
    const right = Math.min(rect.left + rect.width, viewport.right - SIDE_CHAT_GAP_PX)
    const bottom = Math.min(rect.top + rect.height, viewport.bottom - SIDE_CHAT_GAP_PX)
    store.resize(props.chatId, { left, top }, {
      width: right - left,
      // A side handle keeps the height free, so that the card still grows with its text.
      height: dir === 'e' || dir === 'w' ? placement()?.size?.height : bottom - top,
    })
  }
  const shownRect = (): ResizeRect => {
    const { left, top } = shown()
    return { left, top, ...measurePopoverSize(element(), FALLBACK_SIZE) }
  }

  createTopLayerPopover({ element, visible: () => true, place })
  onCleanup(subscribeVisualViewport(place))
  const layout = createMemo(() => ({
    position: placement()?.position,
    size: placement()?.size,
    collapsed: card()?.collapsed,
    phone: props.phone,
  }), undefined, { equals: shallowEqual })
  createEffect(on(layout, place, { defer: true }))
  const order = createMemo(() => card()?.order)
  /** Puts the card above the others. The top layer has no z-index, so the card that enters last is the highest one. */
  const enterTopLayerAgain = () => {
    const el = element()
    if (el?.isConnected) {
      setTopLayerPopover(el, false)
      setTopLayerPopover(el, true)
    }
  }
  createEffect(on(order, enterTopLayerAgain, { defer: true }))
  // A phone shows only the newest card. The others enter the top layer after it when the wide layout comes back.
  createEffect(on(() => props.phone, (phone) => {
    if (!phone)
      queueMicrotask(enterTopLayerAgain)
  }, { defer: true }))
  createEffect(() => {
    const current = dialog()
    if (!current)
      return
    const onClose = () => store.leaveDialog(props.chatId)
    current.addEventListener('close', onClose)
    onCleanup(() => current.removeEventListener('close', onClose))
  })
  // The move to another parent closes a popover. The portal moves it in an effect of its own, before the microtask.
  createEffect(on(dialog, () => queueMicrotask(() => {
    const el = element()
    if (el?.isConnected) {
      setTopLayerPopover(el, true)
      place()
    }
  }), { defer: true }))

  const onPointerDown = (event: PointerEvent) => {
    store.raise(props.chatId)
    if (props.phone || event.button !== 0 || !isOnHeader(event))
      return
    const { left, top } = shown()
    const { clientX, clientY } = event
    drag.start({
      coalesce: true,
      onMove: move => moveTo({ left: left + move.clientX - clientX, top: top + move.clientY - clientY }),
    })
  }
  // A `wheel` listener of JSX is passive, and a passive listener cannot stop the page from scrolling.
  createEffect(() => {
    const el = element()
    if (!el || props.phone)
      return
    const onWheel = (event: WheelEvent) => {
      const target = event.target instanceof Element ? event.target : null
      if (!target?.closest('[data-side-chat-header]'))
        return
      event.preventDefault()
      const step = opacityWheelStep(event)
      if (step !== 0)
        store.setOpacity(props.chatId, clampWindowOpacity((placement()?.opacity ?? 1) + step))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    onCleanup(() => el.removeEventListener('wheel', onWheel))
  })
  const onResizeStart = (dir: ResizeDir, event: PointerEvent) => {
    if (event.button !== 0)
      return
    // Without this, the drag selects the text of the card.
    event.preventDefault()
    const start = shownRect()
    const { clientX, clientY } = event
    drag.start({
      coalesce: true,
      onMove: move => resizeFrom(dir, start, move.clientX - clientX, move.clientY - clientY),
    })
  }
  /**
   * The sheet of a phone covers the tab, and the dialog of a card makes the tab inert. Both go away, and the tab shows
   * the unsent text. A card on a desktop leaves most of the tab free, so it stays.
   */
  const moveToTab = () => {
    const current = dialog()
    store.releaseCard(props.chatId)
    current?.close()
  }
  const onKeyDown = (event: KeyboardEvent) => {
    const step = ARROW_STEPS[event.key]
    if (!step || props.phone || event.altKey || event.ctrlKey || event.metaKey || !isOnHeader(event))
      return
    event.preventDefault()
    if (event.shiftKey) {
      if (!card()?.collapsed)
        resizeFrom(step.left === 0 ? 's' : 'e', shownRect(), step.left, step.top)
      return
    }
    const { left, top } = shown()
    moveTo({ left: left + step.left, top: top + step.top })
  }

  return (
    <Portal mount={dialog() ?? document.body}>
      <div
        ref={setElement}
        class={css.surface}
        classList={{ [css.sheet]: props.phone }}
        popover={supportsTopLayerPopover() ? 'manual' : undefined}
        data-side-chat-card=""
        data-testid="side-chat-floating"
        data-fixed-height={shown().height === undefined ? undefined : ''}
        style={{
          'left': `${shown().left}px`,
          'top': `${shown().top}px`,
          'max-height': `${shown().maxHeight}px`,
          'opacity': props.phone ? undefined : placement()?.opacity,
          'width': shown().width === undefined ? undefined : `${shown().width}px`,
          'height': shown().height === undefined ? undefined : `${shown().height}px`,
        }}
        onPointerDown={onPointerDown}
        onKeyDown={onKeyDown}
      >
        <SideChatCard chatId={props.chatId} variant="floating" onOpenedInTab={props.phone || dialog() ? moveToTab : undefined} />
        <Show when={!props.phone && !card()?.collapsed}>
          <ResizeHandles onStart={onResizeStart} />
        </Show>
      </div>
    </Portal>
  )
}

/** Every floating side chat of the active workspace. A phone shows the newest one only. */
export const SideChatFloatingLayer: Component<{ phone: boolean }> = (props) => {
  const store = useSideChats()
  const ids = createMemo<string[]>((previous) => {
    const all = store.floating().map(chat => chat.id)
    const wanted = new Set(props.phone ? all.slice(-1) : all)
    // A raise changes the order of the chats. An element that moves in the document leaves the top layer.
    const kept = previous.filter(id => wanted.has(id))
    return [...kept, ...[...wanted].filter(id => !kept.includes(id))]
  }, [])
  return <For each={ids()}>{id => <FloatingSideChat chatId={id} phone={props.phone} />}</For>
}
