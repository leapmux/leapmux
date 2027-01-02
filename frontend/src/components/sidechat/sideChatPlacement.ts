import type { ViewportRect } from '~/lib/visualViewport'
import type { SideChatAnchor, SideChatSpot } from '~/stores/sideChats.store'
import { clamp } from '~/lib/clamp'

/** The gap between a quoted text and its card, and between a card and the edge of the viewport. */
export const SIDE_CHAT_GAP_PX = 8
export const SIDE_CHAT_MAX_HEIGHT_PX = 560
/** The smallest size with room for the question field and its buttons. */
export const SIDE_CHAT_MIN_SIZE = { width: 320, height: 240 }

type Rect = Pick<DOMRect, 'left' | 'right' | 'top' | 'bottom'>

interface Size {
  width: number
  height: number
}

/** The free space that a card beside `rect` can fill, or undefined when no side has room for it. */
function spotBeside(rect: Rect, left: number, size: Size, viewport: ViewportRect, bottomLimit: number): SideChatSpot | undefined {
  const needed = Math.max(size.height, SIDE_CHAT_MIN_SIZE.height)
  const limit = (space: number) => Math.min(space, SIDE_CHAT_MAX_HEIGHT_PX)
  const above = rect.top - viewport.top - 2 * SIDE_CHAT_GAP_PX
  const belowUntil = (end: number) => end - rect.bottom - 2 * SIDE_CHAT_GAP_PX
  // The card grows with its answer, so its first size does not show whether the space above is large enough.
  if (above >= needed && (above >= SIDE_CHAT_MAX_HEIGHT_PX || above >= belowUntil(bottomLimit)))
    return { left, bottom: rect.top - SIDE_CHAT_GAP_PX, maxHeight: limit(above) }
  // The space above the composer of a chat comes first. The card covers the composer only when that space is too small.
  for (const end of [bottomLimit, viewport.bottom]) {
    const below = belowUntil(end)
    if (below >= needed)
      return { left, top: rect.bottom + SIDE_CHAT_GAP_PX, maxHeight: limit(below) }
  }
  const before = rect.left - viewport.left
  const after = viewport.right - rect.right
  if (Math.max(before, after) < size.width + 2 * SIDE_CHAT_GAP_PX)
    return undefined
  return {
    left: after >= before ? rect.right + SIDE_CHAT_GAP_PX : rect.left - size.width - SIDE_CHAT_GAP_PX,
    top: Math.max(rect.top, viewport.top + SIDE_CHAT_GAP_PX),
    maxHeight: limit(viewport.bottom - viewport.top - 2 * SIDE_CHAT_GAP_PX),
  }
}

/**
 * The first place of a card: above the quoted text when a fully grown card fits there, else above or below it, where
 * more room is, else at the side with the most space. The card grows with its answer, so the place also limits the
 * height. A card above keeps its bottom edge.
 */
export function sideChatSpot(anchor: SideChatAnchor | undefined, size: Size, viewport: ViewportRect): SideChatSpot {
  const available = viewport.bottom - viewport.top - 2 * SIDE_CHAT_GAP_PX
  if (!anchor) {
    return {
      left: (viewport.left + viewport.right - size.width) / 2,
      top: viewport.top + (viewport.bottom - viewport.top - size.height) / 3,
      maxHeight: Math.min(available, SIDE_CHAT_MAX_HEIGHT_PX),
    }
  }
  const { selection } = anchor
  const left = clamp(
    selection.left,
    viewport.left + SIDE_CHAT_GAP_PX,
    Math.max(viewport.left + SIDE_CHAT_GAP_PX, viewport.right - size.width - SIDE_CHAT_GAP_PX),
  )
  const bottomLimit = Math.min(anchor.bottomLimit ?? viewport.bottom, viewport.bottom)
  // A message can fill the view. The card then leaves at least the selected words free.
  for (const rect of [anchor.content ?? selection, selection]) {
    const spot = spotBeside(rect, left, size, viewport, bottomLimit)
    if (spot)
      return spot
  }
  // Nothing has room, so the card covers a part of the selection at the side with the most space.
  const above = selection.top - viewport.top - 2 * SIDE_CHAT_GAP_PX
  const below = viewport.bottom - selection.bottom - 2 * SIDE_CHAT_GAP_PX
  const maxHeight = Math.min(available, SIDE_CHAT_MIN_SIZE.height)
  return above > below
    ? { left, top: viewport.top + SIDE_CHAT_GAP_PX, maxHeight: Math.max(above, maxHeight) }
    : { left, bottom: viewport.bottom - SIDE_CHAT_GAP_PX, maxHeight: Math.max(below, maxHeight) }
}
