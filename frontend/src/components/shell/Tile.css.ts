import { globalStyle, style } from '@vanilla-extract/css'

export const tabBarRow = style({
  display: 'flex',
  alignItems: 'stretch',
  backgroundColor: 'var(--background)',
  borderBottom: '1px solid var(--border)',
})

export const tabBarFiller = style({
  flex: 1,
  minWidth: 0,
})

/**
 * One tile, with its tab bar and its content.
 *
 * `isolation` makes the tile a stacking context, so a `z-index` inside it orders
 * the parts of this tile only. Without it, the toolbar of a file (10) or the
 * scroll rail of a chat (20) shows above the layers that cover all tiles: the
 * Full View of the launcher (9) and the Quake terminal (10).
 *
 * An element that must show outside its tile enters the top layer of the
 * browser instead, as the menus, the tooltips, and the toolbar of a text
 * selection do.
 */
export const tile = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  overflow: 'hidden',
  position: 'relative',
  isolation: 'isolate',
})

export const tileFocused = style({})

globalStyle(`${tileFocused} ${tabBarRow}`, {
  borderBottomColor: 'var(--primary)',
})

export const tileContent = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  overflow: 'hidden',
  // Opaque app background for every non-terminal tab (including inside
  // floating windows), and behind a non-floating terminal tab whose window
  // cannot show what is behind it, or whose user turned see-through terminals
  // off. The terminal background opacity then blends against `--background`.
  backgroundColor: 'var(--background)',
  // Positioning context for `tilePane` (in AppShell.css). Tile content
  // panes (agent / terminal / file) absolutely fill this container so
  // multiple panes can share the same slot and toggle via
  // `visibility: hidden` rather than collapsing the layout to zero.
  position: 'relative',
})

/**
 * Applied to `tileContent` when the tile shows a terminal tab and something is
 * behind it to show: the workspace behind a floating window, or the desktop
 * behind a see-through window (`~/lib/seeThroughWindow`). The configured
 * background opacity of the terminal container then reveals it.
 */
export const tileContentTransparent = style({
  backgroundColor: 'transparent',
})

export const splitActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  paddingLeft: 'var(--space-1)',
  paddingRight: 'var(--space-2)',
  borderLeft: '1px solid var(--border)',
})

// --- Responsive: hide split actions at micro width (they move to TabBar overflow) ---
globalStyle(`${tile}[data-tile-size="micro"] ${splitActions}`, {
  display: 'none',
})

// --- Responsive: reduced tab bar height at short height ---
globalStyle(`${tile}[data-tile-height="short"] ${tabBarRow}`, {
  minHeight: '28px',
})

// --- Responsive: hide tab bar at tiny height ---
globalStyle(`${tile}[data-tile-height="tiny"] ${tabBarRow}`, {
  display: 'none',
})

// Floating overlay trigger for tiny height
export const tinyOverlayTrigger = style({
  position: 'absolute',
  top: '4px',
  right: '4px',
  zIndex: 10,
})
