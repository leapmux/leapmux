import { style } from '@vanilla-extract/css'

export const notice = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-3)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
})

export const noticeWarning = style({
  color: 'var(--warning-text)',
  backgroundColor: 'var(--lm-warning-subtle)',
})

export const noticeText = style({
  flex: '1 1 16rem',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const noticeActions = style({
  display: 'flex',
  gap: 'var(--space-2)',
  marginInlineStart: 'auto',
})
