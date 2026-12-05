import { style } from '@vanilla-extract/css'

export const typeSelector = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-4)',
  marginBottom: 'var(--space-4)',
})

export const typeOption = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const fieldRow = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
  gap: 'var(--space-3)',
  marginBottom: 'var(--space-3)',
})

export const fieldGroup = style({
  marginBottom: 'var(--space-3)',
})

export const trustNotice = style({
  marginBottom: 'var(--space-3)',
})

export const trustNoticeContent = style({
  display: 'grid',
  gap: 'var(--space-1)',
})
