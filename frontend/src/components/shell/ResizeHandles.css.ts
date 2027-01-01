import { createVar, fallbackVar, style } from '@vanilla-extract/css'

/** The thickness of an edge handle. A surface with a free margin inside its border can set a larger one. */
export const resizeEdgeWidth = createVar()
const edgeWidth = fallbackVar(resizeEdgeWidth, '6px')
/** The size of a corner handle. The rounded corner of the surface clips the outer part of it. */
export const resizeCornerSize = createVar()
const cornerSize = fallbackVar(resizeCornerSize, '12px')

const resizeHandleBase = style({
  position: 'absolute',
  zIndex: 1,
  touchAction: 'none',
})

export const resizeN = style([
  resizeHandleBase,
  {
    top: '-3px',
    left: '8px',
    right: '8px',
    height: edgeWidth,
    cursor: 'n-resize',
  },
])

export const resizeS = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    left: '8px',
    right: '8px',
    height: edgeWidth,
    cursor: 's-resize',
  },
])

export const resizeE = style([
  resizeHandleBase,
  {
    top: '8px',
    right: '-3px',
    bottom: '8px',
    width: edgeWidth,
    cursor: 'e-resize',
  },
])

export const resizeW = style([
  resizeHandleBase,
  {
    top: '8px',
    left: '-3px',
    bottom: '8px',
    width: edgeWidth,
    cursor: 'w-resize',
  },
])

export const resizeNE = style([
  resizeHandleBase,
  {
    top: '-3px',
    right: '-3px',
    width: cornerSize,
    height: cornerSize,
    cursor: 'ne-resize',
  },
])

export const resizeNW = style([
  resizeHandleBase,
  {
    top: '-3px',
    left: '-3px',
    width: cornerSize,
    height: cornerSize,
    cursor: 'nw-resize',
  },
])

export const resizeSE = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    right: '-3px',
    width: cornerSize,
    height: cornerSize,
    cursor: 'se-resize',
  },
])

export const resizeSW = style([
  resizeHandleBase,
  {
    bottom: '-3px',
    left: '-3px',
    width: cornerSize,
    height: cornerSize,
    cursor: 'sw-resize',
  },
])
