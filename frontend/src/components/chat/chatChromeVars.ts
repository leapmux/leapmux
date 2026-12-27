/**
 * The custom properties the chat ROOT publishes, and the shared chrome dimensions
 * that keep chat overlays aligned with the scroll rail.
 *
 * Multiple stylesheets read these names -- `~/components/chat/ChatView.css.ts`
 * declares the custom properties, `~/components/chat/messageStyles.css.ts` cancels
 * the gutter to bleed a row to the panel edge, `~/components/chat/ChatScrollRail.css.ts`
 * sizes its column from the right gutter, `~/components/chat/timeline/EpisodeHeader.css.ts`
 * and `~/components/chat/timeline/ChatOutline.css.ts` share `CHAT_NAV_INSET` with
 * `~/components/chat/timeline/RailLens.css.ts`'s `CHAT_NAV_RAIL_GAP` to align
 * their right edges, and `./widgets/SpanLines.geometry.ts` adds the
 * gutter to the rails' reserved width. One exported name for each property turns a
 * typo in any reader into a type error instead of a silent layout collapse.
 *
 * This module imports nothing on purpose so stylesheets can share it without cycles.
 */

/** Distance from the chat list's left edge to the first content column. */
export const CHAT_PAD_LEFT_VAR = '--chat-pad-left'

/** Distance from the chat list's right edge to the content column. The scroll rail fills it. */
export const CHAT_PAD_RIGHT_VAR = '--chat-pad-right'

/**
 * Width of the scroll rail's column. At least the right gutter, so the rail owns that
 * strip exactly; never less than a finger, so the thumb stays draggable on a phone
 * where the gutter shrinks to reclaim text width.
 */
export const CHAT_RAIL_WIDTH_VAR = '--chat-rail-width'

/** Horizontal gap (`8px`) separating rail-clearing overlays (`RailLens`, `ChatOutline`, and `EpisodeHeader`'s pill) from the rail column. */
export const CHAT_NAV_RAIL_GAP = 'var(--space-2)'

/**
 * Shared right inset for rail-clearing desktop navigation chrome (`EpisodeHeader`'s
 * `[ ↩ | ↑ | ↓ ]` pill, the docked `ChatOutline` panel, and `RailLens`'s `8px` rail gap):
 * `16px` rail + `8px` (`--space-2`) = `24px` on fine pointers.
 */
export const CHAT_NAV_INSET = `calc(var(${CHAT_RAIL_WIDTH_VAR}, var(--space-4)) + ${CHAT_NAV_RAIL_GAP})`

/**
 * Width (px) of the rail's interactive touch target on a coarse pointer. The
 * painted visual track stays right-aligned inside it, leaving the extra width
 * on the left as a transparent hit apron.
 */
export const COARSE_HIT_PX = 24

/**
 * Inherited right inset for embedded floating Markdown ToCs inside chat rows,
 * flush-right bubbles, and inline artifact cards so each surface owns its own
 * padding/border subtraction against the scroll rail.
 */
export const TOC_RIGHT_OFFSET_VAR = '--toc-right-offset'
