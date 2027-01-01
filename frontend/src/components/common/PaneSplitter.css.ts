import { style } from '@vanilla-extract/css'
import { resizeHandleSelectors } from '~/styles/resizeHandle'

export const splitter = style({
  position: 'relative',
  flexShrink: 0,
  boxSizing: 'border-box',
  width: '4px',
  margin: '0 -2px',
  zIndex: 5,
  cursor: 'col-resize',
  touchAction: 'none',
  outline: 'none',
  selectors: {
    ...resizeHandleSelectors('horizontal'),
    '&:focus-visible::before': {
      background: 'var(--primary)',
      width: '2px',
    },
  },
})
