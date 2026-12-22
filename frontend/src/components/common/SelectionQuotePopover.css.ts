import { style } from '@vanilla-extract/css'
import { popoverBase } from '~/styles/popover.css'

/**
 * The toolbar of a selection. It is in the top layer of the browser, because it
 * can reach past the tile that holds the selection, over the sidebar or over
 * another tile, and each tile is a stacking context of its own.
 */
export const popover = style([
  popoverBase,
  {
    // Replace what the browser gives a `[popover]`: a box in the centre of the
    // screen, with its own padding and scroll bar.
    right: 'auto',
    bottom: 'auto',
    padding: 0,
    overflow: 'visible',
    borderRadius: 'var(--radius-overlay)',
    border: '1px solid var(--overlay-border)',
    backgroundColor: 'var(--overlay-surface)',
    WebkitBackdropFilter: 'var(--overlay-backdrop)',
    backdropFilter: 'var(--overlay-backdrop)',
    boxShadow: 'var(--overlay-shadow)',
  },
])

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
