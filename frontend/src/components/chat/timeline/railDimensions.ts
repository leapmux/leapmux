import { scrollbarThumbInsetPx } from '~/styles/tokens'

/**
 * Shared scroll-rail geometry constants consumed by both `railLayout.ts` (bucketing)
 * and `ChatScrollRail.css.ts` / `ChatView.css.ts` (CSS sizing) so layout pitches and
 * painted dimensions cannot drift apart.
 *
 * Horizontal track layout inside the 16 px painted visual track:
 *   [0, 2)   outer inset (`scrollbarThumbInsetPx`)
 *   [2, 7)   attention lane (5×5 square marks)
 *   [7, 9)   center ambient density spine (2×4 continuous cells)
 *   [9, 14)  reader lane (5×5 square marks)
 *   [14, 16) outer inset (`scrollbarThumbInsetPx`)
 *
 * The inner 12 px span `[2, 14)` matches the painted `scrollbarThumb` width exactly.
 */

/** Outer horizontal inset on each side of the painted track, matching `scrollbarThumb`. */
export const RAIL_TRACK_INSET_PX = scrollbarThumbInsetPx

/** Square width and height (px) of a reader or attention landmark mark. */
export const RAIL_MARK_SIZE_PX = 5

/** Vertical gap (px) between adjacent landmark marks in the same lane. */
export const RAIL_MARK_GAP_PX = 1

/** Vertical pitch (px) for reader and attention landmark buckets (`5 + 1 = 6`). */
export const RAIL_MARK_PITCH_PX = RAIL_MARK_SIZE_PX + RAIL_MARK_GAP_PX

/** Width (px) of the dedicated center ambient density spine. */
export const RAIL_DENSITY_WIDTH_PX = 2

/** Height (px) of an ambient density cell. */
export const RAIL_DENSITY_HEIGHT_PX = 4

/** Vertical pitch (px) for ambient density buckets (0 px gap for a continuous spine). */
export const RAIL_DENSITY_PITCH_PX = RAIL_DENSITY_HEIGHT_PX

/** Left offset (px) of the attention lane inside the painted visual track. */
export const RAIL_ATTENTION_LEFT_PX = RAIL_TRACK_INSET_PX

/** Left offset (px) of the center density spine inside the painted visual track. */
export const RAIL_DENSITY_LEFT_PX = RAIL_ATTENTION_LEFT_PX + RAIL_MARK_SIZE_PX

/** Left offset (px) of the reader lane inside the painted visual track. */
export const RAIL_READER_LEFT_PX = RAIL_DENSITY_LEFT_PX + RAIL_DENSITY_WIDTH_PX

/**
 * Fixed width (px) of the painted visual track (`2 + 5 + 2 + 5 + 2 = 16`).
 * On coarse pointers (`COARSE_HIT_PX = 24`), the interactive rail widens on the left
 * as a transparent hit apron while the painted track stays right-aligned at this width.
 */
export const RAIL_TRACK_WIDTH_PX = RAIL_READER_LEFT_PX + RAIL_MARK_SIZE_PX + RAIL_TRACK_INSET_PX
