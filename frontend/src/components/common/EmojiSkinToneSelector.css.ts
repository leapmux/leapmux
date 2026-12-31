import { style } from '@vanilla-extract/css'

export const skinToneGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
  marginLeft: 'auto',
})

export const skinToneButton = style({
  appearance: 'none',
  border: '1px solid transparent',
  background: 'transparent',
  borderRadius: 'var(--radius-small)',
  padding: '1px 4px',
  fontSize: '13px',
  lineHeight: 1.2,
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--hover-veil)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const skinToneButtonActive = style({
  borderColor: 'var(--primary)',
  backgroundColor: 'var(--hover-veil)',
})
