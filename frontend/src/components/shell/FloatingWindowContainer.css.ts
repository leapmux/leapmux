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

// Resize handles
const resizeHandleBase = style({
  position: 'absolute',
  zIndex: 1,
})

export const resizeN = style([
  resizeHandleBase,
  {
    top: '-3px',
    left: '8px',
    right: '8px',
    height: '6px',
    cursor: 'n-resize',
  },
])

export const resizeS = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    left: '8px',
    right: '8px',
    height: '6px',
    cursor: 's-resize',
  },
])

export const resizeE = style([
  resizeHandleBase,
  {
    top: '8px',
    right: '-3px',
    bottom: '8px',
    width: '6px',
    cursor: 'e-resize',
  },
])

export const resizeW = style([
  resizeHandleBase,
  {
    top: '8px',
    left: '-3px',
    bottom: '8px',
    width: '6px',
    cursor: 'w-resize',
  },
])

export const resizeNE = style([
  resizeHandleBase,
  {
    top: '-3px',
    right: '-3px',
    width: '12px',
    height: '12px',
    cursor: 'ne-resize',
  },
])

export const resizeNW = style([
  resizeHandleBase,
  {
    top: '-3px',
    left: '-3px',
    width: '12px',
    height: '12px',
    cursor: 'nw-resize',
  },
])

export const resizeSE = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    right: '-3px',
    width: '12px',
    height: '12px',
    cursor: 'se-resize',
  },
])

export const resizeSW = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    left: '-3px',
    width: '12px',
    height: '12px',
    cursor: 'sw-resize',
  },
])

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
