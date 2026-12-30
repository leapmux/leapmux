import { style } from '@vanilla-extract/css'

export const triggerContent = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  maxWidth: '240px',
})

export const triggerPrefix = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const triggerTitle = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  fontWeight: 500,
})

export const triggerBranch = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  maxWidth: '90px',
})

export const optionLeading = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  flexShrink: 0,
})

export const dotReady = style({
  backgroundColor: 'var(--success)',
})

export const dotBusy = style({
  backgroundColor: 'var(--warning)',
})

export const warningIcon = style({
  color: 'var(--warning)',
  flexShrink: 0,
})
