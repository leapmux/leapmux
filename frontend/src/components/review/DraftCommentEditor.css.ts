import { style } from '@vanilla-extract/css'
import { iconButtonHover } from '~/styles/tokens'

export const root = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  width: '100%',
})

export const existingAttachmentsRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
})

export const existingAttachmentChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  maxWidth: '220px',
})

export const existingAttachmentButton = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'minWidth': 0,
  'cursor': 'pointer',
  'color': 'inherit',
  ':hover': {
    color: 'var(--primary)',
  },
})

export const attachmentIcon = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
})

export const removeButton = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'cursor': 'pointer',
  'color': 'var(--muted-foreground)',
  'flexShrink': 0,
  'borderRadius': 'var(--radius-small)',
  ':hover': iconButtonHover,
})

export const footerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const hiddenInput = style({
  display: 'none',
})

export const discardBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--secondary)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const errorBanner = style({
  fontSize: 'var(--text-7)',
  color: 'var(--danger-text)',
})
