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

export const tile = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  overflow: 'hidden',
  position: 'relative',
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
  // floating windows) and behind non-floating terminal tabs so terminal
  // background opacity blends consistently against `--background` without
  // revealing anything behind the tile.
  backgroundColor: 'var(--background)',
  // Positioning context for `tilePane` (in AppShell.css). Tile content
  // panes (agent / terminal / file) absolutely fill this container so
  // multiple panes can share the same slot and toggle via
  // `visibility: hidden` rather than collapsing the layout to zero.
  position: 'relative',
})

/**
 * Applied to `tileContent` when a floating-window tile shows a terminal tab,
 * letting the terminal container's configured background opacity reveal the
 * workspace underneath.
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
