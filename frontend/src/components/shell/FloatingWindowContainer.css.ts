import { globalStyle, style } from '@vanilla-extract/css'

export const floatingWindow = style({
  position: 'absolute',
  display: 'flex',
  flexDirection: 'column',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  // Leave the shell background transparent so a terminal tab inside a floating
  // window can show the workspace underneath at the configured terminal
  // background opacity. Non-terminal chrome (`titleBar`, `tabBarRow`,
  // `tileContent` for non-terminal tabs, and `editorPanelWrapper`) each paint
  // their own opaque surface.
  boxShadow: 'var(--shadow-large)',
  overflow: 'hidden',
  pointerEvents: 'auto',
})

export const titleBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  height: '32px',
  minHeight: '32px',
  padding: '0 8px',
  backgroundColor: 'var(--muted)',
  borderBottom: '1px solid var(--border)',
  cursor: 'grab',
  userSelect: 'none',
})

export const titleBarDragging = style({
  cursor: 'grabbing',
})

// Decoration only. `ClippedText` owns the clipping rule -- see
// `~/components/common/ClippedText.tsx`. It also supplies the `min-width: 0`
// this was missing, which is what lets a `flex: 1` item shrink past its own
// text and reach the ellipsis.
export const titleText = style({
  fontSize: '12px',
  fontWeight: 'var(--font-normal)',
  flex: 1,
  color: 'var(--foreground)',
})

export const titleCloseButton = style({
  flexShrink: 0,
  marginLeft: 'var(--space-1)',
})

export const windowContent = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  overflow: 'hidden',
})

// Layer
export const floatingLayer = style({
  position: 'absolute',
  inset: 0,
  pointerEvents: 'none',
  zIndex: 50,
})

// Ensure inner tiles fill their space
globalStyle(`${windowContent} > *`, {
  flex: 1,
  minHeight: 0,
})

// Keep the preview above floating windows while elementFromPoint finds the row underneath.
export const dragOverlayAboveFloating = style({
  zIndex: 100,
  pointerEvents: 'none',
})
