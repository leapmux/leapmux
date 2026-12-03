import { style } from '@vanilla-extract/css'

export const popover = style({
  position: 'fixed',
  zIndex: 200,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  // Undo the visual viewport translation inherited from the body.
  transform: 'translateY(calc(-1 * var(--vv-shift, 0px)))',
})

export const actions = style({
  display: 'flex',
  alignItems: 'center',
  padding: 'var(--space-1)',
})

export const actionButton = style({
  'minWidth': '28px',
  'minHeight': '28px',
  'justifyContent': 'center',
  '@media': {
    '(pointer: coarse)': {
      minWidth: '36px',
      minHeight: '36px',
    },
  },
})
