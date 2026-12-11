import { style } from '@vanilla-extract/css'

export const container = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  width: '100%',
  minWidth: 0,
})

export const callout = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderInlineStart: '3px solid var(--warning)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
})

export const heading = style({
  margin: 0,
  fontWeight: 'var(--font-semibold)',
})

export const list = style({
  margin: 0,
  paddingInlineStart: 'var(--space-4)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const checkboxRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  cursor: 'pointer',
  selectors: {
    '&:has(input:disabled)': {
      cursor: 'not-allowed',
      opacity: 0.65,
    },
  },
})

export const checkboxInput = style({
  margin: 0,
  marginTop: '2px',
  flexShrink: 0,
})
