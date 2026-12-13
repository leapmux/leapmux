import { style } from '@vanilla-extract/css'

export const setupPanel = style({
  width: '100%',
  minWidth: 0,
})

export const setupSettingsButton = style({
  marginRight: 'auto',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})
