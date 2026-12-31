import { style } from '@vanilla-extract/css'
import { frostedOverlayProperties, popoverBase } from '~/styles/popover.css'

export const editorMentionChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '0 var(--space-1)',
  marginInline: '1px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid color-mix(in srgb, var(--primary) 28%, var(--border))',
  backgroundColor: 'color-mix(in srgb, var(--primary) 10%, var(--card))',
  color: 'var(--foreground)',
  fontSize: '0.92em',
  lineHeight: 1.35,
  verticalAlign: 'baseline',
  cursor: 'pointer',
  userSelect: 'none',
  transition: 'background-color var(--transition), border-color var(--transition)',
  selectors: {
    '&:hover': {
      backgroundColor: 'color-mix(in srgb, var(--primary) 16%, var(--card))',
      borderColor: 'color-mix(in srgb, var(--primary) 45%, var(--border))',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    '.ProseMirror-selectednode&': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
      backgroundColor: 'color-mix(in srgb, var(--primary) 18%, var(--card))',
    },
  },
})

export const editorMentionIcon = style({
  width: '12px',
  height: '12px',
  flexShrink: 0,
  color: 'var(--primary)',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
})

export const editorMentionIconSvg = style({
  width: '12px',
  height: '12px',
  flexShrink: 0,
  display: 'block',
  pointerEvents: 'none',
})

export const editorMentionLabel = style({
  maxWidth: '240px',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const editorMentionActionsPopover = style([
  popoverBase,
  {
    ...frostedOverlayProperties,
    padding: 'var(--space-1)',
    alignItems: 'center',
    gap: 'var(--space-1)',
  },
])

export const editorMentionActionButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: 'none',
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  cursor: 'pointer',
  selectors: {
    '&[data-action="open"]': {
      backgroundColor: 'var(--primary)',
      color: 'var(--primary-foreground)',
    },
    '&[data-action="remove"]': {
      color: 'var(--danger-text)',
    },
    '&:hover': {
      backgroundColor: 'var(--hover-veil)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})
