import type { Component, JSX } from 'solid-js'
import type { SideChatPosition } from '~/stores/sideChats.store'
import { createEffect, createMemo, createSignal, For, on, onCleanup, untrack, useContext } from 'solid-js'
import { Portal } from 'solid-js/web'
import { createTopLayerPopover, measurePopoverSize, setTopLayerPopover, supportsTopLayerPopover } from '~/components/common/topLayerPopover'
import { useWindowPointerDrag } from '~/components/shell/windowPointerDrag'
import { clamp } from '~/lib/clamp'
import { calcPopoverPosition } from '~/lib/popoverPosition'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import { SideChatsContext } from '~/stores/sideChats.store'
import { SideChatCard } from './SideChatCard'
import * as css from './SideChatFloatingLayer.css'

/** The gap between a selection and its card, and between a card and the edge of the viewport. */
const GAP_PX = 8
const CASCADE_PX = 24
const KEY_STEP_PX = 16
const MAX_HEIGHT_PX = 560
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
  const store = useContext(SideChatsContext)
  const drag = useWindowPointerDrag()
  const [element, setElement] = createSignal<HTMLDivElement>()
  const [shown, setShown] = createSignal<SideChatPosition & { maxHeight: number }>({ left: GAP_PX, top: GAP_PX, maxHeight: MAX_HEIGHT_PX })
  const card = () => store?.get(props.chatId)?.card
  const placement = createMemo(() => {
    const current = card()?.placement
    return current?.kind === 'floating' ? current : undefined
  })
  const dialog = createMemo(() => placement()?.dialog)

  /** Keeps the whole card in the visible part of the page. */
  const fit = (position: SideChatPosition): SideChatPosition => {
    const viewport = readViewportRect()
    const size = measurePopoverSize(element(), FALLBACK_SIZE)
    const within = (value: number, length: number, start: number, end: number) =>
      clamp(value, start + GAP_PX, Math.max(start + GAP_PX, end - length - GAP_PX))
    return {
      left: within(position.left, size.width, viewport.left, viewport.right),
      top: within(position.top, size.height, viewport.top, viewport.bottom),
    }
  }

  /** The place beside the selection, moved when another card is exactly there. */
  const firstPosition = (el: HTMLElement): SideChatPosition => {
    const viewport = readViewportRect()
    const size = measurePopoverSize(el, FALLBACK_SIZE)
    const rect = placement()?.anchorRect
    let position = fit(rect
      ? calcPopoverPosition(rect, el, { placement: 'beside', offset: GAP_PX })
      : {
          left: (viewport.left + viewport.right - size.width) / 2,
          top: viewport.top + (viewport.bottom - viewport.top - size.height) / 3,
        })
    const others = (store?.floating() ?? [])
      .filter(other => other.id !== props.chatId)
      .map(other => other.card?.placement.kind === 'floating' ? other.card.placement.position : undefined)
    while (others.some(other => other?.left === position.left && other.top === position.top)) {
      const next = fit({ left: position.left + CASCADE_PX, top: position.top + CASCADE_PX })
      // The corner of the viewport stops the cascade.
      if (next.left === position.left && next.top === position.top)
        break
      position = next
    }
    return position
  }

  const place = () => untrack(() => {
    const el = element()
    if (!el || !placement())
      return
    const viewport = readViewportRect()
    const height = viewport.bottom - viewport.top
    if (props.phone) {
      const maxHeight = Math.round(height * SHEET_HEIGHT_RATIO)
      const size = measurePopoverSize(el, FALLBACK_SIZE)
      setShown({ left: viewport.left, top: viewport.bottom - Math.min(size.height, maxHeight), maxHeight })
      return
    }
    let position = placement()?.position
    if (!position) {
      position = firstPosition(el)
      store?.move(props.chatId, position)
    }
    setShown({ ...fit(position), maxHeight: Math.min(MAX_HEIGHT_PX, height - 2 * GAP_PX) })
  })

  const moveTo = (position: SideChatPosition) => store?.move(props.chatId, fit(position))

  createTopLayerPopover({ element, visible: () => true, place })
  onCleanup(subscribeVisualViewport(place))
  createEffect(on([() => placement()?.position, () => props.phone], place, { defer: true }))
  // The top layer has no z-index, so the card that enters last is above the others.
  createEffect(on(() => card()?.order, () => {
    const el = element()
    if (el) {
      setTopLayerPopover(el, false)
      setTopLayerPopover(el, true)
    }
  }, { defer: true }))
  createEffect(() => {
    const current = dialog()
    if (!current)
      return
    const onClose = () => store?.leaveDialog(props.chatId)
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
    store?.raise(props.chatId)
    if (props.phone || event.button !== 0 || !isOnHeader(event))
      return
    const { left, top } = shown()
    const { clientX, clientY } = event
    drag.start({
      onMove: move => moveTo({ left: left + move.clientX - clientX, top: top + move.clientY - clientY }),
    })
  }
  const onKeyDown = (event: KeyboardEvent) => {
    const step = ARROW_STEPS[event.key]
    if (!step || props.phone || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || !isOnHeader(event))
      return
    event.preventDefault()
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
        style={{
          'left': `${shown().left}px`,
          'top': `${shown().top}px`,
          'max-height': `${shown().maxHeight}px`,
        }}
        onPointerDown={onPointerDown}
        onKeyDown={onKeyDown}
      >
        <SideChatCard chatId={props.chatId} variant="floating" />
      </div>
    </Portal>
  )
}

/** Every floating side chat of the active workspace. A phone shows the newest one only. */
export const SideChatFloatingLayer: Component<{ phone: boolean }> = (props) => {
  const store = useContext(SideChatsContext)
  const ids = createMemo<string[]>((previous) => {
    const all = (store?.floating() ?? []).map(chat => chat.id)
    const wanted = new Set(props.phone ? all.slice(-1) : all)
    // A raise changes the order of the chats. An element that moves in the document leaves the top layer.
    const kept = previous.filter(id => wanted.has(id))
    return [...kept, ...[...wanted].filter(id => !kept.includes(id))]
  }, [])
  return <For each={ids()}>{id => <FloatingSideChat chatId={id} phone={props.phone} />}</For>
}
