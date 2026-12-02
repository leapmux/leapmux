import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

// Compact zero-Worker setup state sizes the dialog to its content instead of
// the 900px x 80vh creation layout, eliminating empty horizontal/vertical void.
export const setupDialog = style({
  'width': 'min(560px, 92vw)',
  'minWidth': '560px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      width: 'auto',
      minWidth: 'unset',
    },
  },
})

export const setupSettingsButton = style({
  marginRight: 'auto',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})
